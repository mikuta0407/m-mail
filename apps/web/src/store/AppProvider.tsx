import { useState, useCallback, useMemo, useRef, type ReactNode } from 'react'
import type { User } from '../api/types'
import { readStorage, writeStorage } from '../utils/storage'
import { AppContext, ToastListContext, type ColorScheme, type ComposeState, type LayoutMode, type Toast } from './AppContext'

let toastCounter = 0

function loadLayoutMode(): LayoutMode {
  const saved = readStorage('layoutMode')
  if (saved === 'three-pane' || saved === 'two-pane-switch' || saved === 'two-pane-split') {
    return saved
  }
  return 'three-pane'
}

function loadColorScheme(): ColorScheme {
  const saved = readStorage('colorScheme')
  if (saved === 'light' || saved === 'dark' || saved === 'system') return saved
  return 'system'
}

function loadBlockRemoteImages(): boolean {
  // Blocking is the safe default; only an explicit opt-out turns it off.
  return readStorage('blockRemoteImages') !== 'false'
}

export function AppProvider({ children }: { children: ReactNode }) {
  const [user, setUser] = useState<User | null>(null)
  const [compose, setCompose] = useState<ComposeState>({ open: false, accountId: '' })
  const [composeKey, setComposeKey] = useState(0)
  const [toasts, setToasts] = useState<Toast[]>([])
  const [layoutMode, setLayoutModeState] = useState<LayoutMode>(loadLayoutMode)
  const [colorScheme, setColorSchemeState] = useState<ColorScheme>(loadColorScheme)
  const [checkedUids, setCheckedUids] = useState<Map<string, Set<number>>>(new Map())
  const [blockRemoteImages, setBlockRemoteImagesState] = useState<boolean>(loadBlockRemoteImages)

  const composeGuardRef = useRef<(() => Promise<boolean>) | null>(null)

  const registerComposeGuard = useCallback((guard: () => Promise<boolean>) => {
    composeGuardRef.current = guard
    return () => {
      if (composeGuardRef.current === guard) composeGuardRef.current = null
    }
  }, [])

  const openCompose = useCallback(async (opts: Partial<Omit<ComposeState, 'open'>> = {}) => {
    // Replacing an open compose window remounts it: let it save first.
    const guard = composeGuardRef.current
    if (guard && !(await guard())) return
    setCompose({ open: true, accountId: opts.accountId ?? '', ...opts })
    setComposeKey((k) => k + 1)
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
    writeStorage('layoutMode', mode)
  }, [])

  const setColorScheme = useCallback((scheme: ColorScheme) => {
    setColorSchemeState(scheme)
    writeStorage('colorScheme', scheme)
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
    writeStorage('blockRemoteImages', String(v))
  }, [])

  const clearChecked = useCallback((mailboxId: string) => {
    setCheckedUids((prev) => {
      const next = new Map(prev)
      next.delete(mailboxId)
      return next
    })
  }, [])

  const value = useMemo(() => ({
    user, setUser,
    compose, composeKey, openCompose, closeCompose, registerComposeGuard,
    addToast, removeToast,
    layoutMode, setLayoutMode,
    colorScheme, setColorScheme,
    checkedUids, toggleCheck, rangeCheck, clearChecked,
    blockRemoteImages, setBlockRemoteImages,
  }), [
    user, compose, composeKey, openCompose, closeCompose, registerComposeGuard, addToast, removeToast,
    layoutMode, setLayoutMode, colorScheme, setColorScheme,
    checkedUids, toggleCheck, rangeCheck, clearChecked,
    blockRemoteImages, setBlockRemoteImages,
  ])

  return (
    <AppContext.Provider value={value}>
      <ToastListContext.Provider value={toasts}>
        {children}
      </ToastListContext.Provider>
    </AppContext.Provider>
  )
}

