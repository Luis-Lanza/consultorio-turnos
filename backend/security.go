package main

import (
	"bufio"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const staffCookie = "staff_session"
const passwordIterations = 600000

type loginBucket struct {
	start time.Time
	count int
}
type security struct {
	db      *sql.DB
	origins map[string]bool
	secure  bool
	secret  []byte
	now     func() time.Time
	mu      sync.Mutex
	buckets map[string]loginBucket
	global  loginBucket
	active  int
}

func securityJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}
func securityError(w http.ResponseWriter, code int, message string) {
	securityJSON(w, code, map[string]string{"error": message})
}
func newSecurity(db *sql.DB, origins []string, secure bool) (*security, error) {
	s := &security{db: db, origins: map[string]bool{}, secure: secure, now: time.Now, buckets: map[string]loginBucket{}}
	for _, origin := range origins {
		u, e := url.Parse(origin)
		if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("invalid staff origin")
		}
		s.origins[origin] = true
	}
	_, e := db.Exec(`CREATE TABLE IF NOT EXISTS auth_settings(key TEXT PRIMARY KEY,value BLOB NOT NULL); CREATE TABLE IF NOT EXISTS staff_sessions(token_hash TEXT PRIMARY KEY,csrf TEXT NOT NULL,expires INTEGER NOT NULL);`)
	if e != nil {
		return nil, e
	}
	secret := make([]byte, 32)
	if _, e = rand.Read(secret); e != nil {
		return nil, e
	}
	if _, e = db.Exec(`INSERT INTO auth_settings(key,value) VALUES('print_secret',?) ON CONFLICT DO NOTHING`, secret); e != nil {
		return nil, e
	}
	e = db.QueryRow(`SELECT value FROM auth_settings WHERE key='print_secret'`).Scan(&s.secret)
	return s, e
}
func (s *security) setPassword(password string) error {
	if len(password) < 12 || len(password) > 128 {
		return errors.New("password must be 12–128 bytes")
	}
	salt := make([]byte, 16)
	if _, e := rand.Read(salt); e != nil {
		return e
	}
	key, e := pbkdf2.Key(sha256.New, password, salt, passwordIterations, 32)
	if e != nil {
		return e
	}
	value := hex.EncodeToString(salt) + ":" + hex.EncodeToString(key)
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.Exec(`INSERT INTO auth_settings(key,value) VALUES('password',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, value); e != nil {
		return e
	}
	if _, e = tx.Exec(`DELETE FROM staff_sessions`); e != nil {
		return e
	}
	return tx.Commit()
}

// Passwords are read only from bounded stdin, never flags, environment or files.
// Standard input is portable; warn explicitly because this fallback echoes on terminals.
func configureStaffPassword(s *security, in io.Reader, out io.Writer) error {
	fmt.Fprintln(out, "WARNING: terminal input is visible (echo enabled). Use a private terminal; do not record it.")
	reader := bufio.NewReaderSize(in, 256)
	read := func() (string, error) {
		line, e := reader.ReadSlice('\n')
		if e != nil && !(e == io.EOF && len(line) > 0) {
			return "", errors.New("invalid password input")
		}
		line = []byte(strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r"))
		if len(line) < 12 || len(line) > 128 {
			return "", errors.New("password must be 12–128 bytes")
		}
		return string(line), nil
	}
	fmt.Fprint(out, "Password: ")
	a, e := read()
	if e != nil {
		return e
	}
	fmt.Fprint(out, "Repeat password: ")
	b, e := read()
	if e != nil {
		return e
	}
	if a != b {
		return errors.New("passwords do not match")
	}
	return s.setPassword(a)
}
func (s *security) origin(r *http.Request) bool {
	return len(r.Header.Values("Origin")) == 1 && s.origins[r.Header.Get("Origin")]
}
func randomToken() string {
	b := make([]byte, 32)
	if _, e := rand.Read(b); e != nil {
		panic("secure randomness unavailable")
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
func tokenHash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}
func (s *security) session(r *http.Request) (string, string, bool) {
	c, e := r.Cookie(staffCookie)
	if e != nil || len(c.Value) > 128 {
		return "", "", false
	}
	var csrf string
	e = s.db.QueryRowContext(r.Context(), `SELECT csrf FROM staff_sessions WHERE token_hash=? AND expires>?`, tokenHash(c.Value), s.now().Unix()).Scan(&csrf)
	return tokenHash(c.Value), csrf, e == nil
}
func (s *security) mutation(r *http.Request, csrf string) bool {
	return s.origin(r) && csrf != "" && hmac.Equal([]byte(csrf), []byte(r.Header.Get("X-CSRF-Token")))
}
func (s *security) protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, csrf, ok := s.session(r)
		if !ok {
			securityError(w, 401, "authentication required")
			return
		}
		if r.Method != "GET" && !s.mutation(r, csrf) {
			securityError(w, 403, "forbidden")
			return
		}
		next.ServeHTTP(w, r)
	})
}
func (s *security) permit(r *http.Request) bool {
	ip, _, e := net.SplitHostPort(r.RemoteAddr)
	if e != nil {
		ip = r.RemoteAddr
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, b := range s.buckets {
		if now.Sub(b.start) >= time.Minute {
			delete(s.buckets, k)
		}
	}
	if now.Sub(s.global.start) >= time.Minute {
		s.global = loginBucket{start: now}
	}
	b, exists := s.buckets[ip]
	if !exists {
		if len(s.buckets) >= 1024 {
			return false
		}
		b = loginBucket{start: now}
	}
	if b.count >= 5 || s.global.count >= 30 || s.active >= 2 {
		return false
	}
	b.count++
	s.buckets[ip] = b
	s.global.count++
	s.active++
	return true
}
func (s *security) release() { s.mu.Lock(); s.active--; s.mu.Unlock() }
func strictLogin(w http.ResponseWriter, r *http.Request) (map[string]string, bool) {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	t, e := d.Token()
	if e != nil || t != json.Delim('{') {
		return nil, false
	}
	m := map[string]string{}
	for d.More() {
		k, e := d.Token()
		name, ok := k.(string)
		if e != nil || !ok || (name != "username" && name != "password") {
			return nil, false
		}
		if _, ok = m[name]; ok {
			return nil, false
		}
		value, e := d.Token()
		text, ok := value.(string)
		if e != nil || !ok {
			return nil, false
		}
		m[name] = text
	}
	t, e = d.Token()
	var extra any
	return m, e == nil && t == json.Delim('}') && d.Decode(&extra) == io.EOF && len(m) == 2 && len(m["password"]) >= 1 && len(m["password"]) <= 128 && len(m["username"]) <= 80
}
func (s *security) auth(w http.ResponseWriter, r *http.Request) {
	method := "POST"
	if r.URL.Path == "/api/auth/session" {
		method = "GET"
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		securityError(w, 405, "method not allowed")
		return
	}
	if r.URL.RawQuery != "" {
		securityError(w, 400, "invalid request")
		return
	}
	if r.URL.Path == "/api/auth/session" {
		body, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 1))
		if e != nil || len(body) != 0 {
			securityError(w, 400, "invalid request")
			return
		}
		_, csrf, ok := s.session(r)
		if !ok {
			securityError(w, 401, "authentication required")
			return
		}
		securityJSON(w, 200, map[string]string{"username": "personal", "csrfToken": csrf})
		return
	}
	if !s.origin(r) {
		securityError(w, 403, "forbidden")
		return
	}
	if r.URL.Path == "/api/auth/logout" {
		hash, csrf, ok := s.session(r)
		if !ok {
			securityError(w, 401, "authentication required")
			return
		}
		if !s.mutation(r, csrf) {
			securityError(w, 403, "forbidden")
			return
		}
		b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 1))
		if e != nil || len(b) != 0 {
			securityError(w, 400, "invalid request")
			return
		}
		if _, e = s.db.Exec(`DELETE FROM staff_sessions WHERE token_hash=?`, hash); e != nil {
			securityError(w, 503, "service unavailable")
			return
		}
		http.SetCookie(w, &http.Cookie{Name: staffCookie, Value: "", Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: s.secure, MaxAge: -1})
		securityJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	if r.Header.Get("X-Staff-Request") != "1" {
		securityError(w, 403, "forbidden")
		return
	}
	fields, ok := strictLogin(w, r)
	if !ok {
		securityError(w, 400, "invalid request")
		return
	}
	if !s.permit(r) {
		w.Header().Set("Retry-After", "60")
		securityError(w, 429, "too many attempts")
		return
	}
	defer s.release()
	var stored string
	e := s.db.QueryRow(`SELECT value FROM auth_settings WHERE key='password'`).Scan(&stored)
	if e == sql.ErrNoRows {
		securityError(w, 503, "setup_required")
		return
	}
	if e != nil {
		securityError(w, 503, "service unavailable")
		return
	}
	parts := strings.Split(stored, ":")
	if len(parts) != 2 {
		securityError(w, 503, "service unavailable")
		return
	}
	salt, e := hex.DecodeString(parts[0])
	expected, e2 := hex.DecodeString(parts[1])
	if e != nil || e2 != nil {
		securityError(w, 503, "service unavailable")
		return
	}
	derived, e := pbkdf2.Key(sha256.New, fields["password"], salt, passwordIterations, 32)
	if e != nil || subtle.ConstantTimeCompare(derived, expected) != 1 || fields["username"] != "personal" {
		securityError(w, 401, "invalid credentials")
		return
	}
	token, csrf := randomToken(), randomToken()
	expires := s.now().Add(8 * time.Hour)
	tx, e := s.db.Begin()
	if e != nil {
		securityError(w, 503, "service unavailable")
		return
	}
	defer tx.Rollback()
	// Recheck the password generation under the writer lock: a concurrent local
	// password change must not allow a previously verified password to create a session.
	if _, e = tx.Exec(`DELETE FROM staff_sessions WHERE expires<=?`, s.now().Unix()); e != nil {
		securityError(w, 503, "service unavailable")
		return
	}
	if c, err := r.Cookie(staffCookie); err == nil {
		if _, e = tx.Exec(`DELETE FROM staff_sessions WHERE token_hash=?`, tokenHash(c.Value)); e != nil {
			securityError(w, 503, "service unavailable")
			return
		}
	}
	result, e := tx.Exec(`INSERT INTO staff_sessions(token_hash,csrf,expires) SELECT ?,?,? WHERE EXISTS(SELECT 1 FROM auth_settings WHERE key='password' AND value=?)`, tokenHash(token), csrf, expires.Unix(), stored)
	if e != nil {
		securityError(w, 503, "service unavailable")
		return
	}
	n, e := result.RowsAffected()
	if e != nil || n != 1 {
		securityError(w, 401, "invalid credentials")
		return
	}
	if tx.Commit() != nil {
		securityError(w, 503, "service unavailable")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: staffCookie, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: s.secure, MaxAge: 28800, Expires: expires})
	securityJSON(w, 200, map[string]string{"username": "personal", "csrfToken": csrf})
}
func (s *security) printToken(id string) string {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte("ticket-print-v1:" + id))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
func (s *security) authorizePrint(w http.ResponseWriter, r *http.Request, id string) bool {
	token := r.Header.Get("X-Print-Token")
	if token != "" && hmac.Equal([]byte(token), []byte(s.printToken(id))) {
		return true
	}
	_, csrf, ok := s.session(r)
	if !ok {
		securityError(w, 401, "authentication required")
		return false
	}
	if r.Method == "POST" && !s.mutation(r, csrf) {
		securityError(w, 403, "forbidden")
		return false
	}
	return true
}

// An explicit projection, never serialization of private Turn/QueueState.
type displayTurn struct {
	Number    int    `json:"number"`
	Type      string `json:"type"`
	JornadaID int64  `json:"jornadaId"`
	Event     int64  `json:"event,omitempty"`
}

func displayHandler(db *sql.DB) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			w.Header().Set("Allow", "GET")
			securityError(w, 405, "method not allowed")
			return
		}
		tx, e := db.BeginTx(r.Context(), nil)
		if e != nil {
			securityError(w, 503, "service unavailable")
			return
		}
		defer tx.Rollback()
		state, e := loadState(tx)
		if e != nil {
			securityError(w, 503, "service unavailable")
			return
		}
		var active *displayTurn
		if state.Active != nil {
			active = &displayTurn{Number: state.Active.Number, Type: state.Active.Type, JornadaID: state.Active.JornadaID}
		}
		recent := []displayTurn{}
		for _, call := range state.Recent {
			recent = append(recent, displayTurn{Number: call.Number, Type: call.Type, JornadaID: call.JornadaID, Event: call.Event})
		}
		securityJSON(w, 200, map[string]any{"jornadaId": state.JornadaID, "active": active, "recent": recent})
	})
}
func secureMux(db *sql.DB, p *printer, s *security, stores ...*backupStore) *http.ServeMux {
	mux := http.NewServeMux()
	var backups *backupStore
	if len(stores) > 0 {
		backups = stores[0]
	}
	mux.Handle("/api/backups", s.protect(http.HandlerFunc(backups.handler)))
	mux.Handle("/api/backups/", s.protect(http.HandlerFunc(backups.handler)))
	for _, path := range []string{"/api/auth/login", "/api/auth/session", "/api/auth/logout"} {
		mux.HandleFunc(path, s.auth)
	}
	turns := turnsHandler(db, time.Now, p)
	protectedTurns := s.protect(turns)
	mux.HandleFunc("/api/turns", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			turnsHandlerWithSecurity(db, time.Now, p, s).ServeHTTP(w, r)
		} else {
			protectedTurns.ServeHTTP(w, r)
		}
	})
	for _, path := range []string{"/api/state", "/api/actions", "/api/jornadas"} {
		mux.Handle(path, s.protect(lifecycleHandler(db, time.Now)))
	}
	if p != nil {
		mux.Handle("/api/print", p.handler(s))
	}
	// Authenticate every report method through the existing session boundary;
	// dispatch the original method afterward so read-only reports return 405
	// without requiring mutation credentials for an operation they never perform.
	mux.HandleFunc("/api/reports", func(w http.ResponseWriter, r *http.Request) {
		check := r.Clone(r.Context())
		check.Method = http.MethodGet
		s.protect(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			reportsHandler(db).ServeHTTP(w, r)
		})).ServeHTTP(w, check)
	})
	mux.Handle("/api/display", displayHandler(db))
	mux.Handle("/api/health", healthHandler(db.PingContext))
	return mux
}
