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

// Endpoints whose 401 is an expected outcome the caller handles itself
// (wrong password, not logged in yet) rather than an expired session.
const NO_REDIRECT_ON_401 = new Set(['/api/login', '/api/register', '/api/me'])

function shouldRedirectOn401(path: string): boolean {
  const pathname = path.split('?')[0]
  if (NO_REDIRECT_ON_401.has(pathname)) return false
  const current = window.location.pathname
  return current !== '/login' && current !== '/register'
}

// gorilla/csrf's default failure handler replies 403 with a plain-text body
// like "Forbidden - CSRF token invalid" / "Forbidden - CSRF token not found
// in request". Only these token failures are worth a retry with a fresh token
// (origin/referer failures would fail again).
const CSRF_TOKEN_FAILURE = /CSRF token/i

export async function apiFetch<T>(path: string, init: RequestInit = {}): Promise<T> {
  const method = (init.method ?? 'GET').toUpperCase()
  const headers = new Headers(init.headers)

  if (!headers.has('Content-Type') && !(init.body instanceof FormData)) {
    headers.set('Content-Type', 'application/json')
  }

  const mutating = MUTATING_METHODS.has(method)
  if (mutating) {
    headers.set('X-CSRF-Token', await getCSRFToken())
  }

  let res = await fetch(path, { ...init, headers })

  if (res.status === 403 && mutating) {
    const text = await res.clone().text().catch(() => '')
    if (CSRF_TOKEN_FAILURE.test(text)) {
      // The token is stale (e.g. the CSRF cookie was rotated or expired):
      // fetch a fresh one and retry exactly once.
      clearCSRFToken()
      headers.set('X-CSRF-Token', await getCSRFToken())
      res = await fetch(path, { ...init, headers })
    }
  }

  if (res.status === 401) {
    clearCSRFToken()
    if (shouldRedirectOn401(path)) {
      window.location.href = '/login'
      throw new APIError('Unauthorized', 'UNAUTHORIZED', 401)
    }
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
