package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Only ASCII is emitted. Variable data comes exclusively from stored tickets;
// filtering also protects receipts migrated from older databases.
func receiptBytes(t Turn) []byte {
	safe := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r < 32 || r > 126 {
				return -1
			}
			return r
		}, s)
	}
	stamp := t.EmittedAt
	if stamp == "" {
		stamp = t.Date + " (hora no registrada)"
	}
	return []byte(fmt.Sprintf("\x1b@\x1bt\x00\x1ba\x01\x1bE\x01CONSULTORIO\x1bE\x00\nTURNO\n\x1d!\x11%03d\x1d!\x00\n%s\nJornada %d\n%s\nEspera tu atencion en la sala.\n\x1bd\x04\x1dV\x00", t.Number, safe(t.Type), t.JornadaID, safe(stamp)))
}

type PrintAttempt struct {
	ID        int64  `json:"id"`
	RequestID string `json:"requestId"`
	Kind      string `json:"kind"`
	Status    string `json:"status"`
	CreatedAt string `json:"createdAt"`
}
type printer struct {
	db      *sql.DB
	address string
	mu      sync.Mutex
}

func newPrinter(db *sql.DB, address string) (*printer, error) {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS print_attempts(id INTEGER PRIMARY KEY AUTOINCREMENT, turn_id TEXT NOT NULL, request_id TEXT NOT NULL, kind TEXT NOT NULL, status TEXT NOT NULL, created_at TEXT NOT NULL, UNIQUE(kind,request_id)); CREATE UNIQUE INDEX IF NOT EXISTS print_original ON print_attempts(turn_id) WHERE kind='original';`)
	return &printer{db: db, address: address}, err
}
func (p *printer) ticket(id string) (Turn, error) {
	var t Turn
	err := p.db.QueryRow(`SELECT date,number,type,request_id,jornada_id,emitted_at FROM jornada_turns WHERE request_id=?`, id).Scan(&t.Date, &t.Number, &t.Type, &t.RequestID, &t.JornadaID, &t.EmittedAt)
	return t, err
}

var errPrintConflict = errors.New("requestId conflict")

// An unknown claim is durable BEFORE opening a socket. A crash at any point
// leaves it unknown, never eligible for automatic replay, even across processes.
func (p *printer) attempt(turnID, id, kind string) (PrintAttempt, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	t, err := p.ticket(turnID)
	if err != nil {
		return PrintAttempt{}, err
	}
	result, err := p.db.Exec(`INSERT INTO print_attempts(turn_id,request_id,kind,status,created_at) VALUES(?,?,?,'unknown',?) ON CONFLICT DO NOTHING`, turnID, id, kind, time.Now().Format(time.RFC3339Nano))
	if err != nil {
		return PrintAttempt{}, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return PrintAttempt{}, err
	}
	var a PrintAttempt
	var storedTurn string
	err = p.db.QueryRow(`SELECT id,turn_id,request_id,kind,status,created_at FROM print_attempts WHERE kind=? AND request_id=?`, kind, id).Scan(&a.ID, &storedTurn, &a.RequestID, &a.Kind, &a.Status, &a.CreatedAt)
	if err != nil {
		return a, err
	}
	if storedTurn != turnID {
		return a, errPrintConflict
	}
	if count == 0 {
		return a, nil
	}
	status := "disabled"
	if p.address != "" {
		status = sendReceipt(p.address, receiptBytes(t))
	}
	_, err = p.db.Exec(`UPDATE print_attempts SET status=? WHERE id=?`, status, a.ID)
	if err != nil {
		return a, err
	}
	a.Status = status
	return a, nil
}
func sendReceipt(address string, payload []byte) string {
	deadline := time.Now().Add(2 * time.Second)
	conn, err := net.DialTimeout("tcp", address, 2*time.Second)
	if err != nil {
		return "failed"
	}
	defer conn.Close()
	if conn.SetWriteDeadline(deadline) != nil {
		return "failed"
	}
	return writeReceipt(conn, payload)
}
func writeReceipt(w io.Writer, b []byte) string {
	written := 0
	for len(b) > 0 {
		n, err := w.Write(b)
		if n < 0 || n > len(b) {
			return "unknown"
		}
		written += n
		b = b[n:]
		if err != nil || n == 0 {
			if written == 0 {
				return "failed"
			}
			return "unknown"
		}
	}
	return "sent"
}
func (p *printer) handler(securities ...*security) http.Handler {
	var security *security
	if len(securities) > 0 {
		security = securities[0]
	}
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
		if r.Method == "GET" {
			values, e := parsePrintQuery(r)
			if e != nil {
				fail(400, "invalid request")
				return
			}
			id := values
			if security != nil && !security.authorizePrint(w, r, id) {
				return
			}
			if _, e = p.ticket(id); errors.Is(e, sql.ErrNoRows) {
				fail(404, "turn not found")
				return
			} else if e != nil {
				fail(503, "service unavailable")
				return
			}
			rows, e := p.db.Query(`SELECT id,request_id,kind,status,created_at FROM print_attempts WHERE turn_id=? AND (kind='original' OR id=(SELECT MAX(id) FROM print_attempts WHERE turn_id=?)) ORDER BY id`, id, id)
			if e != nil {
				fail(503, "service unavailable")
				return
			}
			defer rows.Close()
			var original, latest *PrintAttempt
			for rows.Next() {
				a := new(PrintAttempt)
				if rows.Scan(&a.ID, &a.RequestID, &a.Kind, &a.Status, &a.CreatedAt) != nil {
					fail(503, "service unavailable")
					return
				}
				if a.Kind == "original" {
					original = a
				}
				latest = a
			}
			if rows.Err() != nil {
				fail(503, "service unavailable")
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"original": original, "latest": latest})
			return
		}
		if r.URL.RawQuery != "" {
			fail(400, "invalid request")
			return
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		token, e := d.Token()
		if e != nil || token != json.Delim('{') {
			fail(400, "invalid request")
			return
		}
		fields := map[string]string{}
		for d.More() {
			k, e := d.Token()
			name, ok := k.(string)
			if e != nil || !ok || (name != "turnId" && name != "requestId") {
				fail(400, "invalid request")
				return
			}
			if _, exists := fields[name]; exists {
				fail(400, "invalid request")
				return
			}
			var v string
			if d.Decode(&v) != nil {
				fail(400, "invalid request")
				return
			}
			fields[name] = v
		}
		token, e = d.Token()
		var extra any
		if e != nil || token != json.Delim('}') || d.Decode(&extra) != io.EOF || !requestIDPattern.MatchString(fields["turnId"]) || !requestIDPattern.MatchString(fields["requestId"]) {
			fail(400, "invalid request")
			return
		}
		if security != nil && !security.authorizePrint(w, r, fields["turnId"]) {
			return
		}
		a, e := p.attempt(fields["turnId"], fields["requestId"], "reprint")
		if errors.Is(e, sql.ErrNoRows) {
			fail(404, "turn not found")
			return
		}
		if errors.Is(e, errPrintConflict) {
			fail(409, "requestId conflict")
			return
		}
		if e != nil {
			fail(503, "service unavailable")
			return
		}
		_ = json.NewEncoder(w).Encode(a)
	})
}
func parsePrintQuery(r *http.Request) (string, error) {
	q, e := url.ParseQuery(r.URL.RawQuery)
	if e != nil || len(q) != 1 || len(q["turnId"]) != 1 || !requestIDPattern.MatchString(q.Get("turnId")) {
		return "", errors.New("invalid request")
	}
	return q.Get("turnId"), nil
}
