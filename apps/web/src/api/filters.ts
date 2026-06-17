import { apiFetch } from './client'
import type { FilterRequest, MailFilter } from './types'

export function listFilters(): Promise<MailFilter[]> {
  return apiFetch('/api/filters')
}

export function createFilter(data: FilterRequest): Promise<MailFilter> {
  return apiFetch('/api/filters', { method: 'POST', body: JSON.stringify(data) })
}

export function updateFilter(id: string, data: FilterRequest): Promise<MailFilter> {
  return apiFetch(`/api/filters/${id}`, { method: 'PUT', body: JSON.stringify(data) })
}

export function deleteFilter(id: string): Promise<void> {
  return apiFetch(`/api/filters/${id}`, { method: 'DELETE' })
}