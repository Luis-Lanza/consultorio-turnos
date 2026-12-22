# Consultorio Turnos — tickets, attention and waiting-room display

React + Go + SQLite, inspired by `design/consultorio-turnos/05-pastel-consultorio.html`. Open `/turnos` on the tablet to issue a ticket; `/personal` calls, repeats, finishes and manages absent tickets; `/pantalla` shows the active number and recent calls. Staff access uses one local account (`personal`). Tablet issuance and the minimal TV display remain public; administrative APIs require a staff session. This remains a development deployment: HTTP is not encrypted. Never expose development services publicly or use personal data.

## Routes and interaction

- `/`: entry links and the existing API/SQLite health check with retry.
- `/turnos`: patient-only view, no administrative navigation or personal information. Both visit types share the current manual jornada's sequence. The ticket identifies its jornada and original emission date/time. Submission disables both buttons. Uncertain requests persist in session storage across reloads: the pending visit type is shown explicitly with **Recuperar turno pendiente**, and both new-type buttons stay disabled until recovery succeeds. Recovery reuses the original type and identity, never silently substitutes it for a newly selected type. Invalid saved data blocks issuance and asks for assistance; unresolved requests are never discarded automatically. IDs use 16 cryptographically random bytes (`crypto.getRandomValues`), compatible with trusted HTTP LAN tests without `randomUUID` or a secure-context requirement. If secure randomness is unavailable, an explicit error prevents issuance; there is no weak-random fallback. A native, titled dialog shows the zero-padded number, closes manually or after 10 seconds, and shows the stored ESC/POS transport status with contextual same-ticket reprinting. The timer pauses during explicit reprinting and restarts at 10 seconds afterward. No physical printing is claimed.
- `/personal`: password-protected attention desk, with session loading, login and signout. An expired session returns to login, discards pending desk actions and requires checking server state again; actions are never automatically replayed. The peach active card offers **Finalizar atención**, **Volver a llamar**, and **Marcar ausente**. **Llamar al siguiente** is disabled while someone is active. Waiting/absent selectors include counts; **Reincorporar** puts an absent ticket at the end with its original number. Compact totals distinguish issued tickets from finished consultations. Impossible, uncertain and in-flight actions are disabled; **Recuperar acción pendiente** retries the identical action after a network failure. A rejected stale action asks staff to check the refreshed state, never silently targets another patient. The jornada banner shows its identifier and opening time. **Cerrar jornada** opens a titled confirmation dialog with the waiting, finished and absent counts; cancellation is focused by default. Closing is disabled during active attention, connection errors or an unresolved action. If the queue changes while confirming, cancel and review the new counts. Confirmed closure preserves history and immediately opens a new jornada whose next ticket is **001**, even on the same calendar date.
- `/pantalla`: patient-facing display without an administrative menu. A large peach number and labeled pastel recent-call cards follow server state. Repeating the same number creates a new call event and a single gentle emphasis, disabled under reduced-motion preferences. No audio, flashing or continuous motion.
- Both views poll 2.5 seconds after each completed fetch (not WebSockets), without overlapping polls; 10-second timeouts and unmount cleanup abort requests. Errors label retained data as potentially stale and block new staff actions. Action identities survive network retries while the desk remains open; after a reload, inspect server state before acting again.
- `/reportes`: same protected staff account, with attention/report navigation and logout. Choose **Desde** and **Hasta**, then **Consultar** (no polling or per-keystroke requests). Mint finalized consultations split CONSULTA NUEVA/CONTROL; issued, absent, unserved, waiting and active totals remain separate. The full historical detail includes date, number, jornada, type/state, original emission/first call/finish and wait. Loading, error and empty states are explicit; changing filters clears old results and aborts pending requests. No exports, charts or personal data.

## Staff access: configure locally first

No password is created by default. An unconfigured server starts with staff operations locked; login returns **503** `setup_required`. There is no public setup/reset endpoint, signup, email flow, role model or additional user.

Stop the backend first. In a private terminal, from `backend/`, set the password in the same database the server uses:

```sh
go run . -db data/consultorio.db -set-staff-password
```

Enter the password twice when prompted (12–128 **bytes**). **This dependency-free portable stdin fallback echoes terminal input.** Do not use a shared/recorded terminal or shell pipelines; do not put passwords in command arguments, environment variables, chat or files. The command stores a random 16-byte salt and PBKDF2-HMAC-SHA256 hash (600,000 iterations), revokes all sessions and exits without starting HTTP. It never prints the password. A no-echo terminal reader remains a hardening follow-up. No live password has been provisioned by this change.

