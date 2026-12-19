// Package config resolves all runtime settings for guro-login.
//
// Database URL resolution order (first match wins):
//  1. --database-url flag
//  2. DATABASE_URL environment variable
//  3. DATABASE_URL in a .env file in the working directory (or next to the binary)
//  4. Gurotopia/mysql_login.txt discovered from --gurotopia-dir, GUROTOPIA_DIR,
//     or common relative locations
package config

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

// DefaultDatabase matches the schema created by Gurotopia (include/database/database.cpp).
const DefaultDatabase = "gurotopia"

// Request carries CLI values and environment overrides. Empty strings mean
// "not provided" for string fields. WorkDir and ExecutablePath are optional
// and mainly exist to make tests deterministic.
type Request struct {
	DatabaseURL  string
	GurotopiaDir string
	Database     string
	Listen       string
	TLS          bool
	TLSCert      string
	TLSKey       string

	WorkDir        string
	ExecutablePath string
}

// Config is the fully resolved configuration.
type Config struct {
	DatabaseURL      string // final go-sql-driver DSN
	DatabaseSource   string // flag, environment, .env, gurotopia-config
	DatabaseName     string
	GurotopiaDir     string
	Listen           string
	TLSEnabled       bool
	TLSCert          string
	TLSKey           string
	ExistingLoginURL string // loginurl found in Gurotopia/server_data.php, informational
	SourcePaths      []string
}

// Resolve builds a Config from CLI values, environment, config files and the
// Gurotopia folder. It never mutates the process environment.
func Resolve(req Request) (Config, error) {
	cfg := Config{
		Listen: req.Listen,
	}
	if cfg.Listen == "" {
		cfg.Listen = "127.0.0.1:3000"
	}

	workDir := req.WorkDir
	if workDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return cfg, fmt.Errorf("determine working directory: %w", err)
		}
		workDir = wd
	}
	workDir = absClean(workDir)

	exePath := req.ExecutablePath
	if exePath == "" {
		if exe, err := os.Executable(); err == nil {
			exePath = exe
		}
	}
	exeDir := ""
	if exePath != "" {
		exeDir = filepath.Dir(absClean(exePath))
	}

	// --- Gurotopia directory discovery -------------------------------------
	gurotopiaDir, err := resolveGurotopiaDir(req, workDir, exeDir)
	if err != nil {
		return cfg, err
	}
	cfg.GurotopiaDir = gurotopiaDir

	// --- TLS ---------------------------------------------------------------
	if err := resolveTLS(&cfg, req, gurotopiaDir); err != nil {
		return cfg, err
	}

	// --- server_data.php (informational) ------------------------------------
	if gurotopiaDir != "" {
		sdPath := filepath.Join(gurotopiaDir, "server_data.php")
		if fileExists(sdPath) {
			if values, err := parsePipeFile(sdPath); err == nil {
				cfg.ExistingLoginURL = values["loginurl"]
			}
		}
	}

	// --- DATABASE_URL resolution ------------------------------------------
	dotenv, dotenvPath := readDotEnv(workDir, exeDir)

	type candidate struct {
		value  string
		source string
		path   string
	}
	var candidates []candidate
	if strings.TrimSpace(req.DatabaseURL) != "" {
		candidates = append(candidates, candidate{strings.TrimSpace(req.DatabaseURL), "flag", ""})
	}
	if v := strings.TrimSpace(os.Getenv("DATABASE_URL")); v != "" {
		candidates = append(candidates, candidate{v, "environment", ""})
	}
	if v := strings.TrimSpace(dotenv["DATABASE_URL"]); v != "" {
		candidates = append(candidates, candidate{v, ".env", dotenvPath})
	}

	var chosen *candidate
	for i := range candidates {
		c := &candidates[i]
		if strings.HasPrefix(c.value, "mysql://") || strings.HasPrefix(c.value, "mariadb://") {
			dsn, name, err := DSNFromURL(c.value, req.Database)
			if err != nil {
				return cfg, fmt.Errorf("invalid database URL from %s: %w", c.source, err)
			}
			cfg.DatabaseURL = dsn
			cfg.DatabaseName = name
			chosen = c
			break
		}
		dsn, name, err := NormalizeDSN(c.value, req.Database)
		if err != nil {
			return cfg, fmt.Errorf("invalid database DSN from %s: %w", c.source, err)
		}
		cfg.DatabaseURL = dsn
		cfg.DatabaseName = name
		chosen = c
		break
	}

	if chosen != nil {
		cfg.DatabaseSource = chosen.source
		if chosen.path != "" {
			cfg.SourcePaths = append(cfg.SourcePaths, chosen.path)
		}
		return cfg, nil
	}

	// Fall back to Gurotopia's mysql_login.txt.
	if gurotopiaDir != "" {
		loginPath := filepath.Join(gurotopiaDir, "mysql_login.txt")
		if fileExists(loginPath) {
			dsn, name, err := DSNFromLoginFile(loginPath, req.Database)
			if err != nil {
				return cfg, fmt.Errorf("read %s: %w", loginPath, err)
			}
			cfg.DatabaseURL = dsn
			cfg.DatabaseName = name
			cfg.DatabaseSource = "gurotopia-config"
			cfg.SourcePaths = append(cfg.SourcePaths, loginPath)
			return cfg, nil
		}
	}

	return cfg, errors.New(
		"no database URL configured: pass --database-url, set DATABASE_URL, " +
			"add DATABASE_URL to .env, or point --gurotopia-dir at a Gurotopia folder containing mysql_login.txt")
}

