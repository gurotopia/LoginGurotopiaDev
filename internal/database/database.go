// Package database wraps the MariaDB/MySQL connection used by the login
// endpoints. It only reads from the peer table that Gurotopia creates.
package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	// MySQL/MariaDB driver, registered as "mysql".
	_ "github.com/go-sql-driver/mysql"
)

// DB is a small wrapper around *sql.DB.
type DB struct {
	sql *sql.DB
}

// Open connects to MariaDB/MySQL using a go-sql-driver DSN and verifies the
// connection with a ping. The provided context bounds the ping.
func Open(ctx context.Context, dsn string) (*DB, error) {
	sqlDB, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	sqlDB.SetMaxOpenConns(4)
	sqlDB.SetMaxIdleConns(2)
	sqlDB.SetConnMaxLifetime(5 * time.Minute)

	pingCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(pingCtx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("connect to MariaDB: %w", err)
	}
	return &DB{sql: sqlDB}, nil
}

// Close closes the underlying pool.
func (d *DB) Close() error {
	if d == nil || d.sql == nil {
		return nil
	}
	return d.sql.Close()
}

// SQL exposes the underlying *sql.DB (used by tests/advanced callers).
func (d *DB) SQL() *sql.DB { return d.sql }

// UserExists reports whether a peer row with the given growid exists.
func (d *DB) UserExists(ctx context.Context, growID string) (bool, error) {
	var uid int64
	err := d.sql.QueryRowContext(ctx, "SELECT uid FROM peer WHERE growid = ? LIMIT 1", growID).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// Password returns the stored password for growID and whether the row exists.
func (d *DB) Password(ctx context.Context, growID string) (password string, found bool, err error) {
	var pw sql.NullString
	err = d.sql.QueryRowContext(ctx, "SELECT password FROM peer WHERE growid = ? LIMIT 1", growID).Scan(&pw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return pw.String, true, nil
}
