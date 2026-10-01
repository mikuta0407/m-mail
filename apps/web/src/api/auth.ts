import { apiFetch, clearCSRFToken } from './client'
import type { User } from './types'

export function login(email: string, password: string): Promise<{ user: User }> {
  return apiFetch('/api/login', {
    method: 'POST',
    body: JSON.stringify({ email, password }),
  })
}

export async function logout(): Promise<void> {
  await apiFetch('/api/logout', { method: 'POST' })
  clearCSRFToken()
}

export function getMe(): Promise<User> {
  return apiFetch('/api/me')
}

export function getRegistrationStatus(): Promise<{ enabled: boolean }> {
  return apiFetch('/api/registration')
}

export function register(email: string, password: string): Promise<{ user: User }> {
  return apiFetch('/api/register', {
    method: 'POST',
    body: JSON.stringify({ email, password }),
  })
}
