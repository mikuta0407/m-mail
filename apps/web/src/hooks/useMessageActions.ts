import { useCallback, useEffect, useRef, useState } from 'react'
import { matchPath, useLocation, useNavigate } from 'react-router-dom'
import { useQueryClient } from '@tanstack/react-query'
import { useApp } from '../store/AppContext'
import { isAPIError } from '../api/client'
import { deleteMessage, moveMessage } from '../api/messages'

const UIDVALIDITY_CHANGED = 'UIDVALIDITY_CHANGED'
const CONFIRM_PERMANENT_DELETE = 'CONFIRM_PERMANENT_DELETE'

function errorMessage(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

/** The message currently opened via the /mailbox/:accountId/:mailboxId/:uid route. */
export function useOpenMessage(): { accountId: string; mailboxId: string; uid: number } | null {
  const { pathname } = useLocation()
  const m = matchPath('/mailbox/:accountId/:mailboxId/:uid', pathname)
  if (!m?.params.accountId || !m.params.mailboxId || !m.params.uid) return null
  return {
    accountId: m.params.accountId,
    mailboxId: m.params.mailboxId,
    uid: parseInt(m.params.uid, 10),
  }
}

/**
 * Error reporting for UID-addressed calls. A UIDVALIDITY_CHANGED error means
 * every cached UID of the mailbox is stale: reload it instead of showing the
 * raw error. Returns true when err was such an error.
 */
export function useMailboxErrorHandler() {
  const queryClient = useQueryClient()
  const { addToast } = useApp()

  const handleStale = useCallback((err: unknown, mailboxId: string): boolean => {
    if (!isAPIError(err, UIDVALIDITY_CHANGED)) return false
    addToast('Folder reloaded', 'This folder changed on the server and was reloaded.')
    queryClient.invalidateQueries({ queryKey: ['messages', mailboxId] })
    queryClient.removeQueries({ queryKey: ['message', mailboxId] })
    queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
    return true
  }, [addToast, queryClient])

  const reportError = useCallback((err: unknown, mailboxId: string, title: string) => {
    if (handleStale(err, mailboxId)) return
    addToast(title, errorMessage(err))
  }, [addToast, handleStale])

  return { handleStale, reportError }
}

interface BulkTarget {
  accountId: string
  mailboxId: string
  uids: number[]
  uidValidity?: number
}

/** After uids left mailboxId: refresh, unselect and leave a now-gone open message. */
function useAfterRemoval() {
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const { clearChecked } = useApp()
  // The open message when the (async) operation completes, not when it
  // started: the user may have opened another message meanwhile.
  const open = useOpenMessage()
  const openRef = useRef(open)
  useEffect(() => {
    openRef.current = open
  })

  return useCallback((t: BulkTarget, removed: number[], otherMailboxId?: string) => {
    queryClient.invalidateQueries({ queryKey: ['messages', t.mailboxId] })
    if (otherMailboxId) queryClient.invalidateQueries({ queryKey: ['messages', otherMailboxId] })
    queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
    for (const uid of removed) {
      queryClient.removeQueries({ queryKey: ['message', t.mailboxId, uid] })
    }
    clearChecked(t.mailboxId)
    const current = openRef.current
    if (current && current.mailboxId === t.mailboxId && removed.includes(current.uid)) {
      navigate(`/mailbox/${t.accountId}/${t.mailboxId}`)
    }
  }, [queryClient, navigate, clearChecked])
}

function countLabel(n: number): string {
  return n === 1 ? '1 message' : `${n} messages`
}

export function useMoveMessages() {
  const { addToast } = useApp()
  const { handleStale } = useMailboxErrorHandler()
  const afterRemoval = useAfterRemoval()

  return useCallback(async (t: BulkTarget & { targetMailboxId: string }) => {
    const results = await Promise.allSettled(
      t.uids.map((uid) => moveMessage(t.mailboxId, uid, t.targetMailboxId, t.uidValidity)),
    )
    const moved = t.uids.filter((_, i) => results[i].status === 'fulfilled')
    const failures = results.filter((r): r is PromiseRejectedResult => r.status === 'rejected')
    afterRemoval(t, moved, t.targetMailboxId)

    if (failures.length === 0) {
      addToast('Moved', `${countLabel(moved.length)} moved.`)
      return
    }
    if (failures.some((f) => handleStale(f.reason, t.mailboxId))) return
    addToast(
      moved.length > 0 ? `Moved ${moved.length} of ${t.uids.length}` : 'Move failed',
      `${countLabel(failures.length)} could not be moved: ${errorMessage(failures[0].reason)}`,
    )
  }, [addToast, handleStale, afterRemoval])
}

/**
 * Delete messages (move to Trash). Messages the server can only expunge are
 * held in pendingPermanent until the user confirms (confirmPermanent) or
 * cancels (cancelPermanent).
 */
export function useDeleteMessages() {
  const { addToast } = useApp()
  const { handleStale } = useMailboxErrorHandler()
  const afterRemoval = useAfterRemoval()
  const [pendingPermanent, setPendingPermanent] = useState<BulkTarget | null>(null)

  const run = useCallback(async (t: BulkTarget, permanent: boolean) => {
    const results = await Promise.allSettled(
      t.uids.map((uid) => deleteMessage(t.mailboxId, uid, { uidValidity: t.uidValidity, permanent })),
    )
    const deleted: number[] = []
    const needConfirm: number[] = []
    const failures: unknown[] = []
    let trashId: string | undefined
    results.forEach((r, i) => {
      if (r.status === 'fulfilled') {
        deleted.push(t.uids[i])
        trashId ??= r.value?.target_mailbox_id
      } else if (!permanent && isAPIError(r.reason, CONFIRM_PERMANENT_DELETE)) {
        needConfirm.push(t.uids[i])
      } else {
        failures.push(r.reason)
      }
    })

    if (deleted.length > 0) afterRemoval(t, deleted, trashId)
    if (needConfirm.length > 0) setPendingPermanent({ ...t, uids: needConfirm })

    if (failures.length > 0) {
      if (failures.some((f) => handleStale(f, t.mailboxId))) return
      addToast(
        'Delete failed',
        `${countLabel(failures.length)} could not be deleted: ${errorMessage(failures[0])}`,
      )
    } else if (deleted.length > 0) {
      addToast(permanent ? 'Deleted' : 'Moved to Trash', `${countLabel(deleted.length)} ${permanent ? 'deleted permanently' : 'moved to Trash'}.`)
    }
  }, [addToast, handleStale, afterRemoval])

  const deleteMessages = useCallback((t: BulkTarget) => run(t, false), [run])

  const confirmPermanent = useCallback(() => {
    if (!pendingPermanent) return
    setPendingPermanent(null)
    void run(pendingPermanent, true)
  }, [pendingPermanent, run])

  const cancelPermanent = useCallback(() => setPendingPermanent(null), [])

  return { deleteMessages, pendingPermanent, confirmPermanent, cancelPermanent }
}
