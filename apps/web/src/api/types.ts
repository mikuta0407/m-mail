export interface User {
  id: string
  email: string
  is_admin: boolean
}

export interface Account {
  id: string
  display_name: string
  sender_name: string
  imap_host: string
  imap_port: number
  imap_tls: 'tls' | 'starttls' | 'none'
  smtp_host: string
  smtp_port: number
  smtp_tls: 'tls' | 'starttls' | 'none'
  username: string
  email_address: string
  created_at: string
}

export type MailboxRole = 'inbox' | 'drafts' | 'sent' | 'trash' | 'junk' | 'archive' | ''

export interface Mailbox {
  id: string
  name: string
  /** IMAP attributes, e.g. \\Noselect, \\Drafts. */
  attributes: string[]
  unread_count: number
  /** Hierarchy delimiter ('' for a flat namespace). Missing on old servers. */
  delimiter?: string
  /** Special-use role resolved by the server. Missing on old servers. */
  role?: MailboxRole
}

export interface EmailAddress {
  name: string
  address: string
}

export interface MessageHeader {
  uid: number
  subject: string
  from: EmailAddress[]
  to: EmailAddress[]
  date: string
  flags: string[]
  size: number
  seen: boolean
}

export interface MessageListResponse {
  messages: MessageHeader[]
  total: number
  page: number
  page_size: number
  uid_validity: number
}

export interface Attachment {
  part_id: string
  filename: string
  content_type: string
  size: number
}

export interface InlineInfo {
  part_id: string
  cid: string
  content_type: string
}

export interface MessageDetail {
  uid: number
  uid_validity: number
  flags: string[]
  subject: string
  from: EmailAddress[]
  to: EmailAddress[]
  cc: EmailAddress[]
  bcc?: EmailAddress[]
  reply_to: EmailAddress[]
  date: string
  text_body: string
  html_body: string
  attachments: Attachment[]
  inlines: InlineInfo[]
  /** Message-ID header, including angle brackets. */
  message_id?: string
  /** In-Reply-To header, including angle brackets. */
  in_reply_to?: string
  /** References header: space-separated message ids with angle brackets. */
  references?: string
}

export interface FlagsUpdateRequest {
  add?: string[]
  remove?: string[]
}

export interface FlagsUpdateResponse {
  flags: string[]
}

/** A file uploaded for the message being written. */
export interface UploadedAttachment {
  id: string
  filename: string
  content_type: string
  size: number
}

/** A message to take content from: in a mailbox, or in the search index. */
export type MessageSource =
  | { mailbox_id: string; uid: number; uid_validity?: number }
  | { account_id: string; message_id: string }

export interface RedirectRequest {
  account_id: string
  to: string[]
  source: MessageSource
  /** The message on the mail server: flagged $Forwarded after delivery. */
  original_mailbox_id?: string
  original_uid?: number
  original_uid_validity?: number
}

export interface SendRequest {
  account_id: string
  to: string[]
  cc?: string[]
  bcc?: string[]
  subject: string
  body_text: string
  body_html?: string
  in_reply_to?: string
  references?: string
  draft_mailbox_id?: string
  draft_uid?: number
  draft_uid_validity?: number
  /** Identifies the draft when its uid is unknown (draft_uid 0). */
  draft_message_id?: string
  /**
   * Message being replied to / forwarded; flagged \\Answered / $Forwarded after
   * delivery. Without it, the original recorded in the draft is used.
   */
  original_mailbox_id?: string
  original_uid?: number
  original_uid_validity?: number
  original_action?: 'reply' | 'forward'
  attachment_ids?: string[]
  /** Another copy of the draft to read the original from (without original_*). */
  source_draft?: DraftSource
}

/** An earlier copy of a draft: by uid, or by message_id while uid is 0. */
export interface DraftSource {
  mailbox_id: string
  uid: number
  uid_validity?: number
  message_id?: string
}

export interface SendResponse {
  outbox_id: string
  status: string
}

export interface OutboxItem {
  id: string
  status: 'pending' | 'sending' | 'sent' | 'failed'
  error?: string
  retries: number
  /** On failure: the message was saved to the Drafts folder. */
  draft_saved?: boolean
  /** Recipients the SMTP server refused (delivered to the rest). */
  rejected_recipients?: string[]
  /** Already delivered to while others are still being retried. */
  delivered_to?: string[]
  /** Still to be delivered to (while pending / sending). */
  pending_recipients?: string[]
  /**
   * The work after the outcome is over: Sent copy stored, draft deleted,
   * original flagged (after a failure: the Drafts copy saved).
   */
  post_delivery_done?: boolean
}

export interface DraftRequest {
  account_id: string
  to?: string[]
  cc?: string[]
  bcc?: string[]
  subject?: string
  body_text?: string
  body_html?: string
  in_reply_to?: string
  references?: string
  /** Message replied to / forwarded, recorded in the draft for when it is sent. */
  original_mailbox_id?: string
  original_uid?: number
  original_uid_validity?: number
  original_action?: 'reply' | 'forward'
  attachment_ids?: string[]
  /** The copy this draft replaces: without original_*, its original is kept. */
  source_draft?: DraftSource
}

export interface DraftResponse {
  mailbox_id: string
  /** 0 when the server did not report it: refer to the draft by message_id. */
  uid: number
  uid_validity: number
  /** Message-ID of the stored draft, with angle brackets. */
  message_id?: string
}

export interface DeleteMessageResponse {
  result: 'trashed' | 'deleted'
  target_mailbox_id?: string
}

export interface NotificationPref {
  account_id?: string
  account_name?: string
  mailbox_id: string
  mailbox_name: string
  notify_enabled: boolean
  desktop_enabled: boolean
}

export type FilterMatchMode = 'all' | 'any'
export type FilterConditionField = 'from' | 'to' | 'subject' | 'header' | 'mailbox'

/**
 * How a condition matches: the value is a substring of the field
 * ('contains'), or, for header conditions only, the header is present /
 * absent ('exists' / 'not_exists'; value is then '').
 */
export type FilterConditionOperator = 'contains' | 'exists' | 'not_exists'

export interface FilterCondition {
  id?: string
  field: FilterConditionField
  header_name?: string
  /** Missing from older servers: 'contains'. */
  operator?: FilterConditionOperator
  value: string
  sort_order: number
}

export interface MailFilter {
  id: string
  account_id: string
  name: string
  enabled: boolean
  match_mode: FilterMatchMode
  target_mailbox_id: string
  sort_order: number
  conditions: FilterCondition[]
  created_at: string
  updated_at: string
}

export interface FilterRequest {
  account_id: string
  name: string
  enabled: boolean
  match_mode: FilterMatchMode
  target_mailbox_id: string
  sort_order: number
  conditions: FilterCondition[]
}

export interface APIError {
  error: string
  code: string
}
