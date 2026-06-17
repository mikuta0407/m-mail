import { useEffect, useRef } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { useApp } from '../store/AppContext'
import type { NotificationPref } from '../api/types'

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
  source_mailbox_id: string
  target_mailbox_id: string
  uid: number
}

interface SyncStatusData {
  account_id: string
  status: 'syncing' | 'idle' | 'error'
  message?: string
}

interface SSEEvent {
  type: string
  data: unknown
}

export function useSSE(enabled: boolean, notifPrefs: NotificationPref[] = []) {
  const queryClient = useQueryClient()
  const { addToast } = useApp()
  const esRef = useRef<EventSource | null>(null)
  const retryTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  // Use a ref so the event handler always sees the latest prefs without reconnecting
  const notifPrefsRef = useRef(notifPrefs)
  notifPrefsRef.current = notifPrefs

  useEffect(() => {
    if (!enabled) return

    let retryDelay = 2000

    function connect() {
      const es = new EventSource('/api/events')
      esRef.current = es

      es.onmessage = (e) => {
        try {
          const event: SSEEvent = JSON.parse(e.data)
          handleEvent(event)
        } catch {
          // ignore parse errors
        }
      }

      // Named event types from server
      ;(['mail.new', 'mail.moved', 'unread.count', 'flags.updated', 'sync.status'] as const).forEach((type) => {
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
        retryTimer.current = setTimeout(() => {
          retryDelay = Math.min(retryDelay * 2, 30_000)
          connect()
        }, retryDelay)
      }

      es.addEventListener('open', () => {
        retryDelay = 2000
      })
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
          if (pref?.desktop_enabled && Notification.permission === 'granted') {
            new Notification(fromLabel, {
              body: data.subject || '(no subject)',
              tag: `mail-${data.mailbox_id}-${data.uid}`,
            })
          }
          break
        }
        case 'flags.updated': {
          const data = event.data as FlagsUpdatedData
          queryClient.invalidateQueries({ queryKey: ['messages', data.mailbox_id] })
          queryClient.invalidateQueries({
            queryKey: ['message', data.mailbox_id, data.uid],
          })
          break
        }
        case 'mail.moved': {
          const data = event.data as MailMovedData
          queryClient.invalidateQueries({ queryKey: ['messages', data.source_mailbox_id] })
          queryClient.invalidateQueries({ queryKey: ['messages', data.target_mailbox_id] })
          queryClient.invalidateQueries({ queryKey: ['message', data.source_mailbox_id, data.uid] })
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
      }
    }

    connect()

    return () => {
      if (retryTimer.current) clearTimeout(retryTimer.current)
      esRef.current?.close()
      esRef.current = null
    }
  }, [enabled, queryClient, addToast])
}
