import { useState, useCallback, useMemo, useRef, type ReactNode } from 'react'
import type { User } from '../api/types'
import { readStorage, writeStorage } from '../utils/storage'
import { AppContext, ToastListContext, type ColorScheme, type ComposeDraftRef, type ComposeOptions, type ComposeState, type LayoutMode, type Toast } from './AppContext'

let toastCounter = 0

function recordValidity(map: Map<string, number>, mailboxId: string, uidValidity?: number) {
  if (uidValidity === undefined) map.delete(mailboxId)
  else map.set(mailboxId, uidValidity)
}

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

  // Draft being edited by the open compose window (see setComposeDraft).
  const composeDraftRef = useRef<ComposeDraftRef | null>(null)

  const closeCompose = useCallback(() => {
    composeDraftRef.current = null
    setCompose({ open: false, accountId: '' })
  }, [])

  const openCompose = useCallback(async (
    optsOrLoader: ComposeOptions | (() => Promise<ComposeOptions>) = {},
  ) => {
    // Replacing an open compose window remounts it: let it save first.
    const guard = composeGuardRef.current
    if (guard && !(await guard())) return
    let opts: ComposeOptions
    if (typeof optsOrLoader === 'function') {
      try {
        opts = await optsOrLoader()
      } catch (err) {
        // The guard saved the current window and retired it (no more
        // autosaves): don't leave it open.
        if (guard) closeCompose()
        throw err
      }
    } else {
      opts = optsOrLoader
    }
    composeDraftRef.current = opts.draftMailboxId && opts.draftUid != null
      ? { mailboxId: opts.draftMailboxId, uid: opts.draftUid }
      : null
    setCompose({ open: true, accountId: opts.accountId ?? '', ...opts })
    setComposeKey((k) => k + 1)
  }, [closeCompose])

  const setComposeDraft = useCallback((draft: ComposeDraftRef | null) => {
    composeDraftRef.current = draft
  }, [])

  const isDraftInCompose = useCallback((mailboxId: string, uid: number, messageId?: string) => {
    const d = composeDraftRef.current
    if (!d || d.mailboxId !== mailboxId) return false
    if (d.uid > 0) return d.uid === uid
    return !!messageId && !!d.messageId && messageId === d.messageId
  }, [])

  const composeDraftUidUnknown = useCallback((mailboxId: string) => {
    const d = composeDraftRef.current
    return !!d && d.mailboxId === mailboxId && d.uid === 0
  }, [])

  const addToast = useCallback((title: string, body: string, key?: string) => {
    const id = String(++toastCounter)
    const dedupeKey = key ?? `${title}\n${body}`
    setToasts((prev) => {
      // The same error reported by two views at once (e.g. list and
      // message pane) shows once.
      if (prev.some((t) => t.key === dedupeKey)) return prev
      // Cap at 5 toasts to prevent unbounded stacking
      const trimmed = prev.length >= 5 ? prev.slice(prev.length - 4) : prev
      return [...trimmed, { id, title, body, key: dedupeKey }]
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

  // UIDVALIDITY of each mailbox's checked set (read at action time only).
  const checkedValidityRef = useRef(new Map<string, number>())

  const toggleCheck = useCallback((mailboxId: string, uid: number, uidValidity?: number) => {
    setCheckedUids((prev) => {
      const next = new Map(prev)
      const set = new Set(next.get(mailboxId) ?? [])
      if (set.size === 0) recordValidity(checkedValidityRef.current, mailboxId, uidValidity)
      if (set.has(uid)) {
        set.delete(uid)
      } else {
        set.add(uid)
      }
      next.set(mailboxId, set)
      return next
    })
  }, [])

  const rangeCheck = useCallback((mailboxId: string, uids: number[], uidValidity?: number) => {
    setCheckedUids((prev) => {
      const next = new Map(prev)
      const set = new Set(next.get(mailboxId) ?? [])
      if (set.size === 0) recordValidity(checkedValidityRef.current, mailboxId, uidValidity)
      for (const uid of uids) set.add(uid)
      next.set(mailboxId, set)
      return next
    })
  }, [])

  const uncheck = useCallback((mailboxId: string, uids: number[]) => {
    setCheckedUids((prev) => {
      const cur = prev.get(mailboxId)
      if (!cur || !uids.some((uid) => cur.has(uid))) return prev
      const next = new Map(prev)
      const set = new Set(cur)
      for (const uid of uids) set.delete(uid)
      next.set(mailboxId, set)
      return next
    })
  }, [])

  const checkedUidValidity = useCallback((mailboxId: string) => checkedValidityRef.current.get(mailboxId), [])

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
    checkedValidityRef.current.delete(mailboxId)
  }, [])

  const value = useMemo(() => ({
    user, setUser,
    compose, composeKey, openCompose, closeCompose, registerComposeGuard,
    setComposeDraft, isDraftInCompose, composeDraftUidUnknown,
    addToast, removeToast,
    layoutMode, setLayoutMode,
    colorScheme, setColorScheme,
    checkedUids, toggleCheck, rangeCheck, uncheck, clearChecked, checkedUidValidity,
    blockRemoteImages, setBlockRemoteImages,
  }), [
    user, compose, composeKey, openCompose, closeCompose, registerComposeGuard,
    setComposeDraft, isDraftInCompose, composeDraftUidUnknown, addToast, removeToast,
    layoutMode, setLayoutMode, colorScheme, setColorScheme,
    checkedUids, toggleCheck, rangeCheck, uncheck, clearChecked, checkedUidValidity,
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

