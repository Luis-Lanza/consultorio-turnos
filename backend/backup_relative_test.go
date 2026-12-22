package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBackupRelativeDirectory(t *testing.T) {
	h, _, _, cookie, csrf := backupHarness(t)
	dir, err := os.MkdirTemp(".", "backup-relative-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	b, err := newBackupStore(h.db, filepath.Join(dir, "copies"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.close)
	s, err := newSecurity(h.db, []string{"http://localhost:5173"}, false)
	if err != nil {
		t.Fatal(err)
	}
	p, err := newPrinter(h.db, "")
	if err != nil {
		t.Fatal(err)
	}
	mux := secureMux(h.db, p, s, b)
	before := h.raw()
	w := backupRequest(mux, "POST", "/api/backups", `{"requestId":"relative-copy"}`, cookie, csrf)
	if w.Code != http.StatusCreated {
		t.Fatalf("relative backup: status=%d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"kind":"manual"`) {
		t.Fatal(w.Body.String())
	}
	if h.raw() != before {
		t.Fatal("backup changed queue")
	}
}
