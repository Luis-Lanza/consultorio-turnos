import { useEffect, useState } from "react"
import { Button } from "@/components/ui/button"
import { Patient } from "./Turns"
import { Staff, Display } from "./Lifecycle"
import { StaffAccess } from "./Auth"
import { Reports } from "./Reports"
import { Backups } from "./Backups"
import { StaffNavigation } from "./StaffNavigation"
import "./turns.css"

type Health = "loading" | "ok" | "error"
const sections = [
  ["01", "Turnos", "/turnos", "El comienzo de cada visita.", "mint"],
  ["02", "Personal", "/personal", "Un espacio para organizar la atención.", "lavender"],
  ["03", "Pantalla", "/pantalla", "La sala de espera, en calma.", "peach"],
  ["04", "Reportes", "/reportes", "Una mirada a lo atendido.", "cream"],
]

export default function App() {
  const path = window.location.pathname
  if (path === "/") return <Home />
  return <><header className="top"><div className="brand"><span aria-hidden="true">✳</span> un momento <small>/ consultorio</small></div>{path === "/personal" || path === "/reportes" || path === "/respaldos" ? <div id="staff-header-actions" /> : <span>Un espacio para atenderte bien.</span>}</header>{path === "/turnos" ? <Patient /> : path === "/personal" ? <StaffAccess><StaffNavigation path={path} /><Staff /></StaffAccess> : path === "/reportes" ? <StaffAccess><StaffNavigation path={path} /><Reports /></StaffAccess> : path === "/respaldos" ? <StaffAccess><StaffNavigation path={path} /><Backups /></StaffAccess> : path === "/pantalla" ? <Display /> : <main><h1>Página no disponible</h1><a href="/">Volver al inicio</a></main>}<footer>Un momento / Consultorio · En desarrollo</footer></>
}

function Home() {
  const [health, setHealth] = useState<Health>("loading")
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const controller = new AbortController()
    const timeout = window.setTimeout(() => controller.abort(), 5000)
    setHealth("loading")
    async function check() {
      try {
        const response = await fetch("/api/health", { signal: controller.signal })
        const body: unknown = await response.json()
        if (!response.ok || typeof body !== "object" || body === null || !("status" in body) || body.status !== "ok") throw new Error("Unavailable")
        if (!disposed) setHealth("ok")
      } catch { if (!disposed) setHealth("error") }
      finally { window.clearTimeout(timeout) }
    }
    let disposed = false
    void check()
    return () => { disposed = true; controller.abort(); window.clearTimeout(timeout) }
  }, [attempt])

  return <>
    <header className="top"><a className="brand" href="/" aria-label="Un momento, inicio"><span aria-hidden="true">✳</span> un momento <small>/ consultorio</small></a><span>Un espacio para atenderte bien.</span></header>
    <main>
      <section className="intro" aria-labelledby="title">
        <div><p className="eyebrow">Un espacio para atenderte bien</p><h1 id="title">Una atención<br />más <em>simple.</em></h1><p className="lead">Retirá tu turno y seguí la cola de atención.</p><p className="notice"><a href="/turnos">Ir a retirar un turno ↗</a><br /><a href="/personal">Acceso del personal ↗</a></p></div>
        <aside className="connection" aria-labelledby="connection-title"><span className="eyebrow">Primer paso / conexión</span><div className={`status-mark ${health}`} aria-hidden="true">{health === "ok" ? "✓" : health === "error" ? "!" : "···"}</div><h2 id="connection-title">{health === "ok" ? "La base responde." : health === "error" ? "Falta conectar." : "Conectando…"}</h2><p role="status" aria-live="polite">{health === "ok" ? "API disponible y SQLite conectada." : health === "error" ? "No pudimos verificar la API y la base de datos. Revisá que el backend esté iniciado." : "Verificando la API y la base de datos local."}</p><Button variant="outline" onClick={() => setAttempt(n => n + 1)} disabled={health === "loading"}>Volver a comprobar <span aria-hidden="true">↗</span></Button></aside>
      </section>
      <section aria-labelledby="planned-title"><div className="section-head"><h2 id="planned-title">El recorrido del consultorio</h2><span>Primer circuito disponible</span></div><div className="sections">{sections.map(([number, title, path, description, color]) => <article className={`planned ${color}`} key={path}><div className="card-top"><span>{number}</span><span className="tag">Disponible</span></div><h3>{title}</h3><p>{description}</p><code>{path}</code><span className="planned-note"><a href={path}>Abrir ↗</a></span></article>)}</div></section>
    </main>
    <footer><span>Un momento / Consultorio</span><span>En desarrollo · Acceso del personal protegido</span></footer>
  </>
}
