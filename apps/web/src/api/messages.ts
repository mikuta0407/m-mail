import { apiFetch } from './client'
import type {
  MessageListResponse,
  MessageDetail,
  FlagsUpdateRequest,
  FlagsUpdateResponse,
} from './types'

export interface ListMessagesParams {
  page?: number
  limit?: number
  q?: string
  sort?: 'date' | 'from' | 'subject'
  dir?: 'asc' | 'desc'
}

export function listMessages(
  mailboxID: string,
  params: ListMessagesParams = {},
): Promise<MessageListResponse> {
  const query = new URLSearchParams()
  if (params.page != null) query.set('page', String(params.page))
  if (params.limit != null) query.set('limit', String(params.limit))
  if (params.q) query.set('q', params.q)
  if (params.sort) query.set('sort', params.sort)
  if (params.dir) query.set('dir', params.dir)
  const qs = query.toString()
  return apiFetch(`/api/mailboxes/${mailboxID}/messages${qs ? `?${qs}` : ''}`)
}

export function getMessage(mailboxID: string, uid: number): Promise<MessageDetail> {
  return apiFetch(`/api/mailboxes/${mailboxID}/messages/${uid}`)
}

export function updateFlags(
  mailboxID: string,
  uid: number,
  req: FlagsUpdateRequest,
): Promise<FlagsUpdateResponse> {
  return apiFetch(`/api/mailboxes/${mailboxID}/messages/${uid}/flags`, {
    method: 'PATCH',
    body: JSON.stringify(req),
  })
}

export function attachmentURL(mailboxID: string, uid: number, partID: string): string {
  return `/api/mailboxes/${mailboxID}/messages/${uid}/attachments/${partID}`
}

export function inlineURL(mailboxID: string, uid: number, cid: string): string {
  return `/api/mailboxes/${mailboxID}/messages/${uid}/inline/${encodeURIComponent(cid)}`
}

export function moveMessage(mailboxID: string, uid: number, targetMailboxID: string): Promise<void> {
  return apiFetch(`/api/mailboxes/${mailboxID}/messages/${uid}/move`, {
    method: 'POST',
    body: JSON.stringify({ target_mailbox_id: targetMailboxID }),
  })
}

export function syncMailbox(mailboxID: string): Promise<{ status: string }> {
  return apiFetch(`/api/mailboxes/${mailboxID}/sync`, { method: 'POST' })
}

export function markAllRead(mailboxID: string): Promise<void> {
  return apiFetch(`/api/mailboxes/${mailboxID}/mark-all-read`, { method: 'POST' })
}

export function rawURL(mailboxID: string, uid: number): string {
  return `/api/mailboxes/${mailboxID}/messages/${uid}/raw`
}

export function sourceURL(mailboxID: string, uid: number): string {
  return `/api/mailboxes/${mailboxID}/messages/${uid}/raw?source=1`
}
