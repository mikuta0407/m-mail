import { apiFetch } from './client'

export interface AppConfig {
  app_name: string
  accent_color: string
  max_accounts_per_user?: number
}

export function getAppConfig(): Promise<AppConfig> {
  return apiFetch('/api/config')
}
