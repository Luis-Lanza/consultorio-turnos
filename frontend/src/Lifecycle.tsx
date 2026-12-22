import { useEffect, useRef, useState } from "react"
import { Printing } from "./Printing"
import { useStaffFetch } from "./Auth"
import { Button } from "@/components/ui/button"
import { createRequestIdentity } from "./requestIdentity"

type Turn = { date: string; number: number; type: string; requestId: string; jornadaId: number; emittedAt: string }
type Call = Turn & { event: number; action: string }
type State = { jornadaId: number; openedAt: string; active: Turn | null; queue: Turn[]; absents: Turn[]; recent: Call[]; revision: number; issued: number; finished: number }
type DisplayState = { jornadaId: number; active: Pick<Turn, "number" | "type" | "jornadaId"> | null; recent: (Pick<Turn, "number" | "type" | "jornadaId"> & { event: number })[] }
type Action = { action: string; requestId: string; jornadaId: number; revision: number; turnId?: string }
const number = (n: number) => String(n).padStart(3, "0")
const dateTime = (value: string) => value ? (value.includes("T") ? new Date(value).toLocaleString("es-AR") : value) : "Hora no registrada"

function useQueue<T extends DisplayState & { revision?: number } = State>(display = false) {
  const staffFetch = useStaffFetch()
  const [state, setState] = useState<T | null>(null)
  const [error, setError] = useState("")
  function accept(next: T) { setState(previous => previous && previous.revision !== undefined && next.revision !== undefined && previous.revision > next.revision ? previous : next) }
  useEffect(() => {
    let disposed = false
    let timer: number | undefined
    let controller: AbortController
    async function poll() {
      controller = new AbortController()
      const timeout = window.setTimeout(() => controller.abort(), 10000)
      try {
        const response = await (display ? fetch : staffFetch!)(display ? "/api/display" : "/api/state", { signal: controller.signal, credentials: "same-origin" })
        if (!response.ok) throw new Error("unavailable")
        const next = await response.json() as T
        if (!disposed) { accept(next); setError("") }
      } catch { if (!disposed) setError("unavailable") }
      finally { window.clearTimeout(timeout); if (!disposed) timer = window.setTimeout(poll, 2500) }
    }
    void poll()
    return () => { disposed = true; controller?.abort(); window.clearTimeout(timer) }
  }, [display, staffFetch])
  return { state, accept, error: error ? "No pudimos actualizar. Reintentando automáticamente; los datos anteriores pueden estar desactualizados." : "" }
}

