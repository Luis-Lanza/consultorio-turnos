package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var backupIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
var backupNamePattern = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})_(daily|manual|recovery)_([a-f0-9]{64})_([a-f0-9]{32})\.db$`)
var errBackup = errors.New("backup unavailable")

type backupInfo struct {
	Filename  string `json:"filename"`
	ID        string `json:"id"`
	Date      string `json:"date"`
	CreatedAt string `json:"createdAt"`
	Size      int64  `json:"size"`
	Kind      string `json:"kind"`
	name      string
	request   string
}
type backupStore struct {
	db      *sql.DB
	root    *os.Root
	mu      sync.Mutex
	now     func() time.Time
	failure string
}

func newBackupStore(db *sql.DB, dir string) (*backupStore, error) {
	// SQLite snapshot validation uses a file URI; keep its path absolute even
	// when the operator uses the default relative backup directory.
	var err error
	dir, err = filepath.Abs(dir)
	if err != nil {
		return nil, errBackup
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, errBackup
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return nil, errBackup
	}
	if err = os.Chmod(dir, 0700); err != nil {
		return nil, errBackup
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errBackup
	}
	return &backupStore{db: db, root: root, now: time.Now}, nil
}
func (b *backupStore) close() { _ = b.root.Close() }
func backupRandomID() (string, error) {
	var data [16]byte
	if _, err := rand.Read(data[:]); err != nil {
		return "", errBackup
	}
	return hex.EncodeToString(data[:]), nil
}
func backupDigest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Files are never accepted from a supplied path. Root pins the private directory
// and prevents traversal even if a local entry is replaced while it is opened.
func (b *backupStore) open(name string) (*os.File, error) {
	st, err := b.root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() {
		return nil, errBackup
	}
	f, err := b.root.Open(name)
	if err != nil {
		return nil, errBackup
	}
	actual, err := f.Stat()
	if err != nil || !actual.Mode().IsRegular() || !os.SameFile(st, actual) {
		f.Close()
		return nil, errBackup
	}
	return f, nil
}
func (b *backupStore) list() ([]backupInfo, error) {
	dir, err := b.root.Open(".")
	if err != nil {
		return nil, errBackup
	}
	entries, err := dir.ReadDir(-1)
	dir.Close()
	if err != nil {
		return nil, errBackup
	}
	items := []backupInfo{}
	for _, entry := range entries {
		m := backupNamePattern.FindStringSubmatch(entry.Name())
		if m == nil {
			continue
		}
		date, err := time.Parse("2006-01-02", m[1])
		if err != nil || date.Format("2006-01-02") != m[1] {
			continue
		}
		f, err := b.open(entry.Name())
		if err != nil {
			continue
		}
		st, err := f.Stat()
		f.Close()
		if err != nil {
			continue
		}
		items = append(items, backupInfo{Filename: entry.Name(), ID: m[4], Date: m[1], CreatedAt: st.ModTime().Format(time.RFC3339Nano), Size: st.Size(), Kind: m[2], name: entry.Name(), request: m[3]})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt > items[j].CreatedAt })
	return items, nil
}
func (b *backupStore) find(id string) (backupInfo, error) {
	if !backupIDPattern.MatchString(id) {
		return backupInfo{}, errBackup
	}
	items, err := b.list()
	if err != nil {
		return backupInfo{}, err
	}
	for _, item := range items {
		if item.ID == id {
			return item, nil
		}
	}
	return backupInfo{}, errBackup
}

func readonlyBackup(path string) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	q := url.Values{"mode": {"ro"}, "immutable": {"1"}}
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, errBackup
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// No migration or initialization ever runs against a candidate. Versions 0 and 1
// are supported because jornada migration preserves legacy user_version values;
// both must still match the exact current schema and all domain invariants.
func validateBackup(ctx context.Context, path string) error {
	db, err := readonlyBackup(path)
	if err != nil {
		return errBackup
	}
	defer db.Close()
	var integrity string
	if db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity) != nil || integrity != "ok" {
		return errBackup
	}
	var version int
	if db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version) != nil || (version != 0 && version != 1) {
		return errBackup
	}
	reference, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return errBackup
	}
	defer reference.Close()
	reference.SetMaxOpenConns(1)
	if initTurns(reference) != nil {
		return errBackup
	}
	if _, err = newSecurity(reference, []string{"http://localhost"}, false); err != nil {
		return errBackup
	}
	if _, err = newPrinter(reference, ""); err != nil {
		return errBackup
	}
	schema := func(d *sql.DB) (string, error) {
		rows, e := d.QueryContext(ctx, `SELECT type,name,tbl_name,COALESCE(sql,'') FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY type,name`)
		if e != nil {
			return "", e
		}
		defer rows.Close()
		var out strings.Builder
		for rows.Next() {
			var a, c, f, g string
			if e = rows.Scan(&a, &c, &f, &g); e != nil {
				return "", e
			}
			fmt.Fprintf(&out, "%q|%q|%q|%q\n", a, c, f, g)
		}
		return out.String(), rows.Err()
	}
	actual, err := schema(db)
	if err != nil {
		return errBackup
	}
	expected, err := schema(reference)
	if err != nil || actual != expected {
		return errBackup
	}
	checks := []string{
		`SELECT COUNT(*)!=1 FROM jornadas WHERE closed_at IS NULL`,
		`SELECT COUNT(*)!=1 FROM jornada_migrations WHERE name='legacy-v1'`,
		`SELECT COUNT(*) FROM jornada_turns t LEFT JOIN jornadas j ON j.id=t.jornada_id WHERE j.id IS NULL OR t.number<1 OR t.number>j.last_number OR t.position<1 OR (j.closed_at IS NOT NULL AND t.state IN ('waiting','active'))`,
		`SELECT COUNT(*) FROM jornadas WHERE last_number<0`,
		`SELECT COUNT(*) FROM jornada_events e LEFT JOIN jornadas j ON j.id=e.jornada_id WHERE j.id IS NULL OR e.action NOT IN ('issued','next','recall','finish','absent','reinstate','close')`,
		`SELECT COUNT(*) FROM print_attempts WHERE status NOT IN ('disabled','failed','unknown','sent') OR kind NOT IN ('original','reprint')`,
		`SELECT COUNT(*)!=1 FROM auth_settings WHERE key='print_secret' AND length(value)=32`,
	}
	for _, query := range checks {
		var n int
		if db.QueryRowContext(ctx, query).Scan(&n) != nil || n != 0 {
			return errBackup
		}
	}
	rows, err := db.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return errBackup
	}
	defer rows.Close()
	if rows.Next() || rows.Err() != nil {
		return errBackup
	}
	return nil
}

// The caller holds b.mu, never a queue transaction. VACUUM INTO obtains a
// consistent SQLite snapshot while normal connections may keep serving work.
func (b *backupStore) create(ctx context.Context, kind, request string) (info backupInfo, err error) {
	defer func() {
		if err != nil {
			b.failure = "No se pudo crear la copia. Se volverá a intentar automáticamente."
		} else {
			b.failure = ""
		}
	}()
	items, err := b.list()
	if err != nil {
		return info, errBackup
	}
	date := b.now().Format("2006-01-02")
	for _, item := range items {
		if kind == "daily" && item.Kind == "daily" && item.Date == date || kind == "manual" && item.Kind == "manual" && item.request == backupDigest(request) {
			return item, nil
		}
	}
	id, err := backupRandomID()
	if err != nil {
		return info, errBackup
	}
	temp := ".pending-" + id
	// SQLite requires a nonexistent destination. A private rooted directory and a
	// fresh random name avoid predictable temp-file clobbering.
	target := filepath.Join(b.root.Name(), temp)
	if _, err = b.root.Lstat(temp); !os.IsNotExist(err) {
		return info, errBackup
	}
	defer b.root.Remove(temp)
	if _, err = b.db.ExecContext(ctx, `VACUUM INTO ?`, target); err != nil {
		return info, errBackup
	}
	if err = b.root.Chmod(temp, 0600); err != nil {
		return info, errBackup
	}
	if err = validateBackup(ctx, target); err != nil {
		return info, errBackup
	}
	f, err := b.open(temp)
	if err != nil {
		return info, errBackup
	}
	err = f.Sync()
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return info, errBackup
	}
	name := date + "_" + kind + "_" + backupDigest(request) + "_" + id + ".db"
	if err = b.root.Rename(temp, name); err != nil {
		return info, errBackup
	}
	if err = syncDirectory(b.root.Name()); err != nil {
		return info, errBackup
	}
	return b.find(id)
}
func (b *backupStore) daily(ctx context.Context) {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, _ = b.create(ctx, "daily", "")
}
func (b *backupStore) schedule(ctx context.Context) {
	// Catch-up immediately, then bounded retries/date checks; never spin on error.
	b.daily(ctx)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.daily(ctx)
		}
	}
}

func decodeBackupRequest(w http.ResponseWriter, r *http.Request) (string, bool) {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return "", false
	}
	if !d.More() {
		return "", false
	}
	key, err := d.Token()
	if err != nil || key != "requestId" {
		return "", false
	}
	var id string
	if d.Decode(&id) != nil || !requestIDPattern.MatchString(id) || d.More() {
		return "", false
	}
	token, err = d.Token()
	var extra any
	return id, err == nil && token == json.Delim('}') && d.Decode(&extra) == io.EOF
}
func (b *backupStore) handler(w http.ResponseWriter, r *http.Request) {
	if b == nil {
		securityError(w, 503, "backup unavailable")
		return
	}
	if r.URL.RawQuery != "" {
		securityError(w, 400, "invalid request")
		return
	}
	if r.URL.Path == "/api/backups" {
		if r.Method != "GET" && r.Method != "POST" {
			w.Header().Set("Allow", "GET, POST")
			securityError(w, 405, "method not allowed")
			return
		}
		var id string
		if r.Method == "POST" {
			var ok bool
			id, ok = decodeBackupRequest(w, r)
			if !ok {
				securityError(w, 400, "invalid request")
				return
			}
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if r.Method == "POST" {
			item, err := b.create(r.Context(), "manual", id)
			if err != nil {
				securityError(w, 503, "backup unavailable")
				return
			}
			securityJSON(w, 201, item)
			return
		}
		items, err := b.list()
		if err != nil {
			securityError(w, 503, "backup unavailable")
			return
		}
		var last *backupInfo
		if len(items) > 0 {
			last = &items[0]
		}
		securityJSON(w, 200, map[string]any{"backups": items, "lastSuccessful": last, "failure": b.failure, "today": b.now().Format("2006-01-02")})
		return
	}
	if r.Method != "GET" {
		w.Header().Set("Allow", "GET")
		securityError(w, 405, "method not allowed")
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/backups/"), "/")
	if len(parts) != 2 || parts[1] != "download" || !backupIDPattern.MatchString(parts[0]) {
		securityError(w, 400, "invalid request")
		return
	}
	b.mu.Lock()
	item, err := b.find(parts[0])
	b.mu.Unlock()
	if err != nil {
		securityError(w, 404, "backup not found")
		return
	}
	f, err := b.open(item.name)
	if err != nil {
		securityError(w, 404, "backup not found")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, item.Filename))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "", time.Time{}, f)
}
