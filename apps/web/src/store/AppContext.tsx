import { createContext, useContext, useState, useCallback, type ReactNode } from 'react'
import type { User } from '../api/types'

export type LayoutMode = 'three-pane' | 'two-pane-switch' | 'two-pane-split'

interface ComposeState {
  open: boolean
  accountId: string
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

interface AppContextValue {
  user: User | null
  setUser: (user: User | null) => void
  compose: ComposeState
  openCompose: (opts?: Partial<Omit<ComposeState, 'open'>>) => void
  closeCompose: () => void
  toasts: Toast[]
  addToast: (title: string, body: string) => void
  removeToast: (id: string) => void
  layoutMode: LayoutMode
  setLayoutMode: (mode: LayoutMode) => void
}

const AppContext = createContext<AppContextValue | null>(null)

let toastCounter = 0

function loadLayoutMode(): LayoutMode {
  const saved = localStorage.getItem('layoutMode')
  if (saved === 'three-pane' || saved === 'two-pane-switch' || saved === 'two-pane-split') {
    return saved
  }
  return 'three-pane'
}

export function AppProvider({ children }: { children: ReactNode }) {
  const [user, setUser] = useState<User | null>(null)
  const [compose, setCompose] = useState<ComposeState>({ open: false, accountId: '' })
  const [toasts, setToasts] = useState<Toast[]>([])
  const [layoutMode, setLayoutModeState] = useState<LayoutMode>(loadLayoutMode)

  const openCompose = useCallback((opts: Partial<Omit<ComposeState, 'open'>> = {}) => {
    setCompose({ open: true, accountId: opts.accountId ?? '', ...opts })
  }, [])

  const closeCompose = useCallback(() => {
    setCompose({ open: false, accountId: '' })
  }, [])

  const addToast = useCallback((title: string, body: string) => {
    const id = String(++toastCounter)
    setToasts((prev) => [...prev, { id, title, body }])
    setTimeout(() => {
      setToasts((prev) => prev.filter((t) => t.id !== id))
    }, 4000)
  }, [])

  const removeToast = useCallback((id: string) => {
    setToasts((prev) => prev.filter((t) => t.id !== id))
  }, [])

  const setLayoutMode = useCallback((mode: LayoutMode) => {
    setLayoutModeState(mode)
    localStorage.setItem('layoutMode', mode)
  }, [])

  return (
    <AppContext.Provider value={{
      user, setUser,
      compose, openCompose, closeCompose,
      toasts, addToast, removeToast,
      layoutMode, setLayoutMode,
    }}>
      {children}
    </AppContext.Provider>
  )
}

export function useApp() {
  const ctx = useContext(AppContext)
  if (!ctx) throw new Error('useApp must be used within AppProvider')
  return ctx
}
