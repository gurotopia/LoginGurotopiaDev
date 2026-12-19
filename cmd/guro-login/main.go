// Command guro-login is a single-binary, self-contained replacement for the
// Gurotopia login web app (LoginGurotopia). It serves the login dashboard and
// GrowID validate/check-token endpoints against Gurotopia's MariaDB database.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"gurologin/internal/config"
	"gurologin/internal/database"
	"gurologin/internal/web"
)

var version = "0.2.1"

func main() {
	log.SetFlags(log.LstdFlags)

	var (
		flagDBURL        = flag.String("database-url", "", "MySQL/MariaDB URL or DSN (default: DATABASE_URL env, .env, then Gurotopia/mysql_login.txt)")
		flagGurotopiaDir = flag.String("gurotopia-dir", "", "path to the Gurotopia project folder (default: GUROTOPIA_DIR or auto-discovery)")
		flagDatabase     = flag.String("database", "", "override database name (default: gurotopia, or database from config)")
		flagListen       = flag.String("listen", "127.0.0.1:3000", "address to listen on")
		flagTLS          = flag.Bool("tls", false, "serve HTTPS (uses --tls-cert/--tls-key or Gurotopia/resources/ctx)")
		flagTLSCert      = flag.String("tls-cert", "", "TLS certificate file (implies --tls when paired with --tls-key)")
		flagTLSKey       = flag.String("tls-key", "", "TLS private key file")
		flagVersion      = flag.Bool("version", false, "print version and exit")
	)

	flag.Usage = func() {
		out := flag.CommandLine.Output()
		fmt.Fprintf(out, "guro-login %s — Gurotopia login server (single binary)\n\n", version)
		fmt.Fprintf(out, "Usage:\n  guro-login [flags]\n\n")
		fmt.Fprintf(out, "Database URL resolution (first match wins):\n")
		fmt.Fprintf(out, "  1. --database-url\n  2. DATABASE_URL environment variable\n")
		fmt.Fprintf(out, "  3. DATABASE_URL in .env (working directory, then binary directory)\n")
		fmt.Fprintf(out, "  4. Gurotopia/mysql_login.txt (auto-discovered or --gurotopia-dir)\n\n")
		fmt.Fprintf(out, "Flags:\n")
		flag.PrintDefaults()
		fmt.Fprintf(out, "\nExamples:\n")
		fmt.Fprintf(out, "  guro-login\n")
		fmt.Fprintf(out, "  guro-login --database-url mysql://root:pass@127.0.0.1:3306/gurotopia\n")
		fmt.Fprintf(out, "  guro-login --tls --listen 127.0.0.1:8443\n")
	}

	flag.Parse()
	if *flagVersion {
		fmt.Printf("guro-login %s\n", version)
		return
	}

	cfg, err := config.Resolve(config.Request{
		DatabaseURL:  *flagDBURL,
		GurotopiaDir: *flagGurotopiaDir,
		Database:     *flagDatabase,
		Listen:       *flagListen,
		TLS:          *flagTLS,
		TLSCert:      *flagTLSCert,
		TLSKey:       *flagTLSKey,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "guro-login: %v\n", err)
		os.Exit(1)
	}

	printConfigSummary(cfg)

	// Database connection.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	db, err := database.Open(ctx, cfg.DatabaseURL)
	cancel()
	if err != nil {
		fmt.Fprintf(os.Stderr, "guro-login: %v\n", err)
		fmt.Fprintf(os.Stderr, "hint: check the database URL/credentials and make sure MariaDB is running\n")
		os.Exit(1)
	}
	defer db.Close()

	webServer := web.New(web.Options{
		Store:  db,
		Logger: log.Default(),
	})

	httpServer := &http.Server{
		Addr:              cfg.Listen,
		Handler:           webServer.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	if cfg.TLSEnabled {
		tlsConfig, err := web.BuildTLSConfig(cfg.TLSCert, cfg.TLSKey)
		if err != nil {
			fmt.Fprintf(os.Stderr, "guro-login: %v\n", err)
			os.Exit(1)
		}
		httpServer.TLSConfig = tlsConfig
	}

	scheme := "http"
	if cfg.TLSEnabled {
		scheme = "https"
	}
	log.Printf("[SERVER] Running on %s://%s", scheme, cfg.Listen)
	log.Printf("[SERVER] Endpoints: /player/login/dashboard, /player/growid/login/validate, /player/growid/checktoken, /player/growid/validate/checktoken, /healthz")

	errCh := make(chan error, 1)
	go func() {
		var serveErr error
		if cfg.TLSEnabled {
			// The TLSConfig already holds the certificate, so ServeTLS is
			// called with empty file names.
			serveErr = httpServer.ListenAndServeTLS("", "")
		} else {
			serveErr = httpServer.ListenAndServe()
		}
		errCh <- serveErr
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(os.Stderr, "guro-login: server error: %v\n", err)
			os.Exit(1)
		}
	case sig := <-sigCh:
		log.Printf("[SERVER] Received %s, shutting down...", sig)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			log.Printf("[SERVER] Shutdown error: %v", err)
		}
	}
}

func printConfigSummary(cfg config.Config) {
	log.Printf("[CONFIG] version: %s", version)
	log.Printf("[CONFIG] database: %s (source: %s) -> schema %s", config.RedactDSN(cfg.DatabaseURL), cfg.DatabaseSource, cfg.DatabaseName)
	if cfg.GurotopiaDir != "" {
		log.Printf("[CONFIG] gurotopia dir: %s", cfg.GurotopiaDir)
	}
	if cfg.TLSEnabled {
		log.Printf("[CONFIG] TLS enabled: %s", cfg.TLSCert)
	}
	if cfg.ExistingLoginURL != "" {
		log.Printf("[CONFIG] Gurotopia server_data.php currently points loginurl to %q", cfg.ExistingLoginURL)
	}
}
