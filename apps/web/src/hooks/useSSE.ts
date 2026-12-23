import { useEffect, useRef } from 'react'
import { matchPath, useLocation, useNavigate } from 'react-router-dom'
import { useQueryClient } from '@tanstack/react-query'
import { useApp } from '../store/AppContext'
import { getMe } from '../api/auth'
import { APIError } from '../api/client'
import { listMailboxes } from '../api/mailboxes'
import type { FilterRunAllDone, FilterRunDone } from '../api/filters'
import type { Mailbox, MailFilter, NotificationPref } from '../api/types'
import { applyFlagsToCache, cachedSeen } from '../utils/messageCache'
import { findInbox } from '../utils/mailbox'
import { clearFilterRuns, filterRunAllMessage, filterRunMessage, finishFilterRun } from '../utils/filterRuns'
import { isLocalRemoval } from '../utils/localRemovals'
import { t } from '../i18n'

interface MailNewData {
  account_id: string
  mailbox_id: string
  uid: number
  subject: string
  from: Array<{ name: string; address: string }>
  date: string
}

interface MailNewBatchData {
  account_id: string
  mailbox_id: string
  count: number
}

interface FlagsUpdatedData {
  mailbox_id: string
  uid: number
  flags: string[]
}

interface MailMovedData {
  account_id?: string
  source_mailbox_id: string
  /** Empty when the message was deleted permanently (expunged). */
  target_mailbox_id: string
  /** 0 for a bulk move (filter run) of count messages. */
  uid: number
  count?: number
}

interface UnreadCountData {
  mailbox_id: string
  unread_count: number
}

interface SyncStatusData {
  account_id: string
  status: 'syncing' | 'idle' | 'error'
  message?: string
}

// Event names sent by the server (internal/notify/sse.go). The server only
// sends named events, so there is no generic onmessage handler.
const EVENT_TYPES = [
  'mail.new', 'mail.new_batch', 'mail.moved', 'unread.count', 'flags.updated', 'sync.status',
  'mailbox.reset', 'mailboxes.changed', 'filter.run_done', 'filter.run_all_done', 'resync',
] as const

// New-mail notifications arriving within this window of the last one shown
// are combined into a single "N new messages" notification.
const NOTIFY_COALESCE_MS = 2000
// Message-list refreshes caused by events (new, moved, flag changes) are
// batched over this delay, so a burst of events refetches each list once
// instead of once per message.
const MESSAGE_LIST_REFRESH_MS = 300
// Folder-list refetches caused by events are throttled to one per this
// interval: a filter pass moving mail one message at a time sends a few
// events per message, and refetching on each made hundreds of requests.
// Badges stay live meanwhile: unread.count patches the cached counts.
const MAILBOX_LIST_REFRESH_MS = 1000
// A mail.moved for the open message may be our own move/delete, whose caller
// selects the next message itself; give it this long before leaving.
const MOVED_AWAY_GRACE_MS = 2000

/** One new-mail notification: a single message or a count of them. */
interface NewMailNotice {
  mailboxId: string
  count: number
  message?: MailNewData
}

interface SSEEvent {
  type: (typeof EVENT_TYPES)[number]
  data: unknown
}

