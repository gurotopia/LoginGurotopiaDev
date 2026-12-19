// Package web implements the HTTP(S) endpoints of the Gurotopia login server.
// The routes and response formats mirror LoginGurotopia/index.ts.
package web

import (
	"bytes"
	"context"
	"crypto/tls"
	_ "embed"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"gurologin/internal/auth"
)

//go:embed template/dashboard.html
var dashboardTemplate string

//go:embed static/favicon.ico
var faviconICO []byte

const (
	maxBodyBytes = 2 << 20 // 2 MiB, generous for pipe-delimited client data
	// loginErrorMessageBlocked is shown once the per-IP attempt limit is hit.
	loginErrorMessageBlocked = "Login attempts exhausted from your IP, Please try again later after 1 hour"
	// loginErrorMessageSpent is used when the fifth failure is recorded on the
	// current request.
	loginErrorMessageSpent = "Login attempts exhausted from your IP, Please try again later after 1 hour"
	errorAnchor            = `<div class="row div-content-center">`
)

// Store is the database surface needed by the login endpoints. *database.DB
// implements it.
type Store interface {
	UserExists(ctx context.Context, growID string) (bool, error)
	Password(ctx context.Context, growID string) (string, bool, error)
}

// Options configures the web server.
type Options struct {
	Store  Store
	Logger *log.Logger
}

// Server serves the dashboard and login/token endpoints.
type Server struct {
	opts     Options
	logger   *log.Logger
	attempts *auth.Attempts
	mux      *http.ServeMux
}

// New builds a Server with all routes registered.
func New(opts Options) *Server {
	logger := opts.Logger
	if logger == nil {
		logger = log.Default()
	}
	s := &Server{
		opts:     opts,
		logger:   logger,
		attempts: auth.NewAttempts(),
		mux:      http.NewServeMux(),
	}

	s.mux.HandleFunc("GET /{$}", s.handleRoot)
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("/favicon.ico", s.handleFavicon)
	s.mux.HandleFunc("/player/login/dashboard", s.handleDashboard)
	s.mux.HandleFunc("/player/growid/login/validate", s.handleValidate)
	s.mux.HandleFunc("/player/growid/checktoken", s.handleCheckTokenRedirect)
	s.mux.HandleFunc("/player/growid/validate/checktoken", s.handleCheckToken)
	return s
}

// Handler returns the root HTTP handler with CORS and request logging applied.
func (s *Server) Handler() http.Handler {
	var h http.Handler = s.mux
	h = s.logMiddleware(h)
	h = s.corsMiddleware(h)
	return h
}

// ---------- middleware ----------

func (s *Server) clientIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && host != "" {
		return host
	}
	if r.RemoteAddr == "" {
		return "unknown"
	}
	return r.RemoteAddr
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (s *Server) logMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		details := ""
		if ct := r.Header.Get("Content-Type"); ct != "" {
			details += " ct=" + logPreview(ct, 60)
		}
		if ua := r.Header.Get("User-Agent"); ua != "" {
			details += " ua=" + logPreview(ua, 90)
		}
		if ln := r.Header.Get("Content-Length"); ln != "" {
			details += " len=" + ln + "B"
		}
		s.logger.Printf("[REQ] %s %s -> %s | %d | %dms%s",
			r.Method, r.URL.Path, s.clientIP(r), status, time.Since(start).Milliseconds(), details)
	})
}

// logPreview makes a single-line, bounded, quoted copy of untrusted text for logs.
func logPreview(value string, max int) string {
	value = strings.ReplaceAll(value, "\r", `\r`)
	value = strings.ReplaceAll(value, "\n", `\n`)
	value = strings.ReplaceAll(value, "\t", `\t`)
	if len([]rune(value)) > max {
		runes := []rune(value)
		value = string(runes[:max]) + "…"
	}
	return strconv.Quote(value)
}

func (s *Server) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		if r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Methods", "GET,HEAD,PUT,PATCH,POST,DELETE")
			w.Header().Set("Access-Control-Allow-Headers", r.Header.Get("Access-Control-Request-Headers"))
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ---------- body parsing ----------

// formData is an ordered key/value view of a parsed request body.
type formData struct {
	keys         []string
	values       map[string]string
	parsedObject bool // true for JSON objects and urlencoded forms
	raw          string
	contentType  string
}

func newFormData() *formData {
	return &formData{values: map[string]string{}}
}

func (f *formData) add(key, value string) {
	if _, exists := f.values[key]; !exists {
		f.keys = append(f.keys, key)
	}
	f.values[key] = value
}

