import { createContext, useContext, useState, useCallback, type ReactNode } from 'react'
import type { User } from '../api/types'

interface ComposeState {
  open: boolean
  accountId: string
  replyTo?: {
    messageId: string
    inReplyTo: string
    references: string
    subject: string
    to: string[]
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
}

const AppContext = createContext<AppContextValue | null>(null)

let toastCounter = 0

export function AppProvider({ children }: { children: ReactNode }) {
  const [user, setUser] = useState<User | null>(null)
  const [compose, setCompose] = useState<ComposeState>({ open: false, accountId: '' })
  const [toasts, setToasts] = useState<Toast[]>([])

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

  return (
    <AppContext.Provider value={{ user, setUser, compose, openCompose, closeCompose, toasts, addToast, removeToast }}>
      {children}
    </AppContext.Provider>
  )
}

export function useApp() {
  const ctx = useContext(AppContext)
  if (!ctx) throw new Error('useApp must be used within AppProvider')
  return ctx
}
