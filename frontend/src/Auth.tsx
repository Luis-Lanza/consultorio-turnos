import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from "react"
import { createPortal } from "react-dom"
import { Button } from "@/components/ui/button"
import "./auth.css"

type Auth = { request: (url: string, init?: RequestInit) => Promise<Response> }
const Context = createContext<Auth | null>(null)
export function useStaffFetch() { return useContext(Context)?.request }

// The opaque credential stays exclusively in an HttpOnly cookie. Only the
// session-bound CSRF value is held in memory; no browser storage is used.
export function StaffAccess({ children }: { children: ReactNode }) {
  const [phase, setPhase] = useState<"loading" | "login" | "staff">("loading")
  const [message, setMessage] = useState("")
  const [busy, setBusy] = useState(false)
  const [password, setPassword] = useState("")
  const csrf = useRef<string | null>(null)
  const generation = useRef(0)
  const input = useRef<HTMLInputElement>(null)
  const expire = useCallback(() => {
    generation.current++; csrf.current = null; setPhase("login")
    setMessage("La sesión terminó. Ingresá de nuevo y revisá el estado antes de actuar; no se repetirán acciones pendientes.")
  }, [])
  const request = useCallback(async (url: string, init: RequestInit = {}) => {
    const current = generation.current
    if (!csrf.current) throw new Error("Session ended")
    const headers = new Headers(init.headers)
    if (init.method && init.method !== "GET") headers.set("X-CSRF-Token", csrf.current)
    const response = await fetch(url, { ...init, headers, credentials: "same-origin" })
    if (current !== generation.current) throw new Error("Session changed")
    if (response.status === 401) { expire(); throw new Error("Session ended") }
    return response
  }, [expire])
  useEffect(() => {
    const controller = new AbortController()
    const timeout = window.setTimeout(() => controller.abort(), 10000)
    let disposed = false
    void fetch("/api/auth/session", { credentials: "same-origin", signal: controller.signal }).then(async response => {
      if (response.status === 401) { if (!disposed) setPhase("login"); return }
      if (!response.ok) throw new Error()
      const body = await response.json() as { csrfToken: string }
      if (!disposed) { csrf.current = body.csrfToken; setPhase("staff") }
    }).catch(() => { if (!disposed) { setPhase("login"); setMessage("No pudimos comprobar la sesión. Volvé a ingresar.") } }).finally(() => window.clearTimeout(timeout))
    return () => { disposed = true; controller.abort(); window.clearTimeout(timeout) }
  }, [])
  useEffect(() => { if (phase === "login" && !busy) input.current?.focus() }, [phase, busy])
  async function login(event: React.FormEvent) {
    event.preventDefault(); if (busy) return
    setBusy(true); setMessage("")
    const controller = new AbortController(); const timeout = window.setTimeout(() => controller.abort(), 10000)
    try {
      const response = await fetch("/api/auth/login", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json", "X-Staff-Request": "1" }, body: JSON.stringify({ username: "personal", password }), signal: controller.signal })
      setPassword("")
      if (!response.ok) {
        const body = await response.json() as { error?: string }
        setMessage(body.error === "setup_required" ? "Acceso sin configurar. El responsable debe establecer la contraseña desde la terminal del servidor." : response.status === 429 ? "Demasiados intentos. Esperá un minuto antes de volver a intentar." : response.status === 401 ? "Usuario o contraseña incorrectos." : "No pudimos iniciar sesión. Revisá la conexión y el origen autorizado.")
        return
      }
      const body = await response.json() as { csrfToken: string }
      generation.current++; csrf.current = body.csrfToken; setPhase("staff"); setMessage("")
    } catch { setPassword(""); setMessage("No pudimos confirmar el acceso. Volvé a intentar.") }
    finally { window.clearTimeout(timeout); setBusy(false) }
  }
  async function logout() {
    if (busy) return
    setBusy(true)
    const controller = new AbortController(); const timeout = window.setTimeout(() => controller.abort(), 10000)
    try {
      const response = await request("/api/auth/logout", { method: "POST", signal: controller.signal })
      if (!response.ok) throw new Error()
      expire(); setMessage("Sesión cerrada.")
    } catch { if (csrf.current) setMessage("No pudimos confirmar el cierre. Reintentá antes de dejar este equipo.") }
    finally { window.clearTimeout(timeout); setBusy(false) }
  }
  if (phase === "loading") return <main className="auth-layout"><p className="auth-loading" role="status">Comprobando acceso del personal…</p></main>
  if (phase === "login") return <main className="auth-layout">
    <section className="auth-card" aria-labelledby="auth-title">
      <div className="auth-mark" aria-hidden="true"><svg viewBox="0 0 32 32" fill="none" stroke="currentColor" strokeWidth="1.5"><rect x="7" y="14" width="18" height="14" rx="4" /><path d="M11 14V9a5 5 0 0 1 10 0v5M16 20v3" strokeLinecap="round" /></svg></div>
      <p className="auth-eyebrow">Solo personal</p>
      <h1 id="auth-title">Un acceso <em>cuidado.</em></h1>
      <p className="auth-intro">Ingresá para organizar la atención.</p>
      <form onSubmit={event => void login(event)}>
        <div className="auth-field"><label htmlFor="auth-username">Usuario</label><input id="auth-username" value="personal" readOnly autoComplete="username" /></div>
        <div className="auth-field"><label htmlFor="auth-password">Contraseña</label><input id="auth-password" ref={input} type="password" value={password} onChange={event => setPassword(event.target.value)} maxLength={128} autoComplete="current-password" required disabled={busy} aria-describedby="auth-message" /></div>
        <p className="auth-message" id="auth-message" role="alert">{message}</p>
        <Button className="auth-submit" type="submit" disabled={busy}>{busy ? "Ingresando…" : "Ingresar"}</Button>
      </form>
      <p className="auth-security">En HTTP la conexión no está cifrada. Usá solo una red de confianza o un túnel seguro.</p>
    </section>
  </main>
  return <Context.Provider value={{ request }}>
    {document.getElementById("staff-header-actions") && createPortal(<section className="auth-sessionbar" aria-label="Sesión del personal">
      <div className="auth-session-actions"><span className="auth-personal"><span className="auth-session-dot" aria-hidden="true" />Personal</span><Button className="auth-logout" variant="outline" disabled={busy} onClick={() => void logout()}><svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5"><path d="M10 4H5v16h5M9 12h11m-4-4 4 4-4 4" strokeLinecap="round" strokeLinejoin="round" /></svg>Cerrar sesión</Button></div>
      <p className="auth-session-message" role="status">{message}</p>
    </section>, document.getElementById("staff-header-actions")!)}{children}
  </Context.Provider>
}
