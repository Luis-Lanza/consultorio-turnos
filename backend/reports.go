package main

import (
	"database/sql"
	"net/http"
	"net/url"
	"time"
)

type reportSummary struct {
	Issued          int      `json:"issued"`
	Finished        int      `json:"finished"`
	New             int      `json:"new"`
	Control         int      `json:"control"`
	Absent          int      `json:"absent"`
	Unserved        int      `json:"unserved"`
	Waiting         int      `json:"waiting"`
	Active          int      `json:"active"`
	MeanWaitMinutes *float64 `json:"meanWaitMinutes"`
	KnownWaitCount  int      `json:"knownWaitCount"`
}
type reportTurn struct {
	Date        string   `json:"date"`
	Number      int      `json:"number"`
	JornadaID   int64    `json:"jornadaId"`
	Type        string   `json:"type"`
	State       string   `json:"state"`
	EmittedAt   *string  `json:"emittedAt"`
	FirstCallAt *string  `json:"firstCallAt"`
	FinishedAt  *string  `json:"finishedAt"`
	WaitMinutes *float64 `json:"waitMinutes"`
}
type reportResponse struct {
	From    string        `json:"from"`
	To      string        `json:"to"`
	Summary reportSummary `json:"summary"`
	Turns   []reportTurn  `json:"turns"`
}

func reportTimestamp(value string) *string {
	if _, err := time.Parse(time.RFC3339Nano, value); err != nil {
		return nil
	}
	return &value
}

func reportsHandler(db *sql.DB) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			w.Header().Set("Allow", "GET")
			securityError(w, 405, "method not allowed")
			return
		}
		q, err := url.ParseQuery(r.URL.RawQuery)
		validDate := func(s string) bool {
			d, e := time.Parse("2006-01-02", s)
			return e == nil && d.Year() >= 1 && d.Format("2006-01-02") == s
		}
		from, to := q.Get("from"), q.Get("to")
		if err != nil || len(q) != 2 || len(q["from"]) != 1 || len(q["to"]) != 1 || !validDate(from) || !validDate(to) || from > to {
			securityError(w, 400, "invalid request")
			return
		}
		tx, err := db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			securityError(w, 503, "service unavailable")
			return
		}
		defer tx.Rollback()
		// Two set-based reads share a single snapshot. Event order, not wall-clock
		// sorting, selects the first actual call, even after recalls/reinstatement.
		events, err := tx.QueryContext(r.Context(), `SELECT e.turn_id,e.action,e.event_at FROM jornada_events e JOIN jornada_turns t ON t.request_id=e.turn_id WHERE t.date>=? AND t.date<=? AND e.action IN ('next','finish') ORDER BY e.id`, from, to)
		if err != nil {
			securityError(w, 503, "service unavailable")
			return
		}
		calls, finishes := map[string]string{}, map[string]string{}
		for events.Next() {
			var id, action, at string
			if err = events.Scan(&id, &action, &at); err != nil {
				break
			}
			target := calls
			if action == "finish" {
				target = finishes
			}
			if _, exists := target[id]; !exists {
				target[id] = at
			}
		}
		if err == nil {
			err = events.Err()
		}
		events.Close()
		if err != nil {
			securityError(w, 503, "service unavailable")
			return
		}
		rows, err := tx.QueryContext(r.Context(), `SELECT request_id,date,number,jornada_id,type,state,emitted_at FROM jornada_turns WHERE date>=? AND date<=? ORDER BY date,emitted_at,jornada_id,number,request_id`, from, to)
		if err != nil {
			securityError(w, 503, "service unavailable")
			return
		}
		out := reportResponse{From: from, To: to, Turns: []reportTurn{}}
		sumWait := 0.0
		for rows.Next() {
			var id, emitted string
			var t reportTurn
			if err = rows.Scan(&id, &t.Date, &t.Number, &t.JornadaID, &t.Type, &t.State, &emitted); err != nil {
				break
			}
			t.EmittedAt = reportTimestamp(emitted)
			t.FirstCallAt = reportTimestamp(calls[id])
			t.FinishedAt = reportTimestamp(finishes[id])
			if t.EmittedAt != nil && t.FirstCallAt != nil {
				start, _ := time.Parse(time.RFC3339Nano, *t.EmittedAt)
				call, _ := time.Parse(time.RFC3339Nano, *t.FirstCallAt)
				wait := call.Sub(start).Minutes()
				if wait >= 0 {
					t.WaitMinutes = &wait
					sumWait += wait
					out.Summary.KnownWaitCount++
				} else {
					t.FirstCallAt = nil
				}
			}
			if t.FinishedAt != nil {
				finish, _ := time.Parse(time.RFC3339Nano, *t.FinishedAt)
				if t.EmittedAt != nil {
					start, _ := time.Parse(time.RFC3339Nano, *t.EmittedAt)
					if finish.Before(start) {
						t.FinishedAt = nil
					}
				}
				if t.FinishedAt != nil && t.FirstCallAt != nil {
					call, _ := time.Parse(time.RFC3339Nano, *t.FirstCallAt)
					if finish.Before(call) {
						t.FinishedAt = nil
					}
				}
			}
			s := &out.Summary
			s.Issued++
			switch t.State {
			case "finished":
				s.Finished++
				if t.Type == "CONSULTA NUEVA" {
					s.New++
				} else {
					s.Control++
				}
			case "absent":
				s.Absent++
			case "unserved":
				s.Unserved++
			case "waiting":
				s.Waiting++
			case "active":
				s.Active++
			}
			out.Turns = append(out.Turns, t)
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
		if err != nil {
			securityError(w, 503, "service unavailable")
			return
		}
		if out.Summary.KnownWaitCount > 0 {
			mean := sumWait / float64(out.Summary.KnownWaitCount)
			out.Summary.MeanWaitMinutes = &mean
		}
		securityJSON(w, 200, out)
	})
}
