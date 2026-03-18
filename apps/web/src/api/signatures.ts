import { apiFetch } from './client'

export interface Signature {
  id: string
  name: string
  body: string
  is_default: boolean
  created_at: string
  updated_at: string
}

export function listSignatures(): Promise<Signature[]> {
  return apiFetch('/api/signatures')
}

export function createSignature(data: { name: string; body: string; is_default: boolean }): Promise<Signature> {
  return apiFetch('/api/signatures', { method: 'POST', body: JSON.stringify(data) })
}

export function updateSignature(id: string, data: { name: string; body: string; is_default: boolean }): Promise<Signature> {
  return apiFetch(`/api/signatures/${id}`, { method: 'PUT', body: JSON.stringify(data) })
}

export function deleteSignature(id: string): Promise<void> {
  return apiFetch(`/api/signatures/${id}`, { method: 'DELETE' })
}
