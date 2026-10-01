import { apiFetch } from './client'

export interface AdminSettings {
  registration_enabled: boolean
  /** true when ALLOW_REGISTRATION pins the value and it can't be changed here */
  registration_locked: boolean
}

export function getAdminSettings(): Promise<AdminSettings> {
  return apiFetch('/api/admin/settings')
}

export function updateAdminSettings(req: { registration_enabled: boolean }): Promise<AdminSettings> {
  return apiFetch('/api/admin/settings', {
    method: 'PUT',
    body: JSON.stringify(req),
  })
}
