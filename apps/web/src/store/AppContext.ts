import { createContext, useContext } from 'react'
import type { User } from '../api/types'

export type LayoutMode = 'three-pane' | 'two-pane-switch' | 'two-pane-split'
export type ColorScheme = 'light' | 'dark' | 'system'

export type ComposeMode = 'new' | 'reply' | 'replyAll' | 'forward'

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
    quoteText?: string
  }
  draftMailboxId?: string
  draftUid?: number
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
  openCompose: (opts?: Partial<Omit<ComposeState, 'open'>>) => void
  closeCompose: () => void
  toasts: Toast[]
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

export function useApp() {
  const ctx = useContext(AppContext)
  if (!ctx) throw new Error('useApp must be used within AppProvider')
  return ctx
}
