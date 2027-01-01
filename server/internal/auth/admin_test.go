package auth_test

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chrisgreg/boop/server/internal/auth"
	"github.com/chrisgreg/boop/server/internal/database"
)

const (
	user = "tester"
	pass = "correct horse battery"
)

var ctx = context.Background()

func openDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := database.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func newAdmin(t *testing.T, db *sql.DB, username, password string) *auth.Admin {
	t.Helper()
	a, err := auth.NewAdmin(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil)), username, password)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func login(t *testing.T, a *auth.Admin) string {
	t.Helper()
	tok, ok, err := a.Login(ctx, user, pass)
	if err != nil || !ok {
		t.Fatalf("login: ok=%v err=%v", ok, err)
	}
	return tok
}

// use sends one request with the session cookie and returns whether it was
// accepted and the cookie that was sent back, if any.
func use(t *testing.T, a *auth.Admin, token string) (bool, *http.Cookie) {
	t.Helper()
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: auth.SessionCookie, Value: token})
	w := httptest.NewRecorder()
	ok, err := a.Authorized(w, r)
	if err != nil {
		t.Fatal(err)
	}
	if c := w.Result().Cookies(); len(c) > 0 {
		return ok, c[0]
	}
	return ok, nil
}

func sessions(t *testing.T, db *sql.DB) (n int) {
	t.Helper()
	if err := db.QueryRow(`SELECT COUNT(*) FROM admin_sessions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSessionsSurviveRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "boop.db")
	db := openDB(t, path)
	a := newAdmin(t, db, user, pass)
	kept, loggedOut := login(t, a), login(t, a)
	if err := a.Logout(ctx, loggedOut); err != nil {
		t.Fatal(err)
	}
	db.Close()

	a = newAdmin(t, openDB(t, path), user, pass)
	if ok, _ := use(t, a, kept); !ok {
		t.Error("session was lost by the restart")
	}
	if ok, _ := use(t, a, loggedOut); ok {
		t.Error("logged-out session came back after the restart")
	}
	if ok, _ := use(t, a, "boop_sess_unknown"); ok {
		t.Error("unknown token accepted")
	}
}

func TestCredentialChangeSignsEveryoneOut(t *testing.T) {
	for name, c := range map[string][2]string{
		"password": {user, "another long password"},
		"username": {"someone-else", pass},
		"auth off": {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			db := openDB(t, filepath.Join(t.TempDir(), "boop.db"))
			tok := login(t, newAdmin(t, db, user, pass))
			newAdmin(t, db, c[0], c[1])
			if n := sessions(t, db); n != 0 {
				t.Errorf("%d sessions left", n)
			}
			// Going back to the old credentials must not revive it.
			if ok, _ := use(t, newAdmin(t, db, user, pass), tok); ok {
				t.Error("old session is valid again")
			}
		})
	}
}

func TestSessionRenewal(t *testing.T) {
	db := openDB(t, filepath.Join(t.TempDir(), "boop.db"))
	a := newAdmin(t, db, user, pass)
	start := time.Now()
	at := func(d time.Duration) { a.SetClock(func() time.Time { return start.Add(d) }) }
	at(0)
	used, unused := login(t, a), login(t, a)

	at(23 * time.Hour)
	if ok, c := use(t, a, used); !ok || c != nil {
		t.Errorf("within a day: ok=%v cookie=%v, want valid and not renewed", ok, c)
	}
	at(25 * time.Hour)
	ok, c := use(t, a, used)
	if !ok || c == nil || c.Value != used || c.MaxAge != int(auth.SessionTTL.Seconds()) || !c.HttpOnly {
		t.Fatalf("after a day: ok=%v, want the same cookie resent for the full TTL", ok)
	}
	if ok, c := use(t, a, used); !ok || c != nil {
		t.Errorf("second use that day: ok=%v cookie=%v, want valid and not renewed", ok, c)
	}

	at(auth.SessionTTL + time.Minute)
	if err := a.Cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	if n := sessions(t, db); n != 1 {
		t.Errorf("%d sessions after cleanup, want only the renewed one", n)
	}
	if ok, _ := use(t, a, used); !ok {
		t.Error("renewed session expired at its original time")
	}
	if ok, _ := use(t, a, unused); ok {
		t.Error("unused session outlived the TTL")
	}
}

func TestExpiredSessionRefusedBeforeCleanup(t *testing.T) {
	a := newAdmin(t, openDB(t, filepath.Join(t.TempDir(), "boop.db")), user, pass)
	tok := login(t, a)
	a.SetClock(func() time.Time { return time.Now().Add(auth.SessionTTL + time.Minute) })
	if ok, c := use(t, a, tok); ok || c != nil {
		t.Errorf("expired session: ok=%v cookie=%v", ok, c)
	}
}

func TestDatabaseHoldsNoSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "boop.db")
	tok := login(t, newAdmin(t, openDB(t, path), user, pass))
	files, _ := filepath.Glob(path + "*")
	found := false
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		found = found || bytes.Contains(b, []byte(auth.Hash(tok)))
		for what, secret := range map[string]string{"token": tok, "password": pass, "fast password hash": auth.Hash(pass)} {
			if bytes.Contains(b, []byte(secret)) {
				t.Errorf("%s contains the %s", filepath.Base(f), what)
			}
		}
	}
	if !found {
		t.Error("session hash not found, so this test checked nothing")
	}
}
