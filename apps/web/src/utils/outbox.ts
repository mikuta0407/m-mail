import type { QueryClient } from '@tanstack/react-query'
import { getOutboxItem } from '../api/send'
import { APIError } from '../api/client'
import { t } from '../i18n'
import type { OutboxItem } from '../api/types'

// Outbox polling: the server retries temporary failures with backoff for up
// to two days. Poll with backoff too; tell the user once delivery is
// delayed, and stop watching (telling the user it is still queued) at the cap.
const OUTBOX_POLL_FIRST_MS = 2_000
const OUTBOX_POLL_MAX_MS = 30_000
const OUTBOX_POLL_TOTAL_MS = 15 * 60_000
const OUTBOX_POLL_MAX_ERRORS = 5
// After the outcome the server stores the Sent copy / deletes the draft (or
// saves a failed message to Drafts) in the background, within a minute.
const OUTBOX_FOLLOW_UP_WAIT_MS = 60_000

type AddToast = (title: string, body: string) => void

const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))

/** Follow a queued message and tell the user how its delivery goes. */
export async function watchOutbox(id: string, addToast: AddToast, queryClient: QueryClient) {
  const started = Date.now()
  let delay = OUTBOX_POLL_FIRST_MS
  let errors = 0
  let delayedShown = false
  let refreshed = false
  let last: OutboxItem | null = null
  // Sent gets the new copy, Drafts loses the draft (or gets the failed
  // message): refresh once the server has done that, not before.
  const refreshLists = () => {
    if (refreshed) return
    refreshed = true
    queryClient.invalidateQueries({ queryKey: ['messages'] })
    queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
  }
  /** Poll until the work after the outcome is over (bounded). */
  async function followUp(item: OutboxItem): Promise<OutboxItem> {
    const until = Date.now() + OUTBOX_FOLLOW_UP_WAIT_MS
    while (item.post_delivery_done === false && Date.now() < until) {
      await sleep(OUTBOX_POLL_FIRST_MS)
      try {
        item = await getOutboxItem(id)
      } catch {
        break
      }
    }
    return item
  }
  while (Date.now() - started < OUTBOX_POLL_TOTAL_MS) {
    await sleep(delay)
    delay = Math.min(Math.round(delay * 1.5), OUTBOX_POLL_MAX_MS)
    let item: OutboxItem
    try {
      item = await getOutboxItem(id)
      errors = 0
    } catch (err) {
      // The outbox entry is gone (or we are logged out): nothing to watch.
      if (err instanceof APIError && (err.status === 404 || err.status === 401)) return
      errors += 1
      if (errors >= OUTBOX_POLL_MAX_ERRORS) break
      continue
    }
    last = item
    const delivered = item.delivered_to ?? []
    if (item.status === 'pending' && item.retries > 0 && !delayedShown) {
      delayedShown = true
      const waiting = item.pending_recipients ?? []
      addToast(
        delivered.length > 0 ? t('Partially delivered') : t('Delivery delayed'),
        delivered.length > 0
          ? t('Delivered to {delivered}. Not accepted yet: {waiting}. m-mail keeps retrying them for up to 2 days.', {
              delivered: delivered.join(', '),
              waiting: waiting.join(', ') || t('some recipients'),
            })
          : t('{reason} m-mail keeps retrying for up to 2 days.', {
              reason: item.error || t('The mail server is not accepting the message yet.'),
            }),
      )
    }
    // Partially delivered: the Sent copy and draft deletion don't wait for
    // the remaining recipients.
    if (delivered.length > 0 && item.status !== 'sent' && item.post_delivery_done) refreshLists()
    if (item.status === 'sent') {
      addToast(t('Message sent'), t('The queued message was delivered.'))
      const rejected = item.rejected_recipients ?? []
      if (rejected.length > 0) {
        addToast(t('Some recipients were rejected'), t('Not delivered to: {recipients}', { recipients: rejected.join(', ') }))
      }
      await followUp(item)
      refreshLists()
      return
    }
    if (item.status === 'failed') {
      // The server saves the message to Drafts asynchronously after the
      // failure: give it a moment before reporting.
      item = await followUp(item)
      if (item.draft_saved) refreshLists()
      const reason = item.error || t('The queued message could not be delivered.')
      addToast(
        t('Message failed'),
        item.draft_saved ? t('{reason} The message was saved to Drafts.', { reason }) : reason,
      )
      return
    }
  }
  if (last?.delivered_to?.length) {
    addToast(
      t('Still retrying some recipients'),
      t('Delivered to {delivered}; m-mail keeps retrying the others in the background (for up to 2 days).', {
        delivered: last.delivered_to.join(', '),
      }),
    )
    return
  }
  addToast(
    t('Message still queued'),
    t('m-mail keeps retrying in the background (for up to 2 days). Check the Sent folder later; if it fails, the message is saved to Drafts.'),
  )
}
