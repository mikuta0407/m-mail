/**
 * Messages this tab is moving or deleting right now. The server announces
 * each one (mail.moved) before the whole batch completes; for these the
 * caller picks the next message itself, so the SSE handler must not leave
 * the open message on its own.
 */
const pending = new Map<string, number>()

function key(mailboxId: string, uid: number): string {
  return `${mailboxId}/${uid}`
}

/** Register uids of mailboxId as being removed; call the result when done. */
export function beginLocalRemoval(mailboxId: string, uids: number[]): () => void {
  for (const uid of uids) pending.set(key(mailboxId, uid), (pending.get(key(mailboxId, uid)) ?? 0) + 1)
  let ended = false
  return () => {
    if (ended) return
    ended = true
    for (const uid of uids) {
      const k = key(mailboxId, uid)
      const n = (pending.get(k) ?? 1) - 1
      if (n > 0) pending.set(k, n)
      else pending.delete(k)
    }
  }
}

export function isLocalRemoval(mailboxId: string, uid: number): boolean {
  return pending.has(key(mailboxId, uid))
}
