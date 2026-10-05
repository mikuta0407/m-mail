import { createContext, useContext } from 'react'
import type { User } from '../api/types'

export type LayoutMode = 'three-pane' | 'two-pane-switch' | 'two-pane-split'
export type ColorScheme = 'light' | 'dark' | 'system'

export type ComposeMode = 'new' | 'reply' | 'replyAll' | 'forward' | 'draft'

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

export interface Toast {
  id: string
  title: string
  body: string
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
   */
  openCompose: (opts?: Partial<Omit<ComposeState, 'open'>>) => Promise<void>
  closeCompose: () => void
  /**
   * The open compose window registers a guard that saves its work and
   * resolves false when it must not be replaced. Returns an unregister fn.
   */
  registerComposeGuard: (guard: () => Promise<boolean>) => () => void
  addToast: (title: string, body: string) => void
  removeToast: (id: string) => void
  layoutMode: LayoutMode
  setLayoutMode: (mode: LayoutMode) => void
  colorScheme: ColorScheme
  setColorScheme: (scheme: ColorScheme) => void
  // Multi-select: mailboxId → Set of checked UIDs
  checkedUids: Map<string, Set<number>>
  toggleCheck: (mailboxId: string, uid: number) => void
  rangeCheck: (mailboxId: string, uids: number[]) => void
  clearChecked: (mailboxId: string) => void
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
