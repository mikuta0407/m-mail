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

/** Result of a filter run, reported by the filter.run_done SSE event. */
export interface FilterRunDone {
  filter_id: string
  scanned: number
  matched: number
  moved: number
  /**
   * Matching messages left in place (e.g. the target folder is gone or the
   * move was refused). Missing from older servers: treat as 0.
   */
  skipped?: number
  /** Set when the run stopped early; the counts are what was done so far. */
  error?: string
}

/** 202 {"started": true}; servers before async runs answered 200 with the result. */
export type FilterRunStart = { started: true } | Omit<FilterRunDone, 'filter_id'>

/**
 * Start applying a filter (enabled or not) to the messages already in its
 * source mailboxes. The server answers 202 at once; the result follows as a
 * filter.run_done event. 409 FILTER_RUNNING while a run is in progress.
 */
export function runFilter(id: string): Promise<FilterRunStart> {
  return apiFetch(`/api/filters/${id}/run`, { method: 'POST' })
}
