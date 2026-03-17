import { apiFetch } from './client'
import type { Mailbox } from './types'

export function listMailboxes(accountID: string): Promise<Mailbox[]> {
  return apiFetch(`/api/accounts/${accountID}/mailboxes`)
}
