export class APIError extends Error {
  readonly code: string
  readonly status: number

  constructor(message: string, code: string, status: number) {
    super(message)
    this.name = 'APIError'
    this.code = code
    this.status = status
  }
}

let csrfToken: string | null = null

async function fetchCSRFToken(): Promise<string> {
  const res = await fetch('/api/csrf-token')
  if (!res.ok) throw new APIError('Failed to fetch CSRF token', 'CSRF_ERROR', res.status)
  const data = await res.json()
  return data.csrf_token as string
}

export async function getCSRFToken(): Promise<string> {
  if (!csrfToken) {
    csrfToken = await fetchCSRFToken()
  }
  return csrfToken
}

export function clearCSRFToken() {
  csrfToken = null
}

const MUTATING_METHODS = new Set(['POST', 'PUT', 'PATCH', 'DELETE'])

export async function apiFetch<T>(path: string, init: RequestInit = {}): Promise<T> {
  const method = (init.method ?? 'GET').toUpperCase()
  const headers = new Headers(init.headers)

  if (!headers.has('Content-Type') && !(init.body instanceof FormData)) {
    headers.set('Content-Type', 'application/json')
  }

  if (MUTATING_METHODS.has(method)) {
    const token = await getCSRFToken()
    headers.set('X-CSRF-Token', token)
  }

  const res = await fetch(path, { ...init, headers })

  if (res.status === 401) {
    clearCSRFToken()
    window.location.href = '/login'
    throw new APIError('Unauthorized', 'UNAUTHORIZED', 401)
  }

  if (res.status === 204) {
    return undefined as T
  }

  const body = await res.json().catch(() => ({ error: res.statusText, code: 'PARSE_ERROR' }))

  if (!res.ok) {
    throw new APIError(body.error ?? res.statusText, body.code ?? 'UNKNOWN', res.status)
  }

  return body as T
}
