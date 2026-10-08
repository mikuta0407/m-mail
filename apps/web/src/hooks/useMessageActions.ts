import { useCallback, useEffect, useRef, useState } from 'react'
import { matchPath, useLocation, useNavigate } from 'react-router-dom'
import { useQueryClient } from '@tanstack/react-query'
import { useApp } from '../store/AppContext'
import { APIError, isAPIError } from '../api/client'
import { deleteMessage, getMessage, moveMessage } from '../api/messages'
import { listMailboxes } from '../api/mailboxes'
import type { Mailbox, MessageListResponse } from '../api/types'
import { draftComposeOptions } from '../utils/drafts'
import { findInbox, isDraftsMailbox } from '../utils/mailbox'
import { beginLocalRemoval } from '../utils/localRemovals'
import { t } from '../i18n'

const UIDVALIDITY_CHANGED = 'UIDVALIDITY_CHANGED'
const CONFIRM_PERMANENT_DELETE = 'CONFIRM_PERMANENT_DELETE'
// The message is no longer in the folder (moved or deleted elsewhere).
const NOT_FOUND = 'NOT_FOUND'
// The folder was deleted / renamed on the server; it resyncs the account's
// folder list (a mailboxes.changed event follows).
export const MAILBOX_NOT_FOUND = 'MAILBOX_NOT_FOUND'

// Wording for error codes whose server message is terse (English keys,
// translated in errorMessage).
const CODE_MESSAGES: Record<string, string> = {
  MAILBOX_NOT_FOUND: 'The folder no longer exists on the mail server.',
  SAME_MAILBOX: 'The message is already in that folder.',
  MAILBOX_NOT_SELECTABLE: 'That folder cannot hold messages.',
}

