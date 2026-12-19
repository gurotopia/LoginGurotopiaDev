package database

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestIntegration exercises the real database when GUROLOGIN_TEST_DSN is set,
// e.g. GUROLOGIN_TEST_DSN=root:pass@tcp(127.0.0.1:3306)/gurotopia
// It only performs read-only queries for a growId that should not exist.
func TestIntegration(t *testing.T) {
	dsn := os.Getenv("GUROLOGIN_TEST_DSN")
	if dsn == "" {
		t.Skip("GUROLOGIN_TEST_DSN not set; skipping MariaDB integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	exists, err := db.UserExists(ctx, "__guro_login_missing_user__")
	if err != nil {
		t.Fatalf("UserExists: %v", err)
	}
	if exists {
		t.Fatalf("probe user unexpectedly exists")
	}
	if _, found, err := db.Password(ctx, "__guro_login_missing_user__"); err != nil {
		t.Fatalf("Password: %v", err)
	} else if found {
		t.Fatalf("probe user unexpectedly exists")
	}
}
