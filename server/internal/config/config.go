// Package config reads Boop's configuration from environment variables.
package config

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
)

// Config is the full server configuration.
type Config struct {
	// Host is the interface to listen on. It defaults to loopback so nothing
	// but a local proxy (tailscale serve, Caddy, ...) can reach the server.
	Host          string
	Port          int
	BaseURL       string
	DatabasePath  string
	RetentionDays int
	// RetentionDaysSet is true when BOOP_RETENTION_DAYS was given explicitly; the
	// value then overrides whatever was saved from the web UI on every start.
	RetentionDaysSet bool
	LogLevel         string

	// Optional admin login for the web UI and admin API. Both must be set to enable it.
	AdminUser     string
	AdminPassword string
	// AllowNoAuth is the explicit opt-out from the admin login.
	AllowNoAuth bool

	// MCPToken, when set, is a bearer token that grants read-only access to the
	// MCP endpoint (/mcp). Device credentials and admin logins work there too.
	MCPToken string

	// WebPushContact is the https URL or email address given to push services as
	// the sender contact. Blank uses a neutral placeholder.
	WebPushContact string

	APNS APNS
}

// APNS holds Apple Push Notification service credentials, used only by the
// optional native iOS app.
type APNS struct {
	TeamID         string
	KeyID          string
	BundleID       string
	PrivateKeyPath string
	PrivateKey     string // PEM contents; APNS_PRIVATE_KEY, used only when no path is set.
	Environment    string // "production" or "sandbox"
}

// Configured reports whether every value required for APNs delivery is present.
func (a APNS) Configured() bool {
	return a.TeamID != "" && a.KeyID != "" && a.BundleID != "" && (a.PrivateKeyPath != "" || a.PrivateKey != "")
}

// Unset reports whether APNs was left alone entirely, which is normal: only the
// optional native iOS app uses it.
func (a APNS) Unset() bool {
	return a.TeamID == "" && a.KeyID == "" && a.BundleID == "" && a.PrivateKeyPath == "" && a.PrivateKey == ""
}

// Missing lists the APNs settings that are still empty.
func (a APNS) Missing() []string {
	var m []string
	if a.TeamID == "" {
		m = append(m, "APNS_TEAM_ID")
	}
	if a.KeyID == "" {
		m = append(m, "APNS_KEY_ID")
	}
	if a.BundleID == "" {
		m = append(m, "APNS_BUNDLE_ID")
	}
	if a.PrivateKeyPath == "" && a.PrivateKey == "" {
		m = append(m, "APNS_PRIVATE_KEY_PATH")
	}
	return m
}

// placeholderPasswords have been published in .env.example, so they protect nothing.
var placeholderPasswords = []string{"change-me-please"}

// Load reads configuration from the environment, applying defaults.
func Load() (Config, error) {
	c := Config{
		Host:           strings.TrimSpace(env("BOOP_HOST", "127.0.0.1")),
		Port:           8080,
		BaseURL:        env("BOOP_BASE_URL", ""),
		DatabasePath:   env("BOOP_DATABASE_PATH", "/data/boop.db"),
		RetentionDays:  90,
		LogLevel:       env("BOOP_LOG_LEVEL", "info"),
		AdminUser:      env("BOOP_ADMIN_USER", ""),
		AdminPassword:  env("BOOP_ADMIN_PASSWORD", ""),
		MCPToken:       strings.TrimSpace(env("BOOP_MCP_TOKEN", "")),
		WebPushContact: strings.TrimSpace(env("BOOP_WEB_PUSH_CONTACT", "")),
		APNS: APNS{
			TeamID:         env("APNS_TEAM_ID", ""),
			KeyID:          env("APNS_KEY_ID", ""),
			BundleID:       env("APNS_BUNDLE_ID", ""),
			PrivateKeyPath: env("APNS_PRIVATE_KEY_PATH", ""),
			PrivateKey:     env("APNS_PRIVATE_KEY", ""),
			Environment:    env("APNS_ENVIRONMENT", "production"),
		},
	}
	if c.Host == "" { // an empty host would mean every interface
		c.Host = "127.0.0.1"
	}
	if v := os.Getenv("BOOP_PORT"); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p <= 0 || p > 65535 {
			return c, fmt.Errorf("BOOP_PORT must be a port number, got %q", v)
		}
		c.Port = p
	}
	if v := os.Getenv("BOOP_RETENTION_DAYS"); v != "" {
		d, err := strconv.Atoi(v)
		if err != nil || d < 0 {
			return c, fmt.Errorf("BOOP_RETENTION_DAYS must be a non-negative integer, got %q", v)
		}
		c.RetentionDays = d
		c.RetentionDaysSet = true
	}
	if v := os.Getenv("BOOP_ALLOW_NO_AUTH"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return c, fmt.Errorf("BOOP_ALLOW_NO_AUTH must be true or false, got %q", v)
		}
		c.AllowNoAuth = b
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	if (c.AdminUser == "") != (c.AdminPassword == "") {
		return c, fmt.Errorf("BOOP_ADMIN_USER and BOOP_ADMIN_PASSWORD must be set together")
	}
	if c.AdminPassword == "" && !c.AllowNoAuth {
		return c, fmt.Errorf("set BOOP_ADMIN_USER and BOOP_ADMIN_PASSWORD, or BOOP_ALLOW_NO_AUTH=true to run without a login")
	}
	if slices.Contains(placeholderPasswords, c.AdminPassword) {
		return c, fmt.Errorf("BOOP_ADMIN_PASSWORD is still the example value; generate your own, e.g. openssl rand -base64 24")
	}
	if c.AdminPassword != "" && len(c.AdminPassword) < 8 {
		return c, fmt.Errorf("BOOP_ADMIN_PASSWORD must be at least 8 characters")
	}
	if c.MCPToken != "" && len(c.MCPToken) < 16 {
		return c, fmt.Errorf("BOOP_MCP_TOKEN must be at least 16 characters")
	}
	if c.APNS.Environment != "production" && c.APNS.Environment != "sandbox" {
		return c, fmt.Errorf("APNS_ENVIRONMENT must be production or sandbox, got %q", c.APNS.Environment)
	}
	return c, nil
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return def
}
