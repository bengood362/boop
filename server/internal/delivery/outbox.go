package delivery

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/chrisgreg/boop/server/internal/events"
	"github.com/chrisgreg/boop/server/internal/ids"
	"github.com/chrisgreg/boop/server/internal/projects"
)

const (
	// giveUpAfter bounds retries; a day-old alert is history, not news. It
	// matches how long push services hold an alert for an offline phone.
	giveUpAfter = 24 * time.Hour
	// maxIdle caps how long the worker sleeps. Timers stop while a laptop is
	// asleep, so it re-checks the clock at least this often.
	maxIdle = time.Minute
)

// backoff is the wait after each failed attempt; the last value repeats.
var backoff = []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}

func retryDelay(attempts int) time.Duration {
	return backoff[min(attempts, len(backoff))-1]
}

// Enqueue releases an event stored with events.CreateQueued for delivery.
func (d *Dispatcher) Enqueue(ctx context.Context, eventID string) {
	if _, err := d.db.ExecContext(ctx, `UPDATE push_outbox SET ready = 1 WHERE event_id = ?`, eventID); err != nil {
		// The row is still there, so the next start picks it up.
		d.log.Error("push.enqueue_failed", "event_id", eventID, "error", err.Error())
		return
	}
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// Cancel drops an event from the queue without pushing it.
func (d *Dispatcher) Cancel(ctx context.Context, eventID string) {
	if _, err := d.db.ExecContext(ctx, `DELETE FROM push_outbox WHERE event_id = ?`, eventID); err != nil {
		d.log.Error("push.cancel_failed", "event_id", eventID, "error", err.Error())
	}
}

// Undecided lists events that were stored but neither enqueued nor cancelled,
// because the server stopped in between.
func (d *Dispatcher) Undecided(ctx context.Context) ([]string, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT event_id FROM push_outbox WHERE ready = 0 ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// Start runs the background worker until ctx is cancelled.
func (d *Dispatcher) Start(ctx context.Context) {
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		// A restart is a good moment to try everything again.
		if _, err := d.db.ExecContext(ctx, `UPDATE push_outbox SET next_attempt_at = ? WHERE ready = 1 AND next_attempt_at > ?`, ids.Now(), ids.Now()); err != nil {
			d.log.Error("push.queue_failed", "error", err.Error())
		}
		for ctx.Err() == nil {
			wait := d.runDue(ctx)
			select {
			case <-ctx.Done():
			case <-d.wake:
			case <-time.After(wait):
			}
		}
	}()
}

// runDue delivers everything that is due and returns how long to wait for more.
func (d *Dispatcher) runDue(ctx context.Context) time.Duration {
	for ctx.Err() == nil {
		var id, next string
		var attempts int
		err := d.db.QueryRowContext(ctx, `SELECT event_id, attempts, next_attempt_at FROM push_outbox
			WHERE ready = 1 ORDER BY next_attempt_at, created_at LIMIT 1`).Scan(&id, &attempts, &next)
		if errors.Is(err, sql.ErrNoRows) {
			clear(d.unrecorded) // dismissed or deleted events leave the queue without an attempt
			return maxIdle
		}
		if err != nil {
			if ctx.Err() == nil {
				d.log.Error("push.queue_failed", "error", err.Error())
			}
			return backoff[0]
		}
		if due, err := ids.Parse(next); err == nil {
			if wait := time.Until(due); wait > 0 {
				return min(wait, maxIdle)
			}
		}
		// Not ctx: an attempt that has begun is finished and recorded, which is
		// what prevents a duplicate after the restart.
		if err := d.attempt(context.Background(), id, attempts+1); err != nil {
			d.log.Error("push.queue_failed", "event_id", id, "error", err.Error())
			return backoff[0]
		}
	}
	return 0
}

// attempt pushes one queued event to the targets that still need it, then
// removes it from the queue or schedules the next try.
func (d *Dispatcher) attempt(ctx context.Context, id string, attempts int) error {
	e, err := d.events.Get(ctx, id)
	if errors.Is(err, events.ErrNotFound) {
		return nil // deleted meanwhile; the queue row went with it
	}
	if err != nil {
		return err
	}
	// Dismissing an event deletes its queue row, so look at the row rather than
	// the event: it may have been put back in the inbox since.
	var queued bool
	if err := d.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM push_outbox WHERE event_id = ?)`, id).Scan(&queued); err != nil || !queued {
		return err
	}
	p, err := d.projects.Get(ctx, e.ProjectID)
	if errors.Is(err, projects.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	created, err := ids.Parse(e.CreatedAt)
	if err != nil {
		return err
	}
	deadline := created.Add(giveUpAfter)
	retry := false
	if e.Silenced {
		// nothing to send
	} else if time.Now().After(deadline) {
		d.log.Warn("push.abandoned", "event_id", id, "attempts", attempts-1)
	} else {
		done, err := d.finished(ctx, id)
		if err != nil {
			return err
		}
		var sent []Delivery
		sent, retry = d.deliver(ctx, e, p, func(targetID, addedAt string) bool {
			// A phone added after the event should not get old alerts.
			return !done[targetID] && addedAt <= e.CreatedAt
		})
		for _, r := range sent {
			if r.Status == StatusSent {
				if d.unrecorded[id] == nil {
					d.unrecorded[id] = map[string]bool{}
				}
				d.unrecorded[id][r.DeviceID] = true
			}
		}
	}
	if !retry {
		if _, err = d.db.ExecContext(ctx, `DELETE FROM push_outbox WHERE event_id = ?`, id); err == nil {
			delete(d.unrecorded, id)
		}
		return err
	}
	next := time.Now().Add(retryDelay(attempts))
	res, err := d.db.ExecContext(ctx, `UPDATE push_outbox SET attempts = ?, next_attempt_at = ? WHERE event_id = ?`, attempts, ids.Format(next), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 { // none when the event was dismissed during the attempt
		d.log.Warn("push.retry_scheduled", "event_id", id, "attempts", attempts, "next_attempt_at", ids.Format(next))
	}
	return nil
}

// finished returns the targets that already have this event.
func (d *Dispatcher) finished(ctx context.Context, eventID string) (map[string]bool, error) {
	all, err := d.ForEvent(ctx, eventID)
	if err != nil {
		return nil, err
	}
	done := map[string]bool{}
	for target := range d.unrecorded[eventID] {
		done[target] = true
	}
	for _, r := range all {
		if r.Status != StatusFailed {
			done[r.DeviceID] = true
		}
	}
	return done, nil
}
