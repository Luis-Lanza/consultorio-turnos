package main

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestMidnightContinuity(t *testing.T) {
	h := newAPI(t)
	first := h.issue("before-midnight", "CONTROL")
	h.now = h.now.Add(2 * time.Minute)
	s := h.state()
	if len(s.Queue) != 1 || s.Queue[0].RequestID != first.RequestID {
		t.Fatal("midnight hid the current queue", s)
	}
	second := h.issue("after-midnight", "CONTROL")
	if second.Number != 2 || second.JornadaID != first.JornadaID {
		t.Fatal("midnight reset numbering", second)
	}
}

func TestOvernightAbsent(t *testing.T) {
	h := newAPI(t)
	turn := h.issue("overnight-absent", "CONTROL")
	h.okAction("next", "call-night", turn.RequestID)
	h.now = h.now.Add(24 * time.Hour)
	s := h.okAction("absent", "absent-next-date", turn.RequestID)
	if s.Active != nil || len(s.Absents) != 1 || s.Absents[0] != turn || s.Finished != 0 || s.Issued != 1 {
		t.Fatal("overnight absent changed identity/count", s)
	}
	s = h.okAction("reinstate", "back-same-jornada", turn.RequestID)
	if len(s.Queue) != 1 || s.Queue[0] != turn || len(s.Absents) != 0 {
		t.Fatal("calendar date prevented same-jornada reinstatement", s)
	}
}

func TestManualJornada(t *testing.T) {
	h := newAPI(t)
	first := h.issue("night", "CONTROL")
	waiting := h.issue("pending", "CONSULTA NUEVA")
	s := h.okAction("next", "call", first.RequestID)
	h.now = h.now.Add(2 * time.Minute)
	s = h.state()
	if s.Active == nil || s.Active.RequestID != first.RequestID || len(s.Queue) != 1 || s.Issued != 2 || s.JornadaID != first.JornadaID {
		t.Fatal("midnight hid/reset active jornada", s)
	}
	before := h.raw()
	h.reject(h.action("close", "blocked-close", "", s.JornadaID, s.Revision), 409, "active attention", before)
	s = h.okAction("finish", "finish", first.RequestID)
	absent := h.issue("absent", "CONTROL")
	h.okAction("next", "call-waiting", waiting.RequestID)
	h.okAction("absent", "waiting-absent", waiting.RequestID)
	// Reinstate then leave a waiting ticket for Sin atender on manual closure.
	h.okAction("reinstate", "back", waiting.RequestID)
	h.okAction("next", "call-absent", absent.RequestID)
	s = h.okAction("absent", "absent", absent.RequestID)
	oldJornada, closeRev := s.JornadaID, s.Revision
	s = h.okAction("close", "close", "")
	if s.JornadaID == oldJornada || s.Active != nil || len(s.Queue) != 0 || len(s.Absents) != 0 || len(s.Recent) != 0 || s.Issued != 0 || s.Finished != 0 || s.OpenedAt != h.now.Format(time.RFC3339Nano) {
		t.Fatal("close did not open fresh jornada", s)
	}
	history := h.history(oldJornada)
	if history.ClosedAt == "" || history.Issued != 3 || history.Finished != 1 || history.Absent != 1 || history.Unserved != 1 || len(history.Turns) != 3 {
		t.Fatal(history)
	}
	if history.Turns[0].State != "finished" || history.Turns[1].State != "unserved" || history.Turns[2].State != "absent" || history.Turns[0].Date != first.Date || history.Turns[0].EmittedAt != first.EmittedAt {
		t.Fatal("history lost original dates/states", history)
	}
	before = h.raw()
	if r := h.action("close", "close", "", oldJornada, closeRev); r.Code != 200 || r.Body.String() != before {
		t.Fatal("close retry closed new jornada", r)
	}
	h.reject(h.action("close", "stale-close", "", oldJornada, s.Revision), 409, "jornada changed", before)
	h.reject(h.action("reinstate", "old-absent", absent.RequestID, oldJornada, s.Revision), 409, "jornada changed", before)
	h.reject(h.action("reinstate", "forged-jornada", absent.RequestID, s.JornadaID, s.Revision), 409, "jornada changed", before)
	h.reject(h.action("next", "old-next", waiting.RequestID, s.JornadaID, s.Revision), 409, "jornada changed", before)
	if retry := h.issue(first.RequestID, "CONTROL"); retry != first {
		t.Fatal("closed ticket retry changed identity")
	}
	if h.raw() != before {
		t.Fatal("old retry consumed number")
	}
	next := h.issue("new-first", "CONSULTA NUEVA")
	if next.Number != 1 || next.Date != h.now.Format("2006-01-02") || next.JornadaID != s.JornadaID {
		t.Fatal(next)
	}
	h.okAction("close", "same-date-close", "")
	another := h.issue("same-date-first", "CONTROL")
	if another.Number != 1 || another.Date != next.Date || another.JornadaID == next.JornadaID {
		t.Fatal("same date restart failed", another)
	}
	before = h.raw()
	if r := h.action("close", "close", "", oldJornada, closeRev); r.Code != 200 || r.Body.String() != before {
		t.Fatal("late close retry touched later jornada", r)
	}
	h.db.Close()
	h.open()
	if h.raw() != before {
		t.Fatal("restart lost current jornada")
	}
	if got := h.history(oldJornada); fmt.Sprint(got) != fmt.Sprint(history) {
		t.Fatal("restart lost history", got)
	}
}

