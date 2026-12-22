package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSecurityBoundary(t *testing.T) {
	h := newAPI(t)
	s, err := newSecurity(h.db, []string{"http://localhost:5173"}, false)
	if err != nil {
		t.Fatal(err)
	}
	p, err := newPrinter(h.db, "")
	if err != nil {
		t.Fatal(err)
	}
	mux := secureMux(h.db, p, s)
	request := func(method, path, body string, cookie *http.Cookie, csrf, origin, capability string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:1234"
		if cookie != nil {
			r.AddCookie(cookie)
		}
		r.Header.Set("Origin", origin)
		r.Header.Set("X-Staff-Request", "1")
		r.Header.Set("X-CSRF-Token", csrf)
		r.Header.Set("X-Print-Token", capability)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	origin := "http://localhost:5173"
	for _, path := range []string{"/api/state", "/api/turns", "/api/jornadas?id=1", "/api/reports?from=2026-10-30&to=2026-10-31"} {
		if w := request("GET", path, "", nil, "", "", ""); w.Code != 401 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if w := request("POST", "/api/auth/login", `{"username":"personal","password":"long-password-123"}`, nil, "", origin, ""); w.Code != 503 || !strings.Contains(w.Body.String(), "setup_required") {
		t.Fatal(w)
	}
	if err = s.setPassword("long-password-123"); err != nil {
		t.Fatal(err)
	}
	login := func() *httptest.ResponseRecorder {
		return request("POST", "/api/auth/login", `{"username":"personal","password":"long-password-123"}`, nil, "", origin, "")
	}
	for _, o := range []string{"", "http://evil.test"} {
		if w := request("POST", "/api/auth/login", `{"username":"personal","password":"long-password-123"}`, nil, "", o, ""); w.Code != 403 {
			t.Fatal(w)
		}
	}
	w := login()
	if w.Code != 200 {
		t.Fatal(w)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal(w)
	}
	cookie := cookies[0]
	if len(cookie.Value) < 43 {
		t.Fatal("session has less than 256 bits")
	}
	var storedPassword, storedSession string
	if err = h.db.QueryRow(`SELECT value FROM auth_settings WHERE key='password'`).Scan(&storedPassword); err != nil {
		t.Fatal(err)
	}
	if err = h.db.QueryRow(`SELECT token_hash FROM staff_sessions`).Scan(&storedSession); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(storedPassword, "long-password-123") || storedSession == cookie.Value || len(storedSession) != 64 {
		t.Fatal("plaintext credential persisted")
	}
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" || cookie.Secure || cookie.MaxAge != 28800 {
		t.Fatal(cookie)
	}
	var session struct {
		CSRF string `json:"csrfToken"`
	}
	if json.Unmarshal(w.Body.Bytes(), &session) != nil || session.CSRF == "" {
		t.Fatal(w)
	}
	if w = request("GET", "/api/state", "", cookie, "", "", ""); w.Code != 200 {
		t.Fatal(w)
	}
	for _, path := range []string{"/api/turns", "/api/jornadas?id=1", "/api/health"} {
		if w = request("GET", path, "", cookie, "", "", ""); w.Code != 200 {
			t.Fatal("existing read behavior", w)
		}
	}
	before := h.raw()
	for _, pair := range [][2]string{{"", origin}, {session.CSRF, ""}, {session.CSRF, "http://evil.test"}} {
		if w = request("POST", "/api/actions", `{}`, cookie, pair[0], pair[1], ""); w.Code != 403 {
			t.Fatal(w)
		}
	}
	if h.raw() != before {
		t.Fatal("rejection changed state")
	}
	w = request("POST", "/api/turns", `{"type":"CONTROL","requestId":"patient-secret"}`, nil, "", "", "")
	if w.Code != 201 {
		t.Fatal(w)
	}
	var turn struct {
		PrintToken string `json:"printToken"`
	}
	json.Unmarshal(w.Body.Bytes(), &turn)
	if turn.PrintToken == "" {
		t.Fatal(w)
	}
	issuedBody := w.Body.String()
	reportURL := "/api/reports?from=2026-10-30&to=2026-10-31"
	beforeReport := h.raw()
	for _, method := range []string{"GET", "POST"} {
		if w = request(method, reportURL, "", nil, "", "", turn.PrintToken); w.Code != 401 || w.Body.String() != "{\"error\":\"authentication required\"}\n" {
			t.Fatal("print capability authorized reports", w)
		}
	}
	if w = request("POST", reportURL, "", cookie, "", "", ""); w.Code != 405 || w.Header().Get("Allow") != "GET" || w.Body.String() != "{\"error\":\"method not allowed\"}\n" {
		t.Fatal(w)
	}
	if w = request("GET", reportURL, "", cookie, "", "", ""); w.Code != 200 || strings.Contains(w.Body.String(), "printToken") || strings.Contains(w.Body.String(), "csrf") || strings.Contains(w.Body.String(), "patient-secret") {
		t.Fatal(w)
	}
	if h.raw() != beforeReport {
		t.Fatal("report boundary changed state")
	}
	retry := request("POST", "/api/turns", `{"type":"CONTROL","requestId":"patient-secret"}`, nil, "", "", "")
	if retry.Body.String() != issuedBody {
		t.Fatal("unstable issuance")
	}
	for _, token := range []string{"", "wrong"} {
		if w = request("POST", "/api/print", `{"turnId":"patient-secret","requestId":"copy"}`, nil, "", "", token); w.Code != 401 {
			t.Fatal(w)
		}
	}
	statusBefore := request("GET", "/api/print?turnId=patient-secret", "", nil, "", "", turn.PrintToken)
	if statusBefore.Code != 200 || strings.Contains(statusBefore.Body.String(), `"kind":"reprint"`) {
		t.Fatal("unauthorized print attempt changed status", statusBefore)
	}
	if w = request("POST", "/api/print", `{"turnId":"patient-secret","requestId":"copy"}`, nil, "", "", turn.PrintToken); w.Code != 200 {
		t.Fatal(w)
	}
	if w = request("POST", "/api/print", `{"turnId":"another","requestId":"copy2"}`, nil, "", "", turn.PrintToken); w.Code != 401 {
		t.Fatal(w)
	}
	beforePrint := request("GET", "/api/print?turnId=patient-secret", "", nil, "", "", turn.PrintToken).Body.String()
	if w = request("POST", "/api/print", `{"turnId":"patient-secret","requestId":"staff-copy"}`, cookie, "", origin, ""); w.Code != 403 {
		t.Fatal(w)
	}
	if after := request("GET", "/api/print?turnId=patient-secret", "", nil, "", "", turn.PrintToken).Body.String(); after != beforePrint {
		t.Fatal("rejected staff print changed attempts")
	}
	if w = request("POST", "/api/print", `{"turnId":"patient-secret","requestId":"staff-copy"}`, cookie, session.CSRF, origin, ""); w.Code != 200 {
		t.Fatal(w)
	}
	current := h.state()
	body := fmt.Sprintf(`{"action":"next","requestId":"staff-call","turnId":"patient-secret","jornadaId":%d,"revision":%d}`, current.JornadaID, current.Revision)
	if w = request("POST", "/api/actions", body, cookie, session.CSRF, origin, ""); w.Code != 200 {
		t.Fatal(w)
	}
	if w = request("POST", "/api/actions", body, cookie, session.CSRF, origin, ""); w.Code != 200 {
		t.Fatal("action retry regression", w)
	}
	w = request("GET", "/api/display", "", nil, "", "", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "patient-secret") || strings.Contains(w.Body.String(), "queue") || strings.Contains(w.Body.String(), "issued") {
		t.Fatal(w)
	}
	var display map[string]json.RawMessage
	json.Unmarshal(w.Body.Bytes(), &display)
	if len(display) != 3 || !strings.Contains(string(display["active"]), `"number":1`) || !strings.Contains(string(display["recent"]), `"event":`) {
		t.Fatal(w)
	}
	for _, private := range []string{"requestId", "date", "emittedAt", "printToken", "csrf", "absents", "revision", "finished"} {
		if strings.Contains(w.Body.String(), private) {
			t.Fatal("private display field", private, w)
		}
	}
	s2, err := newSecurity(h.db, []string{origin}, false)
	if err != nil {
		t.Fatal(err)
	}
	mux = secureMux(h.db, p, s2)
	if w = request("GET", "/api/auth/session", "", cookie, "", "", ""); w.Code != 200 {
		t.Fatal("session did not survive restart", w)
	}
	if w = request("POST", "/api/auth/logout", "", cookie, session.CSRF, origin, ""); w.Code != 200 {
		t.Fatal(w)
	}
	if w = request("GET", "/api/state", "", cookie, "", "", ""); w.Code != 401 {
		t.Fatal(w)
	}
	if w = request("GET", "/api/print?turnId=patient-secret", "", nil, "", "", turn.PrintToken); w.Code != 200 {
		t.Fatal("capability did not survive restart", w)
	}
	w = login()
	cookie = w.Result().Cookies()[0]
	if err = s2.setPassword("different-password-123"); err != nil {
		t.Fatal(err)
	}
	if w = request("GET", "/api/state", "", cookie, "", "", ""); w.Code != 401 {
		t.Fatal(w)
	}
}

func TestSecurityValidation(t *testing.T) {
	h := newAPI(t)
	s, e := newSecurity(h.db, []string{"http://localhost:5173"}, true)
	if e != nil {
		t.Fatal(e)
	}
	var out bytes.Buffer
	for _, input := range []string{"short\nshort\n", strings.Repeat("a", 129) + "\n" + strings.Repeat("a", 129) + "\n", "long-password-123\ndifferent-password\n"} {
		if configureStaffPassword(s, strings.NewReader(input), &out) == nil {
			t.Fatal("invalid password accepted")
		}
	}
	if e = configureStaffPassword(s, strings.NewReader("long-password-123\nlong-password-123\n"), &out); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(out.String(), "long-password-123") {
		t.Fatal("password written to output")
	}
	mux := secureMux(h.db, nil, s)
	req := func(method, path, body, origin, header string, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.RemoteAddr = "192.0.2.1:22"
		r.Header.Set("Origin", origin)
		r.Header.Set("X-Staff-Request", header)
		r.Header.Set("X-CSRF-Token", csrf)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	origin := "http://localhost:5173"
	for _, body := range []string{`{}`, `null`, `[]`, `{"username":"personal","password":"x","password":"y"}`, `{"username":"personal","password":"x","extra":"y"}`, `{"username":null,"password":"x"}`, `{"username":"personal","password":"x"} {}`, strings.Repeat(" ", 1025)} {
		w := req("POST", "/api/auth/login", body, origin, "1", nil, "")
		if w.Code != 400 || w.Body.String() != "{\"error\":\"invalid request\"}\n" {
			t.Fatal(w)
		}
	}
	if w := req("POST", "/api/auth/login", `{"username":"personal","password":"long-password-123"}`, origin, "", nil, ""); w.Code != 403 {
		t.Fatal(w)
	}
	for _, path := range []string{"/api/auth/login", "/api/auth/logout", "/api/auth/session"} {
		method := "GET"
		allow := "POST"
		if strings.HasSuffix(path, "session") {
			method = "POST"
			allow = "GET"
		}
		w := req(method, path, "", origin, "1", nil, "")
		if w.Code != 405 || w.Header().Get("Allow") != allow {
			t.Fatal(w)
		}
	}
	w := req("POST", "/api/auth/login", `{"username":"personal","password":"long-password-123"}`, origin, "1", nil, "")
	if w.Code != 200 {
		t.Fatal(w)
	}
	cookie := w.Result().Cookies()[0]
	if !cookie.Secure {
		t.Fatal("HTTPS cookie flag ignored")
	}
	var session struct {
		CSRF string `json:"csrfToken"`
	}
	json.Unmarshal(w.Body.Bytes(), &session)
	for _, body := range []string{"{}", "x"} {
		if w = req("POST", "/api/auth/logout", body, origin, "1", cookie, session.CSRF); w.Code != 400 {
			t.Fatal(w)
		}
	}
	for _, o := range []string{"", "http://evil.test"} {
		if w = req("POST", "/api/auth/logout", "", o, "1", cookie, session.CSRF); w.Code != 403 {
			t.Fatal(w)
		}
	}
	if w = req("POST", "/api/auth/logout", "", origin, "1", cookie, ""); w.Code != 403 {
		t.Fatal(w)
	}
	if w = req("GET", "/api/auth/session?extra=1", "", origin, "1", cookie, ""); w.Code != 400 {
		t.Fatal(w)
	}
	oldCookie := cookie
	w = req("POST", "/api/auth/login", `{"username":"personal","password":"long-password-123"}`, origin, "1", oldCookie, "")
	if w.Code != 200 {
		t.Fatal(w)
	}
	cookie = w.Result().Cookies()[0]
	json.Unmarshal(w.Body.Bytes(), &session)
	if cookie.Value == oldCookie.Value {
		t.Fatal("login did not rotate token")
	}
	if w = req("GET", "/api/auth/session", "", "", "", oldCookie, ""); w.Code != 401 {
		t.Fatal("rotated token remains usable", w)
	}
	if w = req("GET", "/api/auth/session", "x", "", "", cookie, ""); w.Code != 400 {
		t.Fatal(w)
	}
	before := h.raw()
	s.now = func() time.Time { return time.Now().Add(9 * time.Hour) }
	if w = req("GET", "/api/auth/session", "", "", "", cookie, ""); w.Code != 401 {
		t.Fatal("expired session accepted", w)
	}
	if w = req("POST", "/api/actions", `{}`, origin, "1", cookie, session.CSRF); w.Code != 401 {
		t.Fatal(w)
	}
	if h.raw() != before {
		t.Fatal("expired request changed queue")
	}
}

func TestSecurityThrottle(t *testing.T) {
	h := newAPI(t)
	s, e := newSecurity(h.db, []string{"http://localhost:5173"}, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.setPassword("long-password-123"); e != nil {
		t.Fatal(e)
	}
	mux := secureMux(h.db, nil, s)
	for i := 0; i < 7; i++ {
		r := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"username":"personal","password":"wrong-password"}`))
		r.RemoteAddr = "127.0.0.1:8"
		r.Header.Set("X-Forwarded-For", fmt.Sprintf("192.0.2.%d", i))
		r.Header.Set("Origin", "http://localhost:5173")
		r.Header.Set("X-Staff-Request", "1")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		want := 401
		if i >= 5 {
			want = 429
		}
		if w.Code != want {
			t.Fatalf("%d: %d %s", i, w.Code, w.Body)
		}
	}
	s.now = func() time.Time { return time.Now().Add(9 * time.Hour) }
}

func TestSecurityGlobalThrottle(t *testing.T) {
	h := newAPI(t)
	s, e := newSecurity(h.db, []string{"http://localhost:5173"}, false)
	if e != nil {
		t.Fatal(e)
	}
	mux := secureMux(h.db, nil, s)
	for i := 0; i < 31; i++ {
		r := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"username":"personal","password":"unknown"}`))
		r.RemoteAddr = fmt.Sprintf("192.0.2.%d:80", i)
		r.Header.Set("Origin", "http://localhost:5173")
		r.Header.Set("X-Staff-Request", "1")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		want := 503
		if i == 30 {
			want = 429
		}
		if w.Code != want {
			t.Fatal(i, w)
		}
	}
	s.now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	r := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"username":"personal","password":"unknown"}`))
	r.RemoteAddr = "192.0.2.30:80"
	r.Header.Set("Origin", "http://localhost:5173")
	r.Header.Set("X-Staff-Request", "1")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 503 {
		t.Fatal("budget did not reset", w)
	}
}
