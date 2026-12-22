import { useEffect, useRef, useState } from "react"
import { Button } from "@/components/ui/button"
import { createRequestIdentity } from "./requestIdentity"
import { useStaffFetch } from "./Auth"

type Attempt = { status: "disabled" | "failed" | "unknown" | "sent" }
const messages = {
  disabled: "Impresora no configurada. Tu turno sigue vigente.",
  failed: "No se envió el ticket al destino. Tu turno sigue vigente.",
  unknown: "Envío incierto: puede haber una copia. Reimprimir puede duplicarla.",
  sent: "Ticket enviado al emulador; impresión física no confirmada.",
}

export function Printing({ turnId, printToken, onBusy }: { turnId: string; printToken?: string; onBusy?: (busy: boolean) => void }) {
  const staffFetch = useStaffFetch()
  const request = printToken ? fetch : staffFetch
  const capabilityHeaders = printToken ? { "X-Print-Token": printToken } : undefined
  const [attempt, setAttempt] = useState<Attempt | null>(null)
  const [message, setMessage] = useState("Consultando estado de impresión…")
  const [busy, setBusy] = useState(false)
  const [pending, setPending] = useState<string | null>(null)
  const controller = useRef<AbortController | null>(null)
  useEffect(() => {
    if (!request) { setMessage("No se dispone del permiso de impresión. Recuperá el turno original o solicitá asistencia al personal."); return }
    const abort = new AbortController()
    const timeout = window.setTimeout(() => abort.abort(), 10000)
    void request(`/api/print?turnId=${encodeURIComponent(turnId)}`, { signal: abort.signal, credentials: "same-origin", headers: capabilityHeaders }).then(async r => {
      if (!r.ok) throw new Error("unavailable")
      const result = await r.json() as { latest: Attempt | null }
      if (!abort.signal.aborted) { setAttempt(result.latest); setMessage(result.latest ? messages[result.latest.status] : "Sin intento registrado. Podés reimprimir el mismo ticket.") }
    }).catch(() => { if (!abort.signal.aborted) setMessage("No pudimos consultar la impresión. El turno sigue vigente; una copia podría haberse enviado.") }).finally(() => window.clearTimeout(timeout))
    return () => { abort.abort(); window.clearTimeout(timeout); controller.current?.abort() }
  }, [turnId, printToken, staffFetch])
  async function send() {
    if (controller.current || !request) return
    let id: string
    try { id = pending ?? createRequestIdentity() }
    catch { setMessage("No se pudo crear una identidad segura. No se envió la impresión."); return }
    setPending(id); setBusy(true); onBusy?.(true)
    const abort = new AbortController(); controller.current = abort
    const timeout = window.setTimeout(() => abort.abort(), 10000)
    setMessage("Enviando el mismo ticket, sin emitir otro turno…")
    try {
      const r = await request("/api/print", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json", ...capabilityHeaders }, body: JSON.stringify({ turnId, requestId: id }), signal: abort.signal })
      if (!r.ok) throw new Error("unavailable")
      const result = await r.json() as Attempt
      if (!abort.signal.aborted) { setAttempt(result); setMessage(messages[result.status]); setPending(null) }
    } catch { setMessage("No pudimos confirmar el envío. Recuperá este intento con la misma identidad; no se enviará otra copia. Una reimpresión nueva puede duplicarla.") }
    finally { window.clearTimeout(timeout); controller.current = null; setBusy(false); onBusy?.(false) }
  }
  return <div><p role="status">{message}</p>{!pending && <small>{attempt?.status === "sent" ? "Otra copia puede duplicar el ticket enviado." : "Se conserva el mismo turno y número. Una copia previa es posible."}</small>}<Button variant="outline" disabled={busy || !request} onClick={() => void send()}>{busy ? "Enviando…" : pending ? "Recuperar intento de impresión" : "Reimprimir mismo ticket"}</Button></div>
}
