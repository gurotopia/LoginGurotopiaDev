package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

func mustParseDSN(t *testing.T, dsn string) *mysql.Config {
	t.Helper()
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("ParseDSN(%q): %v", dsn, err)
	}
	return cfg
}

func TestDSNFromURL(t *testing.T) {
	dsn, dbName, err := DSNFromURL("mysql://root:password@db.local:3307/gurotopia?parseTime=true&timeout=3s", "")
	if err != nil {
		t.Fatalf("DSNFromURL: %v", err)
	}
	if dbName != "gurotopia" {
		t.Fatalf("dbName = %q, want gurotopia", dbName)
	}
	cfg := mustParseDSN(t, dsn)
	if cfg.User != "root" || cfg.Passwd != "password" {
		t.Fatalf("user/pass = %q/%q", cfg.User, cfg.Passwd)
	}
	if cfg.Net != "tcp" || cfg.Addr != "db.local:3307" {
		t.Fatalf("net/addr = %q/%q", cfg.Net, cfg.Addr)
	}
	if cfg.DBName != "gurotopia" {
		t.Fatalf("DBName = %q", cfg.DBName)
	}
	if !cfg.ParseTime {
		t.Fatalf("ParseTime = false, want true")
	}
	if cfg.Timeout != 3*time.Second {
		t.Fatalf("Timeout = %v, want 3s", cfg.Timeout)
	}
}

func TestDSNFromURLSpecialPasswordAndDefaults(t *testing.T) {
	dsn, dbName, err := DSNFromURL("mariadb://user:p%40ss%3Aword@localhost/", "")
	if err != nil {
		t.Fatalf("DSNFromURL: %v", err)
	}
	if dbName != DefaultDatabase {
		t.Fatalf("dbName = %q, want %q", dbName, DefaultDatabase)
	}
	cfg := mustParseDSN(t, dsn)
	if cfg.Passwd != "p@ss:word" {
		t.Fatalf("Passwd = %q", cfg.Passwd)
	}
	if cfg.Addr != "localhost:3306" {
		t.Fatalf("Addr = %q, want localhost:3306", cfg.Addr)
	}
}

func TestDSNFromURLOverrideDatabase(t *testing.T) {
	_, dbName, err := DSNFromURL("mysql://root:pass@localhost:3306/oldname", "newname")
	if err != nil {
		t.Fatalf("DSNFromURL: %v", err)
	}
	if dbName != "newname" {
		t.Fatalf("dbName = %q, want newname", dbName)
	}
}

func TestNormalizeRawDSN(t *testing.T) {
	dsn, dbName, err := NormalizeDSN("root:pass@tcp(127.0.0.1:3306)/gurotopia?charset=utf8mb4", "")
	if err != nil {
		t.Fatalf("NormalizeDSN: %v", err)
	}
	if dbName != "gurotopia" {
		t.Fatalf("dbName = %q", dbName)
	}
	cfg := mustParseDSN(t, dsn)
	if cfg.User != "root" || cfg.DBName != "gurotopia" {
		t.Fatalf("unexpected DSN: %#v", cfg)
	}

	if _, dbName, err := NormalizeDSN("root:pass@tcp(127.0.0.1:3306)/gurotopia", "other"); err != nil || dbName != "other" {
		t.Fatalf("override: dbName=%q err=%v", dbName, err)
	}
	if _, _, err := NormalizeDSN("not a dsn", ""); err == nil {
		t.Fatalf("expected error for invalid DSN")
	}
}

func TestDSNFromLoginFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mysql_login.txt")
	content := "host|10.0.0.5\r\nuser|guro\r\npassword|pa|ss\r\nport|3307\r\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	dsn, dbName, err := DSNFromLoginFile(path, "")
	if err != nil {
		t.Fatalf("DSNFromLoginFile: %v", err)
	}
	if dbName != DefaultDatabase {
		t.Fatalf("dbName = %q, want %q", dbName, DefaultDatabase)
	}
	cfg := mustParseDSN(t, dsn)
	if cfg.User != "guro" || cfg.Passwd != "pa|ss" || cfg.Addr != "10.0.0.5:3307" || cfg.DBName != "gurotopia" {
		t.Fatalf("unexpected config: user=%q pass=%q addr=%q db=%q", cfg.User, cfg.Passwd, cfg.Addr, cfg.DBName)
	}

	_, dbName, err = DSNFromLoginFile(path, "override")
	if err != nil || dbName != "override" {
		t.Fatalf("override: dbName=%q err=%v", dbName, err)
	}
}

func TestResolveNoDatabaseErrors(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATABASE_URL", "")
	t.Setenv("GUROTOPIA_DIR", "")
	_, err := Resolve(Request{WorkDir: dir, ExecutablePath: filepath.Join(dir, "guro-login.exe")})
	if err == nil || !strings.Contains(err.Error(), "no database URL configured") {
		t.Fatalf("expected no database error, got %v", err)
	}
}

