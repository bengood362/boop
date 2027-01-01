package api

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// titles lists the events a listing returns, newest first, as "title" or
// "title xN" for grouped rows.
func (e *env) titles(query string) string {
	e.t.Helper()
	r := e.do("GET", "/api/v1/events?"+query, "", nil)
	if r.status != 200 {
		e.t.Fatalf("list %s: %d %s", query, r.status, r.raw)
	}
	var out []string
	for _, x := range r.body["events"].([]any) {
		ev := x.(map[string]any)
		s := ev["title"].(string)
		if g, ok := ev["group"].(map[string]any); ok {
			s += fmt.Sprintf(" x%v", g["count"])
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

func (e *env) wantTitles(query, want string) {
	e.t.Helper()
	if got := e.titles(query); got != want {
		e.t.Errorf("list %s = %q, want %q", query, got, want)
	}
}

func (e *env) post(key string, body map[string]string) string {
	e.t.Helper()
	r := e.do("POST", "/api/v1/events", key, body)
	if r.status != 201 {
		e.t.Fatalf("post: %d %s", r.status, r.raw)
	}
	return r.body["id"].(string)
}

func (e *env) move(id, verb, query string, archived bool) {
	e.t.Helper()
	r := e.do("POST", "/api/v1/events/"+id+"/"+verb+"?"+query, "", nil)
	if r.status != 200 || r.body["id"] != id || r.body["archived"] != archived {
		e.t.Fatalf("%s: %d %s", verb, r.status, r.raw)
	}
}

func TestArchiveMovesAnEventOutOfTheInboxAndBack(t *testing.T) {
	e := newEnv(t)
	_, key := e.createProject("Uini")
	e.post(key, map[string]string{"title": "A"})
	b := e.post(key, map[string]string{"title": "B"})
	e.post(key, map[string]string{"title": "C"})

	e.move(b, "archive", "", true)
	e.wantTitles("archived=false", "C, A")
	e.wantTitles("archived=true", "B")
	e.wantTitles("", "C, B, A") // callers that do not know about the archive see everything
	if r := e.do("GET", "/api/v1/events/"+b, "", nil); r.status != 200 || r.body["archived"] != true {
		t.Errorf("archived event must stay readable: %d %s", r.status, r.raw)
	}
	if r := e.do("GET", "/api/v1/status", "", nil); r.body["events"] != float64(3) {
		t.Errorf("status counts stored events: %s", r.raw)
	}
	// A page can start after an event that has been dismissed meanwhile.
	e.wantTitles("archived=false&before="+b, "A")

	e.move(b, "archive", "", true) // dismissing twice is harmless
	e.move(b, "unarchive", "", false)
	e.wantTitles("archived=false", "C, B, A")
	e.wantTitles("archived=true", "")
}

func TestArchiveGroupedRow(t *testing.T) {
	e := newEnv(t)
	p1, k1 := e.createProject("Uini")
	_, k2 := e.createProject("Infra")
	fp := func(title, level string) map[string]string {
		return map[string]string{"title": title, "level": level, "fingerprint": "disk"}
	}
	e.post(k2, fp("other project", "error"))
	e.post(k1, map[string]string{"title": "other fingerprint", "level": "error", "fingerprint": "cpu"})
	e.post(k1, fp("warn", "warning"))
	e.post(k1, fp("err1", "error"))
	shown := e.post(k1, fp("err2", "error"))
	// Arrives after the screen was drawn and before the tap.
	e.post(k1, fp("err3", "error"))

	// The row was shown in a list of errors, so the warning was not in it.
	e.move(shown, "archive", "grouped=true&level=error&archived=false", true)
	e.wantTitles("archived=false", "err3, warn, other fingerprint, other project")
	e.wantTitles("archived=true", "err2, err1")
	e.wantTitles("archived=true&grouped=true", "err2 x2")

	// Later repeats form a fresh row that does not count the archived ones.
	e.post(k1, fp("err4", "error"))
	e.wantTitles("archived=false&grouped=true&project="+p1, "err4 x3, other fingerprint x1")

	// Without grouped, a repeat is moved alone.
	e.move(shown, "unarchive", "", false)
	e.wantTitles("archived=true", "err1")
	e.move(shown, "archive", "", true)

	// Putting the row back restores what it counted.
	e.move(shown, "unarchive", "grouped=true&archived=true", false)
	e.wantTitles("archived=true", "")
	e.wantTitles("archived=false&grouped=true&project="+p1, "err4 x5, other fingerprint x1")
}

// Events without a fingerprint have nothing in common, even in a grouped list.
func TestArchiveGroupedLeavesUngroupedEventsAlone(t *testing.T) {
	e := newEnv(t)
	_, key := e.createProject("Uini")
	e.post(key, map[string]string{"title": "A"})
	b := e.post(key, map[string]string{"title": "B"})
	e.move(b, "archive", "grouped=true&archived=false", true)
	e.wantTitles("archived=false", "A")
}

func TestArchivedEventsFollowTheSameRetention(t *testing.T) {
	e := newEnv(t)
	_, key := e.createProject("Uini")
	e.move(e.post(key, map[string]string{"title": "old"}), "archive", "", true)
	if _, err := e.server.DB.Exec(`UPDATE events SET created_at = '2020-01-01T00:00:00.000000000Z'`); err != nil {
		t.Fatal(err)
	}
	e.move(e.post(key, map[string]string{"title": "recent"}), "archive", "", true)
	if n, err := e.server.Events.Prune(t.Context(), 30, time.Now()); err != nil || n != 1 {
		t.Errorf("prune: %d %v", n, err)
	}
	e.wantTitles("archived=true", "recent")
}

func TestArchiveRejectsBadRequests(t *testing.T) {
	e := newEnv(t)
	_, key := e.createProject("Uini")
	_, device := e.pairDevice("phone")
	id := e.post(key, map[string]string{"title": "A", "fingerprint": "a"})
	for _, c := range []struct {
		path, bearer string
		status       int
	}{
		{"evt_nope/archive", "", 404},
		{"evt_nope/unarchive", "", 404},
		{id + "/archive?grouped=true&level=loud", "", 422},
		{id + "/archive?grouped=true&until=yesterday", "", 422},
		{id + "/archive", key, 403},
		{id + "/archive", device, 403},
		{id + "/unarchive", device, 403},
	} {
		if r := e.do("POST", "/api/v1/events/"+c.path, c.bearer, nil); r.status != c.status {
			t.Errorf("%s: %d %s, want %d", c.path, r.status, r.raw, c.status)
		}
	}
	e.wantTitles("archived=true", "")
}

// The log is the only trace of why a dismissed event was never pushed.
func TestArchiveLogsWhatItMoved(t *testing.T) {
	e := newEnv(t)
	_, key := e.createProject("Uini")
	var id string
	for range 3 {
		id = e.post(key, map[string]string{"title": "disk", "fingerprint": "disk"})
	}
	// Two of them are still waiting to be pushed.
	if _, err := e.server.DB.Exec(`UPDATE push_outbox SET ready = 0`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.server.DB.Exec(`DELETE FROM push_outbox WHERE event_id = ?`, id); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	e.server.Log = slog.New(slog.NewTextHandler(&log, nil))
	for _, c := range []struct{ verb, query, want string }{
		{"archive", "grouped=true&archived=false", "msg=event.archived event_id=" + id + " grouped=true events=3 pushes_cancelled=2"},
		{"archive", "grouped=true", "msg=event.archived event_id=" + id + " grouped=true events=0 pushes_cancelled=0"},
		{"unarchive", "", "msg=event.unarchived event_id=" + id + " grouped=false events=1 pushes_cancelled=0"},
		{"unarchive", "grouped=true", "msg=event.unarchived event_id=" + id + " grouped=true events=2 pushes_cancelled=0"},
	} {
		log.Reset()
		e.move(id, c.verb, c.query, c.verb == "archive")
		if !strings.Contains(log.String(), c.want) {
			t.Errorf("%s?%s logged %q, want %q", c.verb, c.query, log.String(), c.want)
		}
	}
}
