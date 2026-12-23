import { messageText } from './htmlToText'
import type { ComposeOptions } from '../store/AppContext'
import { typedAddress } from './addresses'
import type { EmailAddress, MessageDetail, MessageSource } from '../api/types'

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
): string {
  // Goes into the outgoing mail: not translated.
  const dateLabel = new Date(dateStr).toLocaleString()
  const fromLabel = formatAddresses(from)
  return `\n\n---------- Forwarded message ----------\nFrom: ${fromLabel}\nDate: ${dateLabel}\nSubject: ${subject}\n\n${text}`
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

/** msg's attachments, for the compose window to take over from source. */
export function takeAttachments(msg: MessageDetail, source: MessageSource): ComposeOptions['attachments'] {
  return msg.attachments?.length ? { source, parts: msg.attachments } : undefined
}

/** Compose options for a new message with the recipients, text and attachments of msg. */
export function editAsNewOptions(msg: MessageDetail, accountId: string, source: MessageSource): ComposeOptions {
  return {
    accountId,
    mode: 'new',
    replyTo: {
      messageId: '',
      inReplyTo: '',
      references: '',
      subject: msg.subject || '',
      // Display names kept; Bcc is known for the sender's own copy.
      to: msg.to?.map(typedAddress) ?? [],
      cc: msg.cc?.map(typedAddress),
      bcc: msg.bcc?.map(typedAddress),
      quoteText: messageText(msg),
    },
    attachments: takeAttachments(msg, source),
  }
}

/** Compose options for forwarding msg with its attachments (from source). original is flagged as forwarded, if given. */
export function forwardOptions(msg: MessageDetail, accountId: string, source: MessageSource, original?: MessageLocation): ComposeOptions {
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
      quoteText: buildForwardQuote(msg.date, msg.from, msg.subject || '', messageText(msg)),
    },
    attachments: takeAttachments(msg, source),
  }
}
