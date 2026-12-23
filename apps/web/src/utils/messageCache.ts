import type { QueryClient } from '@tanstack/react-query'
import type { MessageDetail, MessageListResponse } from '../api/types'
import type { SearchResponse } from '../api/search'

const SEEN = '\\Seen'

/**
 * UIDVALIDITY of mailboxId as most recently seen in a cached message list,
 * search result or message, so UID-addressed requests can be checked by the
 * server.
 */
export function cachedUidValidity(queryClient: QueryClient, mailboxId: string): number | undefined {
  let best: { at: number; value: number } | undefined
  const consider = (at: number, value: number | undefined) => {
    if (value && (!best || at > best.at)) best = { at, value }
  }
  const cache = queryClient.getQueryCache()
  for (const q of cache.findAll({ queryKey: ['messages', mailboxId] })) {
    consider(q.state.dataUpdatedAt, (q.state.data as MessageListResponse | undefined)?.uid_validity)
  }
  for (const q of cache.findAll({ queryKey: ['message', mailboxId] })) {
    consider(q.state.dataUpdatedAt, (q.state.data as MessageDetail | undefined)?.uid_validity)
  }
  for (const q of cache.findAll({ queryKey: ['search'] })) {
    const hit = (q.state.data as SearchResponse | undefined)?.results?.find((r) => r.mailbox_id === mailboxId)
    consider(q.state.dataUpdatedAt, hit?.uid_validity)
  }
  return best?.value
}

/** Seen state of a message according to the cache (undefined: not cached). */
export function cachedSeen(queryClient: QueryClient, mailboxId: string, uid: number): boolean | undefined {
  const detail = queryClient.getQueryData<MessageDetail>(['message', mailboxId, uid])
  if (detail) return detail.flags.includes(SEEN)
  for (const [, data] of queryClient.getQueriesData<MessageListResponse>({ queryKey: ['messages', mailboxId] })) {
    const m = data?.messages?.find((x) => x.uid === uid)
    if (m) return m.seen
  }
  return undefined
}

/**
 * Write a message's new flags into every cached copy (detail, lists, search
 * results) without refetching the message body.
 */
export function applyFlagsToCache(queryClient: QueryClient, mailboxId: string, uid: number, flags: string[]) {
  const seen = flags.includes(SEEN)
  queryClient.setQueryData<MessageDetail>(['message', mailboxId, uid], (old) =>
    old ? { ...old, flags } : old,
  )
  queryClient.setQueriesData<MessageListResponse>({ queryKey: ['messages', mailboxId] }, (old) => {
    if (!old?.messages?.some((m) => m.uid === uid)) return old
    return {
      ...old,
      messages: old.messages.map((m) => (m.uid === uid ? { ...m, flags, seen } : m)),
    }
  })
  queryClient.setQueriesData<SearchResponse>({ queryKey: ['search'] }, (old) => {
    if (!old?.results?.some((r) => r.mailbox_id === mailboxId && r.uid === uid)) return old
    return {
      ...old,
      results: old.results.map((r) =>
        r.mailbox_id === mailboxId && r.uid === uid ? { ...r, flags, seen } : r,
      ),
    }
  })
}

/** Write the flags of a message opened from the search index into cached search results. */
export function applyFlagsToIndexResults(queryClient: QueryClient, accountId: string, messageId: string, flags: string[]) {
  queryClient.setQueriesData<SearchResponse>({ queryKey: ['search'] }, (old) => {
    const hit = (r: SearchResponse['results'][number]) => r.account_id === accountId && r.message_id === messageId
    if (!old?.results?.some(hit)) return old
    return { ...old, results: old.results.map((r) => (hit(r) ? { ...r, flags, seen: flags.includes(SEEN) } : r)) }
  })
}

/** Apply flags and refresh what depends on them (list order/filters, unread badges). */
export function afterFlagsChanged(queryClient: QueryClient, mailboxId: string, uid: number, flags: string[]) {
  applyFlagsToCache(queryClient, mailboxId, uid, flags)
  queryClient.invalidateQueries({ queryKey: ['messages', mailboxId] })
  queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
}
