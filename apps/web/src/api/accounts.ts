import { apiFetch } from './client'
import type { Account } from './types'

export interface CreateAccountRequest {
  display_name: string
  sender_name: string
  imap_host: string
  imap_port: number
  imap_tls: 'tls' | 'starttls' | 'none'
  smtp_host: string
  smtp_port: number
  smtp_tls: 'tls' | 'starttls' | 'none'
  username: string
  email_address: string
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

export interface UpdateAccountRequest {
  display_name: string
  sender_name: string
  imap_host: string
  imap_port: number
  imap_tls: 'tls' | 'starttls' | 'none'
  smtp_host: string
  smtp_port: number
  smtp_tls: 'tls' | 'starttls' | 'none'
  username: string
  email_address: string
  password?: string
}

export function updateAccount(accountID: string, req: UpdateAccountRequest): Promise<Account> {
  return apiFetch(`/api/accounts/${accountID}`, {
    method: 'PUT',
    body: JSON.stringify(req),
  })
}

export function deleteAccount(accountID: string): Promise<void> {
  return apiFetch(`/api/accounts/${accountID}`, { method: 'DELETE' })
}

export function testConnection(req: {
  imap_host: string
  imap_port: number
  imap_tls: string
  smtp_host: string
  smtp_port: number
  smtp_tls: string
  username: string
  password: string
  /** With an empty password, test against this account's stored password. */
  account_id?: string
}): Promise<{ status: string }> {
  return apiFetch('/api/accounts/test-connection', {
    method: 'POST',
    body: JSON.stringify(req),
  })
}
