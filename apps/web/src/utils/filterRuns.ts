import { useSyncExternalStore } from 'react'
import type { FilterRunAllDone, FilterRunDone } from '../api/filters'
import { t } from '../i18n'

// Filter runs started from this tab ("Run now"). The server answers 202 and
// reports the result later as a filter.run_done SSE event; until then the
// filter shows as running. Kept outside React so the state survives leaving
// the settings page and can be finished from the SSE handler.

// The server gives up on a run after 30 minutes; a little longer here covers
// a filter.run_done event that never arrives.
const RUN_TIMEOUT_MS = 31 * 60_000

const running = new Map<string, ReturnType<typeof setTimeout>>()
let snapshot: ReadonlySet<string> = new Set()
const listeners = new Set<() => void>()

function emit() {
  snapshot = new Set(running.keys())
  listeners.forEach((l) => l())
}

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

/**
 * Mark filterId as running; onTimeout runs if no result arrives in time.
 * queued is how many runs come before this one ("Run all").
 */
export function startFilterRun(filterId: string, onTimeout: () => void, queued = 0) {
  const prev = running.get(filterId)
  if (prev) clearTimeout(prev)
  running.set(filterId, setTimeout(() => {
    running.delete(filterId)
    emit()
    onTimeout()
  }, RUN_TIMEOUT_MS * (queued + 1)))
  emit()
}

/** The run of filterId ended (result event, or the start request failed). */
export function finishFilterRun(filterId: string) {
  const timer = running.get(filterId)
  if (!timer) return
  clearTimeout(timer)
  running.delete(filterId)
  emit()
}

/**
 * Forget every run: their result events may have been lost. A run still
 * going on the server is picked up again by "Run now" (409 FILTER_RUNNING).
 */
export function clearFilterRuns(): string[] {
  const ids = [...running.keys()]
  if (ids.length === 0) return ids
  running.forEach((timer) => clearTimeout(timer))
  running.clear()
  emit()
  return ids
}

/** Ids of the filters currently running (re-renders on change). */
export function useRunningFilters(): ReadonlySet<string> {
  return useSyncExternalStore(subscribe, () => snapshot)
}

/** Toast title and body describing the totals of "Run all". */
export function filterRunAllMessage(res: FilterRunAllDone): [string, string] {
  const vars = { filters: res.filters, moved: res.moved, matched: res.matched, scanned: res.scanned, skipped: res.skipped }
  const counts = res.skipped > 0
    ? t('Ran {filters} filters: moved {moved} of {matched} matching messages (scanned {scanned}). Skipped {skipped}.', vars)
    : t('Ran {filters} filters: moved {moved} of {matched} matching messages (scanned {scanned}).', vars)
  if (res.failed > 0) {
    return [
      t('Run all: some filters failed'),
      t('{summary} {failed} failed; run them one by one to see why.', { summary: counts, failed: res.failed }),
    ]
  }
  return [t('Run all finished'), counts]
}

/** Toast title and body describing the result of a filter run. */
export function filterRunMessage(name: string, res: Omit<FilterRunDone, 'filter_id'>): [string, string] {
  const skipped = res.skipped ?? 0
  const vars = { moved: res.moved, matched: res.matched, scanned: res.scanned, skipped }
  const counts = skipped > 0
    ? t('Moved {moved} of {matched} matching messages (scanned {scanned}). Skipped {skipped}.', vars)
    : t('Moved {moved} of {matched} matching messages (scanned {scanned}).', vars)
  if (res.error) return [t('Filter "{name}" failed', { name }), `${res.error} ${counts}`]
  return [t('Filter "{name}"', { name }), counts]
}
