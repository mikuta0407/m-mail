import type { Mailbox, MailboxRole } from '../api/types'

/** Hierarchy delimiter of mb; '/' only when the server didn't send one. */
export function mailboxDelimiter(mb: Pick<Mailbox, 'delimiter'>): string {
  return mb.delimiter ?? '/'
}

/** Path segments of the mailbox name ('' delimiter: a flat, single segment). */
export function mailboxPath(mb: Pick<Mailbox, 'name' | 'delimiter'>): string[] {
  const delim = mailboxDelimiter(mb)
  return delim ? mb.name.split(delim) : [mb.name]
}

/** Last path segment, e.g. "Sent" for "[Gmail]/Sent". */
export function mailboxLeafName(mb: Pick<Mailbox, 'name' | 'delimiter'>): string {
  const parts = mailboxPath(mb)
  return parts[parts.length - 1] || mb.name
}

function hasAttr(mb: Mailbox, attr: string): boolean {
  const lower = attr.toLowerCase()
  return mb.attributes?.some((a) => a.toLowerCase() === lower) ?? false
}

/** \Noselect / \NonExistent: a hierarchy node only, it holds no messages. */
export function isNoselect(mb: Mailbox): boolean {
  return hasAttr(mb, '\\Noselect') || hasAttr(mb, '\\NonExistent')
}

const ROLE_NAMES: Record<Exclude<MailboxRole, ''>, string[]> = {
  inbox: ['inbox'],
  drafts: ['drafts'],
  sent: ['sent', 'sent items'],
  trash: ['trash', 'deleted'],
  junk: ['junk', 'spam'],
  archive: ['archive'],
}

/**
 * The role of mb. Uses the server's role when the field is present (even
 * when empty); older servers without it fall back to attributes / names.
 */
export function mailboxRole(mb: Mailbox): MailboxRole {
  if (mb.role !== undefined) return mb.role
  for (const role of Object.keys(ROLE_NAMES) as Exclude<MailboxRole, ''>[]) {
    if (role !== 'inbox' && hasAttr(mb, `\\${role}`)) return role
  }
  if (mb.name.toUpperCase() === 'INBOX') return 'inbox'
  const leaf = mailboxLeafName(mb).toLowerCase()
  for (const [role, names] of Object.entries(ROLE_NAMES) as [Exclude<MailboxRole, ''>, string[]][]) {
    if (names.includes(leaf)) return role
  }
  return ''
}

export function hasRole(mailboxes: Mailbox[], mailboxId: string, role: MailboxRole): boolean {
  const mb = mailboxes.find((m) => m.id === mailboxId)
  return !!mb && mailboxRole(mb) === role
}

export function isDraftsMailbox(mailboxes: Mailbox[], mailboxId: string): boolean {
  return hasRole(mailboxes, mailboxId, 'drafts')
}

export function isSentMailbox(mailboxes: Mailbox[], mailboxId: string): boolean {
  return hasRole(mailboxes, mailboxId, 'sent')
}

/**
 * Mailboxes a message in sourceId can be moved to. mailboxes must be the
 * source's own account (the server refuses cross-account moves).
 */
export function moveTargets(mailboxes: Mailbox[], sourceId: string): Mailbox[] {
  return mailboxes.filter((m) => m.id !== sourceId && !isNoselect(m))
}

/** The account's INBOX (by role, else by name). */
export function findInbox(mailboxes: Mailbox[]): Mailbox | undefined {
  return mailboxes.find((m) => mailboxRole(m) === 'inbox') ??
    mailboxes.find((m) => m.name.toUpperCase() === 'INBOX')
}
