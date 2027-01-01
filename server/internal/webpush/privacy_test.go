package webpush

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chrisgreg/boop/server/internal/database"
)

func newTestClient(t *testing.T, contact string, h http.HandlerFunc) (*Client, string) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	db, err := database.Open(filepath.Join(t.TempDir(), "boop.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	c, err := NewClient(context.Background(), NewStore(db), contact)
	if err != nil {
		t.Fatal(err)
	}
	c.client = srv.Client()
	return c, srv.URL
}

// decrypt does what the phone does (RFC 8291, aes128gcm).
func decrypt(t *testing.T, key *ecdh.PrivateKey, auth, body []byte) []byte {
	t.Helper()
	must := func(b []byte, err error) []byte {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	salt, keyLen := body[:16], int(body[20])
	serverPub, sealed := body[21:21+keyLen], body[21+keyLen:]
	pub, err := ecdh.P256().NewPublicKey(serverPub)
	if err != nil {
		t.Fatal(err)
	}
	shared := must(key.ECDH(pub))
	info := "WebPush: info\x00" + string(key.PublicKey().Bytes()) + string(serverPub)
	ikm := must(hkdf.Key(sha256.New, shared, auth, info, 32))
	cek := must(hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16))
	nonce := must(hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12))
	block, err := aes.NewCipher(cek)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	plain := must(gcm.Open(nil, nonce, sealed, nil))
	return []byte(strings.TrimSuffix(strings.TrimRight(string(plain), "\x00"), "\x02"))
}

// The push service must see neither the alert nor anything naming this server,
// and the message size must not hint at its content.
func TestPushServiceSeesNoContent(t *testing.T) {
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	if _, err := rand.Read(auth); err != nil {
		t.Fatal(err)
	}
	var bodies [][]byte
	var header http.Header
	c, endpoint := newTestClient(t, "", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies, header = append(bodies, b), r.Header
		w.WriteHeader(http.StatusCreated)
	})
	sub := Subscription{Endpoint: endpoint, P256DH: base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()), Auth: base64.RawURLEncoding.EncodeToString(auth)}
	sent := Notification{Title: "Shop · Backup failed", Body: "disk sda1 is full", EventID: "evt_123", Level: "info"}
	for _, n := range []Notification{sent, {Title: "x", EventID: "evt_124"}} {
		if _, err := c.Send(context.Background(), sub, n); err != nil {
			t.Fatal(err)
		}
	}

	var got Notification
	if err := json.Unmarshal(decrypt(t, key, auth, bodies[0]), &got); err != nil {
		t.Fatal(err)
	}
	if got != sent {
		t.Errorf("phone decrypted %+v, want %+v", got, sent)
	}
	for _, secret := range []string{"Backup", "Shop", "sda1"} {
		if strings.Contains(string(bodies[0]), secret) {
			t.Errorf("request body exposes %q", secret)
		}
	}
	if len(bodies[0]) != len(bodies[1]) {
		t.Errorf("message size varies with content: %d and %d bytes", len(bodies[0]), len(bodies[1]))
	}
	token, _, _ := strings.Cut(strings.TrimPrefix(header.Get("Authorization"), "vapid t="), ",")
	claims, err := base64.RawURLEncoding.DecodeString(strings.Split(token, ".")[1])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(claims), `"sub":"`+DefaultContact+`"`) {
		t.Errorf("claims = %s", claims)
	}
	if header.Get("Urgency") != "high" || header.Get("TTL") != "86400" {
		t.Errorf("urgency %q, ttl %q", header.Get("Urgency"), header.Get("TTL"))
	}
}

func TestContact(t *testing.T) {
	for in, want := range map[string]string{
		"": DefaultContact, "https://boop.example.org": "https://boop.example.org",
		"ops@example.org": "ops@example.org", "mailto:ops@example.org": "ops@example.org",
	} {
		if got, err := normalizeContact(in); err != nil || got != want {
			t.Errorf("normalizeContact(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	// Apple answers 403 BadJwtToken for localhost contacts.
	for _, in := range []string{"mailto:boop@localhost", "https://localhost", "http://example.org", "nonsense", "mailto:mailto:a@example.org"} {
		if got, err := normalizeContact(in); err == nil {
			t.Errorf("normalizeContact(%q) = %q, want an error", in, got)
		}
	}
}

func TestSendRetriesOnlyTransientFailures(t *testing.T) {
	sub := Subscription{P256DH: testP256DH, Auth: testAuth}
	for _, tc := range []struct {
		first, calls int
		ok           bool
	}{{503, 2, true}, {429, 2, true}, {403, 1, false}, {410, 1, false}} {
		calls, topics := 0, map[string]bool{}
		c, endpoint := newTestClient(t, "", func(w http.ResponseWriter, r *http.Request) {
			calls++
			topics[r.Header.Get("Topic")] = true
			if calls == 1 {
				w.WriteHeader(tc.first)
				io.WriteString(w, `{"reason":"SomeReason"}`)
				return
			}
			w.WriteHeader(http.StatusCreated)
		})
		sub.Endpoint = endpoint
		_, err := c.Send(context.Background(), sub, Notification{Title: "x", EventID: "evt_1"})
		if (err == nil) != tc.ok || calls != tc.calls || len(topics) != 1 {
			t.Errorf("HTTP %d: err = %v, calls = %d, topics = %v", tc.first, err, calls, topics)
		}
		if errors.Is(err, ErrTemporary) {
			t.Errorf("HTTP %d: %v is marked temporary", tc.first, err)
		}
		if tc.first == 403 && !strings.Contains(err.Error(), "SomeReason") {
			t.Errorf("error hides the push service's reason: %v", err)
		}
	}
}

func TestErrorsDoNotExposeEndpoint(t *testing.T) {
	c, _ := newTestClient(t, "", nil)
	c.client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("no route") })}
	_, err := c.Send(context.Background(), Subscription{Endpoint: "https://push.example.test/private-token", P256DH: testP256DH, Auth: testAuth}, Notification{Title: "x"})
	if err == nil || strings.Contains(err.Error(), "private-token") || !strings.Contains(err.Error(), "no route") || !errors.Is(err, ErrTemporary) {
		t.Errorf("err = %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
