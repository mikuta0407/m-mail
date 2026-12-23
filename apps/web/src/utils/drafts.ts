import type { EmailAddress, MessageDetail } from '../api/types'
import type { ComposeState } from '../store/AppContext'
import { typedAddress } from './addresses'
import { takeAttachments } from './forward'
import { messageText } from './htmlToText'

/** Drafts folder detection: the server's role (see utils/mailbox). */
export { isDraftsMailbox } from './mailbox'

/**
 * Address the server gives a recipient a draft kept as typed because it
 * could not be parsed (e.g. "yamada@"); the typed text is the display name.
 * Keep in sync with incompleteAddress in internal/api/handler/send.go.
 */
const INCOMPLETE_ADDRESS = 'incomplete@m-mail.invalid'

function formatAddress(a: EmailAddress): string {
  return a.address.toLowerCase() === INCOMPLETE_ADDRESS ? a.name : typedAddress(a)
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
      to: detail.to?.map(formatAddress) ?? [],
      cc: detail.cc?.map(formatAddress),
      bcc: detail.bcc?.map(formatAddress),
      quoteText: messageText(detail),
    },
    attachments: takeAttachments(detail, { mailbox_id: mailboxId, uid: detail.uid, uid_validity: detail.uid_validity }),
    // The message the draft replies to / forwards is recorded in the draft
    // itself: the server keeps it when the draft is saved again and flags
    // it when the draft is sent.
    draftMailboxId: mailboxId,
    draftUid: detail.uid,
    draftUidValidity: detail.uid_validity,
  }
}

let composeSaver: (() => Promise<boolean>) | null = null

/**
 * The open compose window registers how to save its work before the session
 * ends (sign-out). Returns an unregister function.
 */
export function registerComposeSaver(saver: () => Promise<boolean>): () => void {
  composeSaver = saver
  return () => {
    if (composeSaver === saver) composeSaver = null
  }
}

/**
 * Save the open compose window's work as a draft while the session is still
 * valid. Resolves false when the user chose to keep the window instead.
 */
export function saveComposeBeforeSignOut(): Promise<boolean> {
  return composeSaver ? composeSaver() : Promise.resolve(true)
}
