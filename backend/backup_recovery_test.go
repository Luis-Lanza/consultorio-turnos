package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBackupFailureIsVisibleAndRetriesWithoutReset(t *testing.T) {
	h, b, mux, cookie, _ := backupHarness(t)
	h.issue("waiting", "CONTROL")
	before := h.raw()
	if _, err := h.db.Exec(`PRAGMA user_version=9`); err != nil {
		t.Fatal(err)
	}
	b.daily(context.Background())
	w := backupRequest(mux, "GET", "/api/backups", "", cookie, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "No se pudo crear la copia") || !strings.Contains(w.Body.String(), `"backups":[]`) {
		t.Fatal(w)
	}
	if h.raw() != before {
		t.Fatal("failed backup reset queue")
	}
	if _, err := h.db.Exec(`PRAGMA user_version=0`); err != nil {
		t.Fatal(err)
	}
	b.daily(context.Background())
	w = backupRequest(mux, "GET", "/api/backups", "", cookie, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"failure":""`) || strings.Contains(w.Body.String(), "pending") {
		t.Fatal(w)
	}
	if h.raw() != before {
		t.Fatal("retry reset queue")
	}
	entries, err := os.ReadDir(b.root.Name())
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
}

func TestRestoreHistoryStatesAndNoPrintReplay(t *testing.T) {
	h, b, mux, cookie, csrf := backupHarness(t)
	old := h.issue("closed-ticket", "CONTROL")
	h.okAction("next", "call-closed", old.RequestID)
	h.okAction("finish", "finish-closed", old.RequestID)
	h.okAction("close", "close-old", "")
	saved := h.issue("saved-new-jornada", "CONSULTA NUEVA")
	if old.Number != 1 || saved.Number != 1 || old.Date != saved.Date || old.JornadaID == saved.JornadaID {
		t.Fatal("fixture must preserve duplicate same-date numbers")
	}
	h.okAction("next", "call-saved", saved.RequestID)
	h.okAction("absent", "absent-saved", saved.RequestID)
	h.issue("waiting-saved", "CONTROL")
	w := backupRequest(mux, "POST", "/api/print", `{"turnId":"saved-new-jornada","requestId":"print-saved"}`, cookie, csrf)
	if w.Code != 200 {
		t.Fatal(w)
	}
	printBefore := backupRequest(mux, "GET", "/api/print?turnId=saved-new-jornada", "", cookie, "").Body.String()
	before, history := h.raw(), h.history(old.JornadaID)
	b.mu.Lock()
	copy, err := b.create(context.Background(), "manual", "history-copy")
	b.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	h.okAction("reinstate", "later-reinstate", saved.RequestID)
	h.issue("later", "CONTROL")
	h.db.Close()
	if out, err := restoreCLI(t, "-db", h.path, "-backup-dir", b.root.Name(), "-restore-backup", copy.ID, "-confirm-restore"); err != nil {
		t.Fatal(string(out), err)
	}
	h.open()
	if h.raw() != before {
		t.Fatal("state/history changed")
	}
	restored := h.history(old.JornadaID)
	if restored.Issued != history.Issued || restored.Finished != history.Finished || restored.ClosedAt != history.ClosedAt || len(restored.Turns) != 1 || restored.Turns[0] != history.Turns[0] {
		t.Fatal(restored, history)
	}
	// Public session boundary proves restored sessions cannot be reused.
	s, err := newSecurity(h.db, []string{"http://localhost:5173"}, false)
	if err != nil {
		t.Fatal(err)
	}
	p, err := newPrinter(h.db, "")
	if err != nil {
		t.Fatal(err)
	}
	restoredMux := secureMux(h.db, p, s, b)
	w = backupRequest(restoredMux, "GET", "/api/state", "", cookie, "")
	if w.Code != 401 {
		t.Fatal("restored session was resurrected", w)
	}
	// Reauthenticate a fixture session, then inspect print status without requesting
	// any new attempt. Initialization and restoration must not replay old attempts.
	if _, err = h.db.Exec(`INSERT INTO staff_sessions VALUES(?,?,?)`, tokenHash(cookie.Value), csrf, 4102444800); err != nil {
		t.Fatal(err)
	}
	printAfter := backupRequest(restoredMux, "GET", "/api/print?turnId=saved-new-jornada", "", cookie, "")
	if printAfter.Code != 200 || printAfter.Body.String() != printBefore {
		t.Fatal("print attempts changed/replayed", printAfter)
	}
}

func TestRestoreRollbackWrongSchemaAndSidecarRefusal(t *testing.T) {
	h, b, _, _, _ := backupHarness(t)
	h.issue("original", "CONTROL")
	b.mu.Lock()
	copy, err := b.create(context.Background(), "manual", "rollback")
	b.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	h.issue("retain-me", "CONTROL")
	h.db.Close()
	original, err := os.ReadFile(h.path)
	if err != nil {
		t.Fatal(err)
	}
	_, unlock, err := acquireDatabase(h.path)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err = restoreBackupWithInstall(context.Background(), h.path, b.root.Name(), copy.ID, func(string, string) error { return errors.New("injected replacement failure") }); err == nil {
		t.Fatal("replacement should fail")
	}
	after, _ := os.ReadFile(h.path)
	if !bytes.Equal(after, original) {
		t.Fatal("rollback lost original bytes")
	}
	if err = os.WriteFile(h.path+"-wal", []byte("unsafe stale pages"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = restoreBackup(context.Background(), h.path, b.root.Name(), copy.ID); err == nil {
		t.Fatal("unsafe sidecars accepted")
	}
	after, _ = os.ReadFile(h.path)
	if !bytes.Equal(after, original) {
		t.Fatal("sidecar rejection changed bytes")
	}
	sidecar, _ := os.ReadFile(h.path + "-wal")
	if string(sidecar) != "unsafe stale pages" {
		t.Fatal("sidecar modified")
	}
	// A syntactically valid SQLite file with the wrong schema is never accepted.
	wrongID := strings.Repeat("f", 32)
	wrongName := "2026-10-30_manual_" + strings.Repeat("0", 64) + "_" + wrongID + ".db"
	wrongPath := filepath.Join(b.root.Name(), wrongName)
	wrong, err := readonlyBackup(filepath.Join(b.root.Name(), copy.name))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = wrong.Exec(`VACUUM INTO ?`, wrongPath); err != nil {
		wrong.Close()
		t.Fatal(err)
	}
	wrong.Close()
	// Read/write only this isolated candidate, never the original target.
	candidate, err := sql.Open("sqlite", wrongPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = candidate.Exec(`PRAGMA user_version=99`); err != nil {
		t.Fatal(err)
	}
	candidate.Close()
	if err = restoreBackup(context.Background(), h.path, b.root.Name(), wrongID); err == nil {
		t.Fatal("wrong version accepted")
	}
	after, _ = os.ReadFile(h.path)
	if !bytes.Equal(after, original) {
		t.Fatal("wrong-schema rejection changed bytes")
	}
}

func TestRestoreCanonicalOwnership(t *testing.T) {
	h, _, _, _, _ := backupHarness(t)
	_, release, err := acquireDatabase(h.path)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, unlock, err := acquireDatabase(filepath.Join(filepath.Dir(h.path), ".", filepath.Base(h.path))); err == nil {
		unlock()
		t.Fatal("dot alias bypassed lock")
	}
	alias := filepath.Join(t.TempDir(), "alias.db")
	if err = os.Symlink(h.path, alias); err != nil {
		t.Log("symlink unavailable:", err)
	} else if _, unlock, err := acquireDatabase(alias); err == nil {
		unlock()
		t.Fatal("symlink alias bypassed lock")
	}
	hard := filepath.Join(t.TempDir(), "hard.db")
	if err = os.Link(h.path, hard); err != nil {
		t.Log("hard link unavailable:", err)
	} else if _, unlock, err := acquireDatabase(hard); err == nil {
		unlock()
		t.Fatal("hard link alias accepted")
	}
}