// resolveGurotopiaDir finds the Gurotopia project directory.
func resolveGurotopiaDir(req Request, workDir, exeDir string) (string, error) {
	if req.GurotopiaDir != "" {
		dir := absClean(req.GurotopiaDir)
		if !isDir(dir) {
			return "", fmt.Errorf("gurotopia directory not found: %s", dir)
		}
		return dir, nil
	}
	if envDir := strings.TrimSpace(os.Getenv("GUROTOPIA_DIR")); envDir != "" {
		dir := absClean(envDir)
		if !isDir(dir) {
			return "", fmt.Errorf("GUROTOPIA_DIR does not exist: %s", dir)
		}
		return dir, nil
	}

	var candidates []string
	add := func(p string) {
		if p == "" {
			return
		}
		p = absClean(p)
		for _, existing := range candidates {
			if existing == p {
				return
			}
		}
		candidates = append(candidates, p)
	}

	parent := filepath.Dir(workDir)
	add(filepath.Join(workDir, "Gurotopia"))
	add(filepath.Join(parent, "Gurotopia"))
	add(filepath.Join(parent, "GuroProject", "Gurotopia"))
	if exeDir != "" {
		add(filepath.Join(exeDir, "Gurotopia"))
		add(filepath.Join(filepath.Dir(exeDir), "Gurotopia"))
	}
	// Also accept being pointed directly at the Gurotopia directory.
	add(workDir)
	if exeDir != "" {
		add(exeDir)
	}

	for _, dir := range candidates {
		if isGurotopiaDir(dir) {
			return dir, nil
		}
	}
	return "", nil
}

func isGurotopiaDir(dir string) bool {
	if !isDir(dir) {
		return false
	}
	return fileExists(filepath.Join(dir, "mysql_login.txt")) ||
		fileExists(filepath.Join(dir, "server_data.php")) ||
		isDir(filepath.Join(dir, "include", "database"))
}

func resolveTLS(cfg *Config, req Request, gurotopiaDir string) error {
	cert := strings.TrimSpace(req.TLSCert)
	key := strings.TrimSpace(req.TLSKey)
	enabled := req.TLS || cert != "" || key != ""

	if !enabled {
		return nil
	}
	if (cert == "") != (key == "") {
		return errors.New("--tls-cert and --tls-key must be provided together")
	}
	if cert == "" && gurotopiaDir != "" {
		autoCert := filepath.Join(gurotopiaDir, "resources", "ctx", "server.crt")
		autoKey := filepath.Join(gurotopiaDir, "resources", "ctx", "server.key")
		if fileExists(autoCert) && fileExists(autoKey) {
			cert, key = autoCert, autoKey
		}
	}
	if cert == "" || key == "" {
		return errors.New("TLS requested but no certificate found: pass --tls-cert/--tls-key or point --gurotopia-dir at Gurotopia")
	}
	if !fileExists(cert) {
		return fmt.Errorf("TLS certificate not found: %s", cert)
	}
	if !fileExists(key) {
		return fmt.Errorf("TLS key not found: %s", key)
	}
	cfg.TLSEnabled = true
	cfg.TLSCert = cert
	cfg.TLSKey = key
	return nil
}

// DSNFromLoginFile builds a DSN from Gurotopia's mysql_login.txt
// (host|..., user|..., password|..., optional port|/database|).
func DSNFromLoginFile(path, databaseOverride string) (string, string, error) {
	values, err := parsePipeFile(path)
	if err != nil {
		return "", "", err
	}
	host := strings.TrimSpace(values["host"])
	if host == "" {
		host = "127.0.0.1"
	}
	port := strings.TrimSpace(values["port"])
	if port == "" {
		port = "3306"
	}
	user := values["user"]
	if user == "" {
		user = "root"
	}
	password := values["password"]
	dbName := strings.TrimSpace(databaseOverride)
	if dbName == "" {
		for _, k := range []string{"database", "db", "name"} {
			if v := strings.TrimSpace(values[k]); v != "" {
				dbName = v
				break
			}
		}
	}
	if dbName == "" {
		dbName = DefaultDatabase
	}

	mc := mysql.NewConfig()
	mc.User = user
	mc.Passwd = password
	mc.Net = "tcp"
	mc.Addr = net.JoinHostPort(host, port)
	mc.DBName = dbName
	mc.ParseTime = true
	mc.Timeout = 5 * time.Second
	return mc.FormatDSN(), dbName, nil
}

