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

function uidValidityQuery(uidValidity?: number): string {
  return uidValidity ? `?uid_validity=${uidValidity}` : ''
}

export function updateDraft(
  mailboxID: string,
  uid: number,
  req: Partial<DraftRequest>,
  uidValidity?: number,
): Promise<DraftResponse> {
  return apiFetch(`/api/drafts/${mailboxID}/${uid}${uidValidityQuery(uidValidity)}`, {
    method: 'PATCH',
    body: JSON.stringify(req),
  })
}

export function deleteDraft(mailboxID: string, uid: number, uidValidity?: number): Promise<void> {
  return apiFetch(`/api/drafts/${mailboxID}/${uid}${uidValidityQuery(uidValidity)}`, { method: 'DELETE' })
}
