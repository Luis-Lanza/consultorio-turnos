package main

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type Call struct {
	Turn
	Event  int64  `json:"event"`
	Action string `json:"action"`
}
type QueueState struct {
	JornadaID int64  `json:"jornadaId"`
	OpenedAt  string `json:"openedAt"`
	Active    *Turn  `json:"active"`
	Queue     []Turn `json:"queue"`
	Absents   []Turn `json:"absents"`
	Recent    []Call `json:"recent"`
	Revision  int64  `json:"revision"`
	Issued    int    `json:"issued"`
	Finished  int    `json:"finished"`
}

func initLifecycle(db *sql.DB) error {
	// Preserve the old schema and backfill conventions for pre-jornada databases.
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS turn_lifecycle (turn_id TEXT PRIMARY KEY REFERENCES turns(request_id),state TEXT NOT NULL CHECK(state IN ('waiting','active','finished','absent')),position INTEGER NOT NULL);
 CREATE UNIQUE INDEX IF NOT EXISTS one_active_turn ON turn_lifecycle(state) WHERE state='active';
 CREATE TABLE IF NOT EXISTS queue_events (id INTEGER PRIMARY KEY AUTOINCREMENT,date TEXT NOT NULL,turn_id TEXT NOT NULL,action TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS queue_requests (request_id TEXT PRIMARY KEY,payload TEXT NOT NULL);
 INSERT INTO turn_lifecycle(turn_id,state,position) SELECT request_id,'waiting',number FROM turns WHERE request_id NOT IN (SELECT turn_id FROM turn_lifecycle);`)
	if err != nil {
		return err
	}
	return initJornadas(db)
}

func loadState(tx *sql.Tx) (QueueState, error) {
	s := QueueState{Queue: []Turn{}, Absents: []Turn{}, Recent: []Call{}}
	if err := tx.QueryRow(`SELECT id,opened_at FROM jornadas WHERE closed_at IS NULL`).Scan(&s.JornadaID, &s.OpenedAt); err != nil {
		return s, err
	}
	if err := tx.QueryRow(`SELECT COALESCE(MAX(id),0) FROM jornada_events`).Scan(&s.Revision); err != nil {
		return s, err
	}
	rows, err := tx.Query(`SELECT date,number,type,request_id,jornada_id,emitted_at,state FROM jornada_turns WHERE jornada_id=? ORDER BY position,number`, s.JornadaID)
	if err != nil {
		return s, err
	}
	for rows.Next() {
		var t Turn
		var state string
		if err = rows.Scan(&t.Date, &t.Number, &t.Type, &t.RequestID, &t.JornadaID, &t.EmittedAt, &state); err != nil {
			break
		}
		s.Issued++
		switch state {
		case "waiting":
			s.Queue = append(s.Queue, t)
		case "absent":
			s.Absents = append(s.Absents, t)
		case "active":
			copy := t
			s.Active = &copy
		case "finished":
			s.Finished++
		}
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return s, err
	}
	rows, err = tx.Query(`SELECT t.date,t.number,t.type,t.request_id,t.jornada_id,t.emitted_at,e.id,e.action FROM jornada_events e JOIN jornada_turns t ON t.request_id=e.turn_id WHERE e.jornada_id=? AND e.action IN ('next','recall') ORDER BY e.id DESC LIMIT 3`, s.JornadaID)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	for rows.Next() {
		var c Call
		if err = rows.Scan(&c.Date, &c.Number, &c.Type, &c.RequestID, &c.JornadaID, &c.EmittedAt, &c.Event, &c.Action); err != nil {
			return s, err
		}
		s.Recent = append(s.Recent, c)
	}
	return s, rows.Err()
}

type actionRequest struct {
	Action    string `json:"action"`
	RequestID string `json:"requestId"`
	JornadaID int64  `json:"jornadaId"`
	Revision  int64  `json:"revision"`
	TurnID    string `json:"turnId,omitempty"`
}

func decodeAction(w http.ResponseWriter, r *http.Request) (actionRequest, bool) {
	var a actionRequest
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return a, false
	}
	fields := map[string]json.RawMessage{}
	for d.More() {
		k, e := d.Token()
		if e != nil {
			return a, false
		}
		key, ok := k.(string)
		if !ok {
			return a, false
		}
		if _, ok = fields[key]; ok {
			return a, false
		}
		switch key {
		case "action", "requestId", "jornadaId", "revision", "turnId":
		default:
			return a, false
		}
		var value json.RawMessage
		if d.Decode(&value) != nil || string(value) == "null" {
			return a, false
		}
		fields[key] = value
	}
	token, err = d.Token()
	var extra any
	if err != nil || token != json.Delim('}') || d.Decode(&extra) != io.EOF {
		return a, false
	}
	b, _ := json.Marshal(fields)
	if json.Unmarshal(b, &a) != nil {
		return a, false
	}
	valid := a.Action == "next" || a.Action == "recall" || a.Action == "finish" || a.Action == "absent" || a.Action == "reinstate"
	if a.Action == "close" {
		valid = len(fields) == 4 && fields["turnId"] == nil
	} else {
		valid = valid && len(fields) == 5 && requestIDPattern.MatchString(a.TurnID)
	}
	return a, valid && requestIDPattern.MatchString(a.RequestID) && a.JornadaID > 0 && a.Revision >= 0
}

func lifecycleHandler(db *sql.DB, now func() time.Time) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		fail := func(code int, msg string) {
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
		}
		method := "POST"
		if r.URL.Path == "/api/state" || r.URL.Path == "/api/jornadas" {
			method = "GET"
		}
		if r.Method != method {
			w.Header().Set("Allow", method)
			fail(405, "method not allowed")
			return
		}
		var a actionRequest
		if method == "POST" {
			var ok bool
			a, ok = decodeAction(w, r)
			if !ok {
				fail(400, "invalid request")
				return
			}
		}
		tx, err := db.BeginTx(r.Context(), nil)
		if err != nil {
			fail(503, "service unavailable")
			return
		}
		defer tx.Rollback()
		if method == "POST" {
			if err = lockJornada(tx); err != nil {
				fail(503, "service unavailable")
				return
			}
		}
		if r.URL.Path == "/api/jornadas" {
			q, queryErr := httpQueryID(r)
			if queryErr != nil {
				fail(400, "invalid request")
				return
			}
			history, e := loadHistory(tx, q)
			if e == sql.ErrNoRows {
				fail(404, "jornada not found")
				return
			}
			if e != nil {
				fail(503, "service unavailable")
				return
			}
			if tx.Commit() != nil {
				fail(503, "service unavailable")
				return
			}
			_ = json.NewEncoder(w).Encode(history)
			return
		}
		s, err := loadState(tx)
		if err != nil {
			fail(503, "service unavailable")
			return
		}
		if method == "POST" {
			payload, _ := json.Marshal(a)
			var prior string
			err = tx.QueryRow(`SELECT payload FROM jornada_requests WHERE request_id=?`, a.RequestID).Scan(&prior)
			if err == nil {
				if prior != string(payload) {
					fail(409, "requestId conflict")
					return
				}
				_ = json.NewEncoder(w).Encode(s)
				return
			}
			if err != sql.ErrNoRows {
				fail(503, "service unavailable")
				return
			}
			if a.JornadaID != s.JornadaID {
				fail(409, "jornada changed")
				return
			}
			if a.Revision != s.Revision {
				fail(409, "state changed")
				return
			}
			timestamp := now().Format(time.RFC3339Nano)
			if a.Action == "close" {
				if s.Active != nil {
					fail(409, "active attention")
					return
				}
				_, err = tx.Exec(`UPDATE jornada_turns SET state='unserved' WHERE jornada_id=? AND state='waiting'`, s.JornadaID)
				if err == nil {
					_, err = tx.Exec(`UPDATE jornadas SET closed_at=? WHERE id=?`, timestamp, s.JornadaID)
				}
				if err == nil {
					_, err = tx.Exec(`INSERT INTO jornadas(opened_at) VALUES (?)`, timestamp)
				}
			} else {
				var target Turn
				var state string
				err = tx.QueryRow(`SELECT date,number,type,request_id,jornada_id,emitted_at,state FROM jornada_turns WHERE request_id=?`, a.TurnID).Scan(&target.Date, &target.Number, &target.Type, &target.RequestID, &target.JornadaID, &target.EmittedAt, &state)
				if err == sql.ErrNoRows {
					fail(404, "turn not found")
					return
				}
				if err != nil {
					fail(503, "service unavailable")
					return
				}
				if target.JornadaID != s.JornadaID {
					fail(409, "jornada changed")
					return
				}
				nextState := state
				valid := false
				switch a.Action {
				case "next":
					valid = s.Active == nil && len(s.Queue) > 0 && s.Queue[0].RequestID == a.TurnID
					nextState = "active"
				case "recall", "finish", "absent":
					valid = s.Active != nil && s.Active.RequestID == a.TurnID
					if a.Action == "finish" {
						nextState = "finished"
					}
					if a.Action == "absent" {
						nextState = "absent"
					}
				case "reinstate":
					valid = state == "absent"
					nextState = "waiting"
				}
				if !valid {
					fail(409, "invalid transition")
					return
				}
				if a.Action == "reinstate" {
					_, err = tx.Exec(`UPDATE jornada_turns SET state='waiting',position=(SELECT COALESCE(MAX(position),0)+1 FROM jornada_turns WHERE jornada_id=?) WHERE request_id=?`, s.JornadaID, a.TurnID)
				} else {
					_, err = tx.Exec(`UPDATE jornada_turns SET state=? WHERE request_id=?`, nextState, a.TurnID)
				}
			}
			if err == nil {
				err = recordJornadaEvent(tx, a.JornadaID, a.TurnID, a.Action, timestamp)
			}
			if err == nil {
				_, err = tx.Exec(`INSERT INTO jornada_requests(request_id,payload) VALUES (?,?)`, a.RequestID, string(payload))
			}
			if err == nil {
				s, err = loadState(tx)
			}
			if err != nil {
				fail(503, "service unavailable")
				return
			}
		}
		if tx.Commit() != nil {
			fail(503, "service unavailable")
			return
		}
		_ = json.NewEncoder(w).Encode(s)
	})
}

func httpQueryID(r *http.Request) (int64, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query) != 1 || len(query["id"]) != 1 {
		return 0, strconv.ErrSyntax
	}
	id, err := strconv.ParseInt(query.Get("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, strconv.ErrSyntax
	}
	return id, nil
}
