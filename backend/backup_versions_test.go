package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func requireBackupVersion(t *testing.T, db *sql.DB, expected int) {
	t.Helper()
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != expected {
		t.Fatalf("user_version: got %d, want %d: %v", version, expected, err)
	}
}

func TestBackupLegacyVersion(t *testing.T) {
	for _, version := range []int{0, 1} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			h, b, mux, cookie, csrf := backupHarness(t)
			if _, err := h.db.Exec(fmt.Sprintf(`PRAGMA user_version=%d`, version)); err != nil {
				t.Fatal(err)
			}
			h.issue("legacy-version-ticket", "CONTROL")
			before := h.raw()
			w := backupRequest(mux, "POST", "/api/backups", `{"requestId":"legacy-manual-copy"}`, cookie, csrf)
			if w.Code != 201 {
				t.Fatalf("manual backup of supported user_version %d: %d %s", version, w.Code, w.Body)
			}
			var item backupInfo
			if err := json.Unmarshal(w.Body.Bytes(), &item); err != nil {
				t.Fatal(err)
			}
			download := backupRequest(mux, "GET", "/api/backups/"+item.ID+"/download", "", cookie, "")
			if download.Code != 200 || !bytes.HasPrefix(download.Body.Bytes(), []byte("SQLite format 3\x00")) {
				t.Fatal(download)
			}
			path := filepath.Join(t.TempDir(), "download.db")
			if err := os.WriteFile(path, download.Body.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			snapshot, err := readonlyBackup(path)
			if err != nil {
				t.Fatal(err)
			}
			defer snapshot.Close()
			requireBackupVersion(t, snapshot, version)
			var count int
			if err = snapshot.QueryRow(`SELECT COUNT(*) FROM jornada_turns`).Scan(&count); err != nil || count != 1 {
				t.Fatal("snapshot lost ticket", count, err)
			}
			requireBackupVersion(t, h.db, version)
			if h.raw() != before {
				t.Fatal("snapshot changed source state/counters")
			}
			entries, err := b.list()
			if err != nil || len(entries) != 1 {
				t.Fatal(entries, err)
			}
		})
	}
}

func TestRestoreLegacyVersion(t *testing.T) {
	h, b, mux, cookie, csrf := backupHarness(t)
	if _, err := h.db.Exec(`PRAGMA user_version=1`); err != nil {
		t.Fatal(err)
	}
	h.issue("legacy-saved", "CONTROL")
	saved := h.raw()
	w := backupRequest(mux, "POST", "/api/backups", `{"requestId":"restore-version-one"}`, cookie, csrf)
	if w.Code != 201 {
		t.Fatalf("legacy restore fixture snapshot: %d %s", w.Code, w.Body)
	}
	var item backupInfo
	if err := json.Unmarshal(w.Body.Bytes(), &item); err != nil {
		t.Fatal(err)
	}
	sourcePath := filepath.Join(b.root.Name(), item.Filename)
	sourceBefore, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	h.issue("legacy-later", "CONTROL")
	h.db.Close()
	output, err := restoreCLI(t, "-db", h.path, "-backup-dir", b.root.Name(), "-restore-backup", item.ID, "-confirm-restore")
	if err != nil {
		t.Fatalf("restore version 1: %s: %v", output, err)
	}
	if !strings.Contains(string(output), "Restore complete. Sessions revoked.") {
		t.Fatal(string(output))
	}
	h.open()
	requireBackupVersion(t, h.db, 1)
	if h.raw() != saved {
		t.Fatal("restore changed saved state/counters", h.raw(), saved)
	}
	sourceAfter, err := os.ReadFile(sourcePath)
	if err != nil || !bytes.Equal(sourceBefore, sourceAfter) {
		t.Fatal("restore modified source snapshot", err)
	}
	var sessions int
	if err = h.db.QueryRow(`SELECT COUNT(*) FROM staff_sessions`).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatal("restored sessions not revoked", sessions, err)
	}
	entries, err := b.list()
	if err != nil {
		t.Fatal(err)
	}
	recovery := false
	for _, entry := range entries {
		if entry.Kind == "recovery" {
			recovery = true
			db, e := readonlyBackup(filepath.Join(b.root.Name(), entry.Filename))
			if e != nil {
				t.Fatal(e)
			}
			requireBackupVersion(t, db, 1)
			db.Close()
		}
	}
	if !recovery {
		t.Fatal("missing version-1 pre-restore recovery snapshot")
	}
}