Start normally with `go run .`, then visit `/personal` and use username **personal**. The opaque 256-bit cookie is HttpOnly, SameSite=Strict, Path=/, expires after eight hours server-side, and survives backend restarts. Only its SHA256 hash is stored. Login rotates the current browser's token; logout and password changes revoke sessions. Neither passwords nor session cookies are stored in browser storage. CSRF values remain in memory only.

| Flag | Default / purpose |
| --- | --- |
| `-set-staff-password` | Read password twice from bounded stdin, update database, revoke sessions and exit |
| `-staff-origins` | Comma-separated exact browser origins; defaults to `http://localhost:5173,http://127.0.0.1:5173,http://luis-ai:5173` |
| `-staff-secure-cookie` | Default false for trusted local HTTP; enable for browser-facing HTTPS only |

For staff use over a trusted LAN, explicitly include its browser origin, for example `-staff-origins http://localhost:5173,http://127.0.0.1:5173,http://luis-ai:5173,http://192.168.1.20:5173`. There are no wildcard origins or trusted forwarded headers. Tablet issuance does not require adding a staff origin. HTTP LAN traffic, including passwords/cookies, is **not encrypted**; use HTTPS or a trusted SSH tunnel. Secure cookies alone do not configure TLS. Vite's same-origin proxy preserves the browser Origin; fetch uses same-origin credentials. No wildcard CORS is enabled.

### Authentication and public display API

- `POST /api/auth/login`: exactly `{"username":"personal","password":"…"}`, trusted **Origin** and `X-Staff-Request: 1`. Returns `{username, csrfToken}` plus cookie. Wrong credentials return **401** `invalid credentials`, independent of which field was wrong. Malformed/duplicate/unknown fields and bodies over 1024 bytes return **400** `invalid request`.
- `GET /api/auth/session`: returns `{username, csrfToken}` for the current session; **401** otherwise. No query parameters or state changes.
- `POST /api/auth/logout`: empty body, trusted Origin and session's **X-CSRF-Token**. Revokes the session and expires its cookie.
- Staff `POST /api/actions` and staff `POST /api/print` require trusted Origin plus session CSRF. Missing/foreign Origin or incorrect CSRF returns **403** `forbidden`; missing/expired sessions return **401** `authentication required`. Rejected requests do not mutate tickets or print attempts. Authentication endpoints reject unsupported methods with **405** and `Allow`.
- Login throttling uses actual socket source IP, not forwarded headers: five attempts per minute per IP, thirty globally and at most two password derivations in flight. Counters have bounded memory; excess attempts return **429** `too many attempts` with `Retry-After: 60`. Limits are process-local, reset on restart and are not a distributed abuse-defense service.
- Public `GET /api/display`: only `{jornadaId, active, recent}`. Active/recent entries contain number, type and jornada; recent entries add event ID. No request IDs, timestamps, queue, absent tickets, totals, session values or print capabilities. `/pantalla` polls this endpoint, not private state.
- Public `POST /api/turns` still issues tickets and returns their stable `printToken`; same-ID/type recovery, including legacy ticket retries, returns the same capability without allocating another number. The HMAC signing secret is generated and retained separately in SQLite `auth_settings`, never sent to browsers or printed on receipts. Keep request identities/capabilities private; they are bearer permissions for that ticket's printing.

Health, issuance and minimal display remain public. Protecting staff navigation alone is not the boundary: the server gates private state, queue/history and actions. `/reportes` and `/api/reports` require the same staff session; a ticket printing capability grants no report access. Back up/protect the database as sensitive credential material; do not share it or run obsolete unauthenticated binaries against it.

## Ticket API

`POST /api/turns` accepts exactly `{"type":"CONSULTA NUEVA","requestId":"unique-client-id"}` or type `CONTROL`. IDs contain 1–80 ASCII letters, digits, underscores or hyphens. Returns **201**, for example:

```json
{"date":"2026-10-30","number":1,"type":"CONSULTA NUEVA","requestId":"unique-client-id","jornadaId":1,"emittedAt":"2026-10-30T23:59:00-03:00","printToken":"opaque-ticket-print-capability"}
```

Number presentation (`001`) belongs to the UI. Use `requestId` as the stable ticket identity, never number/date: multiple jornadas can issue `001` on the same calendar date.

