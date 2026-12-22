package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReceiptBytes(t *testing.T) {
	b := receiptBytes(Turn{Number: 7, Type: "CONSULTA NUEVA", JornadaID: 2, Date: "2026-10-30", EmittedAt: "2026-10-30T23:59:00-03:00"})
	for _, part := range [][]byte{{27, 64}, {27, 97, 1}, {29, 33, 17}, []byte("007"), []byte("CONSULTA NUEVA"), []byte("Jornada 2"), []byte("2026-10-30T23:59:00-03:00"), {29, 86, 0}} {
		if !bytes.Contains(b, part) {
			t.Fatalf("missing %q in %q", part, b)
		}
	}
}
func TestPrintingTCPAndIdempotency(t *testing.T) {
	h := newAPI(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	received := make(chan []byte, 10)
	go func() {
		for {
			c, e := listener.Accept()
			if e != nil {
				return
			}
			b, _ := io.ReadAll(c)
			c.Close()
			received <- b
		}
	}()
	p, err := newPrinter(h.db, listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	issue := turnsHandler(h.db, func() time.Time { return h.now }, p)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := httptest.NewRecorder()
			issue.ServeHTTP(w, httptest.NewRequest("POST", "/api/turns", strings.NewReader(`{"type":"CONTROL","requestId":"one"}`)))
			if w.Code != 201 {
				t.Errorf("issue %d %s", w.Code, w.Body)
			}
		}()
	}
	wg.Wait()
	select {
	case b := <-received:
		if !bytes.Contains(b, []byte("001")) {
			t.Fatal(string(b))
		}
	case <-time.After(time.Second):
		t.Fatal("no TCP receipt")
	}
	request := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		p.handler().ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	before := h.raw()
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := request("POST", "/api/print", `{"turnId":"one","requestId":"copy"}`)
			if w.Code != 200 {
				t.Errorf("reprint %d %s", w.Code, w.Body)
			}
		}()
	}
	wg.Wait()
	select {
	case <-received:
	case <-time.After(time.Second):
		t.Fatal("no copy")
	}
	select {
	case <-received:
		t.Fatal("duplicate emission")
	case <-time.After(30 * time.Millisecond):
	}
	w := request("GET", "/api/print?turnId=one", "")
	var status map[string]json.RawMessage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &status) != nil || !bytes.Contains(status["latest"], []byte(`"sent"`)) {
		t.Fatal(w)
	}
	for _, body := range []string{`{}`, `{"turnId":"one","requestId":"x","requestId":"y"}`, `{"turnId":"one","requestId":"x","host":"evil"}`, strings.Repeat(" ", 2049)} {
		w = request("POST", "/api/print", body)
		h.reject(w, 400, "invalid request", before)
	}
	if h.raw() != before {
		t.Fatal("printing changed queue")
	}
}

type shortReceiptWriter struct {
	calls int
	fail  bool
}

func (w *shortReceiptWriter) Write(b []byte) (int, error) {
	w.calls++
	if w.fail && w.calls > 1 {
		return 0, io.ErrClosedPipe
	}
	if len(b) > 2 {
		return 2, nil
	}
	return len(b), nil
}
func TestPrintShortAndAmbiguousWrites(t *testing.T) {
	w := &shortReceiptWriter{}
	if status := writeReceipt(w, []byte("receipt")); status != "sent" || w.calls < 2 {
		t.Fatal(status, w.calls)
	}
	w = &shortReceiptWriter{fail: true}
	if status := writeReceipt(w, []byte("receipt")); status != "unknown" {
		t.Fatal(status)
	}
}
func TestPrintUnavailableKeepsIssuedTicket(t *testing.T) {
	h := newAPI(t)
	p, e := newPrinter(h.db, "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	handler := turnsHandler(h.db, func() time.Time { return h.now }, p)
	var original string
	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("POST", "/api/turns", strings.NewReader(`{"type":"CONTROL","requestId":"unavailable"}`)))
		if w.Code != 201 {
			t.Fatal(w)
		}
		if i == 0 {
			original = w.Body.String()
		} else if original != w.Body.String() {
			t.Fatal("retry changed issued ticket")
		}
	}
	s := h.state()
	if s.Issued != 1 || len(s.Queue) != 1 || s.Queue[0].Number != 1 || s.Finished != 0 {
		t.Fatal(s)
	}
	before := h.raw()
	for _, tc := range []struct {
		method, path, body string
		code               int
		message            string
	}{
		{"GET", "/api/print?turnId=unavailable&turnId=unavailable", "", 400, "invalid request"},
		{"GET", "/api/print?turnId=unavailable&host=evil", "", 400, "invalid request"},
		{"GET", "/api/print?turnId=missing", "", 404, "turn not found"},
		{"POST", "/api/print", `{"turnId":"missing","requestId":"copy"}`, 404, "turn not found"},
		{"DELETE", "/api/print", "", 405, "method not allowed"},
	} {
		w := httptest.NewRecorder()
		p.handler().ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
		h.reject(w, tc.code, tc.message, before)
		if tc.code == 405 && w.Header().Get("Allow") != "GET, POST" {
			t.Fatal("Allow")
		}
	}
	w := httptest.NewRecorder()
	p.handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/print?turnId=unavailable", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"failed"`) {
		t.Fatal(w)
	}
}
func TestPrintingDisabledFailure(t *testing.T) {
	h := newAPI(t)
	h.issue("one", "CONTROL")
	before := h.raw()
	p, e := newPrinter(h.db, "")
	if e != nil {
		t.Fatal(e)
	}
	a, e := p.attempt("one", "original:one", "original")
	if e != nil || a.Status != "disabled" {
		t.Fatal(a, e)
	}
	p.address = "127.0.0.1:0"
	a, e = p.attempt("one", "copy", "reprint")
	if e != nil || a.Status != "failed" {
		t.Fatal(a, e)
	}
	a, e = p.attempt("one", "copy", "reprint")
	if e != nil || a.Status != "failed" {
		t.Fatal(a, e)
	}
	// An interrupted durable claim must never replay, even after restart.
	_, e = h.db.Exec(`INSERT INTO print_attempts(turn_id,request_id,kind,status,created_at) VALUES('one','interrupted','reprint','unknown','original time')`)
	if e != nil {
		t.Fatal(e)
	}
	p, e = newPrinter(h.db, "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	a, e = p.attempt("one", "interrupted", "reprint")
	if e != nil || a.Status != "unknown" || a.CreatedAt != "original time" {
		t.Fatal(a, e)
	}
	if h.raw() != before {
		t.Fatal("failure changed queue")
	}
}