export function Staff() {
  const staffFetch = useStaffFetch()!
  const { state: s, accept, error } = useQueue()
  const [absents, setAbsents] = useState(false)
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState("")
  const [pending, setPending] = useState<Action | null>(null)
  const [closing, setClosing] = useState<State | null>(null)
  const closeDialog = useRef<HTMLDialogElement>(null)
  const cancelClose = useRef<HTMLButtonElement>(null)
  const controller = useRef<AbortController | null>(null)
  useEffect(() => () => { controller.current?.abort(); controller.current = null }, [])
  async function send(action: string, turn?: Turn, retry?: Action, expected?: State) {
    if (!s || controller.current) return
    const snapshot = expected ?? s
    let body: Action
    try { body = retry ?? { action, jornadaId: snapshot.jornadaId, revision: snapshot.revision, requestId: createRequestIdentity(), ...(turn ? { turnId: turn.requestId } : {}) } }
    catch { setMessage("No se pudo generar una identidad segura. No se envió la acción."); return }
    setPending(body); setBusy(true); setMessage("")
    const abort = new AbortController(); controller.current = abort
    const timeout = window.setTimeout(() => abort.abort(), 10000)
    try {
      const response = await staffFetch("/api/actions", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body), signal: abort.signal })
      if (controller.current !== abort) return
      if (!response.ok) {
        if (response.status < 500) {
          setPending(null)
          setMessage(response.status === 409 ? "La jornada o la cola cambió; no se aplicó esta solicitud. Revisá el estado actualizado y confirmá de nuevo si corresponde." : "Solicitud rechazada. Revisá el turno y volvé a intentar.")
          return
        }
        throw new Error("unavailable")
      }
      const next = await response.json() as State
      if (controller.current === abort) {
        accept(next); setPending(null)
        setMessage(body.action === "close" ? "Cierre confirmado sin borrar el historial. Estás viendo la jornada actual." : "Acción confirmada.")
      }
    } catch { if (controller.current === abort) setMessage("No pudimos confirmar la acción. Recuperá la misma solicitud; no se avanzará a otro paciente ni se cerrará otra jornada.") }
    finally { window.clearTimeout(timeout); if (controller.current === abort) { controller.current = null; setBusy(false) } }
  }
  const locked = busy || !!pending || !!error || !s
  const active = s?.active
  const confirmationChanged = !closing || closing.revision !== s?.revision || closing.jornadaId !== s?.jornadaId
  function requestClose() {
    if (!s || locked || active) return
    setClosing(s)
    closeDialog.current?.showModal()
    cancelClose.current?.focus()
  }
  return <main>
    <p className="eyebrow">Mesa de atención / Acceso del personal</p>
    <h1>Todo a <em>su tiempo.</em></h1>
    <p>No usar en redes públicas ni con datos personales. Actualización por consulta al servidor cada 2,5 segundos.</p>
    <section className="jornada-banner" aria-label="Jornada actual">
      <div><strong>Jornada {s?.jornadaId ?? "—"}</strong><p>Apertura: {s ? dateTime(s.openedAt) : "Cargando…"}. Continúa después de medianoche, hasta el cierre manual.</p></div>
      <Button variant="outline" disabled={locked || !!active} onClick={requestClose}>Cerrar jornada</Button>
    </section>
    <p role="status">{error || message || (!s ? "Cargando turnos…" : active ? `En atención: ${number(active.number)} · Emitido ${active.date}. Finalizá o marcá ausente antes de cerrar.` : "Jornada abierta. El cierre manual inicia otra jornada, incluso en la misma fecha.")}</p>
    {pending && !busy && <Button onClick={() => void send(pending.action, undefined, pending)}>Recuperar acción pendiente</Button>}
    <div className="workspace">
      <aside className="rail"><h2>Esta jornada</h2>{[["Emitidos", s?.issued], ["En espera", s?.queue.length], ["Finalizados", s?.finished], ["Ausentes", s?.absents.length]].map(([label, value]) => <p className="metric" key={label}>{label}<strong>{value ?? "—"}</strong></p>)}<p>Solo una atención finalizada suma una consulta.</p></aside>
      <div className="desk">
        <article className="spotlight"><div><p className="eyebrow">Ahora · En atención</p><div className="number">{active ? number(active.number) : "—"}</div><b>{active?.type ?? "Sin atención activa"}</b>{active && <p>Jornada {active.jornadaId} · Emitido {active.date}</p>}</div><div className="actions">{[["finish", "Finalizar atención ✓"], ["recall", "Volver a llamar"], ["absent", "Marcar ausente"]].map(([action, label]) => <Button key={action} variant={action === "finish" ? "default" : "outline"} disabled={locked || !active} onClick={() => active && void send(action, active)}>{label}</Button>)}{active && <Printing key={active.requestId} turnId={active.requestId} />}</div></article>
        <section className="queue-panel"><div className="queue-tabs" aria-label="Cola de atención"><Button variant="outline" aria-pressed={!absents} onClick={() => setAbsents(false)}>En espera ({s?.queue.length ?? "—"})</Button><Button variant="outline" aria-pressed={absents} onClick={() => setAbsents(true)}>Ausentes ({s?.absents.length ?? "—"})</Button></div><h2 className="sr-only">{absents ? "Ausentes" : "En espera"}</h2>{absents && <p>Reincorporar ubica al final, con el mismo número. Solo esta jornada.</p>}
          <table><thead><tr><th>Turno</th><th>Atención</th><th>Ticket</th>{absents && <th>Acción</th>}</tr></thead><tbody>{(absents ? s?.absents : s?.queue)?.map(t => <tr key={t.requestId}><td>{number(t.number)}</td><td>{t.type}<small className="emitted-date">{t.date}</small></td><td><Printing turnId={t.requestId} /></td>{absents && <td><Button variant="outline" disabled={locked} onClick={() => void send("reinstate", t)}>Reincorporar {number(t.number)}</Button></td>}</tr>)}</tbody></table>
          {s && !(absents ? s.absents : s.queue).length && <p>{absents ? "Sin ausentes en esta jornada." : "No hay turnos en espera."}</p>}
          {!absents && <><Button className="next-call" disabled={locked || !!active || !s?.queue.length} onClick={() => s?.queue[0] && void send("next", s.queue[0])}>Llamar al siguiente →</Button><p>Resolvé la atención activa antes de llamar al siguiente.</p></>}
        </section>
      </div>
    </div>
    <dialog ref={closeDialog} className="jornada-dialog" aria-labelledby="close-title" aria-describedby="close-description" onClose={() => setClosing(null)}>
      <h2 id="close-title">¿Cerrar jornada {closing?.jornadaId}?</h2>
      <p id="close-description">Los {closing?.queue.length ?? 0} turnos en espera quedarán como <strong>Sin atender</strong>. Se conservarán {closing?.finished ?? 0} finalizados y {closing?.absents.length ?? 0} ausentes. No se borra ningún turno.</p>
      <p>Se abrirá una nueva jornada inmediatamente, con el próximo número <strong>001</strong>, aunque sea la misma fecha. No se puede cerrar con una atención activa.</p>
      {confirmationChanged && <p role="status">La cola cambió. Cancelá y revisá los datos antes de confirmar nuevamente.</p>}
      <div className="actions"><Button variant="outline" ref={cancelClose} autoFocus onClick={() => closeDialog.current?.close()}>Cancelar</Button><Button disabled={locked || !!active || confirmationChanged} onClick={() => { if (closing) { const expected = closing; closeDialog.current?.close(); void send("close", undefined, undefined, expected) } }}>Confirmar cierre e iniciar jornada</Button></div>
    </dialog>
  </main>
}

