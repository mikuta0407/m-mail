import { apiFetch } from './client'
import type { EmailAddress, MessageDetail } from './types'

export interface SearchParams {
  accountId: string
  mailboxId?: string
  q?: string
  from?: string
  subject?: string
  to?: string
  since?: string   // YYYY-MM-DD
  before?: string  // YYYY-MM-DD
  offset?: number
  limit?: number
}

export interface SearchResultItem {
  mailbox_id: string
  mailbox_name: string
  account_id: string
  uid: number
  uid_validity: number
  subject: string
  from: EmailAddress[]
  to: EmailAddress[]
  date: string
  flags: string[]
  size: number
  seen: boolean
  /**
   * Set for results of the search index (their uid is 0): open them by this
   * ID. mailbox_id is '' when the folder is not on the mail server.
   */
  message_id?: string
}

export interface SearchResponse {
  results: SearchResultItem[]
  total: number
  offset: number
  limit: number
  has_more: boolean
  /** Some folders could not be searched: the results are incomplete. */
  partial?: boolean
  /** Names of the folders whose search failed (when partial). */
  failed_mailboxes?: string[]
  /** The search index could not be used: the mail server was searched. */
  index_unavailable?: boolean
  /** Mail that is not in the search index yet may be missing. */
  recent_incomplete?: boolean
}

/** Where a message of the search index is on the mail server now. */
export type IndexedLocation =
  | { status: 'found'; mailbox_id: string; uid: number; uid_validity: number; flags: string[] }
  /** missing: on no folder of the server; unknown: could not be checked. */
  | { status: 'missing' | 'unknown' }

function indexedPath(sub: string, accountId: string, messageId: string, extra: Record<string, string> = {}): string {
  const q = new URLSearchParams({ account_id: accountId, message_id: messageId, ...extra })
  return `/api/search/message${sub}?${q.toString()}`
}

export function getIndexedMessage(accountId: string, messageId: string): Promise<MessageDetail> {
  return apiFetch(indexedPath('', accountId, messageId))
}

export function locateIndexedMessage(accountId: string, messageId: string, mailboxId: string): Promise<IndexedLocation> {
  return apiFetch(indexedPath('/location', accountId, messageId, { mailbox_id: mailboxId }))
}

export function indexedAttachmentURL(accountId: string, messageId: string, partId: string): string {
  return indexedPath(`/attachments/${partId}`, accountId, messageId)
}

export function indexedInlineURL(accountId: string, messageId: string, cid: string): string {
  return indexedPath(`/inline/${encodeURIComponent(cid)}`, accountId, messageId)
}

export function indexedRawURL(accountId: string, messageId: string, source = false): string {
  return indexedPath('/raw', accountId, messageId, source ? { source: '1' } : {})
}

/** The browser's IANA time zone (e.g. "Asia/Tokyo"), '' if unknown. */
function browserTimeZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone ?? ''
  } catch {
    return ''
  }
}

export function searchMessages(params: SearchParams): Promise<SearchResponse> {
  const q = new URLSearchParams()
  q.set('account_id', params.accountId)
  if (params.mailboxId) q.set('mailbox_id', params.mailboxId)
  if (params.q) q.set('q', params.q)
  if (params.from) q.set('from', params.from)
  if (params.subject) q.set('subject', params.subject)
  if (params.to) q.set('to', params.to)
  if (params.since) q.set('since', params.since)
  if (params.before) q.set('before', params.before)
  if (params.offset != null) q.set('offset', String(params.offset))
  if (params.limit != null) q.set('limit', String(params.limit))
  // since / before are local calendar days: the server needs the zone.
  const tz = browserTimeZone()
  if (tz) q.set('tz', tz)
  return apiFetch(`/api/search?${q.toString()}`)
}
