import type { Mailbox, MessageDetail } from '../api/types'
import type { ComposeState } from '../store/AppContext'
import { messageText } from './htmlToText'

/** Drafts folder detection, same rules as the sidebar: \Drafts attribute, else name. */
export function isDraftsMailbox(mailboxes: Mailbox[], mailboxId: string): boolean {
  const mb = mailboxes.find((m) => m.id === mailboxId)
  if (!mb) return false
  if (mb.attributes?.some((a) => a.toLowerCase() === '\\drafts')) return true
  return mb.name.split('/').pop()?.toLowerCase() === 'drafts'
}

/** Compose options that reopen a saved draft for editing. */
export function draftComposeOptions(
  detail: MessageDetail,
  accountId: string,
  mailboxId: string,
): Partial<Omit<ComposeState, 'open'>> {
  return {
    accountId,
    mode: 'draft',
    replyTo: {
      messageId: '',
      inReplyTo: detail.in_reply_to ?? '',
      references: detail.references ?? '',
      subject: detail.subject || '',
      to: detail.to?.map((a) => a.address) ?? [],
      cc: detail.cc?.map((a) => a.address),
      bcc: detail.bcc?.map((a) => a.address),
      quoteText: messageText(detail),
    },
    draftMailboxId: mailboxId,
    draftUid: detail.uid,
    draftUidValidity: detail.uid_validity,
  }
}
