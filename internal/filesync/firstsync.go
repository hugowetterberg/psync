package filesync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/hugowetterberg/psync/internal/index"
	"github.com/hugowetterberg/psync/internal/scanner"
)

// A parent folder takes part in sync only once this machine has scanned
// it completely. Two trees that existed before they were paired are
// merged by hash: an entry of the peer's that meets a local entry with the
// same content only takes the merged version, and one with other content
// is an ordinary conflict. That needs the local entry to be in the index.
// Before the first scan is done it may not be, and the peer's file would
// be fetched and swapped over an identical local one, or win over a
// different one as a caught local edit, whatever the mtimes say.
//
// So until its first scan is done, a folder is left out of the hello, the
// peers send nothing for it, and nothing is announced for it. When the
// scan completes, the streams whose hello left it out are reopened.

// folderReady reports whether a folder's first scan is done.
func (s *store) folderReady(ctx context.Context, folder int64) (bool, error) {
	var one int

	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM folder_first_scan WHERE folder = ?`, folder).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("read first scan: %w", err)
	}

	return true, nil
}

// markFolderReady records that a folder's first scan is done.
func (s *store) markFolderReady(ctx context.Context, folder int64, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO folder_first_scan(folder, scanned_ns) VALUES (?, ?)
ON CONFLICT(folder) DO NOTHING`, folder, at.UnixNano())
	if err != nil {
		return fmt.Errorf("record first scan: %w", err)
	}

	return nil
}

// FolderReady reports whether a parent folder takes part in sync, which it
// does once this machine has scanned it completely. An engine without a
// scanner cannot scan, and syncs every folder.
func (e *Engine) FolderReady(ctx context.Context, folderID string) (bool, error) {
	f, ok, err := e.folder(ctx, folderID)
	if err != nil {
		return false, err
	}

	if !ok {
		return false, fmt.Errorf("parent folder %q: %w", folderID, index.ErrNotFound)
	}

	return e.ready(ctx, f.ID)
}

func (e *Engine) ready(ctx context.Context, folder int64) (bool, error) {
	if e.opts.Scanner == nil {
		return true, nil
	}

	return e.st.folderReady(ctx, folder)
}

// startFirstScans starts the first scan of every parent folder that has
// not had one and is not being scanned already. It runs whenever the
// engine dials, so a folder registered by any means is picked up within
// the dial interval, and at once after Wake.
func (e *Engine) startFirstScans() {
	if e.opts.Scanner == nil {
		return
	}

	folders, err := e.ix.Folders(e.ctx)
	if err != nil {
		if e.ctx.Err() == nil {
			e.log.Warn("list parent folders", "err", err)
		}

		return
	}

	for _, f := range folders {
		ok, err := e.st.folderReady(e.ctx, f.ID)
		if err != nil {
			if e.ctx.Err() == nil {
				e.log.Warn("read first scan", "folder_id", f.FolderID, "err", err)
			}

			return
		}

		if ok {
			continue
		}

		e.mu.Lock()
		running := e.firstScans[f.ID]
		e.firstScans[f.ID] = true
		e.mu.Unlock()

		if running {
			continue
		}

		e.goTracked(func() { e.firstScan(f) })
	}
}

// firstScan indexes a folder completely, without the scanner's rate
// limits but in its I/O class, and then lets it take part in sync.
func (e *Engine) firstScan(f index.Folder) {
	defer func() {
		e.mu.Lock()
		delete(e.firstScans, f.ID)
		e.mu.Unlock()
	}()

	e.log.Info("first scan of a parent folder; it syncs once the scan is done",
		"folder_id", f.FolderID, "path", f.Path)

	start := time.Now()

	if e.opts.BeforeFirstScan != nil {
		e.opts.BeforeFirstScan(f.FolderID)
	}

	// Without the scanner's rate limits: nothing of the folder syncs
	// until the scan is done (see scanner.DefaultFirstScanByteRate).
	res, err := e.opts.Scanner.ScanFolderWith(e.ctx, f, scanner.FolderScan{First: true})
	if err != nil {
		// Tried again at the next dial: a folder that is not
		// prepared, or not mounted, stays out of sync until it is.
		if e.ctx.Err() == nil {
			e.log.Warn("first scan of a parent folder failed",
				"folder_id", f.FolderID, "path", f.Path, "err", err)
		}

		return
	}

	err = e.st.markFolderReady(e.ctx, f.ID, time.Now())
	if err != nil {
		if e.ctx.Err() == nil {
			e.log.Warn("record first scan", "folder_id", f.FolderID, "err", err)
		}

		return
	}

	for _, pr := range res.Errors {
		e.log.Warn("first scan of a parent folder could not scan a project",
			"folder_id", f.FolderID, "project", pr.Path, "err", pr.Err)
	}

	e.log.Info("first scan of a parent folder done; syncing it",
		"folder_id", f.FolderID, "path", f.Path, "projects", len(res.Projects),
		"duration", time.Since(start))

	// A stream whose hello left the folder out never carries it. Open
	// those again, with a hello that has it.
	e.mu.Lock()

	for _, s := range e.sessions {
		if !s.listed(f.FolderID) {
			s.fail(errors.New("a parent folder is ready to sync"))
		}
	}

	e.mu.Unlock()

	e.Notify()
	e.Wake()
}