func (f *formData) Get(key string) string {
	if f == nil {
		return ""
	}
	return f.values[key]
}

func (f *formData) Has(key string) bool {
	if f == nil {
		return false
	}
	_, ok := f.values[key]
	return ok
}

func mediaTypeOf(header string) string {
	if header == "" {
		return ""
	}
	if mt, _, err := mime.ParseMediaType(header); err == nil {
		return strings.ToLower(mt)
	}
	return strings.ToLower(strings.TrimSpace(strings.Split(header, ";")[0]))
}

func parseBody(r *http.Request) (*formData, error) {
	fd := newFormData()
	fd.contentType = mediaTypeOf(r.Header.Get("Content-Type"))
	if r.Body == nil {
		return fd, nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	if err != nil {
		return fd, err
	}
	if len(raw) == 0 {
		return fd, nil
	}
	fd.raw = string(raw)

	switch {
	case fd.contentType == "application/json" || strings.HasSuffix(fd.contentType, "+json"):
		if err := parseJSONObject(raw, fd); err != nil {
			return fd, err
		}
		fd.parsedObject = true
	case fd.contentType == "application/x-www-form-urlencoded":
		parseQueryInto(string(raw), fd)
		fd.parsedObject = true
	default:
		fd.raw = string(raw)
	}
	return fd, nil
}

func parseJSONObject(raw []byte, fd *formData) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return fmt.Errorf("JSON body must be an object")
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := keyTok.(string)
		if !ok {
			return fmt.Errorf("invalid JSON object key")
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return err
		}
		fd.add(key, jsonValueToString(value))
	}
	if _, err := dec.Token(); err != nil { // consume closing '}'
		return err
	}
	return nil
}

func jsonValueToString(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	switch trimmed[0] {
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err == nil {
			return s
		}
		return string(trimmed)
	case 'n': // null
		return ""
	default: // numbers, booleans, nested objects/arrays
		return string(trimmed)
	}
}

func parseQueryInto(raw string, fd *formData) {
	if raw == "" {
		return
	}
	for _, part := range strings.Split(raw, "&") {
		if part == "" {
			continue
		}
		k, v, _ := strings.Cut(part, "=")
		if uk, err := url.QueryUnescape(k); err == nil {
			k = uk
		}
		if uv, err := url.QueryUnescape(v); err == nil {
			v = uv
		}
		fd.add(k, v)
	}
}

func parseQueryValues(raw string) url.Values {
	values, _ := url.ParseQuery(raw)
	if values == nil {
		values = url.Values{}
	}
	return values
}

// ---------- responses ----------

type errorResponse struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

type validateSuccessResponse struct {
	Status      string `json:"status"`
	Message     string `json:"message"`
	Token       string `json:"token"`
	URL         string `json:"url"`
	AccountType string `json:"accountType"`
}