func TestResolvePrecedence(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("DATABASE_URL=mysql://dotenv:pass@dotenv-host:3306/gurotopia\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("DATABASE_URL", "")
	t.Setenv("GUROTOPIA_DIR", "")

	// 1. .env wins when there is no env var or flag.
	cfg, err := Resolve(Request{WorkDir: dir, ExecutablePath: filepath.Join(dir, "guro-login.exe")})
	if err != nil {
		t.Fatalf("Resolve .env: %v", err)
	}
	if cfg.DatabaseSource != ".env" {
		t.Fatalf("source = %q, want .env", cfg.DatabaseSource)
	}
	if c := mustParseDSN(t, cfg.DatabaseURL); c.User != "dotenv" {
		t.Fatalf("user = %q, want dotenv", c.User)
	}

	// 2. Process environment overrides .env.
	t.Setenv("DATABASE_URL", "mysql://envuser:pass@envhost:3306/gurotopia")
	cfg, err = Resolve(Request{WorkDir: dir, ExecutablePath: filepath.Join(dir, "guro-login.exe")})
	if err != nil {
		t.Fatalf("Resolve env: %v", err)
	}
	if cfg.DatabaseSource != "environment" {
		t.Fatalf("source = %q, want environment", cfg.DatabaseSource)
	}
	if c := mustParseDSN(t, cfg.DatabaseURL); c.User != "envuser" {
		t.Fatalf("user = %q, want envuser", c.User)
	}

	// 3. Flag overrides everything.
	cfg, err = Resolve(Request{
		WorkDir:        dir,
		ExecutablePath: filepath.Join(dir, "guro-login.exe"),
		DatabaseURL:    "mysql://flaguser:pass@flaghost:3306/gurotopia",
	})
	if err != nil {
		t.Fatalf("Resolve flag: %v", err)
	}
	if cfg.DatabaseSource != "flag" {
		t.Fatalf("source = %q, want flag", cfg.DatabaseSource)
	}
	if c := mustParseDSN(t, cfg.DatabaseURL); c.User != "flaguser" {
		t.Fatalf("user = %q, want flaguser", c.User)
	}
}

func TestResolveAutoDiscoversGurotopia(t *testing.T) {
	root := t.TempDir()
	loginDir := filepath.Join(root, "GuroLogin")
	guroDir := filepath.Join(root, "Gurotopia")
	ctxDir := filepath.Join(guroDir, "resources", "ctx")
	for _, d := range []string{loginDir, guroDir, ctxDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(guroDir, "mysql_login.txt"), "host|127.0.0.1\nuser|root\npassword|secret\n")
	write(filepath.Join(guroDir, "server_data.php"), "server|127.0.0.1\nport|17091\ntype|1\ntype2|1\n#maint|Server under maintenance. Please try again later.\nloginurl|login-gurotopia.vercel.app\nmeta|gurotopia\nRTENDMARKERBS1001")
	write(filepath.Join(ctxDir, "server.crt"), "dummy-cert")
	write(filepath.Join(ctxDir, "server.key"), "dummy-key")

	t.Setenv("DATABASE_URL", "")
	t.Setenv("GUROTOPIA_DIR", "")

	cfg, err := Resolve(Request{
		WorkDir:        loginDir,
		ExecutablePath: filepath.Join(loginDir, "guro-login.exe"),
		TLS:            true,
	})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if cfg.GurotopiaDir != guroDir {
		t.Fatalf("GurotopiaDir = %q, want %q", cfg.GurotopiaDir, guroDir)
	}
	if cfg.DatabaseSource != "gurotopia-config" {
		t.Fatalf("DatabaseSource = %q", cfg.DatabaseSource)
	}
	c := mustParseDSN(t, cfg.DatabaseURL)
	if c.User != "root" || c.Passwd != "secret" || c.Addr != "127.0.0.1:3306" || c.DBName != "gurotopia" {
		t.Fatalf("unexpected DB config: user=%q pass=%q addr=%q db=%q", c.User, c.Passwd, c.Addr, c.DBName)
	}
	if cfg.ExistingLoginURL != "login-gurotopia.vercel.app" {
		t.Fatalf("ExistingLoginURL = %q", cfg.ExistingLoginURL)
	}
	if !cfg.TLSEnabled || cfg.TLSCert != filepath.Join(ctxDir, "server.crt") || cfg.TLSKey != filepath.Join(ctxDir, "server.key") {
		t.Fatalf("TLS cfg = %v %q %q", cfg.TLSEnabled, cfg.TLSCert, cfg.TLSKey)
	}
	if _, err := os.Stat(cfg.TLSCert); err != nil {
		t.Fatalf("cert path does not exist: %v", err)
	}
}

func TestResolveTLSValidation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATABASE_URL", "")
	t.Setenv("GUROTOPIA_DIR", "")
	_, err := Resolve(Request{
		WorkDir:        dir,
		ExecutablePath: filepath.Join(dir, "guro-login.exe"),
		DatabaseURL:    "mysql://root:pass@localhost:3306/gurotopia",
		TLS:            true,
	})
	if err == nil || !strings.Contains(err.Error(), "TLS requested but no certificate") {
		t.Fatalf("expected missing certificate error, got %v", err)
	}
}

func TestRedactDSN(t *testing.T) {
	redacted := RedactDSN("root:supersecret@tcp(127.0.0.1:3306)/gurotopia")
	if strings.Contains(redacted, "supersecret") {
		t.Fatalf("password leaked in redacted DSN: %q", redacted)
	}
	if !strings.Contains(redacted, "root@tcp(127.0.0.1:3306)/gurotopia") {
		t.Fatalf("unexpected redacted DSN: %q", redacted)
	}
}
