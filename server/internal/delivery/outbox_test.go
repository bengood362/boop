package delivery

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chrisgreg/boop/server/internal/database"
	"github.com/chrisgreg/boop/server/internal/devices"
	"github.com/chrisgreg/boop/server/internal/events"
	"github.com/chrisgreg/boop/server/internal/events/redact"
	"github.com/chrisgreg/boop/server/internal/ids"
	"github.com/chrisgreg/boop/server/internal/projects"
	"github.com/chrisgreg/boop/server/internal/webpush"
)

// phones is a push service whose phones can be made to fail.
type phones struct {
	mu   sync.Mutex
	errs map[string]error // by phone name
	got  []string         // "phone:title"
	// during runs while the push service is answering.
	during func()
}

func (f *phones) Send(_ context.Context, sub webpush.Subscription, n webpush.Notification) (string, error) {
	if f.during != nil {
		f.during()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.errs[sub.Name]; err != nil {
		return "", err
	}
	f.got = append(f.got, sub.Name+":"+n.Title)
	return "ok", nil
}

func (f *phones) set(name string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errs[name] = err
}

func (f *phones) received() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.got)
}

type rig struct {
	t       *testing.T
	path    string
	db      *sql.DB
	d       *Dispatcher
	phones  *phones
	project projects.Project
	stop    func()
}

func newRig(t *testing.T, names ...string) *rig {
	r := &rig{t: t, path: filepath.Join(t.TempDir(), "boop.db"), phones: &phones{errs: map[string]error{}}}
	r.boot()
	name := "P"
	p, _, err := projects.New(r.db).Create(context.Background(), projects.Input{Name: &name})
	if err != nil {
		t.Fatal(err)
	}
	r.project = p
	for _, n := range names {
		r.addPhone(n)
	}
	t.Cleanup(func() { r.kill() })
	return r
}