The request ID is globally unique: same ID and type returns the original ticket with 201, including after midnight or restart; another type returns **400** `{"error":"requestId conflict"}`. Malformed JSON, duplicate/unknown fields, invalid types/IDs, trailing values and bodies over 2048 bytes return **400** `{"error":"invalid request"}` without allocating a number. Other methods return **405** `{"error":"method not allowed"}`, `Allow: GET, POST`. Storage failures return **503** `{"error":"service unavailable"}` without private details.

Authenticated `GET /api/turns` returns only the current jornada's **waiting** tickets in FIFO queue-position order, or `[]`. Active, finished, absent and unserved tickets are excluded. Reinstating `001` behind `003` does not renumber either ticket or allocate another issued number. New issuance always joins the end, even after reinstatements.

## Historical reports

Authenticated `GET /api/reports?from=2026-10-01&to=2026-10-31` accepts exactly one `from` and one `to`, real dates in exact `YYYY-MM-DD` format, with `from <= to`. Both boundaries use the original persisted `jornada_turns.date`, inclusive. Finishing or closing after midnight never shifts a ticket to another date. There is no arbitrary day-range limit, pagination or silent truncation: all matching tickets are returned. Large ranges can take more memory/time; narrow dates when needed.

Response: `{from, to, summary, turns}`. Summary contains `issued`, `finished`, `new`, `control`, `absent`, `unserved`, `waiting`, `active`, `meanWaitMinutes` (nullable) and `knownWaitCount`. `new` and `control` count only finished consultations; `issued = finished + absent + unserved + waiting + active`. Closed jornadas retain their finalized counts. Recalls, reinstatement, issuance retries and print copies never add consultations.

Each detail contains `{date, number, jornadaId, type, state, emittedAt, firstCallAt, finishedAt, waitMinutes}`. Date + jornada + number identify a row, including reused numbers on the same date. Order is stored date, emission metadata, jornada, number, then private identity as a stable tie-breaker (identity is not returned). First call is the earliest `next` by persisted event ID, not a recall or later call after reinstatement; finish is the earliest `finish`. Timestamp strings preserve the original server offset without browser timezone conversion. Configure the server timezone consistently; cohorts use the saved date, not UTC or the browser date.

Unknown legacy timestamps and malformed timestamps are `null`, never invented midnight. Negative emission-to-call timing makes the call/wait unknown; invalid finish chronology makes finish unknown. A known timestamp can still appear when a different timestamp is missing. Wait is minutes from valid emission to first call, including zero, averaged only over rows with known nonnegative wait; no eligible rows yields `null`. UI says **No registrada** for unknown times. All summary/detail reads share one read-only transaction snapshot, with two parameterized set-based queries, no schema changes or writes, no PII/session/print capabilities.

Missing, duplicate, unknown or malformed parameters (including reversed dates) return **400** `invalid request`; unauthenticated requests return **401** `authentication required`. Authenticated unsupported methods return **405** `method not allowed`, `Allow: GET`, without requiring mutation CSRF. Storage failures return **503** `service unavailable`. Responses use `Cache-Control: no-store`. Rejections do not change tickets, counters or events.

## ESC/POS printing (development only)

Start the backend with `go run . -printer-address 127.0.0.1:9100` to send receipts to the TCP emulator. The default empty flag disables printing. Only the server chooses the TCP destination; clients cannot supply a host or port. Public print status and explicit reprinting require the issued ticket's `printToken` in the **X-Print-Token** header, never in the URL. It authorizes only that ticket's printing, not staff operations. Staff sessions can inspect any known ticket; staff reprints also require Origin and CSRF validation. Keep development printing on trusted networks.

After ticket issuance commits, one automatic attempt is durably claimed before opening a socket. Retrying the original issuance never sends another receipt. Each receipt uses one connection, serialized per backend process, with a two-second dial/write deadline; partial writes are handled without replay. Printing never holds the queue transaction, allocates another number, changes lifecycle, or rolls back an issued ticket. Additive `print_attempts` records preserve original/latest outcomes without changing legacy tables. Run only one backend printer process per destination to preserve serialization.

`GET /api/print?turnId=ticket-request-id` returns `{original, latest}` (each nullable), with attempt fields `id`, `requestId`, `kind`, `status`, `createdAt`. It accepts exactly one valid `turnId` query parameter. `POST /api/print` accepts exactly `{"turnId":"ticket-request-id","requestId":"stable-copy-id"}` and returns the attempt with **200**. Reuse the same copy ID to recover an uncertain HTTP response: concurrent/repeated requests do not resend bytes. A fresh copy ID explicitly requests another copy of the original stored ticket, preserving its number, type, jornada and original timestamp. A disabled original attempt does not prevent a later explicit reprint after configuration.

