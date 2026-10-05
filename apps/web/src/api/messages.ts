import { apiFetch } from './client'
import type {
  MessageListResponse,
  MessageDetail,
  FlagsUpdateRequest,
  FlagsUpdateResponse,
  DeleteMessageResponse,
} from './types'

/** Append ?uid_validity=N so the server rejects UIDs from a reset mailbox. */
function withUidValidity(path: string, uidValidity?: number, extra: Record<string, string> = {}): string {
  const query = new URLSearchParams(extra)
  if (uidValidity) query.set('uid_validity', String(uidValidity))
  const qs = query.toString()
  return qs ? `${path}?${qs}` : path
}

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

export function getMessage(mailboxID: string, uid: number, uidValidity?: number): Promise<MessageDetail> {
  return apiFetch(withUidValidity(`/api/mailboxes/${mailboxID}/messages/${uid}`, uidValidity))
}

export function updateFlags(
  mailboxID: string,
  uid: number,
  req: FlagsUpdateRequest,
  uidValidity?: number,
): Promise<FlagsUpdateResponse> {
  return apiFetch(withUidValidity(`/api/mailboxes/${mailboxID}/messages/${uid}/flags`, uidValidity), {
    method: 'PATCH',
    body: JSON.stringify(req),
  })
}

export function attachmentURL(mailboxID: string, uid: number, partID: string, uidValidity?: number): string {
  return withUidValidity(`/api/mailboxes/${mailboxID}/messages/${uid}/attachments/${partID}`, uidValidity)
}

export function inlineURL(mailboxID: string, uid: number, cid: string, uidValidity?: number): string {
  return withUidValidity(`/api/mailboxes/${mailboxID}/messages/${uid}/inline/${encodeURIComponent(cid)}`, uidValidity)
}

export function moveMessage(
  mailboxID: string,
  uid: number,
  targetMailboxID: string,
  uidValidity?: number,
): Promise<void> {
  return apiFetch(withUidValidity(`/api/mailboxes/${mailboxID}/messages/${uid}/move`, uidValidity), {
    method: 'POST',
    body: JSON.stringify({ target_mailbox_id: targetMailboxID }),
  })
}

/**
 * Move a message to Trash, or expunge it with permanent. Without permanent
 * the server answers 409 CONFIRM_PERMANENT_DELETE when there is no Trash to
 * move to (or the message already is in Trash).
 */
export function deleteMessage(
  mailboxID: string,
  uid: number,
  opts: { uidValidity?: number; permanent?: boolean } = {},
): Promise<DeleteMessageResponse> {
  const extra: Record<string, string> = opts.permanent ? { permanent: '1' } : {}
  return apiFetch(withUidValidity(`/api/mailboxes/${mailboxID}/messages/${uid}`, opts.uidValidity, extra), {
    method: 'DELETE',
  })
}

export function syncMailbox(mailboxID: string): Promise<{ status: string }> {
  return apiFetch(`/api/mailboxes/${mailboxID}/sync`, { method: 'POST' })
}

export function markAllRead(mailboxID: string): Promise<void> {
  return apiFetch(`/api/mailboxes/${mailboxID}/mark-all-read`, { method: 'POST' })
}

export function rawURL(mailboxID: string, uid: number, uidValidity?: number): string {
  return withUidValidity(`/api/mailboxes/${mailboxID}/messages/${uid}/raw`, uidValidity)
}

export function sourceURL(mailboxID: string, uid: number, uidValidity?: number): string {
  return withUidValidity(`/api/mailboxes/${mailboxID}/messages/${uid}/raw`, uidValidity, { source: '1' })
}
