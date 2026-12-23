import { useState, useEffect, useRef, useCallback, useId } from 'react'
import { useMutation, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query'
import {
  Box,
  Flex,
  Text,
  TextField,
  TextArea,
  Button,
  IconButton,
  Heading,
  Select,
  DropdownMenu,
  Badge,
} from '@radix-ui/themes'
import { sendMessage, getOutboxItem, createDraft, updateDraft, deleteDraft } from '../../api/send'
import { listAccounts } from '../../api/accounts'
import { listSignatures } from '../../api/signatures'
import { useApp, type ComposeMode } from '../../store/AppContext'
import { useMailboxErrorHandler } from '../../hooks/useMessageActions'
import { APIError, isAPIError } from '../../api/client'
import { splitAddrs } from '../../utils/addresses'
import { registerComposeSaver } from '../../utils/drafts'
import { readStorage, writeStorage } from '../../utils/storage'
import { t, useT } from '../../i18n'
import type { Account, DraftRequest, DraftResponse, DraftSource, OutboxItem, SendRequest } from '../../api/types'

const DRAFT_INTERVAL_MS = 30_000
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
const NOT_DRAFTS_MAILBOX = 'NOT_DRAFTS_MAILBOX'

type AddToast = (title: string, body: string) => void

const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))

async function watchOutbox(id: string, addToast: AddToast, queryClient: QueryClient) {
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

// English keys; translated where rendered.
const TITLES: Record<ComposeMode, string> = {
  new: 'New Message',
  reply: 'Reply',
  replyAll: 'Reply all',
  forward: 'Forward',
  draft: 'Edit Draft',
}

interface FormValues {
  accountId: string
  to: string
  cc: string
  bcc: string
  subject: string
  bodyText: string
}

function snapshot(f: FormValues): string {
  return JSON.stringify([f.accountId, f.to, f.cc, f.bcc, f.subject, f.bodyText])
}

/**
 * A signature below the "-- " delimiter, unless it already starts with one
 * ("-- " or a "--" line, e.g. "-- Taro" or "--\nTaro").
 */
function delimitedSignature(body: string): string {
  return /^--( |[ \t]*(\r?\n|$))/.test(body) ? body : `-- \n${body}`
}

/** The default signature as inserted into a new message: after a blank line. */
function signatureBlock(body: string): string {
  return `\n\n${delimitedSignature(body)}`
}

/** A signature inserted at `at` in text, on lines of its own. */
function insertSignatureAt(text: string, at: number, body: string): { text: string; caret: number } {
  const before = text.slice(0, at)
  const after = text.slice(at)
  const lead = before === '' || before.endsWith('\n\n') ? '' : before.endsWith('\n') ? '\n' : '\n\n'
  const head = before + lead + delimitedSignature(body)
  const trail = after === '' || after.startsWith('\n') ? '' : '\n'
  return { text: head + trail + after, caret: head.length }
}

/** requested if it is one of accounts, else the first account (if any). */
function pickAccount(requested: string, accounts: Account[] | undefined): string {
  if (!accounts?.length || accounts.some((a) => a.id === requested)) return requested
  return accounts[0].id
}

interface DraftRef {
  mailboxId: string
  uid: number
  uidValidity?: number
  /** Account the draft is stored in; switching From moves the draft. */
  accountId: string
  /** Message-ID of the draft: identifies it while uid is 0 (unknown). */
  messageId?: string
}

/**
 * d as the source of a new copy: the server takes the original it replies
 * to / forwards from it (compose doesn't know it for a resumed draft).
 */
function draftSource(d: DraftRef): DraftSource {
  return { mailbox_id: d.mailboxId, uid: d.uid, uid_validity: d.uidValidity, message_id: d.messageId }
}

interface SendVars {
  req: SendRequest
  /** Draft saved under another From account: deleted once sent. */
  otherDraft: DraftRef | null
}

const FULLSCREEN_KEY = 'm-mail:compose-fullscreen'

/** Corner arrows pointing out (enter full screen) or in (exit). */
function FullscreenIcon({ exit }: { exit: boolean }) {
  return (
    <svg width="14" height="14" viewBox="0 0 14 14" fill="none" stroke="currentColor" strokeWidth="1.6" aria-hidden="true">
      {exit
        ? <path d="M5 1v4H1M9 1v4h4M5 13V9H1M9 13V9h4" />
        : <path d="M1 5V1h4M13 5V1H9M1 9v4h4M13 9v4H9" />}
    </svg>
  )
}

/** Looks like one mailbox: addr@domain, bare or as "Name <addr@domain>". */
function looksLikeAddress(a: string): boolean {
  const m = /<([^>]*)>\s*$/.exec(a)
  return /^[^\s@<>]+@[^\s@<>]+$/.test((m ? m[1] : a).trim())
}

/**
 * One address-list row (To / CC / BCC). Under the input, each address as it
 * will be sent, so it shows how the list was split.
 */
function RecipientField({ label, value, onChange, placeholder, inputRef }: {
  label: string
  value: string
  onChange: (v: string) => void
  placeholder?: string
  inputRef?: React.Ref<HTMLInputElement>
}) {
  const addrs = splitAddrs(value)
  return (
    <Flex align="start" gap="2" py="1" style={{ borderBottom: '1px solid var(--gray-4)' }}>
      <Text size="2" color="gray" style={{ minWidth: 44, lineHeight: 'var(--space-5)' }}>{label}</Text>
      <Flex direction="column" gap="1" style={{ flex: 1, minWidth: 0 }}>
        <TextField.Root
          variant="soft"
          size="1"
          ref={inputRef}
          aria-label={label}
          placeholder={placeholder}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          style={{ border: 'none', background: 'transparent' }}
        />
        {addrs.length > 0 && (
          <Flex gap="1" wrap="wrap" aria-label={t('{label}: {count} recipients', { label, count: addrs.length })}>
            {addrs.map((a, i) => {
              const ok = looksLikeAddress(a)
              return (
                <Badge
                  key={i}
                  size="1"
                  variant="soft"
                  color={ok ? 'gray' : 'red'}
                  title={ok ? undefined : t('Not an email address')}
                  style={{ maxWidth: '100%', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}
                >
                  {a}
                </Badge>
              )
            })}
          </Flex>
        )}
      </Flex>
    </Flex>
  )
}

/** "Sender name (account name)"; the account name alone when they match or no sender name is set. */
function accountLabel(a: Account): string {
  const name = a.display_name || a.username
  const sender = a.sender_name?.trim()
  return sender && sender !== name ? `${sender} (${name})` : name
}

export default function ComposeModal() {
  const { compose, closeCompose, addToast, registerComposeGuard, setComposeDraft } = useApp()
  const { handleStale } = useMailboxErrorHandler()
  const queryClient = useQueryClient()
  // Re-render on a language change; texts use the imported t, which also
  // serves callbacks and effects at call time.
  useT()
  const titleId = useId()
  // Full-window instead of the floating window; remembered for the next one.
  const [fullscreen, setFullscreen] = useState(() => readStorage(FULLSCREEN_KEY) === '1')
  function toggleFullscreen() {
    setFullscreen((prev) => {
      writeStorage(FULLSCREEN_KEY, prev ? '0' : '1')
      return !prev
    })
  }
  const toInputRef = useRef<HTMLInputElement>(null)
  const bodyRef = useRef<HTMLTextAreaElement>(null)

  // Form as initially populated; also the baseline for "nothing changed".
  const [initialForm] = useState<FormValues>(() => ({
    accountId: pickAccount(compose.accountId, queryClient.getQueryData<Account[]>(['accounts'])),
    to: compose.replyTo?.to.join(', ') ?? '',
    cc: compose.replyTo?.cc?.join(', ') ?? '',
    bcc: compose.replyTo?.bcc?.join(', ') ?? '',
    subject: compose.replyTo?.subject ?? '',
    bodyText: compose.replyTo?.quoteText ?? '',
  }))
  const initialBody = initialForm.bodyText
  const [accountId, setAccountId] = useState(initialForm.accountId)
  const [to, setTo] = useState(initialForm.to)
  const [cc, setCc] = useState(initialForm.cc)
  const [bcc, setBcc] = useState(initialForm.bcc)
  const [subject, setSubject] = useState(initialForm.subject)
  const [bodyText, setBodyText] = useState(initialBody)
  // Body as initially populated (quote / signature). An unchanged new message
  // whose body is still just this is considered empty and not auto-saved.
  const [baseBody, setBaseBody] = useState(initialBody)
  const [error, setError] = useState<string | null>(null)
  const [draftStatus, setDraftStatus] = useState<string | null>(null)
  const [closing, setClosing] = useState(false)
  // True from the Send click until the send fails (or the modal closes);
  // also guards against a double click while the last autosave finishes.
  const [sending, setSending] = useState(false)
  const sendingRef = useRef(false)
  // Settles once the send started by handleSend was queued (true) or not
  // (false), for the guard to wait on.
  const sendDoneRef = useRef<Promise<boolean> | null>(null)
  // Caret in the body (null: not placed yet), where signatures are inserted.
  const bodyCaretRef = useRef<number | null>(null)

  // Draft ref: tracks the most recent auto-saved draft.
  // Initialized from compose state when editing an existing draft.
  const draftRef = useRef<DraftRef | null>(
    compose.draftMailboxId && compose.draftUid != null
      ? {
          mailboxId: compose.draftMailboxId,
          uid: compose.draftUid,
          uidValidity: compose.draftUidValidity,
          accountId: compose.accountId,
        }
      : null
  )
  // Snapshot of the form at the last successful save (null: nothing saved yet,
  // compare against the initial form instead).
  const lastSavedRef = useRef<string | null>(null)
  // Tail of the save queue; saves run one at a time so an update never races
  // the create that produced its draft uid.
  const savingRef = useRef<Promise<unknown> | null>(null)
  // Set once the modal is sending, discarding or closing: no more autosaves.
  const doneRef = useRef(false)
  // False once this window was unmounted (e.g. replaced by another compose):
  // late async completions must not close the window that replaced it.
  const mountedRef = useRef(true)
  const closeSelf = useCallback(() => {
    if (mountedRef.current) closeCompose()
  }, [closeCompose])

  // Keep a ref to current form values to use inside interval (avoids stale closure)
  const formRef = useRef({ accountId, to, cc, bcc, subject, bodyText, baseBody })
  useEffect(() => {
    formRef.current = { accountId, to, cc, bcc, subject, bodyText, baseBody }
  })

  const { data: accounts } = useQuery({
    queryKey: ['accounts'],
    queryFn: listAccounts,
  })

  const { data: signatures } = useQuery({
    queryKey: ['signatures'],
    queryFn: listSignatures,
  })

  // The initial form (with the default signature and account filled in
  // below) is the baseline: an untouched compose window (e.g. a reply nobody
  // typed into, a new message with only the signature) is never saved and
  // can be closed without confirmation.
  const [baseline, setBaseline] = useState(initialForm)
  const initialSnapshot = snapshot(baseline)

  // Append default signature once when signatures are loaded (new message only).
  // Adjusted during render rather than in an effect to avoid an extra commit.
  const [sigApplied, setSigApplied] = useState(!!compose.replyTo)
  if (!sigApplied && signatures) {
    setSigApplied(true)
    const defaultSig = signatures.find((s) => s.is_default)
    if (defaultSig) {
      const sig = signatureBlock(defaultSig.body)
      setBodyText((prev) => prev + sig)
      setBaseBody((prev) => prev + sig)
      setBaseline((prev) => ({ ...prev, bodyText: prev.bodyText + sig }))
    }
  }

  // No (or an unknown) account requested: default to the first one once the
  // accounts are known, without counting that as an edit.
  const defaultAccountId = pickAccount(accountId, accounts)
  if (defaultAccountId !== accountId) {
    setAccountId(defaultAccountId)
    setBaseline((prev) => ({ ...prev, accountId: defaultAccountId }))
  }

  // Focus the first field that needs input: To, else the body (above the quote).
  useEffect(() => {
    if (!toInputRef.current?.value) {
      toInputRef.current?.focus()
    } else if (bodyRef.current) {
      bodyRef.current.focus()
      bodyRef.current.setSelectionRange(0, 0)
    }
  }, [])

  /** Save the draft if it changed; resolves true when something was saved. */
  const saveDraft = useCallback((): Promise<boolean> => {
    async function run(): Promise<boolean> {
      const { baseBody, ...form } = formRef.current
      const snap = snapshot(form)
      if (snap === (lastSavedRef.current ?? initialSnapshot)) return false
      const isEmpty =
        !form.to.trim() && !form.cc.trim() && !form.bcc.trim() && !form.subject.trim() &&
        (!form.bodyText.trim() || form.bodyText === baseBody)
      if (!draftRef.current && isEmpty) return false

      const req: DraftRequest = {
        account_id: form.accountId,
        to: splitAddrs(form.to),
        cc: splitAddrs(form.cc),
        bcc: splitAddrs(form.bcc),
        subject: form.subject,
        body_text: form.bodyText,
        in_reply_to: compose.replyTo?.inReplyTo || undefined,
        references: compose.replyTo?.references || undefined,
        // Recorded in the draft, so the original is still flagged when the
        // draft is sent later (a resumed draft keeps the one it recorded).
        original_mailbox_id: compose.original?.mailboxId,
        original_uid: compose.original?.uid,
        original_uid_validity: compose.original?.uidValidity,
        original_action: compose.original?.action,
      }
      const prev = draftRef.current
      let res: DraftResponse | null = null
      if (prev && prev.accountId === form.accountId) {
        try {
          res = await updateDraft(prev.mailboxId, prev.uid, req, prev.uidValidity, prev.messageId)
        } catch (err) {
          // Save anew when the old copy can't be replaced: it is not in a
          // Drafts folder (NOT_DRAFTS_MAILBOX; the original is left alone),
          // or the Drafts folder was reset so the old uid is gone.
          if (!isAPIError(err, NOT_DRAFTS_MAILBOX) && !handleStale(err, prev.mailboxId)) throw err
        }
      }
      if (!res) {
        res = await createDraft(prev ? { ...req, source_draft: draftSource(prev) } : req)
        // From was switched: drop the copy left in the previous account.
        if (prev && prev.accountId !== form.accountId) {
          await deleteDraft(prev.mailboxId, prev.uid, prev.uidValidity, prev.messageId).catch(() => {})
        }
      }
      // uid 0: the server stored the draft but could not tell where; the
      // next save replaces it by Message-ID, so no copies accumulate.
      draftRef.current = {
        mailboxId: res.mailbox_id,
        uid: res.uid,
        uidValidity: res.uid_validity || undefined,
        accountId: form.accountId,
        messageId: res.message_id,
      }
      if (mountedRef.current) setComposeDraft({ mailboxId: res.mailbox_id, uid: res.uid, messageId: res.message_id })
      lastSavedRef.current = snap
      queryClient.invalidateQueries({ queryKey: ['messages', res.mailbox_id] })
      if (prev && prev.mailboxId !== res.mailbox_id) {
        queryClient.invalidateQueries({ queryKey: ['messages', prev.mailboxId] })
      }
      return true
    }
    const p = (savingRef.current ?? Promise.resolve()).then(run)
    savingRef.current = p.catch(() => {})
    return p
  }, [compose.replyTo, compose.original, initialSnapshot, handleStale, queryClient, setComposeDraft])

  // Auto-save draft every 30 seconds
  useEffect(() => {
    const interval = setInterval(() => {
      if (doneRef.current) return
      saveDraft().then(
        (saved) => {
          if (!saved || doneRef.current) return
          setDraftStatus(t('Draft saved'))
          setTimeout(() => setDraftStatus(null), 2000)
        },
        () => {
          // silently ignore draft save failures; the next tick retries
        },
      )
    }, DRAFT_INTERVAL_MS)
    return () => clearInterval(interval)
  }, [saveDraft])

  // Another compose window is about to replace this one, or the user signs
  // out: save the work first. If saving fails, only a confirmed discard lets
  // it go.
  const guard = useCallback(async (): Promise<boolean> => {
    const send = sendDoneRef.current
    // A send in flight: this window closes once it is queued. If it fails,
    // what was typed is saved as a draft below (not just the last autosave).
    if (send && (await send)) return true
    if (doneRef.current) return true
    try {
      await saveDraft()
      doneRef.current = true
      return true
    } catch (err) {
      const reason = err instanceof Error ? err.message : String(err)
      if (confirm(t('The message being written could not be saved as a draft ({reason}).\n\nDiscard it and continue?', { reason }))) {
        doneRef.current = true
        return true
      }
      setError(t('Failed to save draft: {reason}', { reason }))
      return false
    }
  }, [saveDraft])
  useEffect(() => registerComposeGuard(guard), [registerComposeGuard, guard])
  useEffect(() => registerComposeSaver(guard), [guard])

  // Unmounted without send / discard / close (e.g. leaving the app shell):
  // save what was typed rather than dropping it silently.
  const saveDraftRef = useRef(saveDraft)
  useEffect(() => {
    saveDraftRef.current = saveDraft
  }, [saveDraft])
  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      if (doneRef.current) return
      saveDraftRef.current().then(
        (saved) => { if (saved) addToast(t('Draft saved'), t('The unsent message was saved to Drafts.')) },
        (err: unknown) => addToast(t('Draft not saved'), err instanceof Error ? err.message : String(err)),
      )
    }
  }, [addToast])

  // Warn before the page unloads with unsaved changes.
  useEffect(() => {
    function onBeforeUnload(e: BeforeUnloadEvent) {
      if (doneRef.current) return
      if (snapshot(formRef.current) !== (lastSavedRef.current ?? initialSnapshot)) e.preventDefault()
    }
    window.addEventListener('beforeunload', onBeforeUnload)
    return () => window.removeEventListener('beforeunload', onBeforeUnload)
  }, [initialSnapshot])

  /** Stop autosaving and wait for any save that is still in flight. */
  async function finishSaving() {
    doneRef.current = true
    await savingRef.current
  }

  const sendMutation = useMutation({
    mutationFn: async ({ req }: SendVars) => {
      try {
        return await sendMessage(req)
      } catch (err) {
        // The draft reference isn't in a Drafts folder, so the server won't
        // delete it with the send: send without it (still taking the
        // original it recorded from it).
        if (req.draft_mailbox_id && isAPIError(err, NOT_DRAFTS_MAILBOX)) {
          draftRef.current = null
          return sendMessage({
            ...req,
            draft_mailbox_id: undefined,
            draft_uid: undefined,
            draft_uid_validity: undefined,
            draft_message_id: undefined,
            source_draft: req.source_draft ?? {
              mailbox_id: req.draft_mailbox_id,
              uid: req.draft_uid ?? 0,
              uid_validity: req.draft_uid_validity,
              message_id: req.draft_message_id,
            },
          })
        }
        throw err
      }
    },
    onSuccess: (res, { req, otherDraft }) => {
      addToast(t('Message queued'), t('m-mail will send it from the outbox.'))
      void watchOutbox(res.outbox_id, addToast, queryClient)
      if (req.draft_mailbox_id) {
        queryClient.invalidateQueries({ queryKey: ['messages', req.draft_mailbox_id] })
      }
      // Deleted only now: the server read the original from it.
      if (otherDraft) {
        if (draftRef.current === otherDraft) draftRef.current = null
        deleteDraft(otherDraft.mailboxId, otherDraft.uid, otherDraft.uidValidity, otherDraft.messageId).then(
          () => queryClient.invalidateQueries({ queryKey: ['messages', otherDraft.mailboxId] }),
          () => {},
        )
      }
      closeSelf()
    },
    onError: (err: Error) => {
      if (!mountedRef.current) {
        // This window was already replaced: report it some other way.
        addToast(t('Message not sent'), err.message)
        return
      }
      doneRef.current = false
      sendingRef.current = false
      setSending(false)
      setError(err.message)
    },
  })

  function handleSend() {
    if (sendingRef.current) return
    const done = send()
    sendDoneRef.current = done
    void done.finally(() => {
      if (sendDoneRef.current === done) sendDoneRef.current = null
    })
  }

  /** Queue the message; resolves whether it was queued. */
  async function send(): Promise<boolean> {
    sendingRef.current = true
    setSending(true)
    setError(null)
    const toList = splitAddrs(to)
    const ccList = splitAddrs(cc)
    const bccList = splitAddrs(bcc)

    if (!toList.length || !subject) {
      setError(t('To and Subject are required'))
      sendingRef.current = false
      setSending(false)
      return false
    }

    // Wait for an in-flight autosave so the draft we hand to the server for
    // deletion is the latest one (and no save lands after sending). The draft
    // may lag behind what is sent: if sending fails for good, the server
    // saves the message as sent to Drafts, replacing that draft.
    await finishSaving()

    // A draft saved under another From account isn't the server's to delete
    // with this send; it is deleted here once the message is queued.
    const draft = draftRef.current
    const otherDraft = draft && draft.accountId !== accountId ? draft : null
    const sendDraft = otherDraft ? null : draft

    const req: SendRequest = {
      account_id: accountId,
      to: toList,
      cc: ccList.length ? ccList : undefined,
      bcc: bccList.length ? bccList : undefined,
      subject,
      body_text: bodyText,
      in_reply_to: compose.replyTo?.inReplyTo || undefined,
      references: compose.replyTo?.references || undefined,
      // Include the auto-saved (or pre-existing) draft so the server can delete it
      draft_mailbox_id: sendDraft?.mailboxId,
      draft_uid: sendDraft?.uid,
      draft_uid_validity: sendDraft?.uidValidity,
      draft_message_id: sendDraft && !sendDraft.uid ? sendDraft.messageId : undefined,
      original_mailbox_id: compose.original?.mailboxId,
      original_uid: compose.original?.uid,
      original_uid_validity: compose.original?.uidValidity,
      original_action: compose.original?.action,
      source_draft: otherDraft ? draftSource(otherDraft) : undefined,
    }
    try {
      await sendMutation.mutateAsync({ req, otherDraft })
      return true
    } catch {
      // Reported by onError.
      return false
    }
  }

  function insertSignature(sigBody: string) {
    const at = Math.min(bodyCaretRef.current ?? bodyText.length, bodyText.length)
    const { text, caret } = insertSignatureAt(bodyText, at, sigBody)
    setBodyText(text)
    bodyCaretRef.current = caret
    requestAnimationFrame(() => {
      bodyRef.current?.focus()
      bodyRef.current?.setSelectionRange(caret, caret)
    })
  }

  /** Discarding would lose something: edits, or a saved draft. */
  function hasContent(): boolean {
    return draftRef.current != null || snapshot({ accountId, to, cc, bcc, subject, bodyText }) !== initialSnapshot
  }

  async function handleDiscard() {
    if (hasContent() && !confirm(t('Discard this draft?'))) {
      return
    }
    setClosing(true)
    await finishSaving()
    // Delete the auto-saved draft if one was created
    const draft = draftRef.current
    if (draft) {
      draftRef.current = null
      deleteDraft(draft.mailboxId, draft.uid, draft.uidValidity, draft.messageId).then(
        () => queryClient.invalidateQueries({ queryKey: ['messages', draft.mailboxId] }),
        () => {},
      )
    }
    closeSelf()
  }

  async function handleClose() {
    setClosing(true)
    setError(null)
    doneRef.current = true
    try {
      // Keep the work: save (if non-empty and changed) before closing.
      await saveDraft()
    } catch (err) {
      doneRef.current = false
      setClosing(false)
      setError(t('Failed to save draft: {reason}', { reason: err instanceof Error ? err.message : String(err) }))
      return
    }
    closeSelf()
  }

  // Escape behaves like the close button (save draft, then close). Escapes
  // already handled by an open popup (e.g. the From select) are skipped.
  function handleKeyDown(e: React.KeyboardEvent) {
    if (e.key !== 'Escape' || e.defaultPrevented) return
    e.preventDefault()
    if (!closing && !sending) void handleClose()
  }

  const busy = closing || sending

  return (
    <Box
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
      onKeyDown={handleKeyDown}
      style={{
        position: 'fixed',
        ...(fullscreen
          ? { inset: 0 }
          : { bottom: 0, right: 'var(--space-6)', width: 520, maxHeight: '100vh' }),
        background: 'var(--color-background)',
        border: fullscreen ? 'none' : '1px solid var(--gray-5)',
        borderRadius: fullscreen ? 0 : 'var(--radius-3) var(--radius-3) 0 0',
        boxShadow: 'var(--shadow-5)',
        zIndex: 1000,
        display: 'flex',
        flexDirection: 'column',
      }}
    >
      {/* Title bar */}
      <Flex
        align="center"
        justify="between"
        px="3"
        py="2"
        style={{
          background: 'var(--gray-12)',
          borderRadius: fullscreen ? 0 : 'var(--radius-3) var(--radius-3) 0 0',
          cursor: 'default',
        }}
        onDoubleClick={toggleFullscreen}
      >
        <Heading id={titleId} size="2" style={{ color: 'var(--gray-1)' }}>
          {t(TITLES[compose.mode ?? 'new'])}
        </Heading>
        <Flex align="center" gap="3">
          <IconButton
            variant="ghost"
            size="1"
            onClick={toggleFullscreen}
            title={fullscreen ? t('Exit full screen') : t('Full screen')}
            aria-label={fullscreen ? t('Exit full screen') : t('Full screen')}
            aria-pressed={fullscreen}
            style={{ color: 'var(--gray-1)' }}
          >
            <FullscreenIcon exit={fullscreen} />
          </IconButton>
          <IconButton
            variant="ghost"
            size="1"
            onClick={handleClose}
            disabled={busy}
            title={t('Save draft and close')}
            aria-label={t('Save draft and close')}
            style={{ color: 'var(--gray-1)' }}
          >
            ✕
          </IconButton>
        </Flex>
      </Flex>

      <Flex direction="column" gap="0" px="3" py="2" style={{ flex: 1, minHeight: 0 }}>
        {/* From account selector */}
        <Flex align="center" gap="2" py="1" style={{ borderBottom: '1px solid var(--gray-4)' }}>
          <Text size="2" color="gray" style={{ minWidth: 44 }}>{t('From')}</Text>
          <Select.Root value={accountId} onValueChange={setAccountId} size="1">
            <Select.Trigger variant="ghost" aria-label={t('From account')} />
            <Select.Content>
              {accounts?.map((a) => (
                <Select.Item key={a.id} value={a.id}>
                  {accountLabel(a)}
                </Select.Item>
              ))}
            </Select.Content>
          </Select.Root>
        </Flex>

        <RecipientField label={t('To')} value={to} onChange={setTo} placeholder="recipient@example.com" inputRef={toInputRef} />
        <RecipientField label="CC" value={cc} onChange={setCc} />
        <RecipientField label="BCC" value={bcc} onChange={setBcc} />

        <Flex align="center" gap="2" py="1" style={{ borderBottom: '1px solid var(--gray-4)' }}>
          <Text size="2" color="gray" style={{ minWidth: 44 }}>{t('Subject')}</Text>
          <TextField.Root
            variant="soft"
            size="1"
            placeholder=""
            aria-label={t('Subject')}
            value={subject}
            onChange={(e) => setSubject(e.target.value)}
            style={{ flex: 1, border: 'none', background: 'transparent' }}
          />
        </Flex>

        <TextArea
          ref={bodyRef}
          aria-label={t('Message body')}
          placeholder={t('Write your message...')}
          value={bodyText}
          onChange={(e) => setBodyText(e.target.value)}
          onSelect={(e) => {
            bodyCaretRef.current = e.currentTarget.selectionEnd
          }}
          // No tint: a colored body reads like quoted text.
          style={{ flex: 1, minHeight: 200, border: 'none', resize: 'none', padding: 'var(--space-2) 0', background: 'transparent' }}
          variant="soft"
        />

        {error && <Text size="1" color="red">{error}</Text>}
        {draftStatus && !error && <Text size="1" color="gray">{draftStatus}</Text>}

        <Flex justify="between" align="center" pt="2" style={{ borderTop: '1px solid var(--gray-4)' }}>
          <Flex gap="2" align="center">
            <Button
              size="2"
              onClick={handleSend}
              loading={sending}
              disabled={closing}
            >
              {t('Send')}
            </Button>
            {/* Signatures are only added to new messages automatically. */}
            <DropdownMenu.Root>
              <DropdownMenu.Trigger disabled={busy || !signatures?.length}>
                <Button variant="soft" color="gray" size="2" title={t('Insert signature')}>
                  {t('Signature')}
                  <DropdownMenu.TriggerIcon />
                </Button>
              </DropdownMenu.Trigger>
              {/* Above the compose window (z-index 1000). */}
              <DropdownMenu.Content style={{ zIndex: 1001 }}>
                {signatures?.map((sig) => (
                  <DropdownMenu.Item key={sig.id} onSelect={() => insertSignature(sig.body)}>
                    {sig.name || t('(unnamed)')}
                    {sig.is_default ? t(' (default)') : ''}
                  </DropdownMenu.Item>
                ))}
              </DropdownMenu.Content>
            </DropdownMenu.Root>
          </Flex>
          <IconButton variant="ghost" color="red" size="2" onClick={handleDiscard} disabled={busy} title={t('Discard draft')} aria-label={t('Discard draft')}>
            🗑
          </IconButton>
        </Flex>
      </Flex>
    </Box>
  )
}
