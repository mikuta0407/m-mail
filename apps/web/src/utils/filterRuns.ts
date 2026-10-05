import { useSyncExternalStore } from 'react'
import type { FilterRunDone } from '../api/filters'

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

/** Mark filterId as running; onTimeout runs if no result arrives in time. */
export function startFilterRun(filterId: string, onTimeout: () => void) {
  const prev = running.get(filterId)
  if (prev) clearTimeout(prev)
  running.set(filterId, setTimeout(() => {
    running.delete(filterId)
    emit()
    onTimeout()
  }, RUN_TIMEOUT_MS))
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

/** Toast title and body describing the result of a filter run. */
export function filterRunMessage(name: string, res: Omit<FilterRunDone, 'filter_id'>): [string, string] {
  const skipped = res.skipped ?? 0
  const counts = `Moved ${res.moved} of ${res.matched} matching messages (scanned ${res.scanned}).`
    + (skipped > 0 ? ` Skipped ${skipped}.` : '')
  if (res.error) return [`Filter "${name}" failed`, `${res.error} ${counts}`]
  return [`Filter "${name}"`, counts]
}