| Status | Meaning |
| --- | --- |
| `disabled` | No destination configured; no socket opened |
| `failed` | Connection failed or no payload bytes accepted; ticket remains valid |
| `unknown` | Durable claim in progress/interrupted or partial write; a copy may exist |
| `sent` | All bytes accepted by TCP transport, **not physical printing acknowledgement** |

A claim is stored as `unknown` before I/O and is never automatically replayed after interruption. Even a crash before opening the socket may remain unknown; this conservative boundary avoids duplicate receipts. Final-status database failure can likewise leave unknown. There is no printer acknowledgement, delivery proof or automatic retry. Explicit new copies can duplicate an already received receipt; the UI warns about this and offers identity-preserving recovery after uncertain HTTP responses while its control remains mounted. Closing/reloading loses that client recovery identity; inspect stored status before choosing another copy.

JSON duplicate/unknown/missing fields, invalid IDs, trailing values, query parameters on POST and bodies over 2048 bytes return **400** `invalid request`; missing ticket is **404** `turn not found`; conflicting copy identity is **409** `requestId conflict`; database errors are **503** `service unavailable`. Other methods return **405**, `Allow: GET, POST`. Errors never expose the configured destination. IDs use the existing 1–80 ASCII letter/digit/underscore/hyphen rule. Original and explicit-copy identity namespaces are separate.

Receipts initialize ESC/POS, select codepage 0 with ASCII-safe Spanish text, center the heading and type, enlarge the zero-padded number, include jornada/original emission time, feed and cut. No images/barcodes or encoder dependency are needed. Legacy tickets without timestamps explicitly say the time was not recorded. The UI retains Spanish accents.

### Local emulator and receipt viewer

