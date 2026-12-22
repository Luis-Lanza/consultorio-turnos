import { useEffect, useRef, useState } from "react"
import { Printing } from "./Printing"
import { Button } from "@/components/ui/button"
import { loadPendingRequest, selectRequest, type PendingRequest, type VisitType } from "./requestIdentity"

type Turn = { date: string; number: number; type: string; requestId: string; jornadaId: number; emittedAt: string; printToken?: string }
const number = (n: number) => String(n).padStart(3, "0")

export function Patient() {
  const [busy, setBusy] = useState(false)
  const [printBusy, setPrintBusy] = useState(false)
  const [printCycle, setPrintCycle] = useState(0)
  function printingBusy(value: boolean) { setPrintBusy(value); if (!value) setPrintCycle(n => n + 1) }
  const [error, setError] = useState("")
  const [ticket, setTicket] = useState<Turn | null>(null)
  const [saved] = useState(() => {
    try { return { pending: loadPendingRequest(sessionStorage.getItem("pending-turn")), error: "" } }
    catch (cause) { return { pending: null, error: cause instanceof Error ? cause.message : "No se pudo leer la solicitud pendiente. No se emitirán nuevos turnos; solicitá asistencia." } }
  })
  const [pending, setPending] = useState<PendingRequest | null>(saved.pending)
  const firstChoice = useRef<HTMLButtonElement>(null)
  const controller = useRef<AbortController | null>(null)
  const dialog = useRef<HTMLDialogElement>(null)
  useEffect(() => () => { controller.current?.abort(); controller.current = null }, [])
  useEffect(() => {
    if (!ticket) return
    if (!dialog.current?.open) dialog.current?.showModal()
    if (printBusy) return
    const timer = window.setTimeout(() => dialog.current?.close(), 10000)
    return () => window.clearTimeout(timer)
  }, [ticket, printBusy, printCycle])
  async function issue(type?: VisitType) {
    if (controller.current || ticket || saved.error) return
    let request: PendingRequest
    try { request = selectRequest(pending, type) }
    catch (cause) { setError(cause instanceof Error ? cause.message : "No se pudo crear un identificador seguro. No se emitió un turno."); return }
    try { sessionStorage.setItem("pending-turn", JSON.stringify(request)) }
    catch { setError("No se pudo guardar la solicitud de forma segura. Revisá el almacenamiento del navegador."); return }
    setPending(request)
    const abort = new AbortController()
    controller.current = abort
    const timeout = window.setTimeout(() => abort.abort(), 10000)
    setBusy(true); setError("")
    try {
      const response = await fetch("/api/turns", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(request), signal: abort.signal })
      if (!response.ok) throw new Error("unavailable")
      const result = await response.json() as Turn
      if (!abort.signal.aborted) {
        sessionStorage.removeItem("pending-turn")
        setPending(null)
        setTicket(result)
      }
    } catch { if (controller.current === abort) setError("No pudimos confirmar tu turno. Volvé a intentar: recuperaremos la misma solicitud, sin duplicarla.") }
    finally { window.clearTimeout(timeout); if (controller.current === abort) { controller.current = null; setBusy(false) } }
  }
  return <main><section className="intro patient"><div><p className="eyebrow">Bienvenido al consultorio</p><h1>Tu atención<br />empieza <em>acá.</em></h1><p className="lead">Elegí el motivo de tu visita.<br />Sin formularios. Sin datos personales.</p><div className="steps"><b>1</b> Retirá tu turno <span aria-hidden="true">→</span><b>2</b> Esperá tu atención</div><p className="notice">Ambas opciones comparten una sola cola, por orden de llegada.</p><p role={saved.error || error ? "alert" : "status"}>{saved.error || error || (busy ? "Confirmando tu turno…" : "")}</p>{pending && <div><p>Solicitud pendiente: <strong>{pending.type}</strong>. Recuperá este turno antes de solicitar otro.</p><Button disabled={busy || !!ticket || !!saved.error} onClick={() => void issue()}>Recuperar turno pendiente</Button></div>}</div><div className="choices">{(["CONSULTA NUEVA", "CONTROL"] as const).map((type, i) => <Button variant="outline" className={`choice ${i ? "lavender" : "mint"}`} ref={i === 0 ? firstChoice : undefined} disabled={busy || !!ticket || !!pending || !!saved.error} key={type} onClick={() => void issue(type)}><span><span aria-hidden="true" className="choice-icon">{i ? "↻" : "✳"}</span><b>{type}</b><small>{i ? "Vengo a continuar mi atención" : "Es mi primera visita al consultorio"}</small></span><span aria-hidden="true">↗</span></Button>)}</div></section><dialog ref={dialog} className="ticket" aria-labelledby="ticket-title" onCancel={event => { if (printBusy) event.preventDefault() }} onClose={() => { setTicket(null); window.requestAnimationFrame(() => firstChoice.current?.focus()) }}><h2 id="ticket-title">Tu número de atención</h2><p>Listo, este es tu turno</p><div className="number">{ticket && number(ticket.number)}</div><b>{ticket?.type}</b><p>Jornada {ticket?.jornadaId} · {ticket?.date}{ticket?.emittedAt ? ` · ${new Date(ticket.emittedAt).toLocaleTimeString("es-AR")}` : ""}</p><p>Esperá tu atención en la sala.</p>{ticket && <Printing key={ticket.requestId} turnId={ticket.requestId} printToken={ticket.printToken} onBusy={printingBusy} />}<Button disabled={printBusy} onClick={() => dialog.current?.close()}>Volver al inicio</Button><p>Esta ventana se cierra en 10 segundos.</p></dialog></main>
}

