import { apiFetch } from './client'

export interface AppConfig {
  app_name: string
  accent_color: string
}

export function getAppConfig(): Promise<AppConfig> {
  return apiFetch('/api/config')
}
