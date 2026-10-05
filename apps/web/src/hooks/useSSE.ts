import { useEffect, useRef } from 'react'
import { matchPath, useLocation, useNavigate } from 'react-router-dom'
import { useQueryClient } from '@tanstack/react-query'
import { useApp } from '../store/AppContext'
import { getMe } from '../api/auth'
import { APIError } from '../api/client'
import { listMailboxes } from '../api/mailboxes'
import type { Mailbox, NotificationPref } from '../api/types'
import { applyFlagsToCache, cachedSeen } from '../utils/messageCache'
import { findInbox } from '../utils/mailbox'

interface MailNewData {
  account_id: string
  mailbox_id: string
  uid: number
  subject: string
  from: Array<{ name: string; address: string }>
  date: string
}

interface FlagsUpdatedData {
  mailbox_id: string
  uid: number
  flags: string[]
}

interface MailMovedData {
  account_id?: string
  source_mailbox_id: string
  target_mailbox_id: string
  /** 0 for a bulk move (filter run) of count messages. */
  uid: number
  count?: number
}

interface SyncStatusData {
  account_id: string
  status: 'syncing' | 'idle' | 'error'
  message?: string
}

// Event names sent by the server (internal/notify/sse.go). The server only
// sends named events, so there is no generic onmessage handler.
const EVENT_TYPES = [
  'mail.new', 'mail.moved', 'unread.count', 'flags.updated', 'sync.status',
  'mailbox.reset', 'mailboxes.changed', 'resync',
] as const

interface SSEEvent {
  type: (typeof EVENT_TYPES)[number]
  data: unknown
}

export function useSSE(enabled: boolean, notifPrefs: NotificationPref[] = []) {
  const queryClient = useQueryClient()
  const { addToast } = useApp()
  const esRef = useRef<EventSource | null>(null)
  const retryTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  // Use a ref so the event handler always sees the latest prefs without reconnecting
  const notifPrefsRef = useRef(notifPrefs)
  useEffect(() => {
    notifPrefsRef.current = notifPrefs
  }, [notifPrefs])
  // Latest route, read by event handlers without reconnecting.
  const { pathname } = useLocation()
  const navigate = useNavigate()
  const routeRef = useRef({ pathname, navigate })
  useEffect(() => {
    routeRef.current = { pathname, navigate }
  })

  useEffect(() => {
    if (!enabled) return

    let retryDelay = 2000
    let stopped = false
    let hasConnected = false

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
        if (hasConnected) {
          // Events published while we were disconnected are lost; refetch.
          queryClient.invalidateQueries({ queryKey: ['messages'] })
          queryClient.invalidateQueries({ queryKey: ['message'] })
          queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
        }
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

    function handleEvent(event: SSEEvent) {
      switch (event.type) {
        case 'mail.new': {
          const data = event.data as MailNewData
          // Invalidate message list and mailbox unread counts
          queryClient.invalidateQueries({ queryKey: ['messages', data.mailbox_id] })
          queryClient.invalidateQueries({ queryKey: ['mailboxes'] })

          // App-internal toast (always shown when mail.new arrives via SSE —
          // backend already filters by notify_enabled)
          const fromLabel =
            data.from?.[0]?.name || data.from?.[0]?.address || 'New message'
          addToast(fromLabel, data.subject || '(no subject)')

          // Desktop notification if permission granted and desktop_enabled for this mailbox
          const pref = notifPrefsRef.current.find((p) => p.mailbox_id === data.mailbox_id)
          if (
            pref?.desktop_enabled &&
            typeof Notification !== 'undefined' &&
            Notification.permission === 'granted'
          ) {
            new Notification(fromLabel, {
              body: data.subject || '(no subject)',
              tag: `mail-${data.mailbox_id}-${data.uid}`,
            })
          }
          break
        }
        case 'flags.updated': {
          const data = event.data as FlagsUpdatedData
          if (!data.uid) {
            // uid 0: the whole mailbox changed (mark-all-read).
            queryClient.invalidateQueries({ queryKey: ['messages', data.mailbox_id] })
            queryClient.invalidateQueries({ queryKey: ['message', data.mailbox_id] })
            queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
            break
          }
          // Patch the cached flags instead of refetching the message body.
          const wasSeen = cachedSeen(queryClient, data.mailbox_id, data.uid)
          applyFlagsToCache(queryClient, data.mailbox_id, data.uid, data.flags)
          queryClient.invalidateQueries({ queryKey: ['messages', data.mailbox_id] })
          // Unread badges: the server also sends unread.count after its own
          // flag changes; refresh here only when \Seen (possibly) changed.
          if (wasSeen !== data.flags.includes('\\Seen')) {
            queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
          }
          break
        }
        case 'mail.moved': {
          const data = event.data as MailMovedData
          queryClient.invalidateQueries({ queryKey: ['messages', data.source_mailbox_id] })
          queryClient.invalidateQueries({ queryKey: ['messages', data.target_mailbox_id] })
          if (data.uid) {
            queryClient.invalidateQueries({ queryKey: ['message', data.source_mailbox_id, data.uid] })
          } else {
            // Bulk move: which uids left is unknown, recheck any cached message.
            queryClient.invalidateQueries({ queryKey: ['message', data.source_mailbox_id] })
          }
          queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
          break
        }
        case 'unread.count': {
          queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
          break
        }
        case 'sync.status': {
          const data = event.data as SyncStatusData
          queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
          if (data.status === 'syncing') {
            addToast('Account syncing', data.message || 'Connecting and refreshing mailboxes.')
          }
          if (data.status === 'error') {
            addToast('Account sync failed', data.message || 'Account sync could not complete.')
          }
          break
        }
        case 'mailbox.reset': {
          // UIDVALIDITY changed: every cached UID for this mailbox is stale.
          const data = event.data as { mailbox_id: string }
          queryClient.invalidateQueries({ queryKey: ['messages', data.mailbox_id] })
          queryClient.removeQueries({ queryKey: ['message', data.mailbox_id] })
          queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
          break
        }
        case 'mailboxes.changed': {
          // Folders were created / deleted / renamed on the server.
          const data = event.data as { account_id: string }
          void handleMailboxesChanged(data.account_id)
          break
        }
        case 'resync': {
          // The server dropped events for us (slow consumer): refetch everything.
          queryClient.invalidateQueries()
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
      queryClient.invalidateQueries({ queryKey: ['notification-prefs'] })
      // The open folder is gone: go to the account's INBOX.
      const { pathname: path, navigate: nav } = routeRef.current
      const m = matchPath('/mailbox/:accountId/:mailboxId/*', path)
      if (m?.params.accountId === accountId && m.params.mailboxId && !present.has(m.params.mailboxId)) {
        const inbox = findInbox(after)
        nav(inbox ? `/mailbox/${accountId}/${inbox.id}` : '/accounts', { replace: true })
        addToast('Folder removed', 'The open folder no longer exists on the server.')
      }
    }

    connect()

    return () => {
      stopped = true
      if (retryTimer.current) clearTimeout(retryTimer.current)
      esRef.current?.close()
      esRef.current = null
    }
  }, [enabled, queryClient, addToast])
}
