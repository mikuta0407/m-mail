import { apiFetch } from './client'
import type { EmailAddress } from './types'

export interface SearchParams {
  accountId: string
  mailboxId?: string
  q?: string
  from?: string
  subject?: string
  to?: string
  since?: string   // YYYY-MM-DD
  before?: string  // YYYY-MM-DD
}

export interface SearchResultItem {
  mailbox_id: string
  mailbox_name: string
  account_id: string
  uid: number
  subject: string
  from: EmailAddress[]
  to: EmailAddress[]
  date: string
  flags: string[]
  size: number
  seen: boolean
}

export interface SearchResponse {
  results: SearchResultItem[]
  total: number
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
  return apiFetch(`/api/search?${q.toString()}`)
}
