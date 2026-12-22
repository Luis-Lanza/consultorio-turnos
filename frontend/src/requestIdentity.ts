export type VisitType = "CONSULTA NUEVA" | "CONTROL"
export type PendingRequest = { type: VisitType; requestId: string }
type RandomSource = Pick<Crypto, "getRandomValues">

export function createRequestIdentity(source: RandomSource | undefined = globalThis.crypto): string {
  if (!source || typeof source.getRandomValues !== "function") {
    throw new Error("Este navegador no dispone de un generador seguro de identificadores. No se emitió un turno.")
  }
  const bytes = new Uint8Array(16)
  source.getRandomValues(bytes)
  return Array.from(bytes, byte => byte.toString(16).padStart(2, "0")).join("")
}

export function loadPendingRequest(saved: string | null): PendingRequest | null {
  if (saved === null) return null
  try {
    const value: unknown = JSON.parse(saved)
    if (typeof value !== "object" || value === null || Array.isArray(value)) throw new Error()
    const fields = value as Record<string, unknown>
    if (Object.keys(fields).length !== 2 || (fields.type !== "CONTROL" && fields.type !== "CONSULTA NUEVA") || typeof fields.requestId !== "string" || !/^[A-Za-z0-9_-]{1,80}$/.test(fields.requestId)) throw new Error()
    return { type: fields.type, requestId: fields.requestId }
  } catch {
    throw new Error("No se pudo validar la solicitud pendiente guardada. No se emitirán nuevos turnos; solicitá asistencia sin borrar el almacenamiento.")
  }
}

// Recovery is explicit: a new type selection must never silently replay an old type.
export function selectRequest(pending: PendingRequest | null, type?: VisitType, source?: RandomSource): PendingRequest {
  if (pending) {
    if (type !== undefined) throw new Error("Primero recuperá el turno pendiente.")
    return pending
  }
  if (type === undefined) throw new Error("No hay una solicitud pendiente para recuperar.")
  return { type, requestId: createRequestIdentity(source) }
}
