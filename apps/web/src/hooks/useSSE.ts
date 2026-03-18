import { useEffect, useRef } from 'react'
import { useQueryClient } from '@tanstack/react-query'

interface SSEEvent {
  type: string
  data: unknown
}

interface FlagsUpdatedData {
  mailbox_id: string
  uid: number
  flags: string[]
}

interface NewMailData {
  mailbox_id: string
  uid: number
}

export function useSSE(enabled: boolean) {
  const queryClient = useQueryClient()
  const esRef = useRef<EventSource | null>(null)
  const retryTimer = useRef<ReturnType<typeof setTimeout> | null>(null)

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
          const data = event.data as NewMailData
          // Invalidate message list for the affected mailbox
          queryClient.invalidateQueries({ queryKey: ['messages', data.mailbox_id] })
          // Invalidate mailbox list (unread count may change)
          queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
          break
        }
        case 'flags.updated': {
          const data = event.data as FlagsUpdatedData
          // Invalidate message list and detail
          queryClient.invalidateQueries({ queryKey: ['messages', data.mailbox_id] })
          queryClient.invalidateQueries({
            queryKey: ['message', data.mailbox_id, data.uid],
          })
          break
        }
        case 'unread.count': {
          queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
          break
        }
        case 'sync.status': {
          queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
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
  }, [enabled, queryClient])
}