func TestBackupFutureVersion(t *testing.T) {
	for _, version := range []int{2, 99} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			h, b, mux, cookie, csrf := backupHarness(t)
			if _, err := h.db.Exec(fmt.Sprintf(`PRAGMA user_version=%d`, version)); err != nil {
				t.Fatal(err)
			}
			h.issue("future-ticket", "CONTROL")
			before := h.raw()
			w := backupRequest(mux, "POST", "/api/backups", `{"requestId":"unsupported-version"}`, cookie, csrf)
			if w.Code != 503 || w.Body.String() != "{\"error\":\"backup unavailable\"}\n" {
				t.Fatal(w)
			}
			requireBackupVersion(t, h.db, version)
			if h.raw() != before {
				t.Fatal("rejection changed source counters")
			}
			entries, err := b.list()
			if err != nil || len(entries) != 0 {
				t.Fatal("published unsupported backup", entries, err)
			}
			id := strings.Repeat("a", 32)
			name := "2026-10-30_manual_" + strings.Repeat("0", 64) + "_" + id + ".db"
			candidatePath := filepath.Join(b.root.Name(), name)
			if _, err = h.db.Exec(`VACUUM INTO ?`, candidatePath); err != nil {
				t.Fatal(err)
			}
			// The target stays supported; only the incompatible candidate keeps the future version.
			if _, err = h.db.Exec(`PRAGMA user_version=1`); err != nil {
				t.Fatal(err)
			}
			h.db.Close()
			original, err := os.ReadFile(h.path)
			if err != nil {
				t.Fatal(err)
			}
			source, err := os.ReadFile(candidatePath)
			if err != nil {
				t.Fatal(err)
			}
			output, err := restoreCLI(t, "-db", h.path, "-backup-dir", b.root.Name(), "-restore-backup", id, "-confirm-restore")
			if err == nil || !strings.Contains(string(output), "restore refused or failed") {
				t.Fatal(string(output), err)
			}
			after, err := os.ReadFile(h.path)
			if err != nil || !bytes.Equal(original, after) {
				t.Fatal("future candidate replaced/modified target bytes", err)
			}
			candidateAfter, err := os.ReadFile(candidatePath)
			if err != nil || !bytes.Equal(source, candidateAfter) {
				t.Fatal("future candidate was rewritten", err)
			}
			h.open()
			requireBackupVersion(t, h.db, 1)
			if h.raw() != before {
				t.Fatal("future restore changed counters/state")
			}
		})
	}
	for name, mutation := range map[string]string{
		"extra-table":    `CREATE TABLE unexpected_extension(value TEXT)`,
		"extra-trigger":  `CREATE TRIGGER unexpected_extension AFTER INSERT ON staff_sessions BEGIN SELECT 1; END`,
		"invalid-domain": `UPDATE jornadas SET last_number=-1`,
	} {
		t.Run("version1-"+name, func(t *testing.T) {
			h, b, mux, cookie, csrf := backupHarness(t)
			if _, err := h.db.Exec(`PRAGMA user_version=1;` + mutation); err != nil {
				t.Fatal(err)
			}
			before := h.raw()
			w := backupRequest(mux, "POST", "/api/backups", `{"requestId":"invalid-version-one"}`, cookie, csrf)
			if w.Code != 503 || w.Body.String() != "{\"error\":\"backup unavailable\"}\n" {
				t.Fatal(w)
			}
			requireBackupVersion(t, h.db, 1)
			if h.raw() != before {
				t.Fatal("invalid schema/domain rejection changed source state")
			}
			entries, err := b.list()
			if err != nil || len(entries) != 0 {
				t.Fatal("published invalid version-1 backup", entries, err)
			}
		})
	}
}
