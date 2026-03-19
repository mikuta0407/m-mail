import { createContext, useContext, useState, useCallback, type ReactNode } from 'react'
import type { User } from '../api/types'

export type LayoutMode = 'three-pane' | 'two-pane-switch' | 'two-pane-split'
export type ColorScheme = 'light' | 'dark' | 'system'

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

const AppContext = createContext<AppContextValue | null>(null)

let toastCounter = 0

function loadLayoutMode(): LayoutMode {
  const saved = localStorage.getItem('layoutMode')
  if (saved === 'three-pane' || saved === 'two-pane-switch' || saved === 'two-pane-split') {
    return saved
  }
  return 'three-pane'
}

function loadColorScheme(): ColorScheme {
  const saved = localStorage.getItem('colorScheme')
  if (saved === 'light' || saved === 'dark' || saved === 'system') return saved
  return 'system'
}

function loadBlockRemoteImages(): boolean {
  return localStorage.getItem('blockRemoteImages') === 'true'
}

export function AppProvider({ children }: { children: ReactNode }) {
  const [user, setUser] = useState<User | null>(null)
  const [compose, setCompose] = useState<ComposeState>({ open: false, accountId: '' })
  const [toasts, setToasts] = useState<Toast[]>([])
  const [layoutMode, setLayoutModeState] = useState<LayoutMode>(loadLayoutMode)
  const [colorScheme, setColorSchemeState] = useState<ColorScheme>(loadColorScheme)
  const [checkedUids, setCheckedUids] = useState<Map<string, Set<number>>>(new Map())
  const [blockRemoteImages, setBlockRemoteImagesState] = useState<boolean>(loadBlockRemoteImages)

  const openCompose = useCallback((opts: Partial<Omit<ComposeState, 'open'>> = {}) => {
    setCompose({ open: true, accountId: opts.accountId ?? '', ...opts })
  }, [])

  const closeCompose = useCallback(() => {
    setCompose({ open: false, accountId: '' })
  }, [])

  const addToast = useCallback((title: string, body: string) => {
    const id = String(++toastCounter)
    setToasts((prev) => {
      // Cap at 5 toasts to prevent unbounded stacking
      const trimmed = prev.length >= 5 ? prev.slice(prev.length - 4) : prev
      return [...trimmed, { id, title, body }]
    })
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

  const setColorScheme = useCallback((scheme: ColorScheme) => {
    setColorSchemeState(scheme)
    localStorage.setItem('colorScheme', scheme)
  }, [])

  const toggleCheck = useCallback((mailboxId: string, uid: number) => {
    setCheckedUids((prev) => {
      const next = new Map(prev)
      const set = new Set(next.get(mailboxId) ?? [])
      if (set.has(uid)) {
        set.delete(uid)
      } else {
        set.add(uid)
      }
      next.set(mailboxId, set)
      return next
    })
  }, [])

  const rangeCheck = useCallback((mailboxId: string, uids: number[]) => {
    setCheckedUids((prev) => {
      const next = new Map(prev)
      const set = new Set(next.get(mailboxId) ?? [])
      for (const uid of uids) set.add(uid)
      next.set(mailboxId, set)
      return next
    })
  }, [])

  const setBlockRemoteImages = useCallback((v: boolean) => {
    setBlockRemoteImagesState(v)
    localStorage.setItem('blockRemoteImages', String(v))
  }, [])

  const clearChecked = useCallback((mailboxId: string) => {
    setCheckedUids((prev) => {
      const next = new Map(prev)
      next.delete(mailboxId)
      return next
    })
  }, [])

  return (
    <AppContext.Provider value={{
      user, setUser,
      compose, openCompose, closeCompose,
      toasts, addToast, removeToast,
      layoutMode, setLayoutMode,
      colorScheme, setColorScheme,
      checkedUids, toggleCheck, rangeCheck, clearChecked,
      blockRemoteImages, setBlockRemoteImages,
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
