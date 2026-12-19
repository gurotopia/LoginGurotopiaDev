package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"gurologin/internal/auth"
)

type fakeStore struct {
	users       map[string]string
	err         error
	existsCalls int
	passCalls   int
}

func (f *fakeStore) UserExists(_ context.Context, growID string) (bool, error) {
	f.existsCalls++
	if f.err != nil {
		return false, f.err
	}
	_, ok := f.users[growID]
	return ok, nil
}

func (f *fakeStore) Password(_ context.Context, growID string) (string, bool, error) {
	f.passCalls++
	if f.err != nil {
		return "", false, f.err
	}
	pw, ok := f.users[growID]
	return pw, ok, nil
}

func testHandler(opts Options) http.Handler {
	if opts.Logger == nil {
		opts.Logger = log.New(io.Discard, "", 0)
	}
	return New(opts).Handler()
}

func request(h http.Handler, method, target, contentType, body string, mutate func(*http.Request)) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if mutate != nil {
		mutate(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func formBody(values url.Values) string { return values.Encode() }

func decodeJSON(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("invalid JSON %q: %v", rec.Body.String(), err)
	}
	return out
}

func TestRootHealthAndFavicon(t *testing.T) {
	h := testHandler(Options{})

	rec := request(h, http.MethodGet, "/", "", "", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "Hello, world!" {
		t.Fatalf("GET / = %d %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("root content-type = %q", ct)
	}

	rec = request(h, http.MethodGet, "/healthz", "", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("health status = %d", rec.Code)
	}
	if got := decodeJSON(t, rec); got["status"] != "ok" {
		t.Fatalf("health body = %#v", got)
	}

	rec = request(h, http.MethodGet, "/favicon.ico", "", "", nil)
	if rec.Code != http.StatusOK || rec.Body.Len() != len(faviconICO) {
		t.Fatalf("favicon = %d len %d", rec.Code, rec.Body.Len())
	}

	rec = request(h, http.MethodGet, "/does-not-exist", "", "", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown route status = %d, want 404", rec.Code)
	}
}

func TestDashboardJSON(t *testing.T) {
	h := testHandler(Options{})
	rawKey := "tankIDName|\ntankIDPass|\nrequestedName|\nf|1\nprotocol|225"
	body := `{"` + strings.ReplaceAll(rawKey, "\n", `\n`) + `": ""}`
	rec := request(h, http.MethodPost, "/player/login/dashboard", "application/json", body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("dashboard status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("dashboard content-type = %q", ct)
	}
	encoded := auth.EncodeBase64(rawKey)
	if strings.Contains(rec.Body.String(), "{{ data }}") {
		t.Fatalf("dashboard still contains template placeholder")
	}
	if got := strings.Count(rec.Body.String(), `value="`+encoded+`"`); got != 2 {
		t.Fatalf("encoded client data injected %d times, want 2", got)
	}
}

func TestDashboardFormAndEmpty(t *testing.T) {
	h := testHandler(Options{})
	rawKey := "tankIDName|akio\nprotocol|225"
	body := url.Values{rawKey: {""}}.Encode()
	rec := request(h, http.MethodPost, "/player/login/dashboard", "application/x-www-form-urlencoded", body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("dashboard form status = %d", rec.Code)
	}
	encoded := auth.EncodeBase64(rawKey)
	if got := strings.Count(rec.Body.String(), `value="`+encoded+`"`); got != 2 {
		t.Fatalf("encoded form data injected %d times, want 2", got)
	}

	rec = request(h, http.MethodGet, "/player/login/dashboard", "", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("dashboard GET status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "{{ data }}") {
		t.Fatalf("GET dashboard still contains template placeholder")
	}
	if got := strings.Count(rec.Body.String(), `<input name="_token" type="hidden" value=""`); got != 2 {
		t.Fatalf("empty dashboard tokens = %d, want 2", got)
	}
}

func TestValidateRegistrationSuccess(t *testing.T) {
	store := &fakeStore{users: map[string]string{}}
	h := testHandler(Options{Store: store})
	body := formBody(url.Values{
		"_token":                {"client-token"},
		"growId":                {"NewUser"},
		"email":                 {"new@example.com"},
		"password":              {"secret"},
		"password_confirmation": {"secret"},
	})
	rec := request(h, http.MethodPost, "/player/growid/login/validate", "application/x-www-form-urlencoded", body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Fatalf("register success content-type = %q, want text/html; charset=utf-8 (Express res.send)", ct)
	}
	resp := decodeJSON(t, rec)
	if resp["status"] != "success" || resp["message"] != "Account Created and Validated." ||
		resp["url"] != "" || resp["accountType"] != "growtopia" {
		t.Fatalf("unexpected response: %#v", resp)
	}
	token, _ := resp["token"].(string)
	wantDecoded := "_token=client-token&growId=NewUser&password=secret&reg=1"
	if got := auth.DecodeBase64Lenient(token); got != wantDecoded {
		t.Fatalf("token decoded = %q, want %q", got, wantDecoded)
	}
	if store.existsCalls != 1 {
		t.Fatalf("UserExists calls = %d, want 1", store.existsCalls)
	}
	if len(store.users) != 0 {
		t.Fatalf("web layer must not insert users")
	}
}

func TestValidateRegistrationErrors(t *testing.T) {
	h := testHandler(Options{Store: &fakeStore{users: map[string]string{"Taken": "x"}}})

	// Missing password
	body := formBody(url.Values{"_token": {"t"}, "growId": {"NewUser"}, "email": {"a@b.c"}, "password_confirmation": {"x"}})
	rec := request(h, http.MethodPost, "/player/growid/login/validate", "application/x-www-form-urlencoded", body, nil)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("missing password response = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), "Missing GrowID or password for registration.") {
		t.Fatalf("missing password message absent")
	}
	if strings.Contains(rec.Body.String(), "{{ data }}") {
		t.Fatalf("error page still contains placeholder")
	}
	if !strings.Contains(rec.Body.String(), `<body data-form="register"`) {
		t.Fatalf("registration error should reopen the register form")
	}
	// Double base64 of growId, as in LoginGurotopia.
	doubled := auth.EncodeBase64(auth.EncodeBase64("NewUser"))
	if got := strings.Count(rec.Body.String(), `value="`+doubled+`"`); got != 2 {
		t.Fatalf("error page data injected %d times, want 2", got)
	}

	// Password mismatch
	body = formBody(url.Values{
		"_token": {"t"}, "growId": {"NewUser"}, "email": {"a@b.c"},
		"password": {"one"}, "password_confirmation": {"two"},
	})
	rec = request(h, http.MethodPost, "/player/growid/login/validate", "application/x-www-form-urlencoded", body, nil)
	if !strings.Contains(rec.Body.String(), "Passwords do not match.") {
		t.Fatalf("password mismatch message absent")
	}
	if !strings.Contains(rec.Body.String(), `<body data-form="register"`) {
		t.Fatalf("password mismatch should reopen the register form")
	}

	// Duplicate growId: only GrowID availability is checked; the response
	// re-opens the registration form with the taken GrowID cleared.
	body = formBody(url.Values{
		"_token": {"t"}, "growId": {"Taken"}, "email": {"a@b.c"},
		"password": {"one"}, "password_confirmation": {"one"},
	})
	rec = request(h, http.MethodPost, "/player/growid/login/validate", "application/x-www-form-urlencoded", body, nil)
	if !strings.Contains(rec.Body.String(), "GrowID is already taken. Please choose another name.") {
		t.Fatalf("duplicate growId message absent: %s", rec.Body.String()[:min(400, rec.Body.Len())])
	}
	if strings.Contains(rec.Body.String(), `GrowID &#34;Taken&#34;`) || strings.Contains(rec.Body.String(), `GrowID "Taken"`) {
		t.Fatalf("duplicate growId message should not echo the GrowID")
	}
	if !strings.Contains(rec.Body.String(), `<body data-form="register"`) {
		t.Fatalf("duplicate GrowID should reopen the register form")
	}
	if strings.Contains(rec.Body.String(), `<body data-form="login"`) {
		t.Fatalf("duplicate GrowID kept the login form active")
	}
	if !strings.Contains(rec.Body.String(), `id="register-name"`) {
		t.Fatalf("register GrowID input missing")
	}
	if !strings.Contains(rec.Body.String(), `registerNameInput.value = '';`) {
		t.Fatalf("register form should clear the GrowID input")
	}
	if !strings.Contains(rec.Body.String(), `<div class="text-danger text-danger-wrapper"><ul><li>`) {
		t.Fatalf("error markup not injected")
	}
}

func TestValidateLoginSuccessAndMissing(t *testing.T) {
	store := &fakeStore{users: map[string]string{"Akio": "secret"}}
	h := testHandler(Options{Store: store})

	body := formBody(url.Values{"_token": {"tok"}, "growId": {"Akio"}, "password": {"secret"}})
	rec := request(h, http.MethodPost, "/player/growid/login/validate", "application/x-www-form-urlencoded", body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Fatalf("login success content-type = %q, want text/html; charset=utf-8 (Express res.send)", ct)
	}
	resp := decodeJSON(t, rec)
	if resp["status"] != "success" || resp["message"] != "Account Validated." ||
		resp["url"] != "" || resp["accountType"] != "growtopia" {
		t.Fatalf("unexpected response: %#v", resp)
	}
	if got := auth.DecodeBase64Lenient(resp["token"].(string)); got != "_token=tok&growId=Akio&password=secret&reg=0" {
		t.Fatalf("token decoded = %q", got)
	}

	// Missing fields -> 200 JSON error.
	rec = request(h, http.MethodPost, "/player/growid/login/validate", "application/x-www-form-urlencoded", "growId=Akio", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("missing fields status = %d", rec.Code)
	}
	resp = decodeJSON(t, rec)
	if resp["status"] != "error" || resp["message"] != "Missing growId or password" {
		t.Fatalf("missing fields response = %#v", resp)
	}
}

func TestValidateLoginFailureLockoutAndReset(t *testing.T) {
	store := &fakeStore{users: map[string]string{"Akio": "secret"}}
	h := testHandler(Options{Store: store})

	for i := 1; i <= 4; i++ {
		body := formBody(url.Values{"growId": {"Akio"}, "password": {"wrong"}})
		rec := request(h, http.MethodPost, "/player/growid/login/validate", "application/x-www-form-urlencoded", body, nil)
		msg := "Account credentials missmatched. You have " + itoa(5-i) + " attempt(s) left."
		if !strings.Contains(rec.Body.String(), msg) {
			t.Fatalf("attempt %d: message %q missing", i, msg)
		}
	}
	// Unknown growId uses the same counter and shows the same generic error.
	body := formBody(url.Values{"growId": {"nobody"}, "password": {"wrong"}})
	rec := request(h, http.MethodPost, "/player/growid/login/validate", "application/x-www-form-urlencoded", body, nil)
	if !strings.Contains(rec.Body.String(), "Login attempts exhausted from your IP, Please try again later after 1 hour") {
		t.Fatalf("fifth failure should exhaust attempts")
	}
	// Even the correct password is rejected while blocked, and the store is not queried.
	callsBefore := store.passCalls
	body = formBody(url.Values{"growId": {"Akio"}, "password": {"secret"}})
	rec = request(h, http.MethodPost, "/player/growid/login/validate", "application/x-www-form-urlencoded", body, nil)
	if !strings.Contains(rec.Body.String(), "Login attempts exhausted") {
		t.Fatalf("blocked request should show exhausted message")
	}
	if store.passCalls != callsBefore {
		t.Fatalf("blocked request queried the database")
	}

	// A different IP is unaffected and a success resets its attempt counter.
	otherIP := func(r *http.Request) { r.RemoteAddr = "203.0.113.9:5555" }
	body = formBody(url.Values{"growId": {"Akio"}, "password": {"wrong"}})
	rec = request(h, http.MethodPost, "/player/growid/login/validate", "application/x-www-form-urlencoded", body, otherIP)
	if !strings.Contains(rec.Body.String(), "Account credentials missmatched. You have 4 attempt(s) left.") {
		t.Fatalf("other IP first failure unexpected: %s", rec.Body.String()[:min(300, rec.Body.Len())])
	}
	body = formBody(url.Values{"growId": {"Akio"}, "password": {"secret"}})
	rec = request(h, http.MethodPost, "/player/growid/login/validate", "application/x-www-form-urlencoded", body, otherIP)
	if resp := decodeJSON(t, rec); resp["status"] != "success" {
		t.Fatalf("other IP valid login failed: %#v", resp)
	}
	body = formBody(url.Values{"growId": {"Akio"}, "password": {"wrong"}})
	rec = request(h, http.MethodPost, "/player/growid/login/validate", "application/x-www-form-urlencoded", body, otherIP)
	if !strings.Contains(rec.Body.String(), "You have 4 attempt(s) left.") {
		t.Fatalf("successful login should have reset attempts for the IP")
	}
}

func TestValidateLoginFailureMessagesAndLoopbackNoLockout(t *testing.T) {
	store := &fakeStore{users: map[string]string{"Akio": "secret"}}
	h := testHandler(Options{Store: store})
	loopback := func(r *http.Request) { r.RemoteAddr = "127.0.0.1:5555" }

	// Unknown GrowID and wrong password both show only the generic mismatch
	// message, without revealing which field was wrong or echoing the GrowID.
	for _, body := range []string{
		formBody(url.Values{"growId": {"GhostUser"}, "password": {"whatever"}}),
		formBody(url.Values{"growId": {"Akio"}, "password": {"wrong"}}),
	} {
		rec := request(h, http.MethodPost, "/player/growid/login/validate", "application/x-www-form-urlencoded", body, loopback)
		if !strings.Contains(rec.Body.String(), "Account credentials missmatched.") {
			t.Fatalf("generic mismatch message missing: %s", rec.Body.String()[:min(400, rec.Body.Len())])
		}
		if strings.Contains(rec.Body.String(), "was not found") ||
			strings.Contains(rec.Body.String(), "Wrong password") ||
			strings.Contains(rec.Body.String(), "GhostUser") {
			t.Fatalf("error page leaked credential detail: %s", rec.Body.String()[:min(400, rec.Body.Len())])
		}
	}

	// Repeated failures from loopback never lock the local owner out.
	for i := 0; i < 8; i++ {
		body := formBody(url.Values{"growId": {"Akio"}, "password": {"wrong"}})
		rec := request(h, http.MethodPost, "/player/growid/login/validate", "application/x-www-form-urlencoded", body, loopback)
		if !strings.Contains(rec.Body.String(), "Account credentials missmatched.") {
			t.Fatalf("loopback attempt %d got unexpected response: %s", i+1, rec.Body.String()[:min(300, rec.Body.Len())])
		}
	}

	// Correct credentials still work from loopback afterwards.
	body := formBody(url.Values{"growId": {"Akio"}, "password": {"secret"}})
	rec := request(h, http.MethodPost, "/player/growid/login/validate", "application/x-www-form-urlencoded", body, loopback)
	if resp := decodeJSON(t, rec); resp["status"] != "success" {
		t.Fatalf("valid login after loopback failures = %#v", resp)
	}
}

func TestValidateDatabaseError(t *testing.T) {
	store := &fakeStore{users: map[string]string{}, err: errors.New("db down")}
	h := testHandler(Options{Store: store})

	body := formBody(url.Values{"growId": {"Akio"}, "password": {"secret"}})
	rec := request(h, http.MethodPost, "/player/growid/login/validate", "application/x-www-form-urlencoded", body, nil)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("login DB error status = %d, want 500", rec.Code)
	}
	resp := decodeJSON(t, rec)
	if resp["status"] != "error" || resp["message"] != "Internal Server Error" {
		t.Fatalf("login DB error response = %#v", resp)
	}

	body = formBody(url.Values{"growId": {"Akio"}, "password": {"secret"}, "email": {"a@b.c"}, "password_confirmation": {"secret"}})
	rec = request(h, http.MethodPost, "/player/growid/login/validate", "application/x-www-form-urlencoded", body, nil)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("register DB error status = %d, want 500", rec.Code)
	}
}

func TestCheckTokenRedirect(t *testing.T) {
	h := testHandler(Options{})
	rec := request(h, http.MethodPost, "/player/growid/checktoken", "application/x-www-form-urlencoded", "refreshToken=a&clientData=b", nil)
	if rec.Code != http.StatusTemporaryRedirect {
		t.Fatalf("redirect status = %d, want 307", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/player/growid/validate/checktoken" {
		t.Fatalf("redirect location = %q", loc)
	}
}

func makeToken(decoded string) string { return auth.EncodeBase64(decoded) }

func TestCheckTokenFlows(t *testing.T) {
	store := &fakeStore{users: map[string]string{"Akio": "secret", "Taken": "x"}}
	h := testHandler(Options{Store: store})

	loginToken := makeToken("_token=old&growId=Akio&password=secret&reg=0")
	newClient := "bmV3" // arbitrary clientData string
	wantDecoded := "_token=" + auth.EncodeBase64(newClient) + "&growId=Akio&password=secret"

	// Form-urlencoded with direct fields.
	body := formBody(url.Values{"refreshToken": {loginToken}, "clientData": {newClient}})
	rec := request(h, http.MethodPost, "/player/growid/validate/checktoken", "application/x-www-form-urlencoded", body, nil)
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Fatalf("checktoken success content-type = %q, want text/html; charset=utf-8 (Express res.send)", ct)
	}
	resp := decodeJSON(t, rec)
	if resp["status"] != "success" || resp["message"] != "Account Validated." ||
		resp["url"] != "" || resp["accountType"] != "growtopia" || resp["accountAge"] != float64(2) {
		t.Fatalf("checktoken response = %#v", resp)
	}
	if got := auth.DecodeBase64Lenient(resp["token"].(string)); got != wantDecoded {
		t.Fatalf("checktoken decoded = %q, want %q", got, wantDecoded)
	}

	// JSON body.
	jsonBody := `{"refreshToken":` + quoteJSON(loginToken) + `,"clientData":` + quoteJSON(newClient) + `}`
	rec = request(h, http.MethodPost, "/player/growid/validate/checktoken", "application/json", jsonBody, nil)
	resp = decodeJSON(t, rec)
	if resp["status"] != "success" || auth.DecodeBase64Lenient(resp["token"].(string)) != wantDecoded {
		t.Fatalf("json checktoken response = %#v", resp)
	}

	// Single-key urlencoded payload.
	payload := "refreshToken=" + url.QueryEscape(loginToken) + "&clientData=" + url.QueryEscape(newClient)
	singleKey := url.QueryEscape(payload)
	rec = request(h, http.MethodPost, "/player/growid/validate/checktoken", "application/x-www-form-urlencoded", singleKey, nil)
	resp = decodeJSON(t, rec)
	if resp["status"] != "success" || auth.DecodeBase64Lenient(resp["token"].(string)) != wantDecoded {
		t.Fatalf("single-key checktoken response = %#v", resp)
	}

	// Raw text/plain stream.
	rec = request(h, http.MethodPost, "/player/growid/validate/checktoken", "text/plain", payload, nil)
	resp = decodeJSON(t, rec)
	if resp["status"] != "success" || auth.DecodeBase64Lenient(resp["token"].(string)) != wantDecoded {
		t.Fatalf("raw checktoken response = %#v", resp)
	}
}

func TestCheckTokenErrors(t *testing.T) {
	store := &fakeStore{users: map[string]string{"Akio": "secret", "Taken": "x"}}
	h := testHandler(Options{Store: store})

	// Missing parameters.
	rec := request(h, http.MethodPost, "/player/growid/validate/checktoken", "application/x-www-form-urlencoded", "refreshToken=abc", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("missing status = %d, want 200", rec.Code)
	}
	if resp := decodeJSON(t, rec); resp["status"] != "error" || resp["message"] != "Missing refreshToken or clientData" {
		t.Fatalf("missing response = %#v", resp)
	}

	// Registration token with an existing growId.
	regToken := makeToken("_token=x&growId=Taken&password=p&reg=1")
	body := formBody(url.Values{"refreshToken": {regToken}, "clientData": {"Y2xpZW50"}})
	rec = request(h, http.MethodPost, "/player/growid/validate/checktoken", "application/x-www-form-urlencoded", body, nil)
	if resp := decodeJSON(t, rec); resp["status"] != "error" || resp["message"] != "GrowID is already taken" {
		t.Fatalf("existing reg token with different password = %#v", resp)
	}

	// Registration token for a new growId keeps reg=1.
	regToken = makeToken("_token=x&growId=BrandNew&password=p&reg=1")
	body = formBody(url.Values{"refreshToken": {regToken}, "clientData": {"Y2xpZW50"}})
	rec = request(h, http.MethodPost, "/player/growid/validate/checktoken", "application/x-www-form-urlencoded", body, nil)
	resp := decodeJSON(t, rec)
	if resp["status"] != "success" {
		t.Fatalf("new reg token = %#v", resp)
	}
	want := "_token=" + auth.EncodeBase64("Y2xpZW50") + "&growId=BrandNew&password=p&reg=1"
	if got := auth.DecodeBase64Lenient(resp["token"].(string)); got != want {
		t.Fatalf("new reg token decoded = %q, want %q", got, want)
	}

	// A registration token whose account now exists (Gurotopia creates the
	// peer row on the first game connection) must refresh as a login token
	// instead of failing with "GrowID is already taken".
	settledRegToken := makeToken("_token=x&growId=Akio&password=secret&reg=1")
	body = formBody(url.Values{"refreshToken": {settledRegToken}, "clientData": {"Y2xpZW50"}})
	rec = request(h, http.MethodPost, "/player/growid/validate/checktoken", "application/x-www-form-urlencoded", body, nil)
	resp = decodeJSON(t, rec)
	if resp["status"] != "success" || resp["message"] != "Account Validated." {
		t.Fatalf("completed reg token = %#v", resp)
	}
	want = "_token=" + auth.EncodeBase64("Y2xpZW50") + "&growId=Akio&password=secret"
	if got := auth.DecodeBase64Lenient(resp["token"].(string)); got != want {
		t.Fatalf("completed reg token decoded = %q, want %q", got, want)
	}

	// Login token with wrong password.
	badPwToken := makeToken("_token=x&growId=Akio&password=wrong&reg=0")
	body = formBody(url.Values{"refreshToken": {badPwToken}, "clientData": {"Y2xpZW50"}})
	rec = request(h, http.MethodPost, "/player/growid/validate/checktoken", "application/x-www-form-urlencoded", body, nil)
	if resp := decodeJSON(t, rec); resp["status"] != "error" || resp["message"] != "Invalid credentials in token" {
		t.Fatalf("bad password token = %#v", resp)
	}

	// Login token with unknown growId.
	unknownToken := makeToken("_token=x&growId=Unknown&password=p&reg=0")
	body = formBody(url.Values{"refreshToken": {unknownToken}, "clientData": {"Y2xpZW50"}})
	rec = request(h, http.MethodPost, "/player/growid/validate/checktoken", "application/x-www-form-urlencoded", body, nil)
	if resp := decodeJSON(t, rec); resp["status"] != "error" || resp["message"] != "Invalid credentials in token" {
		t.Fatalf("unknown user token = %#v", resp)
	}

	// Token without growId skips DB checks.
	noGrowToken := makeToken("_token=x&password=p")
	body = formBody(url.Values{"refreshToken": {noGrowToken}, "clientData": {"Y2xpZW50"}})
	rec = request(h, http.MethodPost, "/player/growid/validate/checktoken", "application/x-www-form-urlencoded", body, nil)
	if resp := decodeJSON(t, rec); resp["status"] != "success" {
		t.Fatalf("no-growId token = %#v", resp)
	}

	// Database error -> HTTP 200 JSON error.
	store.err = errors.New("db down")
	body = formBody(url.Values{"refreshToken": {makeToken("_token=x&growId=Akio&password=secret&reg=0")}, "clientData": {"Y2xpZW50"}})
	rec = request(h, http.MethodPost, "/player/growid/validate/checktoken", "application/x-www-form-urlencoded", body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("DB error status = %d, want 200", rec.Code)
	}
	if resp := decodeJSON(t, rec); resp["status"] != "error" || resp["message"] != "Internal Server Error" {
		t.Fatalf("DB error response = %#v", resp)
	}
}

func TestCORS(t *testing.T) {
	h := testHandler(Options{})
	rec := request(h, http.MethodOptions, "/player/growid/login/validate", "", "", func(r *http.Request) {
		r.Header.Set("Access-Control-Request-Headers", "content-type")
	})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS status = %d, want 204", rec.Code)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("missing CORS origin header")
	}
	rec = request(h, http.MethodGet, "/", "", "", nil)
	if rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("missing CORS origin header on GET")
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func quoteJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
