package config

import (
	"strings"
	"testing"
)

func TestLoadAdminLogin(t *testing.T) {
	cases := []struct {
		name, user, password, allow string
		wantErr                     string
	}{
		{"no login is refused", "", "", "", "BOOP_ALLOW_NO_AUTH"},
		{"explicit false is still refused", "", "", "false", "BOOP_ALLOW_NO_AUTH"},
		{"explicit opt-out", "", "", "true", ""},
		{"bad opt-out value", "", "", "maybe", "true or false"},
		{"published example password", "chris", "change-me-please", "", "example value"},
		{"opt-out does not excuse the example password", "chris", "change-me-please", "true", "example value"},
		{"too short", "me", "short", "", "at least 8"},
		{"user without password", "me", "", "", "set together"},
		{"real login", "me", "correct horse battery", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("BOOP_ADMIN_USER", c.user)
			t.Setenv("BOOP_ADMIN_PASSWORD", c.password)
			t.Setenv("BOOP_ALLOW_NO_AUTH", c.allow)
			_, err := Load()
			if c.wantErr == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
				t.Fatalf("got %v, want an error containing %q", err, c.wantErr)
			}
		})
	}
}

func TestLoadHost(t *testing.T) {
	t.Setenv("BOOP_ALLOW_NO_AUTH", "true")
	if c, err := Load(); err != nil || c.Host != "127.0.0.1" {
		t.Fatalf("default host = %q, %v; want loopback", c.Host, err)
	}
	t.Setenv("BOOP_HOST", "")
	if c, err := Load(); err != nil || c.Host != "127.0.0.1" {
		t.Fatalf("blank host = %q, %v; want loopback", c.Host, err)
	}
	t.Setenv("BOOP_HOST", "0.0.0.0")
	if c, err := Load(); err != nil || c.Host != "0.0.0.0" {
		t.Fatalf("host = %q, %v", c.Host, err)
	}
}