export function useSSE(enabled: boolean, notifPrefs: NotificationPref[] = []) {
  const queryClient = useQueryClient()
  const { addToast, clearChecked } = useApp()
  const esRef = useRef<EventSource | null>(null)
  const retryTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  // Use a ref so the event handler always sees the latest prefs without reconnecting
  const notifPrefsRef = useRef(notifPrefs)
  useEffect(() => {
    notifPrefsRef.current = notifPrefs
  }, [notifPrefs])
  // Latest route, read by event handlers without reconnecting.
  const { pathname, search } = useLocation()
  const navigate = useNavigate()
  const routeRef = useRef({ pathname, search, navigate })
  useEffect(() => {
    routeRef.current = { pathname, search, navigate }
  })

  useEffect(() => {
    if (!enabled) return

    let retryDelay = 2000
    let stopped = false
    let hasConnected = false
    // Accounts already told about a sync failure (until a non-error status).
    const syncErrorShown = new Set<string>()
    // New-mail notification coalescing (see NOTIFY_COALESCE_MS).
    let noticeTimer: ReturnType<typeof setTimeout> | null = null
    let pendingNotices: NewMailNotice[] = []
    let batchSeq = 0
    // Mailboxes whose message lists to refresh (see invalidateMessageList).
    const refreshMailboxes = new Set<string>()
    let refreshTimer: ReturnType<typeof setTimeout> | null = null
    const timers = new Set<ReturnType<typeof setTimeout>>()
    let mailboxListTimer: ReturnType<typeof setTimeout> | null = null

    function connect() {
      if (stopped) return
      const es = new EventSource('/api/events')
      esRef.current = es

      EVENT_TYPES.forEach((type) => {
        es.addEventListener(type, (e) => {
          try {
            const data = JSON.parse((e as MessageEvent).data)
            handleEvent({ type, data })
          } catch {
            // ignore
          }
        })
      })

      es.onerror = () => {
        es.close()
        esRef.current = null
        if (stopped) return
        // EventSource hides the HTTP status, so probe the session: when it
        // has expired, reconnecting would only fail forever.
        getMe().then(
          () => scheduleReconnect(),
          (err: unknown) => {
            if (stopped) return
            if (err instanceof APIError && err.status === 401) {
              stopped = true
              window.location.href = '/login'
              return
            }
            scheduleReconnect()
          },
        )
      }

      es.addEventListener('open', () => {
        retryDelay = 2000
        // Events published while we were disconnected are lost; refetch.
        if (hasConnected) refetchAfterLostEvents()
        hasConnected = true
      })
    }

    function scheduleReconnect() {
      if (stopped) return
      retryTimer.current = setTimeout(() => {
        retryDelay = Math.min(retryDelay * 2, 30_000)
        connect()
      }, retryDelay)
    }

    function later(fn: () => void, ms: number) {
      const t = setTimeout(() => {
        timers.delete(t)
        fn()
      }, ms)
      timers.add(t)
    }

    /**
     * Refetch what SSE events keep up to date, after events were lost
     * (reconnect, or the server dropped some for us). Account / settings
     * data is not event-driven and needs no refresh.
     */
    function refetchAfterLostEvents() {
      queryClient.invalidateQueries({ queryKey: ['messages'] })
      queryClient.invalidateQueries({ queryKey: ['message'] })
      invalidateMailboxList()
      queryClient.invalidateQueries({ queryKey: ['search'] })
      // A filter.run_done may have been among the lost events: stop showing
      // the runs as running (a run still going is re-detected on "Run now").
      clearFilterRuns()
    }

    function filterName(id: string): string {
      return queryClient.getQueryData<MailFilter[]>(['filters'])?.find((f) => f.id === id)?.name ?? t('Filter')
    }

    /** The message open in the route, if it is in mailboxId (and is uid, if given). */
    function openMessageIn(mailboxId: string, uid?: number) {
      const { pathname: path, search: qs, navigate: nav } = routeRef.current
      const m = matchPath('/mailbox/:accountId/:mailboxId/:uid', path)
      if (!m?.params.accountId || m.params.mailboxId !== mailboxId) return null
      if (uid !== undefined && Number(m.params.uid) !== uid) return null
      // Back to the list, keeping its page (search params).
      const leave = () => nav(`/mailbox/${m.params.accountId}/${mailboxId}${qs}`, { replace: true })
      return { leave }
    }

    /**
     * Store a mailbox's new unread count in the cached folder lists. Returns
     * true when a cached count differed (the mailbox's lists are stale).
     */
    function patchUnreadCount(mailboxId: string, count: number): boolean {
      let changed = false
      for (const [key, list] of queryClient.getQueriesData<Mailbox[]>({ queryKey: ['mailboxes'] })) {
        const mb = list?.find((m) => m.id === mailboxId)
        if (!mb || mb.unread_count === count) continue
        changed = true
        queryClient.setQueryData<Mailbox[]>(key, list?.map((m) => (m.id === mailboxId ? { ...m, unread_count: count } : m)))
      }
      return changed
    }

    /**
     * Refetch the cached folder lists, at most once per
     * MAILBOX_LIST_REFRESH_MS. Trailing: the refetch runs after the window,
     * so it always sees the state after the last event in it.
     */
    function invalidateMailboxList() {
      if (mailboxListTimer) return
      mailboxListTimer = setTimeout(() => {
        mailboxListTimer = null
        queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
      }, MAILBOX_LIST_REFRESH_MS)
    }

    /** Refetch a mailbox's message lists, batched over MESSAGE_LIST_REFRESH_MS. */
    function invalidateMessageList(mailboxId: string) {
      refreshMailboxes.add(mailboxId)
      if (refreshTimer) return
      refreshTimer = setTimeout(() => {
        refreshTimer = null
        for (const id of refreshMailboxes) {
          queryClient.invalidateQueries({ queryKey: ['messages', id] })
        }
        refreshMailboxes.clear()
      }, MESSAGE_LIST_REFRESH_MS)
    }

    /**
     * Show a new-mail notification. The first one after a quiet period is
     * shown at once; any arriving within NOTIFY_COALESCE_MS after it are
     * combined into one, so a burst doesn't flood toasts and the desktop.
     */
    function notifyNewMail(notice: NewMailNotice) {
      // The server only notifies for folders with notifications enabled;
      // skip as well if this client already knows they were turned off.
      const pref = notifPrefsRef.current.find((p) => p.mailbox_id === notice.mailboxId)
      if (pref && !pref.notify_enabled) return
      if (noticeTimer) {
        pendingNotices.push(notice)
        return
      }
      showNotices([notice])
      startNoticeWindow()
    }

    function startNoticeWindow() {
      noticeTimer = setTimeout(() => {
        noticeTimer = null
        if (pendingNotices.length === 0) return
        const notices = pendingNotices
        pendingNotices = []
        showNotices(notices)
        startNoticeWindow()
      }, NOTIFY_COALESCE_MS)
    }

    function showNotices(notices: NewMailNotice[]) {
      const total = notices.reduce((n, x) => n + x.count, 0)
      const single = notices.length === 1 && notices[0].count === 1 ? notices[0].message : undefined
      let title: string
      let body: string
      let tag: string
      if (single) {
        title = single.from?.[0]?.name || single.from?.[0]?.address || t('New message')
        body = single.subject || t('(no subject)')
        tag = `mail-${single.mailbox_id}-${single.uid}`
      } else {
        title = t('{n} new messages', { n: total })
        const folders = new Set(notices.map((x) => x.mailboxId))
        body = folders.size === 1 ? t('New mail arrived in one folder.') : t('New mail arrived in {n} folders.', { n: folders.size })
        tag = `mail-batch-${notices[0].mailboxId}`
      }
      // Two mails with the same sender and subject are two toasts; the same
      // message reported twice (same uid) is one. Each batch is its own.
      addToast(title, body, single ? tag : `${tag}-${++batchSeq}`)

      // Desktop notification if permission granted and desktop_enabled for one of the mailboxes
      const desktop = notices.some((x) =>
        notifPrefsRef.current.find((p) => p.mailbox_id === x.mailboxId)?.desktop_enabled,
      )
      if (desktop && typeof Notification !== 'undefined' && Notification.permission === 'granted') {
        new Notification(title, { body, tag })
      }
    }

    function handleEvent(event: SSEEvent) {
      switch (event.type) {
        case 'mail.new': {
          const data = event.data as MailNewData
          invalidateMessageList(data.mailbox_id)
          invalidateMailboxList()
          notifyNewMail({ mailboxId: data.mailbox_id, count: 1, message: data })
          break
        }
        case 'mail.new_batch': {
          // Sent instead of individual mail.new events when many arrived at once.
          const data = event.data as MailNewBatchData
          invalidateMessageList(data.mailbox_id)
          invalidateMailboxList()
          if (data.count > 0) notifyNewMail({ mailboxId: data.mailbox_id, count: data.count })
          break
        }
        case 'flags.updated': {
          const data = event.data as FlagsUpdatedData
          if (!data.uid) {
            // uid 0: the whole mailbox changed (mark-all-read).
            invalidateMessageList(data.mailbox_id)
            queryClient.invalidateQueries({ queryKey: ['message', data.mailbox_id] })
            invalidateMailboxList()
            break
          }
          // Patch the cached flags instead of refetching the message body.
          const wasSeen = cachedSeen(queryClient, data.mailbox_id, data.uid)
          applyFlagsToCache(queryClient, data.mailbox_id, data.uid, data.flags)
          invalidateMessageList(data.mailbox_id)
          // Unread badges: the server also sends unread.count after its own
          // flag changes; refresh here only when \Seen (possibly) changed.
          if (wasSeen !== data.flags.includes('\\Seen')) {
            invalidateMailboxList()
          }
          break
        }
        case 'mail.moved': {
          const data = event.data as MailMovedData
          const deleted = !data.target_mailbox_id
          invalidateMessageList(data.source_mailbox_id)
          if (!deleted) invalidateMessageList(data.target_mailbox_id)
          queryClient.invalidateQueries({ queryKey: ['search'] })
          invalidateMailboxList()
          if (data.uid) {
            const uid = data.uid
            if (openMessageIn(data.source_mailbox_id, uid)) {
              // The open message left its folder. If this was our own move / delete,
              // its caller moves on to the next message meanwhile.
              later(() => {
                const open = openMessageIn(data.source_mailbox_id, uid)
                // Still being removed by this tab: its caller moves on.
                if (!open || isLocalRemoval(data.source_mailbox_id, uid)) return
                open.leave()
                if (deleted) addToast(t('Message deleted'), t('The open message was deleted.'))
                else addToast(t('Message moved'), t('The open message was moved to another folder.'))
                queryClient.removeQueries({ queryKey: ['message', data.source_mailbox_id, uid] })
              }, MOVED_AWAY_GRACE_MS)
            } else {
              queryClient.removeQueries({ queryKey: ['message', data.source_mailbox_id, uid] })
            }
          } else {
            // Bulk move: which uids left is unknown, recheck any cached message.
            queryClient.invalidateQueries({ queryKey: ['message', data.source_mailbox_id] })
          }
          break
        }
        case 'unread.count': {
          const data = event.data as UnreadCountData
          // Another client read / deleted messages: the open list's bold
          // state is stale too. Only on an actual change of the count: the
          // server also sends this after a list fetch that corrected it, and
          // refetching the list for an unchanged count would loop.
          if (patchUnreadCount(data.mailbox_id, data.unread_count)) {
            invalidateMessageList(data.mailbox_id)
          }
          invalidateMailboxList()
          break
        }
        case 'sync.status': {
          const data = event.data as SyncStatusData
          invalidateMailboxList()
          if (data.status === 'syncing') {
            addToast(t('Account syncing'), data.message || t('Connecting and refreshing mailboxes.'))
          }
          if (data.status === 'error') {
            // Once per failure, not for every retry of a still-broken account.
            if (!syncErrorShown.has(data.account_id)) {
              syncErrorShown.add(data.account_id)
              addToast(t('Account sync failed'), data.message || t('Account sync could not complete.'))
            }
          } else {
            syncErrorShown.delete(data.account_id)
          }
          break
        }
        case 'mailbox.reset': {
          // UIDVALIDITY changed: every cached UID for this mailbox is stale.
          const data = event.data as { mailbox_id: string }
          // Leave an open message of this mailbox first: refetched under the
          // new UIDVALIDITY its uid could show a different message.
          const open = openMessageIn(data.mailbox_id)
          if (open) {
            open.leave()
            addToast(t('Folder reloaded'), t('This folder changed on the server and was reloaded.'))
          }
          queryClient.invalidateQueries({ queryKey: ['messages', data.mailbox_id] })
          queryClient.removeQueries({ queryKey: ['message', data.mailbox_id] })
          queryClient.invalidateQueries({ queryKey: ['search'] })
          clearChecked(data.mailbox_id)
          invalidateMailboxList()
          break
        }
        case 'mailboxes.changed': {
          // Folders were created / deleted / renamed on the server.
          const data = event.data as { account_id: string }
          void handleMailboxesChanged(data.account_id)
          break
        }
        case 'filter.run_all_done': {
          addToast(...filterRunAllMessage(event.data as FilterRunAllDone))
          break
        }
        case 'filter.run_done': {
          const data = event.data as FilterRunDone
          finishFilterRun(data.filter_id)
          // Runs of "Run all" are summarised by filter.run_all_done.
          if (!data.run_all) addToast(...filterRunMessage(filterName(data.filter_id), data))
          // mail.moved (bulk) already refreshed the folders; recheck counts
          // in case of an older server or a lost event.
          if (data.moved > 0) {
            queryClient.invalidateQueries({ queryKey: ['messages'] })
            invalidateMailboxList()
            queryClient.invalidateQueries({ queryKey: ['search'] })
          }
          break
        }
        case 'resync': {
          // The server dropped events for us (slow consumer).
          refetchAfterLostEvents()
          break
        }
      }
    }

    async function handleMailboxesChanged(accountId: string) {
      const before = queryClient.getQueryData<Mailbox[]>(['mailboxes', accountId])
      let after: Mailbox[]
      try {
        after = await queryClient.fetchQuery({
          queryKey: ['mailboxes', accountId],
          queryFn: () => listMailboxes(accountId),
          staleTime: 0,
        })
      } catch {
        return
      }
      const present = new Set(after.map((m) => m.id))
      // Drop everything cached for folders that vanished.
      for (const mb of before ?? []) {
        if (present.has(mb.id)) continue
        queryClient.removeQueries({ queryKey: ['messages', mb.id] })
        queryClient.removeQueries({ queryKey: ['message', mb.id] })
      }
      // The server disables filters / clears targets / drops sources of
      // vanished folders, and adjusts notification settings.
      queryClient.invalidateQueries({ queryKey: ['notification-prefs'] })
      queryClient.invalidateQueries({ queryKey: ['filters'] })
      // Loads that failed with MAILBOX_NOT_FOUND for a folder that is still
      // there (renamed on the server, same id) work now: retry them.
      queryClient.invalidateQueries({
        predicate: (q) =>
          (q.queryKey[0] === 'messages' || q.queryKey[0] === 'message') &&
          present.has(String(q.queryKey[1])) &&
          q.state.status === 'error',
      })
      // The open folder is gone: go to the account's INBOX.
      const { pathname: path, navigate: nav } = routeRef.current
      const m = matchPath('/mailbox/:accountId/:mailboxId/*', path)
      if (m?.params.accountId === accountId && m.params.mailboxId && !present.has(m.params.mailboxId)) {
        const inbox = findInbox(after)
        nav(inbox ? `/mailbox/${accountId}/${inbox.id}` : '/accounts', { replace: true })
        addToast(t('Folder removed'), t('The open folder no longer exists on the server.'))
      }
    }

    connect()

    return () => {
      stopped = true
      if (retryTimer.current) clearTimeout(retryTimer.current)
      if (noticeTimer) clearTimeout(noticeTimer)
      if (refreshTimer) clearTimeout(refreshTimer)
      if (mailboxListTimer) clearTimeout(mailboxListTimer)
      timers.forEach((t) => clearTimeout(t))
      esRef.current?.close()
      esRef.current = null
    }
  }, [enabled, queryClient, addToast, clearChecked])
}