// boot opens the database as a new server process would, without starting the worker.
func (r *rig) boot() {
	r.t.Helper()
	db, err := database.Open(r.path)
	if err != nil {
		r.t.Fatal(err)
	}
	r.db = db
	r.d = New(db, devices.New(db), nil, webpush.NewStore(db), r.phones, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.stop = func() {}
}

func (r *rig) start() {
	ctx, cancel := context.WithCancel(context.Background())
	r.d.Start(ctx)
	r.stop = func() { cancel(); r.d.Wait() }
}

// kill drops all in-memory state.
func (r *rig) kill() { r.stop(); r.stop = func() {}; r.db.Close() }

func (r *rig) addPhone(name string) {
	r.t.Helper()
	_, err := webpush.NewStore(r.db).Upsert(context.Background(), webpush.Input{Endpoint: "https://push.example.test/" + name, Name: name, Keys: webpush.Keys{
		P256DH: "BNNL5ZaTfK81qhXOx23-wewhigUeFb632jN6LvRWCFH1ubQr77FE_9qV1FuojuRmHP42zmf34rXgW80OvUVDgTk", Auth: "zqbxT6JKstKSY9JKibZLSQ"}}, "")
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) store(title string) string {
	r.t.Helper()
	e, err := events.New(r.db).CreateQueued(context.Background(), r.project.ID, events.Input{Title: title, Body: "b"}, redact.New())
	if err != nil {
		r.t.Fatal(err)
	}
	return e.ID
}

func (r *rig) dismiss(id string) {
	r.t.Helper()
	if _, _, err := events.New(r.db).Archive(context.Background(), id, events.Filter{}); err != nil {
		r.t.Error(err)
	}
}

func (r *rig) exec(q string, args ...any) {
	r.t.Helper()
	if _, err := r.db.Exec(q, args...); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) queued() int {
	r.t.Helper()
	var n int
	if err := r.db.QueryRow(`SELECT COUNT(*) FROM push_outbox`).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

func (r *rig) waitQueue(n int) {
	r.t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if r.queued() == n {
			return
		}
	}
	r.t.Fatalf("queue still holds %d, want %d", r.queued(), n)
}

func (r *rig) want(msgs ...string) {
	r.t.Helper()
	if got := r.phones.received(); !slices.Equal(got, msgs) {
		r.t.Errorf("phones received %q, want %q", got, msgs)
	}
}

var down = fmt.Errorf("%w: HTTP 503", webpush.ErrTemporary)

func TestQueuedAlertsSurviveRestart(t *testing.T) {
	r := newRig(t, "a")
	for _, title := range []string{"one", "two", "three"} {
		r.d.Enqueue(context.Background(), r.store(title)) // the worker never ran
	}
	r.kill()
	r.boot()
	r.start()
	r.waitQueue(0)
	r.want("a:P · one", "a:P · two", "a:P · three")
}

func TestRestartDoesNotRepeatPhonesAlreadyReached(t *testing.T) {
	r := newRig(t, "a", "b")
	r.phones.set("b", down)
	id := r.store("x")
	r.d.Enqueue(context.Background(), id)
	if err := r.d.attempt(context.Background(), id, 1); err != nil {
		t.Fatal(err)
	}
	r.want("a:P · x")
	r.kill()
	r.phones.set("b", nil)
	r.boot()
	r.start()
	r.waitQueue(0)
	r.want("a:P · x", "b:P · x")
}

func TestOutageIsRetriedWithOneHistoryLine(t *testing.T) {
	r := newRig(t, "a")
	r.phones.set("a", down)
	id := r.store("x")
	r.d.Enqueue(context.Background(), id)
	for n := 1; n <= 4; n++ {
		if err := r.d.attempt(context.Background(), id, n); err != nil {
			t.Fatal(err)
		}
	}
	if h, _ := r.d.ForEvent(context.Background(), id); len(h) != 1 || h[0].Status != StatusFailed {
		t.Errorf("history during outage = %+v", h)
	}
	var next string
	if err := r.db.QueryRow(`SELECT next_attempt_at FROM push_outbox`).Scan(&next); err != nil || next <= ids.Now() {
		t.Errorf("next attempt %q is not in the future (%v)", next, err)
	}
	r.phones.set("a", nil)
	r.exec(`UPDATE push_outbox SET next_attempt_at = ?`, ids.Now())
	r.start()
	r.waitQueue(0)
	r.want("a:P · x")
	if h, _ := r.d.ForEvent(context.Background(), id); len(h) != 1 || h[0].Status != StatusSent {
		t.Errorf("history after recovery = %+v", h)
	}
}

func TestPermanentFailureAndOldAlertsLeaveTheQueue(t *testing.T) {
	r := newRig(t, "a")
	r.phones.set("a", fmt.Errorf("push service returned HTTP 403"))
	r.d.Enqueue(context.Background(), r.store("rejected"))
	r.start()
	r.waitQueue(0)
	r.phones.set("a", nil)

	old := r.store("old")
	r.exec(`UPDATE events SET created_at = ? WHERE id = ?`, ids.Format(time.Now().Add(-giveUpAfter-time.Minute)), old)
	r.d.Enqueue(context.Background(), old)
	r.waitQueue(0)
	r.want()
}

func TestUndecidedEventsWaitForSilenceRules(t *testing.T) {
	r := newRig(t, "a")
	id := r.store("maybe silenced")
	r.kill()
	r.boot()
	r.start()
	time.Sleep(50 * time.Millisecond)
	r.want()
	if got, err := r.d.Undecided(context.Background()); err != nil || !slices.Equal(got, []string{id}) {
		t.Fatalf("undecided = %v, %v", got, err)
	}
	r.d.Cancel(context.Background(), id)
	r.waitQueue(0)
	r.want()
}

func TestDismissedAlertIsNotPushed(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, "a")
	r.phones.set("a", down)
	waiting, kept := r.store("dismissed"), r.store("kept")
	for _, id := range []string{waiting, kept} {
		r.d.Enqueue(ctx, id)
		if err := r.d.attempt(ctx, id, 1); err != nil {
			t.Fatal(err)
		}
	}
	undecided := r.store("dismissed before silence rules ran")
	for _, id := range []string{waiting, undecided} {
		r.dismiss(id)
	}
	r.d.Enqueue(ctx, undecided)
	if r.queued() != 1 {
		t.Errorf("queue holds %d alerts, want only the one still in the inbox", r.queued())
	}
	r.phones.set("a", nil)
	r.kill()
	r.boot()
	r.start()
	r.waitQueue(0)
	r.want("a:P · kept")
	if e, err := events.New(r.db).Get(ctx, waiting); err != nil || !e.Archived {
		t.Errorf("after a restart: archived=%v err=%v", e.Archived, err)
	}
}

