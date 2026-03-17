export interface User {
  id: string
  email: string
}

export interface Account {
  id: string
  display_name: string
  imap_host: string
  imap_port: number
  imap_tls: 'tls' | 'starttls' | 'none'
  smtp_host: string
  smtp_port: number
  smtp_tls: 'tls' | 'starttls' | 'none'
  username: string
  created_at: string
}

export interface Mailbox {
  id: string
  name: string
  attributes: string[]
  unread_count: number
}

export interface EmailAddress {
  name: string
  address: string
}

export interface MessageHeader {
  uid: number
  subject: string
  from: EmailAddress[]
  date: string
  flags: string[]
  size: number
}

export interface MessageListResponse {
  messages: MessageHeader[]
  total: number
}

export interface Attachment {
  part_id: string
  filename: string
  mime_type: string
  size: number
}

export interface MessageDetail extends MessageHeader {
  to: EmailAddress[]
  cc: EmailAddress[]
  body_text: string
  body_html_sanitized: string
  has_attachments: boolean
  attachments: Attachment[]
}

export interface FlagsUpdateRequest {
  add?: string[]
  remove?: string[]
}

export interface FlagsUpdateResponse {
  flags: string[]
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
}

export interface DraftResponse {
  mailbox_id: string
  uid: number
}

export interface NotificationPref {
  mailbox_id: string
  mailbox_name: string
  notify_enabled: boolean
  desktop_enabled: boolean
}

export interface APIError {
  error: string
  code: string
}
