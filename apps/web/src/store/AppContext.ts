import { createContext, useContext } from 'react'
import type { Attachment, MessageSource, User } from '../api/types'

export type LayoutMode = 'three-pane' | 'two-pane-switch' | 'two-pane-split'
export type ColorScheme = 'light' | 'dark' | 'system'

export type ComposeMode = 'new' | 'reply' | 'replyAll' | 'forward' | 'draft'

/** The saved draft a compose window edits (uid 0: only its Message-ID is known). */
export interface ComposeDraftRef {
  mailboxId: string
  uid: number
  messageId?: string
}

export interface ComposeState {
  open: boolean
  accountId: string
  /** Determines the compose window title. Defaults to 'new'. */
  mode?: ComposeMode
  replyTo?: {
    messageId: string
    inReplyTo: string
    references: string
    subject: string
    to: string[]
    cc?: string[]
    bcc?: string[]
    quoteText?: string
  }
  /** Attachments of an existing message (forwarded, or a reopened draft) to take over. */
  attachments?: { source: MessageSource; parts: Attachment[] }
  /** Message replied to / forwarded: the server flags it after delivery. */
  original?: {
    mailboxId: string
    uid: number
    uidValidity?: number
    action: 'reply' | 'forward'
  }
  /** Set when editing an existing draft: autosave replaces it, send deletes it. */
  draftMailboxId?: string
  draftUid?: number
  draftUidValidity?: number
}

export type ComposeOptions = Partial<Omit<ComposeState, 'open'>>

export interface Toast {
  id: string
  title: string
  body: string
  /** Toasts with the same key shown at once merge into one. */
  key: string
}

export interface AppContextValue {
  user: User | null
  setUser: (user: User | null) => void
  compose: ComposeState
  /** Incremented on every openCompose so the modal remounts with fresh state. */
  composeKey: number
  /**
   * Open the compose window. When one is already open, its guard runs first
   * (saving the draft); if that is refused the current window stays.
   * opts may be a loader, called only after the guard: e.g. to fetch a draft
   * after the current window saved its own. If the loader throws, a window
   * the guard retired is closed (its work was saved) and the error rethrown.
   */
  openCompose: (opts?: ComposeOptions | (() => Promise<ComposeOptions>)) => Promise<void>
  closeCompose: () => void
  /**
   * The draft the open compose window is editing. Set from openCompose's
   * draft fields; the window reports each autosave (which gives the draft a
   * new uid) here.
   */
  setComposeDraft: (draft: ComposeDraftRef | null) => void
  /**
   * Whether the draft uid of mailboxId is the one being edited. While the
   * compose window's draft UID is unknown (uid 0), pass the draft's
   * Message-ID to compare that instead.
   */
  isDraftInCompose: (mailboxId: string, uid: number, messageId?: string) => boolean
  /** Whether the compose window edits a draft of mailboxId whose UID is unknown. */
  composeDraftUidUnknown: (mailboxId: string) => boolean
  /**
   * The open compose window registers a guard that saves its work and
   * resolves false when it must not be replaced. Returns an unregister fn.
   */
  registerComposeGuard: (guard: () => Promise<boolean>) => () => void
  /**
   * Show a toast. Toasts with the same title and body shown at once merge
   * into one; pass key to merge by it instead (e.g. one per new message).
   */
  addToast: (title: string, body: string, key?: string) => void
  removeToast: (id: string) => void
  layoutMode: LayoutMode
  setLayoutMode: (mode: LayoutMode) => void
  colorScheme: ColorScheme
  setColorScheme: (scheme: ColorScheme) => void
  // Multi-select: mailboxId → Set of checked UIDs
  checkedUids: Map<string, Set<number>>
  /**
   * Check / uncheck uids. uidValidity is the UIDVALIDITY of the list the
   * uids were picked from; it is recorded when the mailbox's set starts
   * (see checkedUidValidity).
   */
  toggleCheck: (mailboxId: string, uid: number, uidValidity?: number) => void
  rangeCheck: (mailboxId: string, uids: number[], uidValidity?: number) => void
  /** Uncheck uids (e.g. the ones a bulk action removed). */
  uncheck: (mailboxId: string, uids: number[]) => void
  clearChecked: (mailboxId: string) => void
  /** UIDVALIDITY the checked uids of mailboxId belong to. */
  checkedUidValidity: (mailboxId: string) => number | undefined
  // Privacy
  blockRemoteImages: boolean
  setBlockRemoteImages: (v: boolean) => void
}

export const AppContext = createContext<AppContextValue | null>(null)

// Toast list lives in its own context so a toast appearing doesn't re-render
// every useApp() consumer (e.g. each message row).
export const ToastListContext = createContext<Toast[]>([])

export function useApp() {
  const ctx = useContext(AppContext)
  if (!ctx) throw new Error('useApp must be used within AppProvider')
  return ctx
}

export function useToasts(): Toast[] {
  return useContext(ToastListContext)
}
