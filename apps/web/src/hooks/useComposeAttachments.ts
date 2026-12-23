import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { deleteAttachment, importAttachments, uploadAttachment } from '../api/send'
import { formatSize } from '../utils/size'
import { t } from '../i18n'
import type { ComposeState } from '../store/AppContext'

/** Total size of the files of a message; keep in sync with maxAttachmentsSize on the server. */
const MAX_TOTAL_SIZE = 25 << 20

export interface AttachedFile {
  key: number
  name: string
  size: number
  status: 'uploading' | 'done' | 'failed'
  /** Server id, once uploaded. */
  id?: string
  error?: string
}

type InitialState = 'loading' | 'ready' | 'failed'

const message = (err: unknown) => (err instanceof Error ? err.message : String(err))
const keyOf = (ids: string[]) => ids.join(' ')
const idsOf = (items: AttachedFile[]) => items.flatMap((f) => (f.id ? [f.id] : []))

/**
 * The files of a compose window. initial are attachments of an existing
 * message to take over (forward, reopened draft): until that has succeeded
 * or was skipped, a draft must not be saved, or it would lose them.
 */
export function useComposeAttachments(initial: ComposeState['attachments']) {
  const [items, setItems] = useState<AttachedFile[]>([])
  const [initialState, setInitialState] = useState<InitialState>(initial ? 'loading' : 'ready')
  const [initialError, setInitialError] = useState('')
  // What a window nobody changed has attached.
  const [initialKey, setInitialKey] = useState('')
  // The latest items, also for callbacks running before the next render.
  const itemsRef = useRef<AttachedFile[]>([])
  const nextKey = useRef(1)
  const importRef = useRef<Promise<void>>(Promise.resolve())

  const update = useCallback((fn: (prev: AttachedFile[]) => AttachedFile[]) => {
    itemsRef.current = fn(itemsRef.current)
    setItems(itemsRef.current)
  }, [])

  const startImport = useCallback(() => {
    if (!initial) return
    const p = importAttachments(initial.source, initial.parts.map((a) => a.part_id)).then((files) => {
      if (importRef.current !== p) {
        // Skipped, or started again (StrictMode mounts twice).
        files.forEach((f) => void deleteAttachment(f.id).catch(() => {}))
        return
      }
      const added = files.map((f): AttachedFile => ({
        key: nextKey.current++, name: f.filename, size: f.size, status: 'done', id: f.id,
      }))
      update((prev) => [...added, ...prev])
      setInitialKey(keyOf(files.map((f) => f.id)))
      setInitialState('ready')
    })
    importRef.current = p
    p.catch((err: unknown) => {
      if (importRef.current !== p) return
      setInitialError(message(err))
      setInitialState('failed')
    })
  }, [initial, update])

  useEffect(() => { startImport() }, [startImport])

  const remove = useCallback((key: number) => {
    const file = itemsRef.current.find((f) => f.key === key)
    update((prev) => prev.filter((f) => f.key !== key))
    if (file?.id) void deleteAttachment(file.id).catch(() => {})
  }, [update])

  const add = useCallback((list: FileList | File[]) => {
    for (const file of Array.from(list)) {
      const key = nextKey.current++
      const total = itemsRef.current.reduce((n, f) => (f.status === 'failed' ? n : n + f.size), 0)
      const tooLarge = total + file.size > MAX_TOTAL_SIZE
      const entry: AttachedFile = { key, name: file.name, size: file.size, status: tooLarge ? 'failed' : 'uploading' }
      if (tooLarge) entry.error = t('Not attached: over the limit of {size} in total', { size: formatSize(MAX_TOTAL_SIZE) })
      update((prev) => [...prev, entry])
      if (tooLarge) continue
      uploadAttachment(file).then(
        (res) => {
          if (!itemsRef.current.some((f) => f.key === key)) {
            // Removed meanwhile.
            void deleteAttachment(res.id).catch(() => {})
            return
          }
          update((prev) => prev.map((f) => (f.key === key ? { ...f, name: res.filename, status: 'done', id: res.id } : f)))
        },
        (err: unknown) => {
          // Folders cannot be read and end up here too.
          update((prev) => prev.map((f) => (f.key === key ? { ...f, status: 'failed', error: t('Not attached: {reason}', { reason: message(err) }) } : f)))
        },
      )
    }
  }, [update])

  /** Resolves once the initial files are attached; rejects if that failed. */
  const waitForInitial = useCallback(() => importRef.current, [])

  /** The uploaded files right now. */
  const current = useCallback(() => {
    const done = itemsRef.current.filter((f) => f.id)
    const ids = idsOf(done)
    return { ids, key: keyOf(ids), size: done.reduce((n, f) => n + f.size, 0) }
  }, [])

  const retryInitial = useCallback(() => {
    setInitialState('loading')
    startImport()
  }, [startImport])

  const skipInitial = useCallback(() => {
    importRef.current = Promise.resolve()
    setInitialState('ready')
  }, [])

  /** Delete the uploaded files (the message is discarded). */
  const discard = useCallback(() => {
    for (const id of idsOf(itemsRef.current)) void deleteAttachment(id).catch(() => {})
  }, [])

  return useMemo(() => ({
    items,
    uploading: items.some((f) => f.status === 'uploading'),
    initialState, initialError, initialKey,
    add, remove, waitForInitial, current, retryInitial, skipInitial, discard,
  }), [items, initialState, initialError, initialKey, add, remove, waitForInitial, current, retryInitial, skipInitial, discard])
}
