package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/chrisgreg/boop/server/internal/auth"
)

// Other websites must not be able to use the owner's browser to change Boop.
func TestOtherWebsitesCannotMakeChanges(t *testing.T) {
	e := newEnv(t)
	_, key := e.createProject("Uini")
	_, device := e.pairDevice("phone")
	e.server.Config.BaseURL = "https://Boop.example.test:8443/"
	e.server.Config.MCPToken = "token"
	admin, err := auth.NewAdmin(t.Context(), e.server.DB, e.server.Log, "demo", "password")
	if err != nil {
		t.Fatal(err)
	}
	e.server.Admin = admin
	srv := httptest.NewServer(e.server.Handler())
	t.Cleanup(srv.Close)

	const silence = `{"field":"title","value":"x"}`
	type headers map[string]string
	for _, c := range []struct {
		name, method, path, body string
		headers                  headers
		status                   int
	}{
		{"another site", "POST", "/api/v1/silences", silence, headers{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"}, 403},
		{"another app on the same machine", "POST", "/api/v1/silences", silence, headers{"Sec-Fetch-Site": "same-site", "Origin": "https://boop.example.test"}, 403},
		{"older browser", "POST", "/api/v1/silences", silence, headers{"Origin": "https://evil.example"}, 403},
		{"sandboxed page", "POST", "/api/v1/silences", silence, headers{"Origin": "null"}, 403},
		{"delete", "DELETE", "/api/v1/silences/none", "", headers{"Sec-Fetch-Site": "cross-site"}, 403},
		{"change", "PATCH", "/api/v1/settings", "{}", headers{"Sec-Fetch-Site": "cross-site"}, 403},
		{"login", "POST", "/api/v1/auth/login", `{"username":"demo","password":"password"}`, headers{"Sec-Fetch-Site": "cross-site"}, 403},

		{"web UI", "POST", "/api/v1/silences", silence, headers{"Sec-Fetch-Site": "same-origin"}, 201},
		{"web UI in an older browser", "POST", "/api/v1/silences", silence, headers{"Origin": srv.URL}, 201},
		{"web UI behind a proxy that changes Host", "POST", "/api/v1/silences", silence, headers{"Origin": "https://boop.example.test:8443"}, 201},
		{"curl", "POST", "/api/v1/silences", silence, nil, 201},
		{"reading from a link", "GET", "/api/v1/events", "", headers{"Sec-Fetch-Site": "cross-site"}, 200},

		// These bring their own key, which a website cannot make the browser add.
		{"project key", "POST", "/api/v1/events", `{"title":"A"}`, headers{"Sec-Fetch-Site": "cross-site", "Authorization": "Bearer " + key}, 201},
		{"device key", "POST", "/api/v1/devices", "{}", headers{"Sec-Fetch-Site": "cross-site", "Authorization": "Bearer " + device}, 0},
		{"Sentry SDK in a page", "POST", "/api/1/envelope/?sentry_key=" + key, "{}\n", headers{"Sec-Fetch-Site": "cross-site", "Origin": "https://shop.example"}, 200},
	} {
		req, _ := http.NewRequest(c.method, srv.URL+c.path, strings.NewReader(c.body))
		req.SetBasicAuth("demo", "password")
		for k, v := range c.headers {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		refused := strings.Contains(string(raw), "cross_origin")
		if c.status == 403 != refused || c.status != 0 && res.StatusCode != c.status {
			t.Errorf("%s: %d %s, want %d", c.name, res.StatusCode, raw, c.status)
		}
	}
}

// Without a login there is no cookie to protect, only the browser's position.
func TestOtherWebsitesCannotMakeChangesWithoutALogin(t *testing.T) {
	e := newEnv(t)
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/silences", strings.NewReader(`{"field":"title","value":"x"}`))
	req.Header.Set("Origin", "http://evil.example")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Errorf("status %d, want 403", res.StatusCode)
	}
}
