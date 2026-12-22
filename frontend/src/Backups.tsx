import { useEffect, useRef, useState } from "react"
import { Button } from "@/components/ui/button"
import { useStaffFetch } from "./Auth"
import { createRequestIdentity } from "./requestIdentity"
import "./backups.css"

type Backup = { filename: string; id: string; date: string; createdAt: string; size: number; kind: "daily" | "manual" | "recovery" }
type Status = { backups: Backup[]; lastSuccessful: Backup | null; failure: string; today: string }
const kinds = { daily: "Automática", manual: "Manual", recovery: "Antes de restaurar" }
const downloadURL = (backup: Backup) => `/api/backups/${backup.id}/download`
const size = (bytes: number) => bytes < 1024 * 1024 ? `${(bytes / 1024).toLocaleString("es-AR", { maximumFractionDigits: 1 })} KB` : `${(bytes / (1024 * 1024)).toLocaleString("es-AR", { maximumFractionDigits: 1 })} MB`

export function Backups() {
  const request = useStaffFetch()!
  const [status, setStatus] = useState<Status | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")
  const [created, setCreated] = useState<Backup | null>(null)
  const [uncertain, setUncertain] = useState(false)
  const pendingID = useRef<string | null>(null)
  const pending = useRef<{ controller: AbortController; timer: number } | null>(null)
  const generation = useRef(0)

  async function load(create = false) {
    if (pending.current) return
    const current = ++generation.current
    const controller = new AbortController()
    const timer = window.setTimeout(() => controller.abort(), 30000)
    pending.current = { controller, timer }
    setBusy(true); setError(""); setStatus(null)
    try {
      if (create) {
        pendingID.current ??= createRequestIdentity()
        const response = await request("/api/backups", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ requestId: pendingID.current }), signal: controller.signal })
        if (!response.ok) throw new Error()
        const backup = await response.json() as Backup
        if (generation.current !== current) return
        pendingID.current = null; setUncertain(false); setCreated(backup)
      }
      const response = await request("/api/backups", { signal: controller.signal })
      if (!response.ok) throw new Error()
      const body = await response.json() as Status
      if (generation.current === current) setStatus(body)
    } catch {
      if (generation.current === current) {
        setUncertain(pendingID.current !== null)
        setError(pendingID.current ? "No pudimos confirmar la copia. Recuperá la misma solicitud; no crearemos otra por accidente." : "No pudimos consultar los respaldos. Revisá la conexión y volvé a intentar.")
      }
    } finally {
      window.clearTimeout(timer)
      if (generation.current === current) { pending.current = null; setBusy(false) }
    }
  }
  useEffect(() => {
    void load()
    return () => {
      generation.current++
      if (pending.current) { pending.current.controller.abort(); window.clearTimeout(pending.current.timer); pending.current = null }
    }
    // StaffAccess unmounts this view on expiry; no pending operation is replayed.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const daily = status?.backups.some(backup => backup.date === status.today && backup.kind === "daily")
  return <main className="backups">
    <section className="backups-head">
      <div><p className="eyebrow">Cuidar lo guardado</p><h1>Una copia,<br />más tranquilidad.</h1><p>Turnos, jornadas e historial completos. Crear una copia no cierra la jornada ni cambia la numeración.</p></div>
      <aside className="backups-daily" aria-label="Estado de las copias">
        <p className="eyebrow">Copia diaria automática</p>
        <h2>{busy ? "Consultando…" : !status ? "Estado no disponible" : daily ? "La copia de hoy está guardada." : "La copia de hoy está pendiente."}</h2>
        {status && <><p>Fecha local del servidor: <strong>{status.today}</strong></p><p>Última copia: {status.lastSuccessful ? <time dateTime={status.lastSuccessful.createdAt}>{status.lastSuccessful.createdAt.replace("T", " ")}</time> : "Todavía no hay copias."}</p>{status.failure && <p role="alert">{status.failure}</p>}</>}
        <small>Solo funciona mientras el servidor está encendido. Al iniciarse recupera la copia de hoy si falta; nunca reinicia la jornada.</small>
      </aside>
    </section>
    <section className="backups-actions" aria-label="Crear una copia">
      <div><h2>Guardá una copia ahora</h2><p>Descargala y llevála a un pendrive u otro equipo seguro. Una copia en el mismo disco no protege de una falla de la PC.</p></div>
      <Button disabled={busy} onClick={() => void load(true)}>{busy ? "Procesando…" : uncertain ? "Recuperar la misma copia" : "Crear copia"}</Button>
      <Button variant="outline" disabled={busy} onClick={() => void load()}>Actualizar lista</Button>
    </section>
    <p role="status">{busy ? "Consultando y validando la copia. No cierres esta vista." : created ? "Copia creada y validada. Ya podés descargarla." : ""}</p>
    {created && <p><a className="backup-download" href={downloadURL(created)}>Descargar copia creada · {created.date} · {size(created.size)}</a></p>}
    {error && <p role="alert">{error}</p>}
    {status && <section aria-labelledby="backups-list-title"><div className="section-head"><h2 id="backups-list-title">Copias guardadas</h2><span>{status.backups.length} copias · Sin borrado automático</span></div>
      {status.backups.length === 0 ? <p>Todavía no hay copias. Podés crear la primera ahora.</p> : <ul className="backups-list">{status.backups.map(backup => <li key={backup.id}><div><strong>{backup.date} <span>{kinds[backup.kind]}</span></strong><p><time dateTime={backup.createdAt}>{backup.createdAt.replace("T", " ")}</time> · {size(backup.size)}</p><p>Archivo: <code>{backup.filename}</code><br />ID: <code>{backup.id}</code></p></div><a className="backup-download" href={downloadURL(backup)}>Descargar <span className="sr-only">copia del {backup.createdAt}</span></a></li>)}</ul>}
    </section>}
    <aside className="backups-recovery"><h2>Restauración, con el servidor detenido</h2><p>No se reemplazan datos desde este panel. El responsable debe detener el servidor y validar la copia desde la terminal local siguiendo el README. La restauración conserva una copia del estado anterior y cierra todas las sesiones.</p><p>Comando local: <code>go run . -restore-backup ID -confirm-restore</code> · Usá el identificador de la copia y las rutas configuradas. No lo ejecutes con el servidor abierto.</p><p>Las copias contienen credenciales y secretos de impresión: guardalas como información sensible, nunca en una carpeta pública. Restaurar recupera la contraseña y el secreto de esa copia.</p></aside>
  </main>
}
