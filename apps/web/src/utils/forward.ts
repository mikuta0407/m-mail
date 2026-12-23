import { messageText } from './htmlToText'
import type { ComposeOptions } from '../store/AppContext'
import type { Attachment, EmailAddress, MessageDetail } from '../api/types'

export function formatAddresses(addrs: EmailAddress[]): string {
  return (addrs ?? [])
    .map((a) => (a.name ? `${a.name} <${a.address}>` : a.address))
    .join(', ')
}

/** Normalize Fwd: prefix: collapse multiple Fwd:/FW:/Fw: into a single "Fwd: " */
function normalizeForwardSubject(subject: string): string {
  const stripped = subject.replace(/^(Fwd?:\s*|FW:\s*)+/i, '').trim()
  return `Fwd: ${stripped}`
}

/** Build forwarded text block */
function buildForwardQuote(
  dateStr: string,
  from: EmailAddress[],
  subject: string,
  text: string,
  attachments: Attachment[] = [],
): string {
  // Goes into the outgoing mail: not translated.
  const dateLabel = new Date(dateStr).toLocaleString()
  const fromLabel = formatAddresses(from)
  // Attachments are not re-attached when forwarding; say which were left out.
  const names = attachments.map((a) => a.filename || 'attachment')
  const attachmentNote = names.length
    ? `\n\n[Attachments of the original message not included: ${names.join(', ')}]`
    : ''
  return `\n\n---------- Forwarded message ----------\nFrom: ${fromLabel}\nDate: ${dateLabel}\nSubject: ${subject}\n\n${text}${attachmentNote}`
}

/** Threading headers for a reply to msg (RFC 5322 §3.6.4). */
export function replyThreading(msg: MessageDetail): { inReplyTo: string; references: string } {
  const messageId = msg.message_id ?? ''
  return {
    inReplyTo: messageId,
    references: `${msg.references ?? ''} ${messageId}`.trim(),
  }
}

/** Where a message is on the mail server. */
export interface MessageLocation {
  mailboxId: string
  uid: number
  uidValidity?: number
}

/** Compose options for forwarding msg. original is flagged as forwarded, if given. */
export function forwardOptions(msg: MessageDetail, accountId: string, original?: MessageLocation): ComposeOptions {
  // A forward starts a new conversation: no In-Reply-To. References keeps
  // the link to the original so clients can still relate the two.
  return {
    accountId,
    mode: 'forward',
    original: original && { ...original, action: 'forward' },
    replyTo: {
      messageId: msg.message_id ?? '',
      inReplyTo: '',
      references: replyThreading(msg).references,
      subject: normalizeForwardSubject(msg.subject || ''),
      to: [],
      quoteText: buildForwardQuote(msg.date, msg.from, msg.subject || '', messageText(msg), msg.attachments),
    },
  }
}