type checkTokenSuccessResponse struct {
	Status      string `json:"status"`
	Message     string `json:"message"`
	Token       string `json:"token"`
	URL         string `json:"url"`
	AccountType string `json:"accountType"`
	AccountAge  int    `json:"accountAge"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	writeJSONWithType(w, status, v, "application/json; charset=utf-8")
}

// writeHTMLJSON matches Express's res.send(JSON.stringify(...)) used by
// LoginGurotopia for successful validate/checktoken responses: the body is JSON,
// but Express sets Content-Type to text/html; charset=utf-8 for strings.
func writeHTMLJSON(w http.ResponseWriter, status int, v any) {
	writeJSONWithType(w, status, v, "text/html; charset=utf-8")
}

func writeJSONWithType(w http.ResponseWriter, status int, v any, contentType string) {
	body, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, errorResponse{Status: "error", Message: message})
}

func (s *Server) writeValidateSuccess(w http.ResponseWriter, message, token string) {
	writeHTMLJSON(w, http.StatusOK, validateSuccessResponse{
		Status:      "success",
		Message:     message,
		Token:       token,
		URL:         "",
		AccountType: "growtopia",
	})
}

// injectTemplate replaces the {{ data }} placeholders and returns the HTML.
func injectTemplate(encodedData string) string {
	// LoginGurotopia used String.replace (first occurrence only), leaving the
	// registration form's hidden input unreplaced. Replacing all occurrences
	// fixes that while keeping the same markup.
	return strings.ReplaceAll(dashboardTemplate, "{{ data }}", encodedData)
}

func (s *Server) writeErrorHTML(w http.ResponseWriter, encodedData, message string) {
	s.writeErrorHTMLMode(w, encodedData, message, "login")
}

func (s *Server) writeErrorHTMLMode(w http.ResponseWriter, encodedData, message, formMode string) {
	content := injectTemplate(encodedData)
	errorHTML := `<div class="text-danger text-danger-wrapper"><ul><li>` + html.EscapeString(message) + `</li></ul></div>`
	content = strings.Replace(content, errorAnchor, errorHTML+errorAnchor, 1)
	if formMode == "register" {
		content = strings.Replace(content, `<body data-form="login"`, `<body data-form="register"`, 1)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(content))
}

// writeLoginErrorHTML mirrors LoginGurotopia's error page for failed logins:
// clientData = btoa(growId), then encoded again with base64 before replacing
// {{ data }}.
func (s *Server) writeLoginErrorHTML(w http.ResponseWriter, growID, message string) {
	clientData := auth.EncodeBase64(growID) // btoa(growId)
	encoded := auth.EncodeBase64(clientData)
	s.writeErrorHTMLMode(w, encoded, message, "login")
}

// writeRegisterErrorHTML shows the dashboard with the registration form active
// and its GrowID input cleared, so the player can pick another name.
func (s *Server) writeRegisterErrorHTML(w http.ResponseWriter, growID, message string) {
	clientData := auth.EncodeBase64(growID) // btoa(growId)
	encoded := auth.EncodeBase64(clientData)
	s.writeErrorHTMLMode(w, encoded, message, "register")
}

// ---------- handlers ----------

func (s *Server) handleRoot(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("Hello, world!"))
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleFavicon(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "image/x-icon")
	w.Header().Set("Cache-Control", "public, max-age=0")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(faviconICO)
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	clientData := ""
	fd, err := parseBody(r)
	if err != nil {
		s.logger.Printf("[DASHBOARD] %s %s from %s | body parse error: %v | contentType=%q preview=%s -> 400",
			r.Method, r.URL.Path, ip, err, fd.contentType, logPreview(fd.raw, 200))
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}
	if fd.parsedObject && len(fd.keys) > 0 {
		clientData = fd.keys[0]
	}
	encoded := auth.EncodeBase64(clientData)
	if fd.parsedObject {
		s.logger.Printf("[DASHBOARD] from %s | contentType=%q keys=%d clientDataLen=%d preview=%s",
			ip, fd.contentType, len(fd.keys), len(clientData), logPreview(clientData, 160))
	} else if fd.raw != "" {
		s.logger.Printf("[DASHBOARD] from %s | contentType=%q rawBodyLen=%d preview=%s (not a JSON/form object; token will be empty)",
			ip, fd.contentType, len(fd.raw), logPreview(fd.raw, 160))
	} else {
		s.logger.Printf("[DASHBOARD] from %s | empty body", ip)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(injectTemplate(encoded)))
}

func (s *Server) handleValidate(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)

	if !isLoopbackIP(ip) {
		if blocked, _ := s.attempts.Check(ip); blocked {
			s.logger.Printf("[VALIDATE] from %s -> rejected: IP is locked out (attempts exhausted)", ip)
			s.writeErrorHTML(w, "", loginErrorMessageBlocked)
			return
		}
	}

	fd, err := parseBody(r)
	if err != nil {
		s.logger.Printf("[VALIDATE] from %s | body parse error: %v -> 400", ip, err)
		writeJSONError(w, http.StatusBadRequest, "Invalid request body")
		return
	}

	email := fd.Get("email")
	clientToken := fd.Get("_token")
	growID := fd.Get("growId")
	password := fd.Get("password")

	if email != "" {
		// Registration
		s.logger.Printf("[VALIDATE] from %s | mode=register growId=%q hasToken=%t contentType=%q",
			ip, logPreview(growID, 40), clientToken != "", fd.contentType)
		confirmPassword := fd.Get("password_confirmation")
		if growID == "" || password == "" {
			s.logger.Printf("[VALIDATE] mode=register from %s -> missing GrowID or password", ip)
			s.writeRegisterErrorHTML(w, growID, "Missing GrowID or password for registration.")
			return
		}
		if confirmPassword != "" && password != confirmPassword {
			s.logger.Printf("[VALIDATE] mode=register growId=%q from %s -> passwords do not match", logPreview(growID, 40), ip)
			s.writeRegisterErrorHTML(w, growID, "Passwords do not match.")
			return
		}
		if s.opts.Store != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			exists, err := s.opts.Store.UserExists(ctx, growID)
			cancel()
			if err != nil {
				s.logger.Printf("[VALIDATE] mode=register growId=%q from %s -> database error: %v", logPreview(growID, 40), ip, err)
				writeJSONError(w, http.StatusInternalServerError, "Internal Server Error")
				return
			}
			if exists {
				s.logger.Printf("[VALIDATE] mode=register growId=%q from %s -> rejected: GrowID already taken", logPreview(growID, 40), ip)
				s.writeRegisterErrorHTML(w, growID, "GrowID is already taken. Please choose another name.")
				return
			}
		}
		s.attempts.Reset(ip)
		token := auth.BuildRegisterToken(clientToken, growID, password)
		s.logger.Printf("[VALIDATE] mode=register growId=%q from %s -> success (registration token issued)", logPreview(growID, 40), ip)
		s.writeValidateSuccess(w, "Account Created and Validated.", token)
		return
	}

	// Login
	s.logger.Printf("[VALIDATE] from %s | mode=login growId=%q hasToken=%t contentType=%q",
		ip, logPreview(growID, 40), clientToken != "", fd.contentType)
	if growID == "" || password == "" {
		s.logger.Printf("[VALIDATE] mode=login from %s -> missing growId or password", ip)
		writeJSONError(w, http.StatusOK, "Missing growId or password")
		return
	}
	if s.opts.Store != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		stored, found, err := s.opts.Store.Password(ctx, growID)
		cancel()
		if err != nil {
			s.logger.Printf("[VALIDATE] mode=login growId=%q from %s -> database error: %v", logPreview(growID, 40), ip, err)
			writeJSONError(w, http.StatusInternalServerError, "Internal Server Error")
			return
		}
		if !found || stored != password {
			s.handleFailedLogin(w, ip, growID)
			return
		}
	}
	s.attempts.Reset(ip)
	token := auth.BuildLoginToken(clientToken, growID, password)
	s.logger.Printf("[VALIDATE] mode=login growId=%q from %s -> success (login token issued)", logPreview(growID, 40), ip)
	s.writeValidateSuccess(w, "Account Validated.", token)
}

func (s *Server) handleFailedLogin(w http.ResponseWriter, ip, growID string) {
	// All local clients share 127.0.0.1/::1, so a lockout there would lock the
	// owner out of their own local server for an hour. Keep showing the generic
	// mismatch error without enforcing the per-IP lockout on loopback.
	if isLoopbackIP(ip) {
		s.logger.Printf("[VALIDATE] mode=login growId=%q from %s -> failed: invalid credentials (loopback: lockout disabled)",
			logPreview(growID, 40), ip)
		s.writeLoginErrorHTML(w, growID, "Account credentials missmatched.")
		return
	}

	attemptsLeft := s.attempts.RecordFailure(ip)
	if attemptsLeft > 0 {
		message := fmt.Sprintf("Account credentials missmatched. You have %d attempt(s) left.", attemptsLeft)
		s.logger.Printf("[VALIDATE] mode=login growId=%q from %s -> failed: invalid credentials (%d attempt(s) left)",
			logPreview(growID, 40), ip, attemptsLeft)
		s.writeLoginErrorHTML(w, growID, message)
		return
	}
	s.logger.Printf("[VALIDATE] mode=login growId=%q from %s -> failed: invalid credentials (IP now locked for 1 hour)",
		logPreview(growID, 40), ip)
	s.writeLoginErrorHTML(w, growID, loginErrorMessageSpent)
}

func isLoopbackIP(ip string) bool {
	parsed := net.ParseIP(ip)
	return parsed != nil && parsed.IsLoopback()
}

func (s *Server) handleCheckTokenRedirect(w http.ResponseWriter, r *http.Request) {
	s.logger.Printf("[CHECKTOKEN] %s from %s -> redirect to /player/growid/validate/checktoken", r.Method, s.clientIP(r))
	w.Header().Set("Location", "/player/growid/validate/checktoken")
	w.WriteHeader(http.StatusTemporaryRedirect)
}

func (s *Server) handleCheckToken(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	// Every error path in this handler responds HTTP 200 with a JSON error,
	// matching LoginGurotopia's catch block.
	internalError := func(err error) {
		s.logger.Printf("[CHECKTOKEN] from %s -> database error: %v", ip, err)
		writeJSONError(w, http.StatusOK, "Internal Server Error")
	}

	fd, err := parseBody(r)
	if err != nil {
		s.logger.Printf("[CHECKTOKEN] from %s | body parse error: %v -> 400", ip, err)
		writeJSONError(w, http.StatusBadRequest, "Invalid request body")
		return
	}

	var refreshToken, clientData, source string
	source = "empty"
	if fd.parsedObject {
		if fd.Has("refreshToken") || fd.Has("clientData") {
			refreshToken = fd.Get("refreshToken")
			clientData = fd.Get("clientData")
			if strings.Contains(fd.contentType, "application/json") {
				source = "json/object"
			} else {
				source = "form-urlencoded"
			}
		} else if len(fd.keys) == 1 {
			params := parseQueryValues(fd.keys[0])
			refreshToken = params.Get("refreshToken")
			clientData = params.Get("clientData")
			if refreshToken != "" || clientData != "" {
				source = "single-key-form-payload"
			}
		}
	} else if fd.raw != "" {
		params := parseQueryValues(fd.raw)
		refreshToken = params.Get("refreshToken")
		clientData = params.Get("clientData")
		if refreshToken != "" || clientData != "" {
			source = "raw-stream"
		}
	}

	s.logger.Printf("[CHECKTOKEN] from %s | parsed as %s | refreshTokenLen=%d clientDataLen=%d contentType=%q",
		ip, source, len(refreshToken), len(clientData), fd.contentType)

	if refreshToken == "" || clientData == "" {
		s.logger.Printf("[CHECKTOKEN] from %s -> missing refreshToken or clientData", ip)
		writeJSONError(w, http.StatusOK, "Missing refreshToken or clientData")
		return
	}

	decoded := auth.DecodeBase64Lenient(refreshToken)
	params := auth.TokenParams(decoded)
	tokenGrowID := params.Get("growId")
	tokenPassword := params.Get("password")
	isReg := params.Get("reg") == "1"

	s.logger.Printf("[CHECKTOKEN] from %s | growId=%q reg=%t hasPassword=%t",
		ip, logPreview(tokenGrowID, 40), isReg, tokenPassword != "")

	if tokenGrowID != "" && s.opts.Store != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		stored, found, err := s.opts.Store.Password(ctx, tokenGrowID)
		cancel()
		if err != nil {
			internalError(err)
			return
		}
		if isReg {
			if found {
				// Gurotopia creates the account when the client first connects
				// with a reg=1 token. On later token refreshes the same account
				// exists; only a different password means the GrowID is truly
				// taken by someone else.
				if tokenPassword != "" && stored == tokenPassword {
					s.logger.Printf("[CHECKTOKEN] growId=%q from %s -> registration already completed; refreshing as login", logPreview(tokenGrowID, 40), ip)
					isReg = false
				} else {
					s.logger.Printf("[CHECKTOKEN] growId=%q from %s -> rejected: GrowID is already taken", logPreview(tokenGrowID, 40), ip)
					writeJSONError(w, http.StatusOK, "GrowID is already taken")
					return
				}
			}
		} else if tokenPassword != "" {
			if !found || stored != tokenPassword {
				s.logger.Printf("[CHECKTOKEN] growId=%q from %s -> rejected: invalid credentials in token", logPreview(tokenGrowID, 40), ip)
				writeJSONError(w, http.StatusOK, "Invalid credentials in token")
				return
			}
		}
	}

	if !isReg {
		decoded = auth.StripLoginReg(decoded)
		decoded = auth.StripRegisterReg(decoded)
	}
	refreshed := auth.RefreshToken(decoded, clientData)
	token := auth.EncodeBase64(refreshed)

	s.logger.Printf("[CHECKTOKEN] growId=%q reg=%t from %s -> success (refreshed token issued)", logPreview(tokenGrowID, 40), isReg, ip)
	writeHTMLJSON(w, http.StatusOK, checkTokenSuccessResponse{
		Status:      "success",
		Message:     "Account Validated.",
		Token:       token,
		URL:         "",
		AccountType: "growtopia",
		AccountAge:  2,
	})
}

// ---------- TLS helper ----------

// BuildTLSConfig validates the certificate/key pair eagerly (so startup fails
// fast on a bad file) and returns a TLS config for http.Server.
func BuildTLSConfig(certFile, keyFile string) (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("load TLS certificate/key: %w", err)
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			log.Printf("[TLS] ClientHello from %s sni=%q alpn=%v versions=%v",
				hello.Conn.RemoteAddr(), hello.ServerName, hello.SupportedProtos, hello.SupportedVersions)
			return nil, nil
		},
	}, nil
}