export function Display() {
  const { state: s, error } = useQueue<DisplayState>(true)
  const spotlight = useRef<HTMLElement>(null)
  const event = s?.recent[0]?.event
  useEffect(() => {
    if (!event || window.matchMedia("(prefers-reduced-motion: reduce)").matches) return
    const animation = spotlight.current?.animate([{ transform: "scale(.98)" }, { transform: "scale(1)" }], { duration: 350, easing: "ease-out" })
    return () => animation?.cancel()
  }, [event])
  return <main className="tv"><div className="tv-stage"><article className="tv-call" ref={spotlight}><p className="eyebrow">Sala de espera / Consultorio · Jornada {s?.jornadaId ?? "—"}</p><h1>Es tu momento</h1><div aria-live="polite" aria-atomic="true"><div className="number">{s?.active ? number(s.active.number) : "—"}</div><h2>{s?.active ? "Por favor, pasá al consultorio" : "Esperá el próximo llamado"}</h2><p>{s?.active?.type}</p><span className="sr-only">Evento de llamado {event ?? 0}</span></div></article><aside className="tv-side"><h2>Gracias por<br />esperar.</h2><p>Una sola cola.<br />Siempre por orden de llegada.</p><section className="recent-board"><h3>Ya fueron llamados ↗</h3><ol className="recent-list">{s?.recent.map((call, i) => <li className="recent-item" key={call.event}><span>{i === 0 ? "Último llamado" : i === 1 ? "Llamado anterior" : "Hace un momento"}</span><strong>{number(call.number)}</strong></li>)}</ol>{!s?.recent.length && <p>Los próximos llamados aparecerán acá.</p>}</section></aside></div><p role="status">{error || (!s ? "Conectando con el consultorio…" : "Actualización automática cada 2,5 segundos · Sin audio")}</p></main>
}
