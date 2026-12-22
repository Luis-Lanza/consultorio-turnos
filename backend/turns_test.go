package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type apiTurn struct {
	Date      string `json:"date"`
	Number    int    `json:"number"`
	Type      string `json:"type"`
	RequestID string `json:"requestId"`
	JornadaID int64  `json:"jornadaId"`
	EmittedAt string `json:"emittedAt"`
	State     string `json:"state,omitempty"`
}
type apiState struct {
	JornadaID int64     `json:"jornadaId"`
	OpenedAt  string    `json:"openedAt"`
	Active    *apiTurn  `json:"active"`
	Queue     []apiTurn `json:"queue"`
	Absents   []apiTurn `json:"absents"`
	Recent    []struct {
		apiTurn
		Event  int64  `json:"event"`
		Action string `json:"action"`
	} `json:"recent"`
	Revision int64 `json:"revision"`
	Issued   int   `json:"issued"`
	Finished int   `json:"finished"`
}
type apiHistory struct {
	JornadaID int64     `json:"jornadaId"`
	OpenedAt  string    `json:"openedAt"`
	ClosedAt  string    `json:"closedAt"`
	Issued    int       `json:"issued"`
	Finished  int       `json:"finished"`
	Unserved  int       `json:"unserved"`
	Absent    int       `json:"absent"`
	Turns     []apiTurn `json:"turns"`
}
type apiHarness struct {
	t    *testing.T
	db   *sql.DB
	path string
	now  time.Time
}

func newAPI(t *testing.T) *apiHarness {
	t.Helper()
	h := &apiHarness{t: t, path: filepath.Join(t.TempDir(), "queue.db"), now: time.Date(2026, 10, 30, 23, 59, 0, 0, time.FixedZone("clinic", -3*3600))}
	h.open()
	t.Cleanup(func() { h.db.Close() })
	return h
}
func (h *apiHarness) open() {
	h.t.Helper()
	var err error
	h.db, err = sql.Open("sqlite", h.path)
	if err != nil {
		h.t.Fatal(err)
	}
	h.db.SetMaxOpenConns(1)
	if err = initTurns(h.db); err != nil {
		h.t.Fatal(err)
	}
}
func (h *apiHarness) req(method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRecorder()
	handler := lifecycleHandler(h.db, func() time.Time { return h.now })
	if strings.Split(path, "?")[0] == "/api/turns" {
		handler = turnsHandler(h.db, func() time.Time { return h.now })
	}
	handler.ServeHTTP(r, httptest.NewRequest(method, path, strings.NewReader(body)))
	return r
}
func (h *apiHarness) raw() string {
	h.t.Helper()
	r := h.req("GET", "/api/state", "")
	if r.Code != 200 {
		h.t.Fatal(r)
	}
	return r.Body.String()
}
func (h *apiHarness) state() apiState {
	h.t.Helper()
	var s apiState
	if err := json.Unmarshal([]byte(h.raw()), &s); err != nil {
		h.t.Fatal(err)
	}
	return s
}
func (h *apiHarness) issue(id, kind string) apiTurn {
	h.t.Helper()
	r := h.req("POST", "/api/turns", fmt.Sprintf(`{"type":%q,"requestId":%q}`, kind, id))
	if r.Code != 201 {
		h.t.Fatalf("issue %d %s", r.Code, r.Body.String())
	}
	var turn apiTurn
	if err := json.Unmarshal(r.Body.Bytes(), &turn); err != nil {
		h.t.Fatal(err)
	}
	return turn
}
func (h *apiHarness) action(kind, id, target string, jornada, revision int64) *httptest.ResponseRecorder {
	body := map[string]any{"action": kind, "requestId": id, "jornadaId": jornada, "revision": revision}
	if kind != "close" {
		body["turnId"] = target
	}
	b, _ := json.Marshal(body)
	return h.req("POST", "/api/actions", string(b))
}
func (h *apiHarness) okAction(kind, id, target string) apiState {
	h.t.Helper()
	s := h.state()
	r := h.action(kind, id, target, s.JornadaID, s.Revision)
	if r.Code != 200 {
		h.t.Fatalf("%s: %d %s", kind, r.Code, r.Body.String())
	}
	return h.state()
}
func (h *apiHarness) reject(r *httptest.ResponseRecorder, code int, message, before string) {
	h.t.Helper()
	if r.Code != code || r.Body.String() != fmt.Sprintf("{\"error\":%q}\n", message) {
		h.t.Fatalf("rejection %d %s", r.Code, r.Body.String())
	}
	if h.raw() != before {
		h.t.Fatal("rejection changed observable state/counters")
	}
}
func (h *apiHarness) history(id int64) apiHistory {
	h.t.Helper()
	r := h.req("GET", fmt.Sprintf("/api/jornadas?id=%d", id), "")
	if r.Code != 200 {
		h.t.Fatal(r)
	}
	var out apiHistory
	if err := json.Unmarshal(r.Body.Bytes(), &out); err != nil {
		h.t.Fatal(err)
	}
	return out
}