The development emulator is [`escpos-emulator`](https://github.com/lezram/escpos-emulator), pinned to **0.3.0** under `tools/escpos-emulator/`. It parses raw ESC/POS TCP data and emulates an Epson TM-M30III with 80 mm paper; it is not proof of compatibility with an actual printer. Unlike the initially considered Windows/macOS VirtualESCPOS app, this Node-based viewer also runs in the current Linux development environment.

From the repository root, in an additional terminal (PowerShell or Linux):

```sh
cd tools/escpos-emulator
npm ci
npm start
```

Then start Go from `backend/` with `go run . -printer-address 127.0.0.1:9100`. The emulator receives printer commands on TCP **9100** and its receipt viewer is **http://localhost:3000**. Leave the emulator running while testing. Installation needs internet once; runtime printing and viewing stay local. The emulator stores its receipts in memory, separately from the application's durable turn and print-attempt records.

For the existing SSH workflow, forward both web ports from Windows:

```sh
ssh -N -L 5173:127.0.0.1:5173 -L 3000:127.0.0.1:3000 luis@luis-ai
```

Open the app on `http://localhost:5173` and the receipt viewer on `http://localhost:3000`. No client-side tunnel for 9100 is needed: Go and the emulator communicate on the server. The upstream emulator binds its HTTP/TCP listeners to all interfaces and has no authentication; restrict it to a trusted development network/firewall and do not expose it publicly. The viewer's online/offline switch can be used to test a refused connection; an existing turn must remain issued when printing fails.

The viewer API includes `GET /api/printers` and `GET /api/printers/default/receipts/last`. A displayed receipt verifies that this emulator decoded the byte stream, not that paper physically printed or cut.

## Manual jornadas: midnight changes nothing

There is exactly one open jornada. It continues across midnight, process restarts and calendar dates until staff explicitly confirms **Cerrar jornada**. Midnight does **not** hide the active ticket, discard the queue or reset numbering. Emission dates/timestamps use the server's local timezone; configure that timezone consistently.

Closure requires no active attention: finish or mark that ticket absent first. In one transaction, all waiting tickets become **Sin atender** (`unserved`), absent/finished tickets retain their states, the old jornada receives a closure timestamp, and a new empty jornada opens with counter zero. Its next ticket is **001 immediately**, including on the same calendar date. Nothing is deleted. Previous-jornada absents cannot be reinstated into the new one. An old issued-ticket retry still returns the identical original ticket without consuming the new jornada's number.

Allocation uses a per-jornada counter, unique `(jornada_id, number)` and globally unique ticket request IDs, under SQLite's writer lock. Concurrent issuance and closure cannot lose tickets: issuance either commits in the old jornada (so staff must refresh/confirm the changed queue before closing it) or in the new one.

## Attention API

Authenticated `GET /api/state` returns `{jornadaId, openedAt, active, queue, absents, recent, revision, issued, finished}` for the current jornada, regardless of calendar date. `active` is a ticket or `null`; `queue` and `absents` contain tickets; `recent` contains at most three call events newest first, each with ticket fields plus `event` (monotonic ID) and `action` (`next` or `recall`). An identical number can appear twice when recalled. `revision` is the global event ID, including issuance/transitions/closure; `finished` alone counts consultations. Closing resets current totals, active display and recent calls, not historical data. No PII is collected.

`POST /api/actions` accepts **exactly** these five fields:

```json
{"action":"next","requestId":"unique-action-id","turnId":"ticket-request-id","jornadaId":1,"revision":3}
```

Use the latest state revision/current `jornadaId` and the expected ticket's original `requestId` as `turnId`. Action IDs follow the same 1–80 character rules as ticket IDs. Jornada IDs must be positive integers; revisions must be nonnegative integers. Legacy date-based action payloads are rejected, not silently reinterpreted. Successful actions return **200** with server state.

| Action | Required state | Effect |
| --- | --- | --- |
| `next` | Expected ticket is FIFO head; no active ticket | Waiting → active; records call |
| `recall` | Expected ticket is active | Records another call; no new ticket or consultation |
| `finish` | Expected ticket is active | Active → finished; adds exactly one consultation |
| `absent` | Expected ticket is active | Active → absent; adds no consultation |
| `reinstate` | Expected ticket is absent in the current jornada | Absent → waiting at queue end; original number retained |
| `close` | Expected jornada/revision is current; no active attention | Waiting → unserved; archive jornada and immediately open the next |

For `close`, send exactly **four** fields (no `turnId`):

```json
{"action":"close","requestId":"unique-close-id","jornadaId":1,"revision":8}
```

A committed close retried with its identical identity/payload returns the current state, even after more issuance or another closure; it never closes the new jornada. A different identity targeting the old jornada returns 409.

All transitions acquire SQLite's writer lock before reading revision/state and commit the state change, event and request identity together. Exactly one active ticket is enforced by a unique index. A successful request ID plus identical payload may be retried even after finishing or a restart: it returns current state without replaying the transition. Reusing that ID with a different payload is rejected. Rejected requests allocate no event, issued number or consultation and do not change queue order.

| Status | Exact `error` value | Recovery |
| --- | --- | --- |
| 400 | `invalid request` | Correct malformed, duplicate/unknown/missing fields, invalid IDs/actions/jornada IDs/revisions, trailing JSON or oversized body (2048 bytes max) |
| 404 | `turn not found` | Check expected ticket identity against current state |
| 409 | `state changed` | Refresh state and explicitly choose the action again |
| 409 | `invalid transition` | Resolve active attention or select a valid expected ticket |
| 409 | `jornada changed` | Refresh; do not target a closed jornada or its tickets |
| 409 | `active attention` | Finish or mark the active ticket absent before closing |
| 409 | `requestId conflict` | Do not reuse an action identity for a different payload |
| 405 | `method not allowed` | `Allow: GET` for state, `Allow: POST` for actions |
| 503 | `service unavailable` | Recover using the identical payload/identity after availability returns |

Errors are JSON objects, for example `{"error":"state changed"}`; responses disable caching. Rejections leave stored state, event IDs and counters unchanged.

### Bounded history inspection

Authenticated `GET /api/jornadas?id=1` inspects one known jornada, returning `{jornadaId, openedAt, closedAt, issued, finished, absent, unserved, turns}`. Each ticket includes its effective `state`; `closedAt` is empty for the open jornada. Only one positive `id` parameter is accepted; malformed/missing/duplicate/unknown parameters return **400** `invalid request`; an unknown ID returns **404** `jornada not found`. Other methods return **405** with `Allow: GET`. This is a history-preservation inspection endpoint, not a report/range subsystem.

### Additive migration

New `jornadas`, `jornada_turns`, `jornada_events`, `jornada_requests` and `jornada_migrations` tables become the API source of truth. The existing `turns`, `turn_sequences`, `turn_lifecycle`, `queue_events` and `queue_requests` are retained intact: no drop, rebuild, delete or `user_version` rewrite. A transactional one-time marker prevents duplicate backfill.

Legacy calendar groups become jornadas. The group containing the unique active ticket is current; otherwise the latest legacy group is current. Earlier/non-current groups are archived at migration, with waiting tickets preserved as **Sin atender**, absent/finished states retained, original number/date/type/identity/order preserved, and original sequence counters retained (including gaps). Legacy call event IDs are preserved. Legacy emission times were never recorded: `emittedAt` is empty and opening metadata retains the known date only, rather than inventing a time. New issuance records full local timestamps. New sessions are never derived from dates again. Existing legacy action payloads remain archived; new actions require the new explicit jornada protocol. Stop the old server before starting the upgraded version against this database; do not run old/new binaries together or roll back to writing the frozen legacy tables after migration.

## Backups: keep a copy outside this PC

Open **Respaldos** (`/respaldos`) after staff login. The server creates one automatic, consistent whole-SQLite copy for each **server-local calendar date while running**, checks for today's missing copy immediately on startup, and checks/retries once a minute. It does not backfill dates when the server was off. A failed attempt appears in the panel after updating the list. **Midnight never closes a jornada, resets numbering, discards a queue or changes history.** Manual **Crear copia** uses the same serialized snapshot pipeline; uncertain submissions can recover the same request. Download the resulting SQLite file, not a JSON export.

**A copy on the same disk is not disaster recovery.** Download copies to a private pendrive or another secure computer, preserve their generated filenames, and test recovery only against a disposable database first. Do not publish, email or share these files: they contain password hashes, the print-signing secret, session material and all saved operational data. Keep originals and downloaded copies protected. There is **no automatic deletion or retention cleanup**; monitor free space and manage storage deliberately.

| Flag | Default / behavior |
| --- | --- |
| `-backup-dir` | `data/backups`, private managed backup directory, never static/frontend content; relative paths resolve from the server's working directory |
| `-restore-backup ID` | Restore a managed backup **offline**, then exit without starting HTTP or sending receipts |
| `-confirm-restore` | Required explicit consent to replace the target database; invalid alone or with password setup |
| `-db` | `data/consultorio.db`; use the same target path for server, password setup and restore |

Copies use SQLite **`VACUUM INTO`**, never a raw copy of a live database. Before publication, the candidate passes `integrity_check`, exact current schema/version checks and domain invariants. Partial files are hidden. Snapshots include closed jornadas, duplicate numbers in different jornadas, original dates, queue state, counters, events, credential settings and print attempts. Creating copies does not increment queue counters or hold a queue transaction across file I/O; SQLite can briefly delay other work while it obtains its consistent snapshot. One process-wide mutex serializes manual and automatic snapshot publication. Reusing a manual request ID returns its original copy, even on another date.

Directories are created/restricted to `0700`, published files to `0600`. On Windows these mode bits are not equivalent to a private ACL: use a private local account/folder and restrict NTFS permissions yourself. Use short local paths; avoid network shares, synchronized folders and filesystems without working advisory locks. Backups are never served statically. Download requires the same authenticated staff cookie as private state; a ticket printing capability is insufficient.

### Controlled offline restoration (Linux and Windows PowerShell)

1. Stop the backend with **Ctrl+C** and wait for it to exit. Do not restore a live database. Choose the backup ID shown in **Respaldos** before stopping it. A downloaded copy can be put back into the configured private backup folder, **keeping its complete generated filename**; don't rename an unrelated file to bypass validation.
2. From `backend/`, run the following in either Linux or PowerShell, replacing `BACKUP_ID` with the selected 32-character ID. These commands are instructions for the responsible operator, not automatic actions:

   ```sh
   go run . -db data/consultorio.db -backup-dir data/backups -restore-backup BACKUP_ID -confirm-restore
   ```

   For a downloaded copy held elsewhere, copy it into the private folder while the server is stopped (replace the complete generated filename):

   ```sh
   # Linux
   cp /media/USB/GENERATED_FILENAME.db data/backups/
   ```

   ```powershell
   # Windows PowerShell
   Copy-Item 'E:\\GENERATED_FILENAME.db' -Destination '.\\data\\backups\\'
   ```

3. Check the command's result before starting the server. It stages and validates the candidate before touching the target, clears restored sessions, validates again, and syncs the staged file. If a target exists, it must produce a validated **recovery** snapshot before replacement. It also retains the closed original beside the database as `consultorio.db.before-restore-<random>.db` (not listed in the panel; sensitive, no automatic deletion). Replacement uses two renames so it works without overwriting an open Windows file; second-rename failure attempts to put the original back. A durable `.restore-pending` recovery marker makes every CLI mode refuse startup after an interrupted installation, even if the database path is missing; it is separate from the advisory ownership lock. A crash during this two-phase interval can leave only the private before-restore original: **do not restart against a missing database**. Inspect/recover the retained original locally first, then have the responsible operator remove the recovery marker only after confirming the target is complete and valid. Directory sync is performed where supported; Windows directory fsync is unavailable. This is not a guarantee against hardware/power failure.
4. Restoring brings back the **password and print-signing secret from the copy**, but revokes its saved sessions. If necessary, reset the password locally before restarting:

   ```sh
   go run . -db data/consultorio.db -set-staff-password
   go run . -db data/consultorio.db -backup-dir data/backups
   ```

   The existing visible-input password warning still applies. All staff must log in again. Inspect the jornada, queue, historical report and print status before continuing. No stored `sent`/`unknown` print attempt is automatically replayed during restoration or startup; an explicit new print request can still duplicate a receipt.

Server, password setup and restoration acquire the **same OS advisory lock** on the canonical database path (Unix flock / Windows LockFileEx). Symlink and dot-path aliases resolve to the same lock; hard-linked database aliases are refused. The `.lock` file is persistent, not a stale-active marker: do not delete it to bypass a running process. Stop any old binaries that do not implement this lock. Filesystem/network locking support is required. Unsafe nonempty `-wal`, `-shm` or `-journal` files cause refusal before replacement; do not delete sidecars to force a restore. Have the responsible operator inspect/checkpoint the original through SQLite and shut it down cleanly first. Do not attempt to restore legacy/incompatible schemas: only the current exact schema with `user_version` **0 or 1**, the jornada migration marker and valid domain invariants is accepted. Version 1 is supported because the jornada migration preserves the legacy value; backup and restoration preserve it too, without rewriting it. Other versions (including 2 and later), extra tables/triggers and incompatible schemas remain rejected. Invalid candidates leave the target database bytes unchanged. A damaged current target that cannot produce a validated recovery snapshot also causes refusal; preserve it and request local recovery rather than forcing replacement.

### Backup API (staff only)

- `GET /api/backups`: `{backups, lastSuccessful, failure, today}`. Items contain `{id, filename, date, createdAt, size, kind}`; `kind` is `daily`, `manual` or `recovery`, size is actual bytes, dates/times use the server clock/offset. Empty lists are `[]`; no copy means `lastSuccessful: null`. Failure is a generic human-readable message without filesystem paths, reset after a successful attempt. Refresh the panel to observe scheduler changes; no browser polling is required.
- `POST /api/backups`: exactly `{"requestId":"stable-copy-id"}`, the existing 1–80 ASCII letter/digit/underscore/hyphen rule, no duplicate/unknown fields, trailing JSON or query parameters, maximum 1024-byte body. Requires trusted Origin and session CSRF, returns **201** with the created or already existing item. Rejections allocate no queue/event/consultation counters. No destructive HTTP restore route exists.
- `GET /api/backups/{id}/download`: strict 32-character lowercase hex ID from the managed list, no query parameters; authenticated before any backup file access. Uses `application/octet-stream`, `Content-Disposition: attachment`, `nosniff`, `Cache-Control: no-store`. Filename is a generated basename, never a supplied path. Symlinks, directories, partial files and traversal are not downloadable. Keep the full filename when moving a copy back for offline restoration; its extra digest is an idempotency identifier, not a credential.

Missing/expired sessions return **401**, invalid mutation credentials **403**, malformed requests **400**, unknown downloads **404**, unsupported methods **405** with `Allow`, unavailable copies/storage **503** with a generic error. No passwords, session tokens, print capabilities or directory paths are returned. This flow has isolated automated recovery tests; actual Windows execution, power-loss behavior and browser interaction still need local validation. It is not a production-readiness claim.

## Quick start

Prerequisites: Go **1.27+**, Node **22.12+**, npm **10+** (tested environment: Go 1.27.0, Node 26.8.1, npm 11.19.0). Dependency installation needs internet; the running app uses system fonts and bundled assets, never a CDN.

First install dependencies using the checked-in dependency locks:

```sh
cd backend
go mod download
cd ../frontend
npm ci
```

Then run two terminals, starting from the repository root. These commands work in both **Windows PowerShell** and **Linux shells**:

| Terminal 1 — API | Terminal 2 — frontend |
| --- | --- |
| `cd backend` | `cd frontend` |
| `go run .` | `npm run dev` |

Open the local URL printed by Vite (normally `http://127.0.0.1:5173`). For an SSH tunnel, run `ssh -N -L 5173:127.0.0.1:5173 luis@luis-ai` on your client and open `http://localhost:5173` there. Vite also explicitly accepts the trusted hostname `luis-ai`; arbitrary hostnames remain blocked. Vite proxies `/api` to `http://127.0.0.1:8080`; no CORS setup is needed. Use `Ctrl+C` to stop each process. The backend closes SQLite on normal shutdown. SQLite files persist; they are not deleted on exit.

## Configuration and boundaries

| Area | Current behavior |
| --- | --- |
| API | `GET /api/health`: `200 {"status":"ok"}` after a database ping; `503 {"status":"unavailable"}` if unavailable. Other methods: `405`, `Allow: GET`. Responses do not expose database paths. |
| Backend flags | `go run . -addr 127.0.0.1:8080 -db data/consultorio.db`. Relative paths resolve from the backend process working directory. Parent directories are created. Use a dedicated local database file. |
| Database | Pure-Go `modernc.org/sqlite`, one connection, additive jornada/ticket/event/idempotency tables plus preserved legacy tables. Ignored `backend/data/` by default. Online daily/manual backups and explicitly confirmed offline restoration; see below. |
| Frontend | React, TypeScript, Vite, Tailwind v4 and a conventional shadcn/ui Button using Radix Slot, cva and `cn`. `components.json` configures future additions. |
| Design | Original HTML mockups remain reference-only, unchanged. |

For a **trusted tablet LAN test only**, keep the backend on its default loopback address with `go run .` and run Vite with `npm run dev -- --host 0.0.0.0`. Open `http://<computer-LAN-IP>:5173` on the tablet; the proxy stays local to the computer. Permit only the necessary firewall access. This exposes public issuance/display and a password-protected staff panel, but **without TLS**: never use public networks or real patient data. Add the exact LAN origin with `-staff-origins` only if staff must sign in there. Defaults bind only to loopback.

## Checks

From `backend/`:

```sh
go test ./...
go vet ./...
```

The health handler can also be tested without downloading the SQLite driver:

```sh
# Linux
GO111MODULE=off go test health.go health_test.go
```

```powershell
# Windows PowerShell
$env:GO111MODULE = 'off'
go test health.go health_test.go
Remove-Item Env:GO111MODULE
```

From `frontend/`:

```sh
npm run typecheck
npm run build
```

Dependency-free request identity/state tests (Node 26.8.1, from repository root):

```sh
node --experimental-strip-types --test frontend/src/requestIdentity.test.mjs
```

These cover secure LAN identity generation without `randomUUID`, unavailable randomness, saved-request validation, explicit same-ID/type recovery, and rejection of new selections while pending.

Manual UI checks (not browser-automated): issue both types at `/turnos`, confirm number/dialog/focus and 10-second/manual close, and watch them appear at `/personal` in order. Open `/pantalla` separately: call next, repeat (same number, new recent-call card and one gentle emphasis), mark absent, reinstate behind newer tickets, call and finish. Confirm counts, disabled actions, reduced motion, and no administrative menu on TV. Stop the API and verify retry/error states; restarting must preserve the queue. `/` retains **Volver a comprobar**. No React/browser test runner is installed; browser interaction remains a manual check. Also verify HTTP LAN issuance and, after an uncertain submission plus reload, the visible pending type and dedicated recovery action with new options disabled. Go tests cover invalid input/methods, unchanged rejected state, stale/wrong-jornada/patient transitions, action retries after finishing and closing, competing calls, recall without consultation inflation, absent/reinstate FIFO, preserved legacy migration/counters/`user_version`, original-ticket retries after closure, parallel issuance versus closure, midnight continuity, same-date reset only on explicit closure, restart persistence and health. Run focused jornada tests with `go test -run 'TestMidnightContinuity|TestManualJornada|TestCloseValidationAndIssueRace|TestLegacy' ./...` from `backend/`.

Manual closure checks: keep an active ticket and queue through midnight (neither should disappear); finish/mark absent, open **Cerrar jornada**, cancel once, then confirm and inspect cleared current totals/TV. Emit another ticket on the same date: it must be `001` with a different jornada identifier. Change the queue while the dialog is open: it must require reviewing confirmation again.

Cross-compile the pure-Go backend from `backend/`:

```sh
# Linux
mkdir -p build
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o build/consultorio.exe .
```

```powershell
# Windows PowerShell
New-Item -ItemType Directory -Force build | Out-Null
$env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
go build -o build/consultorio.exe .
Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED
```

## Next step

Next: no-echo password provisioning and deployment hardening. Physical acknowledgement, production hosting and an installer remain deferred. ESC/POS TCP transport is implemented; a successful send never confirms physical printing. Manual jornada closure is implemented; there is no automatic midnight rollover. The backend does **not** serve `frontend/dist`. Dependency locks are retained. Browser interaction and execution on an actual Windows PC remain unverified. This is not production-ready.