func TestAlertDismissedDuringAnAttemptIsNotRetried(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, "a")
	r.phones.set("a", down)
	id := r.store("x")
	r.d.Enqueue(ctx, id)
	var log bytes.Buffer
	r.d.log = slog.New(slog.NewTextHandler(&log, nil))
	if err := r.d.attempt(ctx, id, 1); err != nil || !strings.Contains(log.String(), "push.retry_scheduled") {
		t.Fatalf("a failed attempt must log its retry: %v %q", err, log.String())
	}
	log.Reset()
	r.phones.during = func() { r.dismiss(id) }
	if err := r.d.attempt(ctx, id, 2); err != nil {
		t.Fatal(err)
	}
	if r.queued() != 0 {
		t.Error("a dismissed alert must not go back in the queue")
	}
	if strings.Contains(log.String(), "push.retry_scheduled") {
		t.Errorf("logged a retry that will not happen: %q", log.String())
	}
}

// One phone has the alert and the other is waiting for a retry when it is dismissed.
func TestDismissedAlertLeavesNothingInMemory(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, "a", "b")
	r.phones.set("b", down)
	id := r.store("x")
	r.d.Enqueue(ctx, id)
	r.d.runDue(ctx)
	if len(r.d.unrecorded) != 1 {
		t.Fatalf("expected the worker to remember phone a, got %v", r.d.unrecorded)
	}
	r.dismiss(id)
	r.d.runDue(ctx)
	if len(r.d.unrecorded) != 0 {
		t.Errorf("still remembers %v", r.d.unrecorded)
	}
	r.want("a:P · x")
}

// The worker has picked the alert but not read it yet when it is dismissed and
// put back.
func TestAlertPutBackIsNotPushed(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, "a")
	id := r.store("x")
	r.d.Enqueue(ctx, id)
	ev := events.New(r.db)
	r.dismiss(id)
	if e, _, err := ev.Unarchive(ctx, id, events.Filter{}); err != nil || e.Archived {
		t.Fatalf("archived=%v err=%v", e.Archived, err)
	}
	if err := r.d.attempt(ctx, id, 1); err != nil {
		t.Fatal(err)
	}
	r.want()
}

func TestNewPhoneDoesNotReceiveOldAlerts(t *testing.T) {
	r := newRig(t, "a")
	r.d.Enqueue(context.Background(), r.store("x"))
	r.addPhone("new")
	r.start()
	r.waitQueue(0)
	r.want("a:P · x")
}

// If results cannot be saved (a full disk), the alert must not repeat forever.
func TestUnwritableDatabaseDoesNotRepeatAlerts(t *testing.T) {
	r := newRig(t, "a")
	id := r.store("x")
	r.d.Enqueue(context.Background(), id)
	r.exec(`CREATE TRIGGER full1 BEFORE INSERT ON web_push_deliveries BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	r.exec(`CREATE TRIGGER full2 BEFORE DELETE ON push_outbox BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	for n := 1; n <= 3; n++ {
		if err := r.d.attempt(context.Background(), id, n); err == nil {
			t.Fatal("expected the write to fail")
		}
	}
	r.want("a:P · x")
	r.exec(`DROP TRIGGER full1`)
	r.exec(`DROP TRIGGER full2`)
	r.start()
	r.waitQueue(0)
	r.want("a:P · x")
}

func TestRetryDelayGrowsThenHolds(t *testing.T) {
	if retryDelay(1) != backoff[0] || retryDelay(len(backoff)) != backoff[len(backoff)-1] || retryDelay(1000) != backoff[len(backoff)-1] {
		t.Error("unexpected retry delays")
	}
}
