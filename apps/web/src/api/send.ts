import { apiFetch } from './client'
import type { SendRequest, SendResponse, OutboxItem, DraftRequest, DraftResponse } from './types'

export function sendMessage(req: SendRequest): Promise<SendResponse> {
  return apiFetch('/api/send', {
    method: 'POST',
    body: JSON.stringify(req),
  })
}

export function getOutboxItem(id: string): Promise<OutboxItem> {
  return apiFetch(`/api/outbox/${id}`)
}

export function createDraft(req: DraftRequest): Promise<DraftResponse> {
  return apiFetch('/api/drafts', {
    method: 'POST',
    body: JSON.stringify(req),
  })
}

/**
 * Path of a draft: by uid, or (uid 0, when the server could not report the
 * uid) by Message-ID.
 */
function draftPath(mailboxID: string, uid: number, uidValidity?: number, messageId?: string): string {
  if (!uid && messageId) {
    return `/api/drafts/${mailboxID}/0?message_id=${encodeURIComponent(messageId)}`
  }
  const query = uidValidity ? `?uid_validity=${uidValidity}` : ''
  return `/api/drafts/${mailboxID}/${uid}${query}`
}

export function updateDraft(
  mailboxID: string,
  uid: number,
  req: Partial<DraftRequest>,
  uidValidity?: number,
  messageId?: string,
): Promise<DraftResponse> {
  return apiFetch(draftPath(mailboxID, uid, uidValidity, messageId), {
    method: 'PATCH',
    body: JSON.stringify(req),
  })
}

export function deleteDraft(mailboxID: string, uid: number, uidValidity?: number, messageId?: string): Promise<void> {
  return apiFetch(draftPath(mailboxID, uid, uidValidity, messageId), { method: 'DELETE' })
}