func TestCloseValidationAndIssueRace(t *testing.T) {
	h := newAPI(t)
	s := h.state()
	before := h.raw()
	for _, body := range []string{`{"action":"close","requestId":"a","jornadaId":1,"revision":0,"turnId":"extra"}`, `{"action":"close","requestId":"a","revision":0}`, `{"action":"close","requestId":"a","jornadaId":null,"revision":0}`, `{"action":"close","requestId":"a","jornadaId":1,"revision":-1}`, `{"action":"close","action":"close"}`} {
		h.reject(h.req("POST", "/api/actions", body), 400, "invalid request", before)
	}
	h.reject(h.action("close", "stale-revision", "", s.JornadaID, s.Revision+1), 409, "state changed", before)
	for _, path := range []string{"/api/jornadas", "/api/jornadas?id=0", "/api/jornadas?id=x", "/api/jornadas?id=1&id=2", "/api/jornadas?id=1&extra=1"} {
		h.reject(h.req("GET", path, ""), 400, "invalid request", before)
	}
	h.reject(h.req("GET", "/api/jornadas?id=999999", ""), 404, "jornada not found", before)
	r := h.req("POST", "/api/jornadas?id=1", "")
	h.reject(r, 405, "method not allowed", before)
	if r.Header().Get("Allow") != "GET" {
		t.Fatal("Allow")
	}
	// Two close identities for one snapshot must never close two jornadas.
	var closeWG sync.WaitGroup
	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		closeWG.Add(1)
		go func(i int) {
			defer closeWG.Done()
			codes <- h.action("close", fmt.Sprintf("double-close-%d", i), "", s.JornadaID, s.Revision).Code
		}(i)
	}
	closeWG.Wait()
	close(codes)
	success, conflict := 0, 0
	for code := range codes {
		switch code {
		case 200:
			success++
		case 409:
			conflict++
		default:
			t.Fatal(code)
		}
	}
	if success != 1 || conflict != 1 || h.state().JornadaID != s.JornadaID+1 {
		t.Fatal("double close advanced more than once")
	}
	for i := 0; i < 8; i++ {
		s = h.state()
		old := s.JornadaID
		var wg sync.WaitGroup
		wg.Add(2)
		var closeCode int
		var issueCode int
		go func() {
			defer wg.Done()
			closeCode = h.action("close", fmt.Sprintf("race-close-%d", i), "", old, s.Revision).Code
		}()
		go func() {
			defer wg.Done()
			issueCode = h.req("POST", "/api/turns", fmt.Sprintf(`{"type":"CONTROL","requestId":"race-issue-%d"}`, i)).Code
		}()
		wg.Wait()
		if issueCode != 201 || (closeCode != 200 && closeCode != 409) {
			t.Fatal("race codes", issueCode, closeCode)
		}
		ticket := h.issue(fmt.Sprintf("race-issue-%d", i), "CONTROL")
		current := h.state()
		if closeCode == 200 {
			if ticket.JornadaID != current.JornadaID || ticket.Number != 1 {
				t.Fatal("issue escaped new jornada", ticket)
			}
		} else {
			if ticket.JornadaID != old {
				t.Fatal("issue lost before close", ticket)
			}
			h.okAction("close", fmt.Sprintf("resolve-close-%d", i), "")
			history := h.history(old)
			found := false
			for _, v := range history.Turns {
				if v.RequestID == ticket.RequestID && v.State == "unserved" {
					found = true
				}
			}
			if !found {
				t.Fatal("race ticket missing from history", history)
			}
		}
	}
}

func TestLegacyTicketsOnlyMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tickets-only.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE turns(date TEXT NOT NULL,number INTEGER NOT NULL,type TEXT NOT NULL,request_id TEXT NOT NULL UNIQUE,PRIMARY KEY(date,number));CREATE TABLE turn_sequences(date TEXT PRIMARY KEY,last_number INTEGER NOT NULL);INSERT INTO turns VALUES ('2026-10-30',7,'CONTROL','legacy');INSERT INTO turn_sequences VALUES ('2026-10-30',7);PRAGMA user_version=42;`)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	h := &apiHarness{t: t, path: path, db: db, now: time.Date(2026, 11, 1, 2, 0, 0, 0, time.Local)}
	t.Cleanup(func() { h.db.Close() })
	for i := 0; i < 2; i++ {
		if err = initTurns(db); err != nil {
			t.Fatal(err)
		}
	}
	s := h.state()
	if s.Issued != 1 || len(s.Queue) != 1 || s.Queue[0].Number != 7 || s.Queue[0].Date != "2026-10-30" || s.Queue[0].EmittedAt != "" {
		t.Fatal(s)
	}
	next := h.issue("after-legacy", "CONTROL")
	if next.Number != 8 || next.JornadaID != s.JornadaID {
		t.Fatal("latest legacy group was not continued", next)
	}
}

func TestLegacyJornadaMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	// Seed the exact pre-jornada schema, including its old state CHECK.
	_, err = db.Exec(`CREATE TABLE turns(date TEXT NOT NULL,number INTEGER NOT NULL,type TEXT NOT NULL,request_id TEXT NOT NULL UNIQUE,PRIMARY KEY(date,number));CREATE TABLE turn_sequences(date TEXT PRIMARY KEY,last_number INTEGER NOT NULL);CREATE TABLE turn_lifecycle(turn_id TEXT PRIMARY KEY,state TEXT NOT NULL CHECK(state IN ('waiting','active','finished','absent')),position INTEGER NOT NULL);CREATE TABLE queue_events(id INTEGER PRIMARY KEY AUTOINCREMENT,date TEXT NOT NULL,turn_id TEXT NOT NULL,action TEXT NOT NULL);CREATE TABLE queue_requests(request_id TEXT PRIMARY KEY,payload TEXT NOT NULL);
 INSERT INTO turns VALUES ('2026-10-29',1,'CONTROL','historical'),('2026-10-29',2,'CONTROL','historical-finished'),('2026-10-29',3,'CONSULTA NUEVA','historical-absent'),('2026-10-30',7,'CONTROL','active'),('2026-10-30',8,'CONSULTA NUEVA','waiting'),('2026-10-31',1,'CONTROL','later-waiting');INSERT INTO turn_sequences VALUES ('2026-10-29',3),('2026-10-30',10),('2026-10-31',1);INSERT INTO turn_lifecycle VALUES ('historical','waiting',1),('historical-finished','finished',2),('historical-absent','absent',3),('active','active',7),('waiting','waiting',8),('later-waiting','waiting',1);INSERT INTO queue_events VALUES (5,'2026-10-30','active','next');INSERT INTO queue_requests VALUES ('legacy-request','preserved');PRAGMA user_version=42;`)
	if err != nil {
		t.Fatal(err)
	}
	h := &apiHarness{t: t, path: path, db: db, now: time.Date(2026, 11, 1, 2, 0, 0, 0, time.Local)}
	t.Cleanup(func() { h.db.Close() })
	for i := 0; i < 2; i++ {
		if err = initTurns(db); err != nil {
			t.Fatal(err)
		}
	}
	s := h.state()
	if s.Active == nil || s.Active.RequestID != "active" || s.Active.Number != 7 || s.Active.Date != "2026-10-30" || len(s.Queue) != 1 || s.Queue[0].Number != 8 || s.Recent[0].Event != 5 || s.Issued != 2 {
		t.Fatal("legacy active/order lost", s)
	}
	var version, count int
	var payload string
	if err = db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 42 {
		t.Fatal("version changed", version, err)
	}
	for _, table := range []string{"turns", "turn_lifecycle"} {
		if err = db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil || count != 6 {
			t.Fatal("legacy rows changed", table, count, err)
		}
	}
	if err = db.QueryRow(`SELECT payload FROM queue_requests WHERE request_id='legacy-request'`).Scan(&payload); err != nil || payload != "preserved" {
		t.Fatal("legacy requests changed")
	}
	old := h.history(s.JornadaID - 1)
	if old.Unserved != 1 || old.Finished != 1 || old.Absent != 1 || old.Issued != 3 || old.ClosedAt == "" || old.Turns[0].RequestID != "historical" {
		t.Fatal("historical pending disappeared", old)
	}
	if later := h.history(s.JornadaID + 1); later.Unserved != 1 || later.Turns[0].RequestID != "later-waiting" {
		t.Fatal("active group lost precedence or later waiting disappeared", later)
	}
	h.okAction("finish", "finish-legacy", "active")
	next := h.issue("after-migration", "CONTROL")
	if next.Number != 11 || next.JornadaID != s.JornadaID {
		t.Fatal("legacy counter lost", next)
	}
	before := h.raw()
	db.Close()
	h.open()
	if h.raw() != before {
		t.Fatal("migration duplicated or reset current data")
	}
	h.okAction("close", "close-migrated", "")
	if first := h.issue("fresh", "CONTROL"); first.Number != 1 {
		t.Fatal(first)
	}
}
