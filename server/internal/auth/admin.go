package auth

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/chrisgreg/boop/server/internal/ids"
)

// SessionCookie is the name of the admin session cookie.
const SessionCookie = "boop_session"

// SessionTTL is how long an admin login lasts after it was last renewed.
const SessionTTL = 7 * 24 * time.Hour

// sessionRenewEvery limits renewal to one write per session per day.
const sessionRenewEvery = 24 * time.Hour

// credentialIterations is the PBKDF2-SHA256 cost of the stored credential hash.
const credentialIterations = 600_000

// Admin guards the web UI and admin endpoints with a single username/password
// from the environment. When Enabled is false everything is open (v1 default).
// Sessions are kept in SQLite, as token hashes only.
type Admin struct {
	db       *sql.DB
	log      *slog.Logger
	username string
	password string // stored hashed
	enabled  bool
	now      func() time.Time
}

// NewAdmin returns an Admin; it is enabled only when both values are non-empty.
// Saved sessions are deleted when the username or password differs from the
// one they were created under, or when authentication is off.
func NewAdmin(ctx context.Context, db *sql.DB, log *slog.Logger, username, password string) (*Admin, error) {
	a := &Admin{db: db, log: log, now: time.Now}
	if username != "" && password != "" {
		a.enabled = true
		a.username = username
		a.password = Hash(password)
	}
	if err := a.syncCredentials(ctx, username, password); err != nil {
		return nil, fmt.Errorf("check saved admin sessions: %w", err)
	}
	return a, nil
}

// SetClock overrides the clock (tests).
func (a *Admin) SetClock(now func() time.Time) { a.now = now }

// syncCredentials deletes every session unless the stored credential hash
// matches, then stores the hash of the current credentials.
func (a *Admin) syncCredentials(ctx context.Context, username, password string) error {
	var salt, stored []byte
	err := a.db.QueryRowContext(ctx, `SELECT salt, hash FROM admin_credentials WHERE id = 1`).Scan(&salt, &stored)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if a.enabled && err == nil {
		hash, err := credentialHash(username, password, salt)
		if err != nil {
			return err
		}
		if subtle.ConstantTimeCompare(hash, stored) == 1 {
			return nil
		}
	}

	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM admin_sessions`)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM admin_credentials`); err != nil {
		return err
	}
	if a.enabled {
		salt = make([]byte, 16)
		if _, err := rand.Read(salt); err != nil {
			return err
		}
		hash, err := credentialHash(username, password, salt)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO admin_credentials (id, salt, hash, updated_at) VALUES (1, ?, ?, ?)`, salt, hash, ids.Format(a.now())); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		a.log.Info("auth.sessions_cleared", "sessions", n, "reason", "admin credentials changed")
	}
	return nil
}

// credentialHash is deliberately slow: unlike session tokens, the password may
// be chosen by a person and the database file can be copied. NUL cannot occur
// in an environment variable, so it separates the two values unambiguously.
func credentialHash(username, password string, salt []byte) ([]byte, error) {
	return pbkdf2.Key(sha256.New, username+"\x00"+password, salt, credentialIterations, sha256.Size)
}

// Enabled reports whether admin authentication is configured.
func (a *Admin) Enabled() bool { return a != nil && a.enabled }

// Check verifies a username/password pair in constant time.
func (a *Admin) Check(username, password string) bool {
	if !a.Enabled() {
		return false
	}
	u := subtle.ConstantTimeCompare(hashBytes(username), hashBytes(a.username)) == 1
	p := subtle.ConstantTimeCompare([]byte(Hash(password)), []byte(a.password)) == 1
	return u && p
}

// Login creates a session and returns its raw token. ok is false when the
// credentials are wrong.
func (a *Admin) Login(ctx context.Context, username, password string) (token string, ok bool, err error) {
	if !a.Check(username, password) {
		return "", false, nil
	}
	token = NewSecret("boop_sess")
	now := a.now()
	if _, err := a.db.ExecContext(ctx, `INSERT INTO admin_sessions (token_hash, expires_at, created_at) VALUES (?, ?, ?)`,
		Hash(token), ids.Format(now.Add(SessionTTL)), ids.Format(now)); err != nil {
		return "", false, err
	}
	return token, true, nil
}

// Logout revokes a session token.
func (a *Admin) Logout(ctx context.Context, token string) error {
	_, err := a.db.ExecContext(ctx, `DELETE FROM admin_sessions WHERE token_hash = ?`, Hash(token))
	return err
}

// Cleanup removes expired sessions.
func (a *Admin) Cleanup(ctx context.Context) error {
	_, err := a.db.ExecContext(ctx, `DELETE FROM admin_sessions WHERE expires_at <= ?`, ids.Format(a.now()))
	return err
}

// session reports whether a raw session token is live. At most once a day it
// also extends the session; renewed then tells the caller to resend the cookie.
func (a *Admin) session(ctx context.Context, token string) (valid, renewed bool, err error) {
	if token == "" {
		return false, false, nil
	}
	now := a.now()
	var expires string
	err = a.db.QueryRowContext(ctx, `SELECT expires_at FROM admin_sessions WHERE token_hash = ? AND expires_at > ?`,
		Hash(token), ids.Format(now)).Scan(&expires)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if expires > ids.Format(now.Add(SessionTTL-sessionRenewEvery)) {
		return true, false, nil
	}
	// Matching the old expiry lets one of several parallel requests renew, and
	// leaves a session that was just logged out deleted.
	res, err := a.db.ExecContext(ctx, `UPDATE admin_sessions SET expires_at = ? WHERE token_hash = ? AND expires_at = ?`,
		ids.Format(now.Add(SessionTTL)), Hash(token), expires)
	if err != nil {
		// The session is still good; the next request tries again.
		a.log.Warn("auth.renew_failed", "error", err.Error())
		return true, false, nil
	}
	n, _ := res.RowsAffected()
	return true, n > 0, nil
}

// Authorized reports whether r carries a valid session cookie or HTTP Basic
// credentials, and resends the cookie on w when the session was extended.
// Always true when auth is not enabled. An error means the session could not be
// checked, which must not be reported to the user as being signed out.
func (a *Admin) Authorized(w http.ResponseWriter, r *http.Request) (bool, error) {
	if !a.Enabled() {
		return true, nil
	}
	if u, p, ok := r.BasicAuth(); ok && a.Check(u, p) {
		return true, nil
	}
	c, err := r.Cookie(SessionCookie)
	if err != nil {
		return false, nil
	}
	valid, renewed, err := a.session(r.Context(), c.Value)
	if renewed {
		a.SetCookie(w, r, c.Value)
	}
	return valid, err
}

// SetCookie writes the session cookie for token onto w.
func (a *Admin) SetCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: isHTTPS(r), MaxAge: int(SessionTTL.Seconds()),
	})
}

// ClearCookie removes the session cookie.
func (a *Admin) ClearCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: "", Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isHTTPS(r), MaxAge: -1})
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func hashBytes(s string) []byte {
	sum := sha256.Sum256([]byte(s))
	return sum[:]
}