// NormalizeDSN accepts a mysql:// / mariadb:// URL or a raw go-sql-driver DSN
// and returns a clean DSN plus the database name.
func NormalizeDSN(raw, databaseOverride string) (string, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", errors.New("empty database URL")
	}
	if strings.HasPrefix(raw, "mysql://") || strings.HasPrefix(raw, "mariadb://") {
		return DSNFromURL(raw, databaseOverride)
	}
	mc, err := mysql.ParseDSN(raw)
	if err != nil {
		return "", "", err
	}
	if mc.Net == "" {
		mc.Net = "tcp"
	}
	if mc.Addr == "" && mc.Net == "tcp" {
		mc.Addr = "127.0.0.1:3306"
	}
	if strings.TrimSpace(databaseOverride) != "" {
		mc.DBName = strings.TrimSpace(databaseOverride)
	}
	if mc.DBName == "" {
		mc.DBName = DefaultDatabase
	}
	return mc.FormatDSN(), mc.DBName, nil
}

// DSNFromURL converts mysql://user:pass@host:port/db?params to a driver DSN.
func DSNFromURL(raw, databaseOverride string) (string, string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", "", err
	}
	if u.Scheme != "mysql" && u.Scheme != "mariadb" {
		return "", "", fmt.Errorf("unsupported scheme %q (expected mysql:// or mariadb://)", u.Scheme)
	}
	mc := mysql.NewConfig()
	if u.User != nil {
		mc.User = u.User.Username()
		if pw, ok := u.User.Password(); ok {
			mc.Passwd = pw
		}
	}
	host := u.Hostname()
	if host == "" {
		host = "127.0.0.1"
	}
	port := u.Port()
	if port == "" {
		port = "3306"
	}
	mc.Net = "tcp"
	mc.Addr = net.JoinHostPort(host, port)
	dbName := strings.TrimPrefix(u.Path, "/")
	if strings.TrimSpace(databaseOverride) != "" {
		dbName = strings.TrimSpace(databaseOverride)
	}
	if dbName == "" {
		dbName = DefaultDatabase
	}
	mc.DBName = dbName

	for k, vals := range u.Query() {
		if len(vals) == 0 {
			continue
		}
		v := vals[0]
		switch strings.ToLower(k) {
		case "parsetime":
			if b, err := strconv.ParseBool(v); err == nil {
				mc.ParseTime = b
			}
		case "timeout":
			if d, err := time.ParseDuration(v); err == nil {
				mc.Timeout = d
			}
		case "readtimeout":
			if d, err := time.ParseDuration(v); err == nil {
				mc.ReadTimeout = d
			}
		case "writetimeout":
			if d, err := time.ParseDuration(v); err == nil {
				mc.WriteTimeout = d
			}
		case "tls":
			mc.TLSConfig = v
		case "collation":
			mc.Collation = v
		case "multistatements":
			if b, err := strconv.ParseBool(v); err == nil {
				mc.MultiStatements = b
			}
		case "loc":
			if loc, err := time.LoadLocation(v); err == nil {
				mc.Loc = loc
			}
		default:
			if mc.Params == nil {
				mc.Params = map[string]string{}
			}
			mc.Params[k] = v
		}
	}
	return mc.FormatDSN(), dbName, nil
}

// RedactDSN returns a printable DSN with the password removed.
func RedactDSN(dsn string) string {
	mc, err := mysql.ParseDSN(dsn)
	if err != nil {
		return "(invalid DSN)"
	}
	mc.Passwd = ""
	return mc.FormatDSN()
}

// parsePipeFile parses Gurotopia's "key|value" text files.
func parsePipeFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	values := map[string]string{}
	scanner := bufio.NewScanner(f)
	// Passwords / server lines are short; still allow long lines for safety.
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "|")
		if !ok {
			continue
		}
		key = strings.TrimSpace(strings.TrimPrefix(key, "\ufeff"))
		if key == "" {
			continue
		}
		values[key] = value
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return values, nil
}

// readDotEnv looks for .env in the working directory, then next to the binary.
func readDotEnv(workDir, exeDir string) (map[string]string, string) {
	var paths []string
	if workDir != "" {
		paths = append(paths, filepath.Join(workDir, ".env"))
	}
	if exeDir != "" && exeDir != workDir {
		paths = append(paths, filepath.Join(exeDir, ".env"))
	}
	for _, p := range paths {
		if !fileExists(p) {
			continue
		}
		if values, err := parseDotEnv(p); err == nil {
			return values, p
		}
	}
	return map[string]string{}, ""
}

func parseDotEnv(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	values := map[string]string{}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(strings.TrimSuffix(scanner.Text(), "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if len(value) >= 2 {
			if (value[0] == '"' && value[len(value)-1] == '"') ||
				(value[0] == '\'' && value[len(value)-1] == '\'') {
				value = value[1 : len(value)-1]
			}
		}
		if key != "" {
			values[key] = value
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return values, nil
}

func absClean(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}
