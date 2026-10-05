import type { MessageDetail } from '../api/types'
import type { ComposeState } from '../store/AppContext'
import { messageText } from './htmlToText'

/** Drafts folder detection: the server's role (see utils/mailbox). */
export { isDraftsMailbox } from './mailbox'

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
