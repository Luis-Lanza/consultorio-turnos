import "./staff-navigation.css"

export function StaffNavigation({ path }: { path: string }) {
  return <nav className="staff-navigation" aria-label="Secciones del personal">
    <div className="staff-tabs">
      <a href="/personal" className="staff-tab staff-tab-attention" aria-current={path === "/personal" ? "page" : undefined}>
        <span className="staff-tab-icon" aria-hidden="true"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6"><circle cx="9" cy="8" r="3" /><path d="M3 20v-2a6 6 0 0 1 12 0v2M17 8h4m-2-2v4" strokeLinecap="round" strokeLinejoin="round" /></svg></span>
        <span><strong>Atención</strong><small>Gestioná la jornada</small></span>
      </a>
      <a href="/reportes" className="staff-tab staff-tab-reports" aria-current={path === "/reportes" ? "page" : undefined}>
        <span className="staff-tab-icon" aria-hidden="true"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6"><path d="M4 3v17h17M9 15v-4m5 4V7m5 8V5" strokeLinecap="round" strokeLinejoin="round" /></svg></span>
        <span><strong>Reportes</strong><small>Consultá el historial</small></span>
      </a>
      <a href="/respaldos" className="staff-tab staff-tab-backups" aria-current={path === "/respaldos" ? "page" : undefined}>
        <span className="staff-tab-icon" aria-hidden="true"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6"><path d="M5 4h14v16H5zM8 4v6h8V4M8 20v-6h8v6" strokeLinecap="round" strokeLinejoin="round" /></svg></span>
        <span><strong>Respaldos</strong><small>Cuidá lo guardado</small></span>
      </a>
    </div>
  </nav>
}
