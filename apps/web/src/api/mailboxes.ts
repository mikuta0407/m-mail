import { apiFetch } from './client'
import type { Mailbox } from './types'

export function listMailboxes(accountID: string): Promise<Mailbox[]> {
  return apiFetch(`/api/accounts/${accountID}/mailboxes`)
}

export function refreshUnread(accountID: string): Promise<void> {
  return apiFetch(`/api/accounts/${accountID}/mailboxes/refresh-unread`, { method: 'POST' })
}
