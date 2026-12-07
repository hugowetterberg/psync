package filesync

import (
	"context"
	"fmt"
	"time"

	peerv1 "github.com/hugowetterberg/psync/internal/gen/psync/peer/v1"
)

// The time to reconcile is how long a change takes to be in place on the
// other machine: from when the machine that made it noticed it, its
// entry's index time, to when the other machine acknowledged having
// applied it, both on the clock of the machine that made it. That machine
// times its own changes ('out'), and reports the times to the peer, which
// keeps them as how long its peers' changes take to reach it ('in'). A
// sample stands for the changes one acknowledgement covered in one
// project, with their mean. A range of more than reconcileMaxRange
// changes acknowledged at once, as after a first scan, says nothing about
// how quickly changes reconcile and is left out, and so is a change that
// waited longer than reconcileWindow for a peer that was away.
const (
	reconcileWindow   = time.Hour
	reconcileMaxRange = 2000
)

type reconcileSample struct {
	at      time.Time
	project int64
	peer    string
	in      bool
	changes int64
	latency time.Duration
}

// noteReconciled times the changes of a project the session's peer
// acknowledged, between the sequence numbers it had acknowledged before
// and now, and tells the peer.
func (s *session) noteReconciled(ref projectRef, from, to int64) error {
	e := s.e

	if to <= from || to-from > reconcileMaxRange {
		return nil
	}

	now := time.Now()

	var n, sum int64

	// Only changes made here: what this machine applied from a peer is
	// announced on too, to the others, and is that peer's to time.
	err := e.opts.DB.QueryRowContext(s.ctx, `
SELECT count(*), coalesce(sum(? - x.indexed_ns), 0)
FROM entry x
JOIN entry_version v ON v.project = x.project AND v.path = x.path
WHERE x.project = ? AND x.seq > ? AND x.seq <= ? AND x.indexed_ns >= ? AND x.indexed_ns <= ?
  AND v.modified_by = ?`,
		now.UnixNano(), ref.Project.ID, from, to,
		now.Add(-reconcileWindow).UnixNano(), now.UnixNano(), e.self).Scan(&n, &sum)
	if err != nil {
		return fmt.Errorf("time acknowledged changes: %w", err)
	}

	if n == 0 {
		return nil
	}

	mean := time.Duration(sum / n)

	e.xfers.note(reconcileSample{
		at: now, project: ref.Project.ID, peer: s.peer, changes: n, latency: mean,
	})

	// Best effort: a report that does not fit the queue is dropped rather
	// than hold up the stream.
	select {
	case s.out <- &peerv1.SyncMessage{Message: &peerv1.SyncMessage_ReconcileReport{
		ReconcileReport: &peerv1.ReconcileReport{
			FolderId: ref.Folder.FolderID, Project: ref.Project.Name,
			Changes: n, MeanLatencyNs: mean.Nanoseconds(), AtNs: now.UnixNano(),
		},
	}}:
	default:
	}

	return nil
}

// onReconcileReport keeps what a peer reports of how long its changes
// took to reach this machine.
func (s *session) onReconcileReport(r *peerv1.ReconcileReport) error {
	ref, ok, err := s.e.lookup(s.ctx, r.GetFolderId(), r.GetProject())
	if err != nil || !ok || r.GetChanges() <= 0 || r.GetMeanLatencyNs() < 0 {
		return err
	}

	// On the peer's clock; one that runs ahead is not let place a sample
	// in this machine's future.
	at := time.Unix(0, r.GetAtNs())
	if now := time.Now(); at.After(now) {
		at = now
	}

	s.e.xfers.note(reconcileSample{
		at: at, project: ref.Project.ID, peer: s.peer, in: true, changes: r.GetChanges(),
		latency: time.Duration(r.GetMeanLatencyNs()),
	})

	return nil
}

// ReconcileStats is the time to reconcile: smoothed over the last minute,
// and per minute over the last hour for a sparkline.
type ReconcileStats struct {
	// Current is the mean over the last minute, and Samples how many it
	// is taken from; with none, Current is zero.
	Current time.Duration
	Samples int
	// Minutes are the means of the last 60 minutes, the current one last,
	// -1 for a minute without samples.
	Minutes []time.Duration
	// Last is when the latest sample of the hour was taken.
	Last time.Time
}

// Reconcile works out the time to reconcile in a parent folder or a
// project, or everywhere, one way or both; the query's times are not
// used. Means are weighted by the changes each sample stands for.
func (e *Engine) Reconcile(ctx context.Context, q ActivityQuery) (ReconcileStats, error) {
	const minutes = 60

	now := time.Now()
	end := now.Truncate(time.Minute).Add(time.Minute)

	q.From, q.To = end.Add(-minutes*time.Minute), end

	where, args := q.where()

	out := ReconcileStats{Minutes: make([]time.Duration, minutes)}
	for i := range out.Minutes {
		out.Minutes[i] = -1
	}

	//nolint:gosec // the conditions are fixed strings; the values are bound
	rows, err := e.opts.DB.QueryContext(ctx, `
SELECT (t.at_ns - ?) / ?, sum(t.latency_ns * t.changes), sum(t.changes), max(t.at_ns),
       sum(CASE WHEN t.at_ns >= ? THEN t.latency_ns * t.changes ELSE 0 END),
       sum(CASE WHEN t.at_ns >= ? THEN t.changes ELSE 0 END)
FROM reconcile_sample t INDEXED BY reconcile_sample_at
JOIN project p ON p.id = t.project
JOIN parent_folder f ON f.id = p.folder
WHERE `+where+`
GROUP BY 1`, append([]any{
		q.From.UnixNano(), time.Minute.Nanoseconds(),
		now.Add(-time.Minute).UnixNano(), now.Add(-time.Minute).UnixNano(),
	}, args...)...)
	if err != nil {
		return out, fmt.Errorf("sum reconcile samples: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var recent int64

	for rows.Next() {
		var i, sum, n, last, recentSum, recentN int64

		err := rows.Scan(&i, &sum, &n, &last, &recentSum, &recentN)
		if err != nil {
			return out, fmt.Errorf("read reconcile samples: %w", err)
		}

		if i >= 0 && i < minutes && n > 0 {
			out.Minutes[i] = time.Duration(sum / n)
		}

		if t := time.Unix(0, last); t.After(out.Last) {
			out.Last = t
		}

		recent += recentSum
		out.Samples += int(recentN)
	}

	err = rows.Err()
	if err != nil {
		return out, fmt.Errorf("read reconcile samples: %w", err)
	}

	if out.Samples > 0 {
		out.Current = time.Duration(recent / int64(out.Samples))
	}

	return out, nil
}
