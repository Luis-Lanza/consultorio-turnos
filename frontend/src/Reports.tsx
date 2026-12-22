import { useEffect, useRef, useState } from "react"
import { Button } from "@/components/ui/button"
import { useStaffFetch } from "./Auth"
import "./reports.css"

type Detail = { date: string; number: number; jornadaId: number; type: string; state: string; emittedAt: string | null; firstCallAt: string | null; finishedAt: string | null; waitMinutes: number | null }
type Report = { from: string; to: string; summary: { issued: number; finished: number; new: number; control: number; absent: number; unserved: number; waiting: number; active: number; meanWaitMinutes: number | null; knownWaitCount: number }; turns: Detail[] }
const states: Record<string, string> = { waiting: "En espera", active: "En atención", finished: "Finalizado", absent: "Ausente", unserved: "Sin atender" }
const minutes = (n: number | null) => n === null ? "No registrada" : `${n.toLocaleString("es-AR", { maximumFractionDigits: 1 })} min`
function Timestamp({ value }: { value: string | null }) { return value ? <time dateTime={value}>{value.replace("T", " ")}</time> : <span>No registrada</span> }
function today() { const d = new Date(); return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}` }

export function Reports() {
  const request = useStaffFetch()!
  const [from, setFrom] = useState(today)
  const [to, setTo] = useState(today)
  const [report, setReport] = useState<Report | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")
  const pending = useRef<{ controller: AbortController; timer: number } | null>(null)
  const generation = useRef(0)
  function cancel() { generation.current++; if (pending.current) { pending.current.controller.abort(); window.clearTimeout(pending.current.timer); pending.current = null } }
  useEffect(() => () => cancel(), [])
  function change(which: "from" | "to", value: string) { cancel(); setBusy(false); setReport(null); setError(""); if (which === "from") setFrom(value); else setTo(value) }
  async function consult(event: React.FormEvent) {
    event.preventDefault(); cancel(); setReport(null); setError("")
    if (!from || !to || from > to) { setError("Elegí un rango válido: Desde debe ser anterior o igual a Hasta."); return }
    const current = generation.current
    const controller = new AbortController()
    const timer = window.setTimeout(() => controller.abort(), 10000)
    pending.current = { controller, timer }; setBusy(true)
    try {
      const response = await request(`/api/reports?${new URLSearchParams({ from, to })}`, { signal: controller.signal })
      if (!response.ok) throw new Error()
      const body = await response.json() as Report
      if (generation.current === current) setReport(body)
    } catch { if (generation.current === current) setError("No pudimos consultar el reporte. Revisá el rango y la conexión e intentá de nuevo.") }
    finally { window.clearTimeout(timer); if (generation.current === current) { setBusy(false); pending.current = null } }
  }
  const s = report?.summary
  return <main className="reports">
    <section className="reports-head"><div><p className="eyebrow">Archivo de actividad</p><h1>Una mirada<br />a lo atendido.</h1><p>Por fecha original del turno, aunque la atención termine otro día.</p></div>
      <form className="reports-range" onSubmit={event => void consult(event)}><label htmlFor="report-from">Desde<input id="report-from" type="date" required value={from} max={to || undefined} onChange={e => change("from", e.target.value)} /></label><label htmlFor="report-to">Hasta<input id="report-to" type="date" required value={to} min={from || undefined} onChange={e => change("to", e.target.value)} /></label><Button type="submit" disabled={busy}>{busy ? "Consultando…" : "Consultar"}</Button></form>
    </section>
    <p role="status">{busy ? "Consultando el período seleccionado…" : !report && !error ? "Elegí las fechas y consultá el historial." : ""}</p>
    {error && <p role="alert">{error}</p>}
    {report && s && <section aria-label="Resultado del reporte">
      <p className="reports-period">Período: <strong>{report.from} al {report.to}</strong> · Ambas fechas incluidas · Totales de todo el rango</p>
      <div className="reports-summary"><article className="reports-total"><h2>Consultas finalizadas</h2><strong>{s.finished}</strong><p>{s.new} CONSULTA NUEVA<br />{s.control} CONTROL</p><small>Solo las finalizadas suman consultas.</small></article><div className="reports-stats">{([["Emitidos", s.issued], ["Ausentes", s.absent], ["Sin atender", s.unserved], ["En espera", s.waiting], ["En atención", s.active]] as const).map(([label, count]) => <div key={label}>{label}<strong>{count}</strong></div>)}</div></div>
      <p className="reports-timing">Espera promedio: <strong>{minutes(s.meanWaitMinutes)}</strong> · Emisión → primer llamado real · {s.knownWaitCount} turnos con tiempos válidos. Los tiempos desconocidos no se promedian.</p>
      <h2>Detalle histórico <small>· {report.turns.length} turnos</small></h2>
      {report.turns.length === 0 ? <p>No hay turnos en este período.</p> : <div className="reports-table" role="region" aria-label="Detalle de turnos, desplazable horizontalmente" tabIndex={0}><table><caption>Horarios originales con su offset de zona horaria; sin convertir a la hora del navegador.</caption><thead><tr>{["Fecha / turno", "Jornada", "Tipo", "Estado", "Emisión", "Primer llamado", "Fin", "Espera"].map(h => <th scope="col" key={h}>{h}</th>)}</tr></thead><tbody>{report.turns.map(t => <tr key={`${t.jornadaId}-${t.number}`}><th scope="row">{t.date}<br /><b>{String(t.number).padStart(3, "0")}</b></th><td>#{t.jornadaId}</td><td>{t.type}</td><td>{states[t.state] ?? t.state}</td><td><Timestamp value={t.emittedAt} /></td><td><Timestamp value={t.firstCallAt} /></td><td><Timestamp value={t.finishedAt} /></td><td>{minutes(t.waitMinutes)}</td></tr>)}</tbody></table></div>}
    </section>}
  </main>
}
