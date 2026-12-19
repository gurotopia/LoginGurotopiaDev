package auth

import (
	"log"
	"sync"
	"time"
)

const (
	// MaxAttempts is the number of failed logins allowed per IP before lockout.
	MaxAttempts = 5
	// Cooldown is how long an IP stays locked out.
	Cooldown = time.Hour
)

type attemptRecord struct {
	count        int
	blockedUntil time.Time
}

// Attempts tracks per-IP failed logins and lockouts in memory. It reproduces
// the ipAttempts map from LoginGurotopia, with an injectable clock for tests.
type Attempts struct {
	mu      sync.Mutex
	records map[string]attemptRecord
	now     func() time.Time
}

// NewAttempts creates an empty tracker.
func NewAttempts() *Attempts {
	return &Attempts{
		records: map[string]attemptRecord{},
		now:     time.Now,
	}
}

// NewAttemptsWithClock creates a tracker using a custom clock (tests).
func NewAttemptsWithClock(now func() time.Time) *Attempts {
	if now == nil {
		now = time.Now
	}
	return &Attempts{records: map[string]attemptRecord{}, now: now}
}

// Check reports whether the IP is currently blocked and how many attempts
// remain if it is not. It mirrors checkIpBlocked from the TypeScript code.
func (a *Attempts) Check(ip string) (blocked bool, remaining int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	rec, ok := a.records[ip]
	if !ok {
		return false, MaxAttempts
	}
	if rec.blockedUntil.After(now) {
		return true, 0
	}
	if !rec.blockedUntil.IsZero() && !rec.blockedUntil.After(now) {
		delete(a.records, ip)
		return false, MaxAttempts
	}
	rem := MaxAttempts - rec.count
	if rem < 0 {
		rem = 0
	}
	return false, rem
}

// RecordFailure increments the failed attempt counter for ip and returns the
// remaining attempts (clamped to 0). If the limit is reached, the IP is locked
// out for Cooldown. Mirrors recordFailedAttempt.
func (a *Attempts) RecordFailure(ip string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	rec := a.records[ip]
	if rec.blockedUntil.After(now) {
		return 0
	}
	rec.count++
	remaining := MaxAttempts - rec.count
	if rec.count >= MaxAttempts {
		rec.blockedUntil = now.Add(Cooldown)
		log.Printf("[BLOCKED] IP %s blocked for 1 hour", ip)
	}
	a.records[ip] = rec
	if remaining < 0 {
		remaining = 0
	}
	return remaining
}

// Reset clears failed attempts for ip (called after a successful login or
// registration).
func (a *Attempts) Reset(ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.records, ip)
}
