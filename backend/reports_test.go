package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"
)

func TestReports(t *testing.T) {
	h := newAPI(t)
	get := func(query string) reportResponse {
		t.Helper()
		w := httptest.NewRecorder()
		reportsHandler(h.db).ServeHTTP(w, httptest.NewRequest("GET", "/api/reports?"+query, nil))
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		var out reportResponse
		if e := json.Unmarshal(w.Body.Bytes(), &out); e != nil {
			t.Fatal(e)
		}
		return out
	}
	q := "from=2026-10-30&to=2026-10-30"
	if out := get(q); len(out.Turns) != 0 || out.Summary.Issued != 0 || out.Summary.MeanWaitMinutes != nil {
		t.Fatal(out)
	}
	h.issue("new", "CONSULTA NUEVA")
	h.now = h.now.Add(time.Minute)
	h.okAction("next", "next1", "new")
	h.now = h.now.Add(time.Minute)
	h.okAction("recall", "recall1", "new")
	h.okAction("absent", "absent1", "new")
	h.okAction("reinstate", "reinstate1", "new")
	h.now = h.now.Add(time.Minute)
	h.okAction("next", "next2", "new")
	h.okAction("finish", "finish1", "new")
	h.issue("outside", "CONTROL") // next date, same jornada
	h.okAction("next", "outside-next", "outside")
	h.okAction("finish", "outside-finish", "outside")
	// A second manual jornada on the original date can reuse number 1.
	h.now = h.now.Add(-3 * time.Minute)
	h.issue("unserved", "CONTROL")
	h.okAction("close", "close1", "")
	h.issue("control", "CONTROL")
	h.okAction("next", "control-next", "control")
	h.okAction("finish", "control-finish", "control")
	h.issue("absent", "CONTROL")
	h.okAction("next", "absent-next", "absent")
	h.okAction("absent", "absent-mark", "absent")
	h.issue("active", "CONTROL")
	h.okAction("next", "active-next", "active")
	h.issue("waiting", "CONSULTA NUEVA")
	before := h.raw()
	out := get(q)
	s := out.Summary
	if s.Issued != 6 || s.Finished != 2 || s.New != 1 || s.Control != 1 || s.Absent != 1 || s.Unserved != 1 || s.Active != 1 || s.Waiting != 1 {
		t.Fatal(s)
	}
	// issued is six: two finished plus one in each other state.
	if s.MeanWaitMinutes == nil || *s.MeanWaitMinutes != 0.25 || s.KnownWaitCount != 4 {
		t.Fatal("mean must use only known first calls", s)
	}
	if len(out.Turns) != s.Issued {
		t.Fatal(out)
	}
	var first *reportTurn
	for i := range out.Turns {
		if out.Turns[i].Number == 1 && out.Turns[i].JornadaID == 1 {
			first = &out.Turns[i]
		}
	}
	if first == nil || first.WaitMinutes == nil || *first.WaitMinutes != 1 || first.FirstCallAt == nil || *first.FirstCallAt != "2026-10-31T00:00:00-03:00" || first.FinishedAt == nil {
		t.Fatal(first)
	}
	if h.raw() != before {
		t.Fatal("report mutated state")
	}
	all := get("from=2026-10-30&to=2026-10-31")
	if all.Summary.Issued != s.Issued+1 || all.Summary.Finished != 3 {
		t.Fatal(all)
	}
	if again := get(q); len(again.Turns) != len(out.Turns) {
		t.Fatal(again)
	}
}

func TestReportsFullRange(t *testing.T) {
	h := newAPI(t)
	for i := 0; i < 55; i++ {
		h.issue(fmt.Sprintf("ticket-%d", i), "CONTROL")
	}
	w := httptest.NewRecorder()
	reportsHandler(h.db).ServeHTTP(w, httptest.NewRequest("GET", "/api/reports?from=2020-01-01&to=2030-12-31", nil))
	var out reportResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Turns) != 55 || out.Summary.Issued != 55 {
		t.Fatal(w)
	}
	for i, turn := range out.Turns {
		if turn.Number != i+1 {
			t.Fatal("unstable order", out)
		}
	}
}

func TestReportsValidation(t *testing.T) {
	h := newAPI(t)
	h.issue("kept", "CONTROL")
	before := h.raw()
	for _, q := range []string{"", "from=2026-10-30", "from=2026-02-30&to=2026-10-30", "from=0000-01-01&to=2026-10-30", "from=2026-1-01&to=2026-10-30", "from=2026-10-31&to=2026-10-30", "from=2026-10-30&to=2026-10-30&x=1", "from=2026-10-30&from=2026-10-30&to=2026-10-30", "from=2026-10-30&to=2026-10-30&to=2026-10-30", "from=%27OR%201=1&to=2026-10-30", "from=%ZZ&to=2026-10-30"} {
		w := httptest.NewRecorder()
		reportsHandler(h.db).ServeHTTP(w, httptest.NewRequest("GET", "/api/reports?"+q, nil))
		h.reject(w, 400, "invalid request", before)
	}
	w := httptest.NewRecorder()
	reportsHandler(h.db).ServeHTTP(w, httptest.NewRequest("POST", "/api/reports", nil))
	h.reject(w, 405, "method not allowed", before)
	if w.Header().Get("Allow") != "GET" {
		t.Fatal(w)
	}
}

func TestReportsUnknownTimes(t *testing.T) {
	h := newAPI(t)
	// Fixtures model legacy and corrupt timing metadata, not a new write API.
	for _, v := range []struct{ id, emitted, called string }{{"legacy", "", ""}, {"malformed", "broken", "2026-10-30T12:00:00Z"}, {"negative", "2026-10-30T12:00:00Z", "2026-10-30T11:00:00Z"}, {"badcall", "2026-10-30T12:00:00Z", "bad"}} {
		h.issue(v.id, "CONTROL")
		if _, e := h.db.Exec(`UPDATE jornada_turns SET emitted_at=? WHERE request_id=?`, v.emitted, v.id); e != nil {
			t.Fatal(e)
		}
		if _, e := h.db.Exec(`INSERT INTO jornada_events(jornada_id,turn_id,action,event_at) VALUES(1,?,'next',?)`, v.id, v.called); e != nil {
			t.Fatal(e)
		}
	}
	w := httptest.NewRecorder()
	reportsHandler(h.db).ServeHTTP(w, httptest.NewRequest("GET", "/api/reports?from=2026-10-30&to=2026-10-30", nil))
	var out reportResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatal(w)
	}
	if out.Summary.MeanWaitMinutes != nil || len(out.Turns) != 4 {
		t.Fatal(out)
	}
	for _, v := range out.Turns {
		if v.WaitMinutes != nil || (v.Number != 2 && v.FirstCallAt != nil) || v.FinishedAt != nil {
			t.Fatal(v)
		}
	}
}
