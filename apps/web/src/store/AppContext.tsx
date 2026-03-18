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

interface AppContextValue {
  user: User | null
  setUser: (user: User | null) => void
  compose: ComposeState
  openCompose: (opts?: Partial<Omit<ComposeState, 'open'>>) => void
  closeCompose: () => void
}

const AppContext = createContext<AppContextValue | null>(null)

export function AppProvider({ children }: { children: ReactNode }) {
  const [user, setUser] = useState<User | null>(null)
  const [compose, setCompose] = useState<ComposeState>({ open: false, accountId: '' })

  const openCompose = useCallback((opts: Partial<Omit<ComposeState, 'open'>> = {}) => {
    setCompose({ open: true, accountId: opts.accountId ?? '', ...opts })
  }, [])

  const closeCompose = useCallback(() => {
    setCompose({ open: false, accountId: '' })
  }, [])

  return (
    <AppContext.Provider value={{ user, setUser, compose, openCompose, closeCompose }}>
      {children}
    </AppContext.Provider>
  )
}

export function useApp() {
  const ctx = useContext(AppContext)
  if (!ctx) throw new Error('useApp must be used within AppProvider')
  return ctx
}
