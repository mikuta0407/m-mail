import { apiFetch } from './client'
import type { Account } from './types'

export interface CreateAccountRequest {
  display_name: string
  imap_host: string
  imap_port: number
  imap_tls: 'tls' | 'starttls' | 'none'
  smtp_host: string
  smtp_port: number
  smtp_tls: 'tls' | 'starttls' | 'none'
  username: string
  password: string
}

export function listAccounts(): Promise<Account[]> {
  return apiFetch('/api/accounts')
}

export function createAccount(req: CreateAccountRequest): Promise<Account> {
  return apiFetch('/api/accounts', {
    method: 'POST',
    body: JSON.stringify(req),
  })
}

export function deleteAccount(accountID: string): Promise<void> {
  return apiFetch(`/api/accounts/${accountID}`, { method: 'DELETE' })
}
