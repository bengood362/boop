// Package webpush owns browser push subscriptions, durable VAPID identity,
// and standards-based Web Push delivery.
package webpush

import (
	"context"
	"crypto/elliptic"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"

	pushlib "github.com/SherClockHolmes/webpush-go"

	"github.com/chrisgreg/boop/server/internal/ids"
)

const (
	maxEndpoint  = 4096
	maxName      = 100
	maxUserAgent = 500
	defaultName  = "Web app"
	// pushTTL is how long the push service keeps a message for a phone that is
	// off or offline, so an overnight alert still arrives in the morning.
	pushTTL    = 24 * 60 * 60
	maxPayload = 3500
	retryDelay = 500 * time.Millisecond
)

// DefaultContact is the sender contact given to push services. It is a neutral
// placeholder so that the server's private hostname is not disclosed. Apple
// rejects an empty or localhost contact with 403 BadJwtToken.
const DefaultContact = "https://example.com"

var (
	// ErrInvalid is returned when a browser subscription is malformed.
	ErrInvalid = errors.New("invalid web push subscription")
	// ErrSubscriptionExpired marks a 404/410 response from a push service.
	ErrSubscriptionExpired = errors.New("web push subscription expired")
	// ErrTemporary marks failures worth trying again later.
	ErrTemporary = errors.New("temporary failure")
)

// Keys are the browser-generated encryption keys for a PushSubscription.
type Keys struct {
	P256DH string `json:"p256dh"`
	Auth   string `json:"auth"`
}

// Input is accepted from PushSubscription.toJSON().
type Input struct {
	Endpoint string `json:"endpoint"`
	Keys     Keys   `json:"keys"`
	Name     string `json:"name"`
}

// Subscription is a stored browser push target. Private encryption material
// is intentionally omitted from its JSON representation.
type Subscription struct {
	ID            string `json:"id"`
	Endpoint      string `json:"-"`
	P256DH        string `json:"-"`
	Auth          string `json:"-"`
	Name          string `json:"name"`
	UserAgent     string `json:"user_agent,omitempty"`
	LastSuccessAt string `json:"last_success_at,omitempty"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

// Notification is the safe payload displayed by the service worker.
type Notification struct {
	Title     string `json:"title"`
	Body      string `json:"body"`
	EventID   string `json:"event_id"`
	ProjectID string `json:"project_id"`
	Level     string `json:"level"`
	URL       string `json:"url"`
	Tag       string `json:"tag"`
	Icon      string `json:"icon"`
	Badge     string `json:"badge"`
}

// Store persists Web Push state in the same SQLite backup boundary as events.
type Store struct {
	db *sql.DB
}

type vapidKeys struct {
	PublicKey  string `json:"publicKey"`
	PrivateKey string `json:"privateKey"`
}

// NewStore returns a Web Push store.
func NewStore(db *sql.DB) *Store { return &Store{db: db} }

// LoadOrCreateVAPIDKeys returns the server's stable VAPID identity. The
// private key is generated once and retained by normal database backups.
func (s *Store) LoadOrCreateVAPIDKeys(ctx context.Context) (*vapidKeys, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT keys_json FROM web_push_configuration WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		privateKey, publicKey, err := pushlib.GenerateVAPIDKeys()
		if err != nil {
			return nil, fmt.Errorf("generate VAPID keys: %w", err)
		}
		keys := vapidKeys{PublicKey: publicKey, PrivateKey: privateKey}
		body, err := json.Marshal(keys)
		if err != nil {
			return nil, fmt.Errorf("encode VAPID keys: %w", err)
		}
		if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO web_push_configuration (id, keys_json, created_at) VALUES (1, ?, ?)`, string(body), ids.Now()); err != nil {
			return nil, fmt.Errorf("store VAPID keys: %w", err)
		}
		if err := s.db.QueryRowContext(ctx, `SELECT keys_json FROM web_push_configuration WHERE id = 1`).Scan(&raw); err != nil {
			return nil, fmt.Errorf("reload VAPID keys: %w", err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("load VAPID keys: %w", err)
	}
	var keys vapidKeys
	if err := json.Unmarshal([]byte(raw), &keys); err != nil {
		return nil, fmt.Errorf("decode VAPID keys: %w", err)
	}
	if keys.PublicKey == "" || keys.PrivateKey == "" {
		return nil, errors.New("decode VAPID keys: public and private keys are required")
	}
	return &keys, nil
}

