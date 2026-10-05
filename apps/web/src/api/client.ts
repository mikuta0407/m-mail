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
// In-flight token request, shared so concurrent mutations fetch only once.
let csrfTokenPromise: Promise<string> | null = null

async function fetchCSRFToken(): Promise<string> {
  const res = await fetch('/api/csrf-token')
  if (!res.ok) throw new APIError('Failed to fetch CSRF token', 'CSRF_ERROR', res.status)
  const data = await res.json()
  return data.csrf_token as string
}

export function getCSRFToken(): Promise<string> {
  if (csrfToken) return Promise.resolve(csrfToken)
  if (!csrfTokenPromise) {
    const p = fetchCSRFToken().then(
      (token) => {
        // Ignore the result if the token was cleared while this was pending.
        if (csrfTokenPromise === p) {
          csrfToken = token
          csrfTokenPromise = null
        }
        return token
      },
      (err: unknown) => {
        if (csrfTokenPromise === p) csrfTokenPromise = null
        throw err
      },
    )
    csrfTokenPromise = p
  }
  return csrfTokenPromise
}

export function clearCSRFToken() {
  csrfToken = null
  csrfTokenPromise = null
}

/** True when err is an APIError carrying the given error code. */
export function isAPIError(err: unknown, code: string): err is APIError {
  return err instanceof APIError && err.code === code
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

/**
 * Handle a 401 for a request to path: drop the CSRF token and, unless the
 * caller expects the 401, send the user to /login. Returns true on redirect.
 */
export function handleUnauthorized(path: string): boolean {
  clearCSRFToken()
  if (!shouldRedirectOn401(path)) return false
  window.location.href = '/login'
  return true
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

  if (res.status === 401 && handleUnauthorized(path)) {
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
