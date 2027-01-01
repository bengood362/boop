package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/chrisgreg/boop/server/internal/config"
)

func TestSetupAPNS(t *testing.T) {
	full := config.APNS{TeamID: "T", KeyID: "K", BundleID: "B", PrivateKey: "not a key", Environment: "production"}
	cases := []struct {
		name    string
		cfg     config.APNS
		wantLog string // "" means nothing at the default level
		wantErr string
	}{
		{"unset is normal", config.APNS{Environment: "production"}, "", "missing APNS_TEAM_ID"},
		{"half set is a mistake", config.APNS{TeamID: "T", Environment: "production"}, `"level":"WARN","msg":"apns.not_configured"`, "missing APNS_KEY_ID"},
		{"bad key is a mistake", full, `"level":"WARN","msg":"apns.invalid"`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			client, reason := setupAPNS(c.cfg, slog.New(slog.NewJSONHandler(&buf, nil)))
			if client != nil {
				t.Fatal("got a client")
			}
			if reason == "" || !strings.Contains(reason, c.wantErr) {
				t.Errorf("reason = %q, want it to contain %q", reason, c.wantErr)
			}
			if c.wantLog == "" && buf.Len() != 0 {
				t.Errorf("logged %s", buf.String())
			}
			if !strings.Contains(buf.String(), c.wantLog) {
				t.Errorf("log = %s, want %s", buf.String(), c.wantLog)
			}
		})
	}
}
