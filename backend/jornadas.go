package main

import (
	"database/sql"
	"time"
)

// Jornada tables are the new source of truth. Legacy tables remain intact for
// audit/recovery; the marker and every backfilled row commit in one transaction.
func initJornadas(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`CREATE TABLE IF NOT EXISTS jornadas (id INTEGER PRIMARY KEY AUTOINCREMENT,opened_at TEXT NOT NULL,closed_at TEXT,last_number INTEGER NOT NULL DEFAULT 0);
 CREATE UNIQUE INDEX IF NOT EXISTS one_open_jornada ON jornadas((1)) WHERE closed_at IS NULL;
 CREATE TABLE IF NOT EXISTS jornada_turns (request_id TEXT PRIMARY KEY,jornada_id INTEGER NOT NULL REFERENCES jornadas(id),number INTEGER NOT NULL,date TEXT NOT NULL,emitted_at TEXT NOT NULL,type TEXT NOT NULL CHECK(type IN ('CONSULTA NUEVA','CONTROL')),state TEXT NOT NULL CHECK(state IN ('waiting','active','finished','absent','unserved')),position INTEGER NOT NULL,UNIQUE(jornada_id,number));
 CREATE UNIQUE INDEX IF NOT EXISTS one_jornada_active ON jornada_turns(state) WHERE state='active';
 CREATE TABLE IF NOT EXISTS jornada_events (id INTEGER PRIMARY KEY AUTOINCREMENT,jornada_id INTEGER NOT NULL,turn_id TEXT NOT NULL,action TEXT NOT NULL,event_at TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS jornada_requests (request_id TEXT PRIMARY KEY,payload TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS jornada_migrations (name TEXT PRIMARY KEY);`)
	if err != nil {
		return err
	}
	var migrated int
	if err = tx.QueryRow(`SELECT COUNT(*) FROM jornada_migrations WHERE name='legacy-v1'`).Scan(&migrated); err != nil {
		return err
	}
	if migrated != 0 {
		return tx.Commit()
	}
	var current sql.NullString
	err = tx.QueryRow(`SELECT COALESCE((SELECT t.date FROM turns t JOIN turn_lifecycle l ON l.turn_id=t.request_id WHERE l.state='active'),(SELECT MAX(date) FROM (SELECT date FROM turns UNION SELECT date FROM turn_sequences)))`).Scan(&current)
	if err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT d.date,MAX(COALESCE(s.last_number,0),COALESCE((SELECT MAX(number) FROM turns WHERE date=d.date),0)) FROM (SELECT date FROM turns UNION SELECT date FROM turn_sequences) d LEFT JOIN turn_sequences s ON s.date=d.date ORDER BY d.date`)
	if err != nil {
		return err
	}
	type legacyDay struct {
		date string
		last int
	}
	days := []legacyDay{}
	for rows.Next() {
		var d legacyDay
		if err = rows.Scan(&d.date, &d.last); err != nil {
			break
		}
		days = append(days, d)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return err
	}
	migratedAt := time.Now().Format(time.RFC3339Nano)
	for _, day := range days {
		var closed any = migratedAt
		if day.date == current.String {
			closed = nil
		}
		result, e := tx.Exec(`INSERT INTO jornadas(opened_at,closed_at,last_number) VALUES (?,?,?)`, day.date, closed, day.last)
		if e != nil {
			return e
		}
		id, e := result.LastInsertId()
		if e != nil {
			return e
		}
		// Legacy dates have no emission time; an empty emitted_at means unknown,
		// never an invented midnight timestamp. Archived waiting remains unserved.
		_, err = tx.Exec(`INSERT INTO jornada_turns(request_id,jornada_id,number,date,emitted_at,type,state,position) SELECT t.request_id,?,t.number,t.date,'',t.type,CASE WHEN l.state='waiting' AND ? IS NOT NULL THEN 'unserved' ELSE l.state END,l.position FROM turns t JOIN turn_lifecycle l ON l.turn_id=t.request_id WHERE t.date=?`, id, closed, day.date)
		if err != nil {
			return err
		}
	}
	if !current.Valid {
		if _, err = tx.Exec(`INSERT INTO jornadas(opened_at) VALUES (?)`, migratedAt); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`INSERT INTO jornada_events(id,jornada_id,turn_id,action,event_at) SELECT e.id,t.jornada_id,e.turn_id,e.action,'' FROM queue_events e JOIN jornada_turns t ON t.request_id=e.turn_id;
 INSERT INTO jornada_migrations(name) VALUES ('legacy-v1');`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func lockJornada(tx *sql.Tx) error {
	_, err := tx.Exec(`UPDATE jornadas SET last_number=last_number WHERE closed_at IS NULL`)
	return err
}

func recordJornadaEvent(tx *sql.Tx, jornadaID int64, turnID, action, timestamp string) error {
	_, err := tx.Exec(`INSERT INTO jornada_events(jornada_id,turn_id,action,event_at) VALUES (?,?,?,?)`, jornadaID, turnID, action, timestamp)
	return err
}

type JornadaHistory struct {
	JornadaID int64            `json:"jornadaId"`
	OpenedAt  string           `json:"openedAt"`
	ClosedAt  string           `json:"closedAt"`
	Issued    int              `json:"issued"`
	Finished  int              `json:"finished"`
	Absent    int              `json:"absent"`
	Unserved  int              `json:"unserved"`
	Turns     []HistoricalTurn `json:"turns"`
}
type HistoricalTurn struct {
	Turn
	State string `json:"state"`
}

func loadHistory(tx *sql.Tx, id int64) (JornadaHistory, error) {
	h := JornadaHistory{JornadaID: id, Turns: []HistoricalTurn{}}
	err := tx.QueryRow(`SELECT opened_at,COALESCE(closed_at,'') FROM jornadas WHERE id=?`, id).Scan(&h.OpenedAt, &h.ClosedAt)
	if err != nil {
		return h, err
	}
	rows, err := tx.Query(`SELECT date,number,type,request_id,jornada_id,emitted_at,state FROM jornada_turns WHERE jornada_id=? ORDER BY number`, id)
	if err != nil {
		return h, err
	}
	defer rows.Close()
	for rows.Next() {
		var t HistoricalTurn
		if err = rows.Scan(&t.Date, &t.Number, &t.Type, &t.RequestID, &t.JornadaID, &t.EmittedAt, &t.State); err != nil {
			return h, err
		}
		h.Issued++
		switch t.State {
		case "finished":
			h.Finished++
		case "absent":
			h.Absent++
		case "unserved":
			h.Unserved++
		}
		h.Turns = append(h.Turns, t)
	}
	return h, rows.Err()
}
