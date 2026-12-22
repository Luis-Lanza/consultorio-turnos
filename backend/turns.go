package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"time"
)

type Turn struct {
	Date       string `json:"date"`
	Number     int    `json:"number"`
	Type       string `json:"type"`
	RequestID  string `json:"requestId"`
	JornadaID  int64  `json:"jornadaId"`
	EmittedAt  string `json:"emittedAt"`
	PrintToken string `json:"printToken,omitempty"`
}

func initTurns(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS turn_sequences (date TEXT PRIMARY KEY, last_number INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS turns (date TEXT NOT NULL, number INTEGER NOT NULL, type TEXT NOT NULL CHECK(type IN ('CONSULTA NUEVA','CONTROL')), request_id TEXT NOT NULL UNIQUE, PRIMARY KEY(date,number));`)
	if err != nil {
		return err
	}
	return initLifecycle(db)
}

var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)

func turnsHandler(db *sql.DB, now func() time.Time, printers ...*printer) http.Handler {
	var p *printer
	if len(printers) > 0 {
		p = printers[0]
	}
	return turnsHandlerWithSecurity(db, now, p, nil)
}

func turnsHandlerWithSecurity(db *sql.DB, now func() time.Time, p *printer, security *security) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		fail := func(code int, message string) {
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
		}
		if r.Method != "GET" && r.Method != "POST" {
			w.Header().Set("Allow", "GET, POST")
			fail(405, "method not allowed")
			return
		}
		emitted := now()
		date := emitted.Format("2006-01-02")
		if r.Method == "GET" {
			rows, err := db.QueryContext(r.Context(), `SELECT date,number,type,request_id,jornada_id,emitted_at FROM jornada_turns WHERE jornada_id=(SELECT id FROM jornadas WHERE closed_at IS NULL) AND state='waiting' ORDER BY position,number`)
			if err != nil {
				fail(503, "service unavailable")
				return
			}
			defer rows.Close()
			turns := []Turn{}
			for rows.Next() {
				var t Turn
				if err = rows.Scan(&t.Date, &t.Number, &t.Type, &t.RequestID, &t.JornadaID, &t.EmittedAt); err != nil {
					fail(503, "service unavailable")
					return
				}
				turns = append(turns, t)
			}
			if rows.Err() != nil {
				fail(503, "service unavailable")
				return
			}
			_ = json.NewEncoder(w).Encode(turns)
			return
		}
		// Decode tokens explicitly so duplicate keys are rejected as well as unknown fields.
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		token, err := decoder.Token()
		if err != nil || token != json.Delim('{') {
			fail(400, "invalid request")
			return
		}
		fields := map[string]string{}
		for decoder.More() {
			key, e := decoder.Token()
			if e != nil {
				fail(400, "invalid request")
				return
			}
			name, ok := key.(string)
			if !ok || (name != "type" && name != "requestId") {
				fail(400, "invalid request")
				return
			}
			if _, exists := fields[name]; exists {
				fail(400, "invalid request")
				return
			}
			var value string
			if decoder.Decode(&value) != nil {
				fail(400, "invalid request")
				return
			}
			fields[name] = value
		}
		token, err = decoder.Token()
		var extra any
		if err != nil || token != json.Delim('}') || decoder.Decode(&extra) != io.EOF || (fields["type"] != "CONTROL" && fields["type"] != "CONSULTA NUEVA") || !requestIDPattern.MatchString(fields["requestId"]) {
			fail(400, "invalid request")
			return
		}
		tx, err := db.BeginTx(r.Context(), nil)
		if err != nil {
			fail(503, "service unavailable")
			return
		}
		defer tx.Rollback()
		// First statement acquires SQLite's writer lock, including across processes.
		if err = lockJornada(tx); err != nil {
			fail(503, "service unavailable")
			return
		}
		t := Turn{}
		err = tx.QueryRowContext(r.Context(), `SELECT date,number,type,request_id,jornada_id,emitted_at FROM jornada_turns WHERE request_id=?`, fields["requestId"]).Scan(&t.Date, &t.Number, &t.Type, &t.RequestID, &t.JornadaID, &t.EmittedAt)
		if err == nil {
			if t.Type != fields["type"] {
				fail(400, "requestId conflict")
				return
			}
		} else if errors.Is(err, sql.ErrNoRows) {
			timestamp := emitted.Format(time.RFC3339Nano)
			t = Turn{Date: date, Type: fields["type"], RequestID: fields["requestId"], EmittedAt: timestamp}
			err = tx.QueryRowContext(r.Context(), `UPDATE jornadas SET last_number=last_number+1 WHERE closed_at IS NULL RETURNING id,last_number`).Scan(&t.JornadaID, &t.Number)
			if err == nil {
				_, err = tx.ExecContext(r.Context(), `INSERT INTO jornada_turns(request_id,jornada_id,number,date,emitted_at,type,state,position) VALUES (?,?,?,?,?,?,'waiting',(SELECT COALESCE(MAX(position),0)+1 FROM jornada_turns WHERE jornada_id=?))`, t.RequestID, t.JornadaID, t.Number, t.Date, t.EmittedAt, t.Type, t.JornadaID)
				if err == nil {
					err = recordJornadaEvent(tx, t.JornadaID, t.RequestID, "issued", t.EmittedAt)
				}
			}
		}
		if err != nil {
			fail(503, "service unavailable")
			return
		}
		if tx.Commit() != nil {
			fail(503, "service unavailable")
			return
		}
		// The ticket transaction has committed before any printer network I/O.
		if p != nil {
			_, _ = p.attempt(t.RequestID, "original:"+t.RequestID, "original")
		}
		if security != nil {
			t.PrintToken = security.printToken(t.RequestID)
		}
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(t)
	})
}
