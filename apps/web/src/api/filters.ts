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

/**
 * Set the evaluation order (the first matching filter moves a message).
 * ids must be all of the user's filters; 409 FILTER_ORDER_MISMATCH if they
 * changed meanwhile. Returns the filters in the new order.
 */
export function reorderFilters(ids: string[]): Promise<MailFilter[]> {
  return apiFetch('/api/filters/order', { method: 'PUT', body: JSON.stringify({ ids }) })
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
  /** Set when the run is part of "Run all" (summarised by filter.run_all_done). */
  run_all?: boolean
}

/** Totals of "Run all", reported by the filter.run_all_done SSE event. */
export interface FilterRunAllDone {
  filters: number
  scanned: number
  matched: number
  moved: number
  skipped: number
  /** Runs that stopped early or could not start. */
  failed: number
}

/**
 * Run all enabled filters one after another, from the top of the list. Each
 * result follows as a filter.run_done event (run_all set), the totals as a
 * filter.run_all_done event. 409 FILTER_RUNNING if one of them is running,
 * 400 NO_ENABLED_FILTERS if there is none.
 */
export function runAllFilters(): Promise<{ started: true; filters: number }> {
  return apiFetch('/api/filters/run-all', { method: 'POST' })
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

/**
 * Filter export document: accounts and folders are referred to by address
 * and folder name, so it can be imported on another instance.
 */
export interface FilterExport {
  format: 'm-mail-filters'
  version: number
  exported_at: string
  filters: unknown[]
}

export function exportFilters(): Promise<FilterExport> {
  return apiFetch('/api/filters/export')
}

/** Why a filter of a document cannot be imported (or replace the filters). */
export interface FilterIssue {
  /** Position in the document's filters; -1 for the document as a whole. */
  index: number
  name: string
  /** Field of the filter ("account", "target_mailbox", "conditions[2].value"); missing = the whole filter. */
  path?: string
  error: string
  code: string
}

export interface FilterImportResult {
  imported: MailFilter[]
  /** Filters of the document that were not imported, with the reason. */
  skipped: FilterIssue[]
}

export interface FilterReplaceResult {
  /** Whether the document can replace the filters; when false nothing changed. */
  valid: boolean
  errors: FilterIssue[]
  /** The filters after the replacement (not on a dry run). */
  filters?: MailFilter[]
}

/**
 * Replace all filters by those of an export document (in its order). Nothing
 * changes unless all are valid; dryRun only validates. 409 FILTER_RUNNING
 * while a filter runs.
 */
export function replaceFilters(doc: unknown, options: { dryRun?: boolean; signal?: AbortSignal } = {}): Promise<FilterReplaceResult> {
  return apiFetch(`/api/filters${options.dryRun ? '?dry_run=1' : ''}`, {
    method: 'PUT',
    body: JSON.stringify(doc),
    signal: options.signal,
  })
}

/**
 * Add the filters of an export document. Each goes to the matching account
 * (same login and server, else same address) unless accountID is given;
 * disable imports them disabled. Filters that cannot be imported are
 * skipped and reported, the others are imported.
 */
export function importFilters(
  doc: unknown,
  options: { accountID?: string; disable?: boolean } = {},
): Promise<FilterImportResult> {
  const params = new URLSearchParams()
  if (options.accountID) params.set('account_id', options.accountID)
  if (options.disable) params.set('disable', '1')
  const query = params.toString()
  return apiFetch(`/api/filters/import${query ? `?${query}` : ''}`, { method: 'POST', body: JSON.stringify(doc) })
}
