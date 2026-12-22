package main

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
)

var errRestore = errors.New("restore refused or failed; original database preserved; check the backup and stop the server")

func safeSidecars(path string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		st, err := os.Lstat(path + suffix)
		if os.IsNotExist(err) {
			continue
		}
		// Empty regular files cannot contain pages from the prior database. A shared
		// memory file is only safe after SQLite has cleanly removed it on shutdown.
		if err != nil || !st.Mode().IsRegular() || st.Size() != 0 {
			return errRestore
		}
	}
	return nil
}

// Called only after the CLI owns the canonical database's OS lock. There is no
// HTTP route. Original contents remain in both a validated recovery snapshot and
// a private, closed-SQLite original file; neither is automatically deleted.
func restoreBackup(ctx context.Context, path, dir, id string) error {
	return restoreBackupWithInstall(ctx, path, dir, id, os.Rename)
}

func restoreBackupWithInstall(ctx context.Context, path, dir, id string, install func(string, string) error) error {
	if !backupIDPattern.MatchString(id) {
		return errRestore
	}
	store, err := newBackupStore(nil, dir)
	if err != nil {
		return errRestore
	}
	defer store.close()
	item, err := store.find(id)
	if err != nil {
		return errRestore
	}
	source, err := store.open(item.name)
	if err != nil {
		return errRestore
	}
	defer source.Close()
	// Validate a private staged copy, never a user-controlled mutable source path.
	stage, err := os.CreateTemp(filepath.Dir(path), ".restore-*.db")
	if err != nil {
		return errRestore
	}
	stagePath := stage.Name()
	defer os.Remove(stagePath)
	if _, err = io.Copy(stage, source); err != nil {
		stage.Close()
		return errRestore
	}
	if err = stage.Sync(); err != nil {
		stage.Close()
		return errRestore
	}
	if err = stage.Close(); err != nil {
		return errRestore
	}
	if validateBackup(ctx, stagePath) != nil {
		return errRestore
	}
	staged, err := sql.Open("sqlite", stagePath)
	if err != nil {
		return errRestore
	}
	_, err = staged.ExecContext(ctx, `DELETE FROM staff_sessions`)
	closeErr := staged.Close()
	if err != nil || closeErr != nil {
		return errRestore
	}
	if validateBackup(ctx, stagePath) != nil {
		return errRestore
	}
	stage, err = os.OpenFile(stagePath, os.O_RDWR, 0600)
	if err != nil {
		return errRestore
	}
	err = stage.Sync()
	closeErr = stage.Close()
	if err != nil || closeErr != nil {
		return errRestore
	}
	if safeSidecars(stagePath) != nil {
		return errRestore
	}
	st, err := os.Lstat(path)
	exists := err == nil
	if err != nil && !os.IsNotExist(err) {
		return errRestore
	}
	if exists {
		if !st.Mode().IsRegular() || safeSidecars(path) != nil {
			return errRestore
		}
		// Reject a rollback journal, including a hot journal, before SQLite can perform
		// recovery writes. WAL is checkpointed through SQLite under exclusive ownership.
		if journal, e := os.Lstat(path + "-journal"); e == nil && (!journal.Mode().IsRegular() || journal.Size() != 0) {
			return errRestore
		} else if e != nil && !os.IsNotExist(e) {
			return errRestore
		}
		current, e := sql.Open("sqlite", path)
		if e != nil {
			return errRestore
		}
		current.SetMaxOpenConns(1)
		recovery, e := newBackupStore(current, dir)
		if e != nil {
			current.Close()
			return errRestore
		}
		recovery.mu.Lock()
		_, e = recovery.create(ctx, "recovery", "")
		recovery.mu.Unlock()
		recovery.close()
		if e != nil {
			current.Close()
			return errRestore
		}
		var busy, logPages, checkpointed int
		e = current.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logPages, &checkpointed)
		closeErr = current.Close()
		if e != nil || busy != 0 || closeErr != nil {
			return errRestore
		}
	}
	if safeSidecars(path) != nil {
		return errRestore
	}
	original := ""
	if exists {
		random, e := backupRandomID()
		if e != nil {
			return errRestore
		}
		original = path + ".before-restore-" + random + ".db"
		if os.Chmod(path, 0600) != nil {
			return errRestore
		}
	}
	// A durable recovery marker is NOT a process lock. Any interrupted install
	// makes every CLI mode fail closed instead of initializing a new empty DB.
	markerPath := path + ".restore-pending"
	marker, err := os.OpenFile(markerPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errRestore
	}
	_, writeErr := marker.WriteString("Inspect target before restarting. Retained original: " + filepath.Base(original) + "\n")
	syncErr := marker.Sync()
	closeErr = marker.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil || syncDirectory(filepath.Dir(path)) != nil {
		return errRestore
	}
	clearMarker := func() error {
		if syncDirectory(filepath.Dir(path)) != nil {
			return errRestore
		}
		if os.Remove(markerPath) != nil {
			return errRestore
		}
		return syncDirectory(filepath.Dir(path))
	}
	// Two-phase replacement also works on Windows without renaming over an open
	// or existing destination. A failed second rename rolls the original back.
	if exists && os.Rename(path, original) != nil {
		_ = clearMarker()
		return errRestore
	}
	if err = install(stagePath, path); err != nil {
		if original != "" {
			if rollbackErr := os.Rename(original, path); rollbackErr != nil {
				return errors.New("restore replacement and rollback failed; original remains in the private before-restore file; do not start the server")
			}
		}
		_ = clearMarker()
		return errRestore
	}
	if clearMarker() != nil {
		return errors.New("restore installed but final sync failed; original retained; inspect locally before starting")
	}
	return nil
}
