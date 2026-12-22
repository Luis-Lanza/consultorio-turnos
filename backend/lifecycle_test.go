package main

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestLifecycle(t *testing.T) {
	h := newAPI(t)
	first := h.issue("first", "CONSULTA NUEVA")
	second := h.issue("second", "CONTROL")
	h.issue("third", "CONTROL")
	s := h.state()
	before := h.raw()
	h.reject(h.action("finish", "not-active", first.RequestID, s.JornadaID, s.Revision), 409, "invalid transition", before)
	h.reject(h.action("next", "not-head", second.RequestID, s.JornadaID, s.Revision), 409, "invalid transition", before)
	h.reject(h.action("next", "missing", "missing", s.JornadaID, s.Revision), 404, "turn not found", before)
	for _, check := range []struct{ path, method, allow string }{{"/api/state", "POST", "GET"}, {"/api/actions", "GET", "POST"}, {"/api/actions", "DELETE", "POST"}} {
		r := h.req(check.method, check.path, "")
		h.reject(r, 405, "method not allowed", before)
		if r.Header().Get("Allow") != check.allow {
			t.Fatal("Allow")
		}
	}
	for _, body := range []string{`{}`, `null`, `[]`, `{"action":"next","action":"next"}`, `{"action":"next","requestId":"a","turnId":"first","jornadaId":1,"revision":0,"unknown":1}`, `{"action":"next","requestId":"a","turnId":"first","jornadaId":1,"revision":null}`, `{"action":"next","requestId":"a","turnId":"first","jornadaId":0,"revision":0}`, `{"action":"next","requestId":"a","turnId":"first","date":"2026-10-30","revision":0}`, `{"action":"bad","requestId":"a","turnId":"first","jornadaId":1,"revision":0}`, `{"action":"next","requestId":"a","turnId":"first","jornadaId":1,"revision":0} {}`, strings.Repeat(" ", 2049)} {
		h.reject(h.req("POST", "/api/actions", body), 400, "invalid request", before)
	}
	var wg sync.WaitGroup
	results := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results <- h.action("next", fmt.Sprintf("next%d", i), first.RequestID, s.JornadaID, s.Revision).Code
		}(i)
	}
	wg.Wait()
	close(results)
	ok := 0
	for c := range results {
		if c == 200 {
			ok++
		} else if c != 409 {
			t.Fatal(c)
		}
	}
	if ok != 1 {
		t.Fatal("must call exactly once")
	}
	s = h.state()
	if s.Active == nil || s.Active.RequestID != first.RequestID || len(s.Queue) != 2 || s.Finished != 0 {
		t.Fatal(s)
	}
	before = h.raw()
	h.reject(h.action("next", "blocked", second.RequestID, s.JornadaID, s.Revision), 409, "invalid transition", before)
	h.reject(h.action("finish", "wrong-patient", second.RequestID, s.JornadaID, s.Revision), 409, "invalid transition", before)
	recallRev := s.Revision
	s = h.okAction("recall", "recall", first.RequestID)
	if s.Finished != 0 || s.Issued != 3 || len(s.Queue) != 2 || len(s.Recent) != 2 || s.Revision != recallRev+1 || s.Recent[0].Number != first.Number || s.Recent[0].Action != "recall" {
		t.Fatal(s)
	}
	s = h.okAction("absent", "absent", first.RequestID)
	if len(s.Absents) != 1 || s.Finished != 0 || s.Active != nil {
		t.Fatal(s)
	}
	s = h.okAction("reinstate", "back", first.RequestID)
	if s.Queue[2].Number != 1 || s.Issued != 3 || len(s.Absents) != 0 {
		t.Fatal("reinstate order/count", s)
	}
	callRev := s.Revision
	s = h.okAction("next", "call2", second.RequestID)
	s = h.okAction("finish", "finish", second.RequestID)
	if s.Finished != 1 {
		t.Fatal(s)
	}
	before = h.raw()
	r := h.action("next", "call2", second.RequestID, s.JornadaID, callRev)
	if r.Code != 200 || r.Body.String() != before {
		t.Fatal("exact retry advanced queue", r)
	}
	h.reject(h.action("next", "call2", s.Queue[0].RequestID, s.JornadaID, s.Revision), 409, "requestId conflict", before)
	h.reject(h.action("finish", "stale-patient", second.RequestID, s.JornadaID, s.Revision), 409, "invalid transition", before)
	if retry := h.issue(second.RequestID, "CONTROL"); retry != second {
		t.Fatal("finished issuance retry changed ticket")
	}
	h.db.Close()
	h.open()
	if h.raw() != before {
		t.Fatal("restart lost lifecycle")
	}
}