// Upsert validates and stores a browser subscription by endpoint.
func (s *Store) Upsert(ctx context.Context, in Input, userAgent string) (Subscription, error) {
	in.Endpoint = strings.TrimSpace(in.Endpoint)
	in.Name = strings.TrimSpace(in.Name)
	userAgent = strings.TrimSpace(userAgent)
	if in.Name == "" {
		in.Name = defaultName
	}
	if err := validate(in, userAgent); err != nil {
		return Subscription{}, err
	}
	now := ids.Now()
	row := s.db.QueryRowContext(ctx, `INSERT INTO web_push_subscriptions
		(id, endpoint, p256dh, auth, name, user_agent, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(endpoint) DO UPDATE SET
			p256dh = excluded.p256dh,
			auth = excluded.auth,
			name = excluded.name,
			user_agent = excluded.user_agent,
			updated_at = excluded.updated_at
		RETURNING id, endpoint, p256dh, auth, name, user_agent, COALESCE(last_success_at, ''), created_at, updated_at`,
		ids.New("wps"), in.Endpoint, in.Keys.P256DH, in.Keys.Auth, in.Name, userAgent, now, now)
	return scanSubscription(row)
}

func validate(in Input, userAgent string) error {
	if in.Endpoint == "" || len(in.Endpoint) > maxEndpoint {
		return fmt.Errorf("%w: endpoint is required and must be at most %d characters", ErrInvalid, maxEndpoint)
	}
	u, err := url.Parse(in.Endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return fmt.Errorf("%w: endpoint must be an HTTPS URL without credentials", ErrInvalid)
	}
	if len(in.Name) > maxName {
		return fmt.Errorf("%w: name must be at most %d characters", ErrInvalid, maxName)
	}
	if len(userAgent) > maxUserAgent {
		return fmt.Errorf("%w: user agent must be at most %d characters", ErrInvalid, maxUserAgent)
	}
	if err := validateSubscriptionKeys(in.Keys); err != nil {
		return fmt.Errorf("%w: invalid subscription keys: %v", ErrInvalid, err)
	}
	return nil
}

func validateSubscriptionKeys(keys Keys) error {
	auth, err := decodeSubscriptionKey(keys.Auth)
	if err != nil || len(auth) == 0 {
		return errors.New("auth key is not valid base64url")
	}
	p256dh, err := decodeSubscriptionKey(keys.P256DH)
	if err != nil {
		return errors.New("p256dh key is not valid base64url")
	}
	if x, _ := elliptic.Unmarshal(elliptic.P256(), p256dh); x == nil {
		return errors.New("p256dh key is not a valid P-256 point")
	}
	return nil
}

func decodeSubscriptionKey(value string) ([]byte, error) {
	if decoded, err := base64.RawURLEncoding.DecodeString(value); err == nil {
		return decoded, nil
	}
	return base64.StdEncoding.DecodeString(value)
}

// List returns all active browser subscriptions.
func (s *Store) List(ctx context.Context) ([]Subscription, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, endpoint, p256dh, auth, name, user_agent, COALESCE(last_success_at, ''), created_at, updated_at
		FROM web_push_subscriptions ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Subscription{}
	for rows.Next() {
		sub, err := scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

// Count returns the number of active browser subscriptions.
func (s *Store) Count(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM web_push_subscriptions`).Scan(&n)
	return n, err
}

// Delete removes a subscription by id. It is idempotent.
func (s *Store) Delete(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM web_push_subscriptions WHERE id = ?`, id)
	return err
}

// DeleteEndpoint removes a browser subscription. It is idempotent so a user
// can disable notifications even after the push service has expired it.
func (s *Store) DeleteEndpoint(ctx context.Context, endpoint string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM web_push_subscriptions WHERE endpoint = ?`, strings.TrimSpace(endpoint))
	return err
}

// MarkSuccess records that the push service accepted the subscription.
func (s *Store) MarkSuccess(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE web_push_subscriptions SET last_success_at = ?, updated_at = ? WHERE id = ?`, ids.Now(), ids.Now(), id)
	return err
}

type scanner interface {
	Scan(dest ...any) error
}

func scanSubscription(row scanner) (Subscription, error) {
	var sub Subscription
	err := row.Scan(&sub.ID, &sub.Endpoint, &sub.P256DH, &sub.Auth, &sub.Name, &sub.UserAgent, &sub.LastSuccessAt, &sub.CreatedAt, &sub.UpdatedAt)
	return sub, err
}

// Client sends encrypted notifications through browser push services.
type Client struct {
	client  pushlib.HTTPClient
	keys    *vapidKeys
	subject string
}

// normalizeContact validates the VAPID contact and returns it in the form the
// push library expects: an https URL, or a bare email address (the library adds
// "mailto:" itself).
func normalizeContact(contact string) (string, error) {
	contact = strings.TrimSpace(contact)
	if contact == "" {
		return DefaultContact, nil
	}
	if strings.HasPrefix(contact, "https://") {
		u, err := url.Parse(contact)
		if err != nil || !publicHost(u.Hostname()) {
			return "", errors.New("web push contact must be an https URL with a full domain name")
		}
		return contact, nil
	}
	email := strings.TrimPrefix(contact, "mailto:")
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || !publicHost(email[strings.LastIndex(email, "@")+1:]) {
		return "", errors.New("web push contact must be an https URL or an email address")
	}
	return email, nil
}