func TestTurns(t *testing.T) {
	h := newAPI(t)
	if len(h.state().Queue) != 0 {
		t.Fatal("initial queue")
	}
	before := h.raw()
	for _, body := range []string{`{}`, `null`, `[]`, `{"type":"control","requestId":"a"}`, `{"type":"CONTROL","requestId":""}`, `{"type":"CONTROL","requestId":"a","extra":1}`, `{"type":"CONTROL","requestId":2}`, `{"type":"CONTROL","type":"CONTROL","requestId":"a"}`, `{"type":"CONTROL","requestId":"a"} {}`, `{`, strings.Repeat(" ", 2049)} {
		h.reject(h.req("POST", "/api/turns", body), 400, "invalid request", before)
	}
	r := h.req("DELETE", "/api/turns", "")
	h.reject(r, 405, "method not allowed", before)
	if r.Header().Get("Allow") != "GET, POST" {
		t.Fatal("Allow")
	}
	first := h.issue("first", "CONSULTA NUEVA")
	if first.Number != 1 || first.Date != "2026-10-30" || first.JornadaID == 0 || first.EmittedAt != h.now.Format(time.RFC3339Nano) {
		t.Fatal(first)
	}
	if retry := h.issue("first", "CONSULTA NUEVA"); retry != first {
		t.Fatal("retry changed ticket")
	}
	before = h.raw()
	h.reject(h.req("POST", "/api/turns", `{"type":"CONTROL","requestId":"first"}`), 400, "requestId conflict", before)
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r := h.req("POST", "/api/turns", fmt.Sprintf(`{"type":"CONTROL","requestId":"parallel-%d"}`, i))
			if r.Code != 201 {
				t.Errorf("parallel: %d %s", r.Code, r.Body.String())
			}
		}(i)
	}
	wg.Wait()
	s := h.state()
	if s.Issued != 25 || len(s.Queue) != 25 {
		t.Fatal(s)
	}
	for i, v := range s.Queue {
		if v.Number != i+1 || v.JornadaID != first.JornadaID {
			t.Fatal(v)
		}
	}
	h.db.Close()
	h.open()
	if h.state().Issued != 25 {
		t.Fatal("restart lost data")
	}
	h.now = h.now.Add(2 * time.Minute)
	next := h.issue("after-midnight", "CONTROL")
	if next.Number != 26 || next.JornadaID != first.JornadaID || next.Date != "2026-10-31" || len(h.state().Queue) != 26 {
		t.Fatal("calendar reset", next)
	}
	if retry := h.issue("first", "CONSULTA NUEVA"); retry != first {
		t.Fatal("midnight retry")
	}
	r = h.req("GET", "/api/turns", "")
	b, _ := json.Marshal(h.state().Queue)
	if r.Code != 200 || r.Body.String() != string(b)+"\n" {
		t.Fatal("FIFO waiting endpoint", r)
	}
}
