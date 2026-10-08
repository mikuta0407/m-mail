import { apiFetch } from './client'

export interface AdminSettings {
  registration_enabled: boolean
  /** true when ALLOW_REGISTRATION pins the value and it can't be changed here */
  registration_locked: boolean
  /** Name shown in the UI (top bar, sign-in page, page title). */
  app_name: string
  /** Name used when app_name is reset (APP_NAME, else "m-mail"). */
  app_name_default: string
}

export function getAdminSettings(): Promise<AdminSettings> {
  return apiFetch('/api/admin/settings')
}

/** app_name "" resets the name to the default. */
export function updateAdminSettings(req: { registration_enabled?: boolean; app_name?: string }): Promise<AdminSettings> {
  return apiFetch('/api/admin/settings', {
    method: 'PUT',
    body: JSON.stringify(req),
  })
}