func publicHost(host string) bool {
	return strings.Contains(host, ".") && !strings.HasSuffix(host, ".localhost")
}

// NewClient loads the durable VAPID identity and constructs a bounded sender.
// An empty contact uses DefaultContact.
func NewClient(ctx context.Context, store *Store, contact string) (*Client, error) {
	subject, err := normalizeContact(contact)
	if err != nil {
		return nil, err
	}
	keys, err := store.LoadOrCreateVAPIDKeys(ctx)
	if err != nil {
		return nil, err
	}
	return &Client{
		client:  &http.Client{Timeout: 10 * time.Second},
		keys:    keys,
		subject: subject,
	}, nil
}

// PublicKey is safe to expose to the browser when subscribing.
func (c *Client) PublicKey() string { return c.keys.PublicKey }

// Send encrypts and sends one notification, retrying once on a transient
// failure. Both attempts share a Topic, so the push service replaces rather than
// repeats a message it had already accepted.
func (c *Client) Send(ctx context.Context, sub Subscription, n Notification) (string, error) {
	body, err := marshalNotification(n)
	if err != nil {
		return "", err
	}
	id, retry, err := c.send(ctx, sub, n, body)
	if err == nil || !retry {
		return id, err
	}
	select {
	case <-time.After(retryDelay):
		id, retry, err = c.send(ctx, sub, n, body)
	case <-ctx.Done():
	}
	if err != nil && retry {
		err = fmt.Errorf("%w: %w", ErrTemporary, err)
	}
	return id, err
}

func (c *Client) send(ctx context.Context, sub Subscription, n Notification, body []byte) (id string, retry bool, err error) {
	response, err := pushlib.SendNotificationWithContext(ctx, body, &pushlib.Subscription{
		Endpoint: sub.Endpoint,
		Keys:     pushlib.Keys{Auth: sub.Auth, P256dh: sub.P256DH},
	}, &pushlib.Options{
		HTTPClient:      c.client,
		Subscriber:      c.subject,
		VAPIDPublicKey:  c.keys.PublicKey,
		VAPIDPrivateKey: c.keys.PrivateKey,
		TTL:             pushTTL,
		// Projects already choose which levels notify, so anything that gets
		// this far should be shown now, not when the phone next wakes.
		Urgency: pushlib.UrgencyHigh,
		Topic:   topic(n.EventID),
	})
	if err != nil {
		// url.Error carries the full endpoint, which is a private address for
		// this phone. Keep it out of logs and delivery history.
		var ue *url.Error
		if errors.As(err, &ue) {
			return "", true, fmt.Errorf("push service unreachable: %w", ue.Err)
		}
		return "", false, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone {
		return "", false, fmt.Errorf("%w: push service returned HTTP %d", ErrSubscriptionExpired, response.StatusCode)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		transient := response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500
		return "", transient, fmt.Errorf("push service returned HTTP %d%s", response.StatusCode, reason(response.Body))
	}
	if location, err := response.Location(); err == nil {
		return location.String(), false, nil
	}
	return fmt.Sprintf("HTTP %d", response.StatusCode), false, nil
}

// reason extracts Apple's {"reason":"..."} code, when present.
func reason(body io.Reader) string {
	var parsed struct {
		Reason string `json:"reason"`
	}
	if json.NewDecoder(io.LimitReader(body, 4096)).Decode(&parsed) != nil || parsed.Reason == "" {
		return ""
	}
	return ": " + parsed.Reason
}

func marshalNotification(n Notification) ([]byte, error) {
	body, err := json.Marshal(n)
	if err != nil || len(body) <= maxPayload {
		return body, err
	}
	runes := []rune(n.Body)
	low, high := 0, len(runes)
	best := ""
	for low <= high {
		middle := low + (high-low)/2
		candidate := string(runes[:middle])
		if middle < len(runes) {
			candidate += "…"
		}
		n.Body = candidate
		encoded, err := json.Marshal(n)
		if err != nil {
			return nil, err
		}
		if len(encoded) <= maxPayload {
			best = candidate
			low = middle + 1
		} else {
			high = middle - 1
		}
	}
	n.Body = best
	return json.Marshal(n)
}

func topic(eventID string) string {
	// Event ids contain only the generated prefix and URL-safe random bytes.
	// Keep the topic comfortably below the Web Push 32-byte limit.
	if len(eventID) > 28 {
		eventID = eventID[len(eventID)-28:]
	}
	return eventID
}