function errorMessage(err: unknown): string {
  if (err instanceof APIError && CODE_MESSAGES[err.code]) return t(CODE_MESSAGES[err.code])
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
 * raw error. A MAILBOX_NOT_FOUND error means a folder of the call (for a
 * move: the source or the target) vanished: refresh the folder list (the
 * mailboxes.changed event then leaves a vanished open folder). Returns true
 * when err was such an error.
 */
export function useMailboxErrorHandler() {
  const queryClient = useQueryClient()
  const { addToast, clearChecked } = useApp()

  const handleStale = useCallback((err: unknown, mailboxId: string): boolean => {
    if (isAPIError(err, MAILBOX_NOT_FOUND)) {
      addToast(t('Folder not found'), t('The folder no longer exists on the mail server; the folder list is being refreshed.'))
      queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
      queryClient.invalidateQueries({ queryKey: ['messages', mailboxId] })
      queryClient.invalidateQueries({ queryKey: ['search'] })
      clearChecked(mailboxId)
      return true
    }
    if (!isAPIError(err, UIDVALIDITY_CHANGED)) return false
    addToast(t('Folder reloaded'), t('This folder changed on the server and was reloaded.'))
    queryClient.invalidateQueries({ queryKey: ['messages', mailboxId] })
    queryClient.removeQueries({ queryKey: ['message', mailboxId] })
    queryClient.invalidateQueries({ queryKey: ['search'] })
    queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
    // The checked uids are stale too.
    clearChecked(mailboxId)
    return true
  }, [addToast, clearChecked, queryClient])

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

/**
 * The message to show after the open uid left the list: the next one in the
 * displayed order, else the previous one, skipping removed messages. Looks
 * at the cached list page (any sort) that contains uid, most recent first.
 */
function neighbourAfterRemoval(
  queryClient: ReturnType<typeof useQueryClient>,
  mailboxId: string,
  uid: number,
  removed: number[],
): number | null {
  const pages = queryClient.getQueryCache()
    .findAll({ queryKey: ['messages', mailboxId] })
    .filter((q) => (q.state.data as MessageListResponse | undefined)?.messages?.some((m) => m.uid === uid))
    .sort((a, b) => b.state.dataUpdatedAt - a.state.dataUpdatedAt)
  const list = (pages[0]?.state.data as MessageListResponse | undefined)?.messages
  if (!list) return null
  const gone = new Set(removed)
  const idx = list.findIndex((m) => m.uid === uid)
  const next = list.slice(idx + 1).find((m) => !gone.has(m.uid))
    ?? list.slice(0, idx).reverse().find((m) => !gone.has(m.uid))
  return next?.uid ?? null
}

/** After uids left mailboxId: refresh, uncheck them and leave a now-gone open message. */
function useAfterRemoval() {
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const { uncheck } = useApp()
  // The open message when the (async) operation completes, not when it
  // started: the user may have opened another message meanwhile.
  const open = useOpenMessage()
  const { search } = useLocation()
  const openRef = useRef({ open, search })
  useEffect(() => {
    openRef.current = { open, search }
  })

  return useCallback((t: BulkTarget, removed: number[], otherMailboxId?: string) => {
    const { open: current, search: qs } = openRef.current
    // Pick the next message from the list as displayed, before it refetches.
    const leavingOpen = !!current && current.mailboxId === t.mailboxId && removed.includes(current.uid)
    const mailboxes = queryClient.getQueryData<Mailbox[]>(['mailboxes', t.accountId]) ?? []
    // Drafts open in the compose window, not in the message view.
    const nextUid = leavingOpen && current && !isDraftsMailbox(mailboxes, t.mailboxId)
      ? neighbourAfterRemoval(queryClient, t.mailboxId, current.uid, removed)
      : null

    queryClient.invalidateQueries({ queryKey: ['messages', t.mailboxId] })
    if (otherMailboxId) queryClient.invalidateQueries({ queryKey: ['messages', otherMailboxId] })
    queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
    for (const uid of removed) {
      queryClient.removeQueries({ queryKey: ['message', t.mailboxId, uid] })
    }
    queryClient.invalidateQueries({ queryKey: ['search'] })
    // Only the removed ones: those that failed stay checked for a retry.
    uncheck(t.mailboxId, removed)
    if (leavingOpen) {
      // Replace: Back must not return to the removed message. The search
      // params (list page) are kept.
      const base = `/mailbox/${t.accountId}/${t.mailboxId}`
      navigate(`${base}${nextUid != null ? `/${nextUid}` : ''}${qs}`, { replace: true })
    }
  }, [queryClient, navigate, uncheck])
}

function countLabel(n: number): string {
  return n === 1 ? t('1 message') : t('{n} messages', { n })
}

export function useMoveMessages() {
  const { addToast } = useApp()
  const { handleStale } = useMailboxErrorHandler()
  const afterRemoval = useAfterRemoval()

  return useCallback(async (target: BulkTarget & { targetMailboxId: string }) => {
    const endRemoval = beginLocalRemoval(target.mailboxId, target.uids)
    const results = await Promise.allSettled(
      target.uids.map((uid) => moveMessage(target.mailboxId, uid, target.targetMailboxId, target.uidValidity)),
    ).finally(endRemoval)
    const moved = target.uids.filter((_, i) => results[i].status === 'fulfilled')
    // Already gone (moved or deleted elsewhere): drop them from the list too.
    const gone = target.uids.filter((_, i) => {
      const r = results[i]
      return r.status === 'rejected' && isAPIError(r.reason, NOT_FOUND)
    })
    const failures = results.filter((r): r is PromiseRejectedResult =>
      r.status === 'rejected' && !isAPIError(r.reason, NOT_FOUND))
    afterRemoval(target, [...moved, ...gone], target.targetMailboxId)

    if (failures.length === 0) {
      addToast(t('Moved'), gone.length > 0
        ? t('{moved} moved; {gone} had already left this folder.', {
            moved: countLabel(moved.length),
            gone: countLabel(gone.length),
          })
        : t('{count} moved.', { count: countLabel(moved.length) }))
      return
    }
    if (failures.some((f) => handleStale(f.reason, target.mailboxId))) return
    addToast(
      moved.length > 0 ? t('Moved {moved} of {total}', { moved: moved.length, total: target.uids.length }) : t('Move failed'),
      t('{count} could not be moved: {error}', { count: countLabel(failures.length), error: errorMessage(failures[0].reason) }),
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

  const run = useCallback(async (target: BulkTarget, permanent: boolean) => {
    const endRemoval = beginLocalRemoval(target.mailboxId, target.uids)
    const results = await Promise.allSettled(
      target.uids.map((uid) => deleteMessage(target.mailboxId, uid, { uidValidity: target.uidValidity, permanent })),
    ).finally(endRemoval)
    const deleted: number[] = []
    const needConfirm: number[] = []
    const gone: number[] = []
    const failures: unknown[] = []
    let trashId: string | undefined
    results.forEach((r, i) => {
      if (r.status === 'fulfilled') {
        deleted.push(target.uids[i])
        trashId ??= r.value?.target_mailbox_id
      } else if (!permanent && isAPIError(r.reason, CONFIRM_PERMANENT_DELETE)) {
        needConfirm.push(target.uids[i])
      } else if (isAPIError(r.reason, NOT_FOUND)) {
        // Already gone (moved or deleted elsewhere).
        gone.push(target.uids[i])
      } else {
        failures.push(r.reason)
      }
    })

    if (deleted.length > 0 || gone.length > 0) afterRemoval(target, [...deleted, ...gone], trashId)
    if (needConfirm.length > 0) setPendingPermanent({ ...target, uids: needConfirm })

    if (failures.length > 0) {
      if (failures.some((f) => handleStale(f, target.mailboxId))) return
      addToast(
        t('Delete failed'),
        t('{count} could not be deleted: {error}', { count: countLabel(failures.length), error: errorMessage(failures[0]) }),
      )
    } else if (deleted.length > 0) {
      const count = countLabel(deleted.length)
      addToast(
        permanent ? t('Deleted') : t('Moved to Trash'),
        permanent ? t('{count} deleted permanently.', { count }) : t('{count} moved to Trash.', { count }),
      )
    } else if (gone.length > 0) {
      addToast(t('Already removed'), t('{count} had already left this folder.', { count: countLabel(gone.length) }))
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

/**
 * Open a saved draft in the compose window. A draft the compose window is
 * already editing stays as it is (reopening the saved copy would fork it);
 * any other is fetched fresh, after the current window saved its work.
 */
export function useOpenDraft() {
  const queryClient = useQueryClient()
  const { openCompose, isDraftInCompose, composeDraftUidUnknown, addToast } = useApp()
  const { reportError } = useMailboxErrorHandler()

  return useCallback(async (accountId: string, mailboxId: string, uid: number, uidValidity?: number) => {
    const alreadyOpen = () => addToast(t('Draft already open'), t('This draft is being edited in the compose window.'))
    if (isDraftInCompose(mailboxId, uid)) {
      alreadyOpen()
      return
    }
    try {
      // The compose window's draft UID is unknown (server without UIDPLUS):
      // compare Message-IDs, or the guard would replace this very draft.
      if (composeDraftUidUnknown(mailboxId)) {
        const detail = await getMessage(mailboxId, uid, uidValidity)
        if (isDraftInCompose(mailboxId, uid, detail.message_id)) {
          alreadyOpen()
          return
        }
      }
      await openCompose(async () => {
        const detail = await queryClient.fetchQuery({
          queryKey: ['message', mailboxId, uid],
          queryFn: () => getMessage(mailboxId, uid, uidValidity),
          staleTime: 0,
        })
        return draftComposeOptions(detail, accountId, mailboxId)
      })
    } catch (err) {
      reportError(err, mailboxId, t('Failed to open draft'))
    }
  }, [queryClient, openCompose, isDraftInCompose, composeDraftUidUnknown, addToast, reportError])
}

/**
 * Handle a MAILBOX_NOT_FOUND on loading mailboxId (shown in the route). The
 * server resyncs the account's folder list on such an error; a folder that
 * was only renamed keeps its id. So refresh the folder list first and leave
 * for the account's INBOX only when the folder is really gone from it. A
 * folder still listed is left alone: the mailboxes.changed event that follows
 * the server's resync retries the failed queries (see useSSE).
 */
export function useLeaveGoneMailbox() {
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const { addToast, clearChecked } = useApp()
  const { pathname } = useLocation()
  const pathRef = useRef(pathname)
  useEffect(() => {
    pathRef.current = pathname
  })
  // The list and the message view may report the same folder at once.
  const inFlight = useRef(new Set<string>())

  return useCallback(async (accountId: string, mailboxId: string) => {
    if (inFlight.current.has(mailboxId)) return
    inFlight.current.add(mailboxId)
    clearChecked(mailboxId)
    queryClient.invalidateQueries({ queryKey: ['search'] })
    let mailboxes: Mailbox[]
    try {
      mailboxes = await queryClient.fetchQuery({
        queryKey: ['mailboxes', accountId],
        queryFn: () => listMailboxes(accountId),
        staleTime: 0,
      })
    } catch {
      return
    } finally {
      inFlight.current.delete(mailboxId)
    }
    if (mailboxes.some((m) => m.id === mailboxId)) return
    queryClient.removeQueries({ queryKey: ['messages', mailboxId] })
    queryClient.removeQueries({ queryKey: ['message', mailboxId] })
    // mailboxes.changed may have left the folder meanwhile.
    const m = matchPath('/mailbox/:accountId/:mailboxId/*', pathRef.current)
    if (m?.params.mailboxId !== mailboxId) return
    const inbox = findInbox(mailboxes)
    navigate(inbox ? `/mailbox/${accountId}/${inbox.id}` : '/accounts', { replace: true })
    // Same wording as useSSE's mailboxes.changed handler: shown once.
    addToast(t('Folder removed'), t('The open folder no longer exists on the server.'))
  }, [queryClient, navigate, addToast, clearChecked])
}
