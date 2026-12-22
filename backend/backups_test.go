package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func backupHarness(t *testing.T) (*apiHarness, *backupStore, *http.ServeMux, *http.Cookie, string) {
	t.Helper()
	h := newAPI(t)
	s, err := newSecurity(h.db, []string{"http://localhost:5173"}, false)
	if err != nil {
		t.Fatal(err)
	}
	p, err := newPrinter(h.db, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := newBackupStore(h.db, filepath.Join(t.TempDir(), "backups"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.close)
	b.now = func() time.Time { return h.now }
	token, csrf := randomToken(), randomToken()
	if _, err = h.db.Exec(`INSERT INTO staff_sessions VALUES(?,?,?)`, tokenHash(token), csrf, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	return h, b, secureMux(h.db, p, s, b), &http.Cookie{Name: staffCookie, Value: token}, csrf
}
func backupRequest(mux http.Handler, method, path, body string, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if cookie != nil {
		r.AddCookie(cookie)
	}
	r.Header.Set("Origin", "http://localhost:5173")
	r.Header.Set("X-CSRF-Token", csrf)
	r.Header.Set("X-Print-Token", "not-a-staff-capability")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}
func TestBackupAuthenticationBoundary(t *testing.T) {
	h, _, mux, cookie, csrf := backupHarness(t)
	before := h.raw()
	for _, path := range []string{"/api/backups", "/api/backups/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/download"} {
		w := backupRequest(mux, "GET", path, "", nil, "")
		if w.Code != 401 || w.Body.String() != "{\"error\":\"authentication required\"}\n" {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	w := backupRequest(mux, "POST", "/api/backups", `{"requestId":"copy"}`, cookie, "")
	if w.Code != 403 || w.Body.String() != "{\"error\":\"forbidden\"}\n" {
		t.Fatal(w)
	}
	for _, body := range []string{`{}`, `{"requestId":"a","requestId":"b"}`, `{"requestId":"../a"}`, `{"requestId":"a","extra":1}`, `{"requestId":"a"} {}`} {
		w = backupRequest(mux, "POST", "/api/backups", body, cookie, csrf)
		if w.Code != 400 || w.Body.String() != "{\"error\":\"invalid request\"}\n" {
			t.Fatal(w)
		}
	}
	if h.raw() != before {
		t.Fatal("rejection changed queue")
	}
	w = backupRequest(mux, "GET", "/api/backups", "", cookie, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"backups":[]`) {
		t.Fatal(w)
	}
}
func TestBackupSnapshotDailyAndDownload(t *testing.T) {
	h, b, mux, cookie, csrf := backupHarness(t)
	h.issue("first", "CONTROL")
	before := h.raw()
	w := backupRequest(mux, "POST", "/api/backups", `{"requestId":"copy-first"}`, cookie, csrf)
	if w.Code != 201 {
		t.Fatal(w)
	}
	var copy backupInfo
	if json.Unmarshal(w.Body.Bytes(), &copy) != nil || !backupIDPattern.MatchString(copy.ID) || copy.Size <= 0 {
		t.Fatal(w)
	}
	again := backupRequest(mux, "POST", "/api/backups", `{"requestId":"copy-first"}`, cookie, csrf)
	if again.Code != 201 || again.Body.String() != w.Body.String() {
		t.Fatal("manual request not idempotent", again)
	}
	download := backupRequest(mux, "GET", "/api/backups/"+copy.ID+"/download", "", cookie, "")
	if download.Code != 200 || download.Header().Get("Cache-Control") != "no-store" || download.Header().Get("Content-Type") != "application/octet-stream" || download.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(download.Header().Get("Content-Disposition"), "attachment;") || !bytes.HasPrefix(download.Body.Bytes(), []byte("SQLite format 3\x00")) {
		t.Fatal(download)
	}
	downloaded := filepath.Join(t.TempDir(), "download.db")
	if os.WriteFile(downloaded, download.Body.Bytes(), 0600) != nil {
		t.Fatal("write download")
	}
	if err := validateBackup(context.Background(), downloaded); err != nil {
		t.Fatal(err)
	}
	snapshot, err := readonlyBackup(downloaded)
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()
	var count int
	if snapshot.QueryRow(`SELECT COUNT(*) FROM jornada_turns`).Scan(&count) != nil || count != 1 {
		t.Fatal("missing turn")
	}
	b.daily(context.Background())
	b.daily(context.Background())
	items, err := b.list()
	if err != nil || len(items) != 2 {
		t.Fatal(items, err)
	}
	h.now = h.now.Add(2 * time.Minute)
	b.daily(context.Background())
	b.daily(context.Background())
	items, err = b.list()
	if err != nil || len(items) != 3 {
		t.Fatal(items, err)
	}
	reopened, err := newBackupStore(h.db, b.root.Name())
	if err != nil {
		t.Fatal(err)
	}
	reopened.now = b.now
	reopened.daily(context.Background())
	reopened.close()
	items, err = b.list()
	if err != nil || len(items) != 3 {
		t.Fatal("restart duplicated daily copy", items, err)
	}
	if h.raw() != before {
		t.Fatal("backup/midnight changed queue")
	}
	turn := h.issue("after-midnight", "CONTROL")
	if turn.Number != 2 {
		t.Fatal(turn)
	}
	// PRESERVE: public display and existing staff reads remain available.
	if w = backupRequest(mux, "GET", "/api/display", "", nil, ""); w.Code != 200 {
		t.Fatal(w)
	}
	if w = backupRequest(mux, "GET", "/api/state", "", cookie, ""); w.Code != 200 {
		t.Fatal(w)
	}
}
func TestBackupConcurrentManualAndDaily(t *testing.T) {
	h, b, mux, cookie, csrf := backupHarness(t)
	h.issue("retain", "CONTROL")
	before := h.raw()
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := backupRequest(mux, "POST", "/api/backups", `{"requestId":"concurrent-copy"}`, cookie, csrf)
			if w.Code != 201 {
				t.Errorf("manual backup: %d %s", w.Code, w.Body)
			}
		}()
	}
	wg.Add(1)
	go func() { defer wg.Done(); b.daily(context.Background()) }()
	wg.Wait()
	items, err := b.list()
	if err != nil || len(items) != 2 {
		t.Fatal("manual/daily not serialized or deduplicated", items, err)
	}
	if h.raw() != before {
		t.Fatal("concurrent backups changed queue")
	}
}

func TestBackupConcurrentIssuanceAndUnsafeEntries(t *testing.T) {
	h, b, mux, cookie, _ := backupHarness(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			w := backupRequest(mux, "POST", "/api/turns", fmt.Sprintf(`{"requestId":"race-%d","type":"CONTROL"}`, i), nil, "")
			if w.Code != 201 {
				t.Errorf("issue: %d %s", w.Code, w.Body)
			}
		}(i)
	}
	b.daily(context.Background())
	wg.Wait()
	items, err := b.list()
	if err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	if err = validateBackup(context.Background(), filepath.Join(b.root.Name(), items[0].name)); err != nil {
		t.Fatal(err)
	}
	if h.state().Issued != 8 {
		t.Fatal("lost issuance")
	}
	outside := filepath.Join(t.TempDir(), "private.db")
	if err = os.WriteFile(outside, []byte("not for download"), 0600); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("b", 32)
	name := "2026-10-30_manual_" + strings.Repeat("a", 64) + "_" + id + ".db"
	if err = os.Symlink(outside, filepath.Join(b.root.Name(), name)); err != nil {
		t.Log("symlink unavailable:", err)
	} else {
		w := backupRequest(mux, "GET", "/api/backups/"+id+"/download", "", cookie, "")
		if w.Code != 404 {
			t.Fatal(w)
		}
	}
	before := h.raw()
	for _, path := range []string{"/api/backups/not-an-id/download", "/api/backups/" + strings.Repeat("c", 32) + "/download?path=other"} {
		w := backupRequest(mux, "GET", path, "", cookie, "")
		if w.Code != 400 {
			t.Fatal(w)
		}
	}
	if h.raw() != before {
		t.Fatal("unsafe input changed state")
	}
}

// Execute the public CLI in a fresh test process, without building a binary or
// touching backend/data. The test executable calls the same run() used by main.
func TestRestoreCLIProcess(t *testing.T) {
	if os.Getenv("CONSULTORIO_RESTORE_TEST_CHILD") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Args = append([]string{os.Args[0]}, os.Args[i+1:]...)
			break
		}
	}
	// Testing already parsed its flags; use an isolated FlagSet through the helper.
	if err := runRestoreTestCLI(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}
func restoreCLI(t *testing.T, args ...string) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestRestoreCLIProcess$", "--"}, args...)...)
	command.Env = append(os.Environ(), "CONSULTORIO_RESTORE_TEST_CHILD=1")
	return command.CombinedOutput()
}
func TestRestoreRejectsAndRecoversThroughCLI(t *testing.T) {
	h, b, _, _, _ := backupHarness(t)
	h.issue("saved", "CONTROL")
	before := h.raw()
	b.mu.Lock()
	copy, err := b.create(context.Background(), "manual", "restore-source")
	b.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	h.issue("later", "CONTROL")
	h.db.Close()
	original, err := os.ReadFile(h.path)
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-db", h.path, "-backup-dir", b.root.Name(), "-restore-backup", copy.ID, "-confirm-restore"}
	// A held server-mode ownership lock must stop the CLI before replacing bytes.
	_, release, err := acquireDatabase(h.path)
	if err != nil {
		t.Fatal(err)
	}
	output, err := restoreCLI(t, args...)
	release()
	if err == nil || !strings.Contains(string(output), "database is in use") {
		t.Fatal(string(output), err)
	}
	after, _ := os.ReadFile(h.path)
	if !bytes.Equal(original, after) {
		t.Fatal("locked restore changed database")
	}
	// Corrupt managed candidate is rejected without changing target or credentials.
	corruptID := strings.Repeat("d", 32)
	corruptName := "2026-10-30_manual_" + strings.Repeat("e", 64) + "_" + corruptID + ".db"
	if err = os.WriteFile(filepath.Join(b.root.Name(), corruptName), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	badArgs := append([]string{}, args...)
	badArgs[len(badArgs)-2] = corruptID
	if output, err = restoreCLI(t, badArgs...); err == nil {
		t.Fatal(string(output))
	}
	after, _ = os.ReadFile(h.path)
	if !bytes.Equal(original, after) {
		t.Fatal("corrupt candidate changed database")
	}
	if output, err = restoreCLI(t, args...); err != nil {
		t.Fatal(string(output), err)
	}
	h.open()
	if h.raw() != before {
		t.Fatal("did not restore saved queue", h.raw(), before)
	}
	var sessions int
	if h.db.QueryRow(`SELECT COUNT(*) FROM staff_sessions`).Scan(&sessions) != nil || sessions != 0 {
		t.Fatal("sessions resurrected")
	}
	items, err := b.list()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range items {
		if item.Kind == "recovery" {
			found = true
		}
	}
	if !found {
		t.Fatal("missing pre-restore snapshot")
	}
	if turn := h.issue("new-after-restore", "CONTROL"); turn.Number != 2 {
		t.Fatal(turn)
	}
}

func TestRestoreRefusesLiveServerAndUnconfirmedCLI(t *testing.T) {
	h, b, _, _, _ := backupHarness(t)
	h.issue("live-saved", "CONTROL")
	b.mu.Lock()
	copy, err := b.create(context.Background(), "manual", "live-copy")
	b.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	h.db.Close()
	for _, args := range [][]string{
		{"-db", h.path, "-restore-backup", copy.ID},
		{"-db", h.path, "-confirm-restore"},
	} {
		if output, err := restoreCLI(t, args...); err == nil || !strings.Contains(string(output), "restore requires") {
			t.Fatal(string(output), err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRestoreCLIProcess$", "--", "-db", h.path, "-backup-dir", b.root.Name(), "-addr", "127.0.0.1:0")
	command.Env = append(os.Environ(), "CONSULTORIO_RESTORE_TEST_CHILD=1")
	pipe, err := command.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = command.Wait() }()
	scanner := bufio.NewScanner(pipe)
	ready := false
	for scanner.Scan() {
		if strings.Contains(scanner.Text(), "Listening on") {
			ready = true
			break
		}
	}
	if !ready {
		t.Fatal("isolated server did not become ready", scanner.Err())
	}
	original, err := os.ReadFile(h.path)
	if err != nil {
		t.Fatal(err)
	}
	output, err := restoreCLI(t, "-db", h.path, "-backup-dir", b.root.Name(), "-restore-backup", copy.ID, "-confirm-restore")
	if err == nil || !strings.Contains(string(output), "database is in use") {
		t.Fatal(string(output), err)
	}
	after, _ := os.ReadFile(h.path)
	if !bytes.Equal(original, after) {
		t.Fatal("live-server rejection changed database bytes")
	}
}

func TestRestoreInterruptedInstallFailsClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.db")
	if err := os.WriteFile(path+".restore-pending", []byte("interrupted isolated test"), 0600); err != nil {
		t.Fatal(err)
	}
	output, err := restoreCLI(t, "-db", path, "-set-staff-password")
	if err == nil || !strings.Contains(string(output), "unfinished restore") {
		t.Fatal(string(output), err)
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("startup created an empty database after interrupted restore", err)
	}
}

func runRestoreTestCLI() error {
	flag.CommandLine = flag.NewFlagSet("restore-test", flag.ContinueOnError)
	return run()
}
