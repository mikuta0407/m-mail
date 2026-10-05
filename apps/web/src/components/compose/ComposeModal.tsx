import { useState, useEffect, useRef, useCallback, useId } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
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
} from '@radix-ui/themes'
import { sendMessage, getOutboxItem, createDraft, updateDraft, deleteDraft } from '../../api/send'
import { listAccounts } from '../../api/accounts'
import { listSignatures } from '../../api/signatures'
import { useApp, type ComposeMode } from '../../store/AppContext'
import { useMailboxErrorHandler } from '../../hooks/useMessageActions'
import type { Account, DraftRequest, DraftResponse, SendRequest } from '../../api/types'

const DRAFT_INTERVAL_MS = 30_000
const OUTBOX_POLL_INTERVAL_MS = 3_000
const OUTBOX_POLL_ATTEMPTS = 20

type AddToast = (title: string, body: string) => void

async function watchOutbox(id: string, addToast: AddToast) {
  for (let attempt = 0; attempt < OUTBOX_POLL_ATTEMPTS; attempt += 1) {
    try {
      const item = await getOutboxItem(id)
      if (item.status === 'sent') {
        addToast('Message sent', 'The queued message was delivered.')
        return
      }
      if (item.status === 'failed') {
        addToast('Message failed', item.error || 'The queued message could not be delivered.')
        return
      }
    } catch {
      return
    }
    await new Promise((resolve) => setTimeout(resolve, OUTBOX_POLL_INTERVAL_MS))
  }
}

const TITLES: Record<ComposeMode, string> = {
  new: 'New Message',
  reply: 'Reply',
  replyAll: 'Reply all',
  forward: 'Forward',
  draft: 'Edit Draft',
}

function splitAddrs(s: string): string[] {
  return s.split(',').map((a) => a.trim()).filter(Boolean)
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
}

export default function ComposeModal() {
  const { compose, closeCompose, addToast } = useApp()
  const { handleStale } = useMailboxErrorHandler()
  const queryClient = useQueryClient()
  const titleId = useId()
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

  // Append default signature once when signatures are loaded (new message only).
  // Adjusted during render rather than in an effect to avoid an extra commit.
  const [sigApplied, setSigApplied] = useState(!!compose.replyTo)
  if (!sigApplied && signatures) {
    setSigApplied(true)
    const defaultSig = signatures.find((s) => s.is_default)
    if (defaultSig) {
      const sig = `\n\n-- \n${defaultSig.body}`
      setBodyText((prev) => prev + sig)
      setBaseBody((prev) => prev + sig)
    }
  }

  // The initial form is the baseline: an untouched compose window (e.g. a
  // reply nobody typed into) is never saved.
  const [initialSnapshot, setInitialSnapshot] = useState(() => snapshot(initialForm))

  // No (or an unknown) account requested: default to the first one once the
  // accounts are known, without counting that as an edit.
  const defaultAccountId = pickAccount(accountId, accounts)
  if (defaultAccountId !== accountId) {
    setAccountId(defaultAccountId)
    setInitialSnapshot(snapshot({ ...initialForm, accountId: defaultAccountId }))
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
      }
      const prev = draftRef.current
      let res: DraftResponse | null = null
      if (prev && prev.accountId === form.accountId) {
        try {
          res = await updateDraft(prev.mailboxId, prev.uid, req, prev.uidValidity)
        } catch (err) {
          // The Drafts folder was reset, so the old uid is gone: save anew.
          if (!handleStale(err, prev.mailboxId)) throw err
        }
      }
      if (!res) {
        res = await createDraft(req)
        // From was switched: drop the copy left in the previous account.
        if (prev && prev.accountId !== form.accountId) {
          await deleteDraft(prev.mailboxId, prev.uid, prev.uidValidity).catch(() => {})
        }
      }
      draftRef.current = {
        mailboxId: res.mailbox_id,
        uid: res.uid,
        uidValidity: res.uid_validity,
        accountId: form.accountId,
      }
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
  }, [compose.replyTo, initialSnapshot, handleStale, queryClient])

  // Auto-save draft every 30 seconds
  useEffect(() => {
    const interval = setInterval(() => {
      if (doneRef.current) return
      saveDraft().then(
        (saved) => {
          if (!saved || doneRef.current) return
          setDraftStatus('Draft saved')
          setTimeout(() => setDraftStatus(null), 2000)
        },
        () => {
          // silently ignore draft save failures; the next tick retries
        },
      )
    }, DRAFT_INTERVAL_MS)
    return () => clearInterval(interval)
  }, [saveDraft])

  /** Stop autosaving and wait for any save that is still in flight. */
  async function finishSaving() {
    doneRef.current = true
    await savingRef.current
  }

  const sendMutation = useMutation({
    mutationFn: (req: SendRequest) => sendMessage(req),
    onSuccess: (res, req) => {
      addToast('Message queued', 'm-mail will send it from the outbox.')
      void watchOutbox(res.outbox_id, addToast)
      if (req.draft_mailbox_id) {
        queryClient.invalidateQueries({ queryKey: ['messages', req.draft_mailbox_id] })
      }
      closeCompose()
    },
    onError: (err: Error) => {
      doneRef.current = false
      sendingRef.current = false
      setSending(false)
      setError(err.message)
    },
  })

  async function handleSend() {
    if (sendingRef.current) return
    sendingRef.current = true
    setSending(true)
    setError(null)
    const toList = splitAddrs(to)
    const ccList = splitAddrs(cc)
    const bccList = splitAddrs(bcc)

    if (!toList.length || !subject) {
      setError('To and Subject are required')
      sendingRef.current = false
      setSending(false)
      return
    }

    // Wait for an in-flight autosave so the draft we hand to the server for
    // deletion is the latest one (and no save lands after sending).
    await finishSaving()

    // A draft saved under another From account isn't the server's to delete
    // with this send; remove it here.
    const draft = draftRef.current
    if (draft && draft.accountId !== accountId) {
      draftRef.current = null
      deleteDraft(draft.mailboxId, draft.uid, draft.uidValidity).catch(() => {})
    }

    sendMutation.mutate({
      account_id: accountId,
      to: toList,
      cc: ccList.length ? ccList : undefined,
      bcc: bccList.length ? bccList : undefined,
      subject,
      body_text: bodyText,
      in_reply_to: compose.replyTo?.inReplyTo || undefined,
      references: compose.replyTo?.references || undefined,
      // Include the auto-saved (or pre-existing) draft so the server can delete it
      draft_mailbox_id: draftRef.current?.mailboxId,
      draft_uid: draftRef.current?.uid,
      draft_uid_validity: draftRef.current?.uidValidity,
    })
  }

  function hasContent(): boolean {
    return [to, cc, bcc, subject, bodyText].some((value) => value.trim() !== '')
  }

  async function handleDiscard() {
    if (hasContent() && !confirm('Discard this draft?')) {
      return
    }
    setClosing(true)
    await finishSaving()
    // Delete the auto-saved draft if one was created
    const draft = draftRef.current
    if (draft) {
      draftRef.current = null
      deleteDraft(draft.mailboxId, draft.uid, draft.uidValidity).then(
        () => queryClient.invalidateQueries({ queryKey: ['messages', draft.mailboxId] }),
        () => {},
      )
    }
    closeCompose()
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
      setError(`Failed to save draft: ${err instanceof Error ? err.message : String(err)}`)
      return
    }
    closeCompose()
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
        bottom: 0,
        right: 'var(--space-6)',
        width: 520,
        background: 'var(--color-background)',
        border: '1px solid var(--gray-5)',
        borderRadius: 'var(--radius-3) var(--radius-3) 0 0',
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
          borderRadius: 'var(--radius-3) var(--radius-3) 0 0',
          cursor: 'default',
        }}
      >
        <Heading id={titleId} size="2" style={{ color: 'white' }}>
          {TITLES[compose.mode ?? 'new']}
        </Heading>
        <IconButton
          variant="ghost"
          size="1"
          onClick={handleClose}
          disabled={busy}
          title="Save draft and close"
          aria-label="Save draft and close"
          style={{ color: 'white' }}
        >
          ✕
        </IconButton>
      </Flex>

      <Flex direction="column" gap="0" px="3" py="2" style={{ flex: 1 }}>
        {/* From account selector */}
        <Flex align="center" gap="2" py="1" style={{ borderBottom: '1px solid var(--gray-4)' }}>
          <Text size="2" color="gray" style={{ minWidth: 44 }}>From</Text>
          <Select.Root value={accountId} onValueChange={setAccountId} size="1">
            <Select.Trigger variant="ghost" aria-label="From account" />
            <Select.Content>
              {accounts?.map((a) => (
                <Select.Item key={a.id} value={a.id}>
                  {a.display_name || a.username}
                </Select.Item>
              ))}
            </Select.Content>
          </Select.Root>
        </Flex>

        <Flex align="center" gap="2" py="1" style={{ borderBottom: '1px solid var(--gray-4)' }}>
          <Text size="2" color="gray" style={{ minWidth: 44 }}>To</Text>
          <TextField.Root
            variant="soft"
            size="1"
            ref={toInputRef}
            aria-label="To"
            placeholder="recipient@example.com"
            value={to}
            onChange={(e) => setTo(e.target.value)}
            style={{ flex: 1, border: 'none', background: 'transparent' }}
          />
        </Flex>

        <Flex align="center" gap="2" py="1" style={{ borderBottom: '1px solid var(--gray-4)' }}>
          <Text size="2" color="gray" style={{ minWidth: 44 }}>CC</Text>
          <TextField.Root
            variant="soft"
            size="1"
            placeholder=""
            aria-label="CC"
            value={cc}
            onChange={(e) => setCc(e.target.value)}
            style={{ flex: 1, border: 'none', background: 'transparent' }}
          />
        </Flex>

        <Flex align="center" gap="2" py="1" style={{ borderBottom: '1px solid var(--gray-4)' }}>
          <Text size="2" color="gray" style={{ minWidth: 44 }}>BCC</Text>
          <TextField.Root
            variant="soft"
            size="1"
            placeholder=""
            aria-label="BCC"
            value={bcc}
            onChange={(e) => setBcc(e.target.value)}
            style={{ flex: 1, border: 'none', background: 'transparent' }}
          />
        </Flex>

        <Flex align="center" gap="2" py="1" style={{ borderBottom: '1px solid var(--gray-4)' }}>
          <Text size="2" color="gray" style={{ minWidth: 44 }}>Subject</Text>
          <TextField.Root
            variant="soft"
            size="1"
            placeholder=""
            aria-label="Subject"
            value={subject}
            onChange={(e) => setSubject(e.target.value)}
            style={{ flex: 1, border: 'none', background: 'transparent' }}
          />
        </Flex>

        <TextArea
          ref={bodyRef}
          aria-label="Message body"
          placeholder="Write your message..."
          value={bodyText}
          onChange={(e) => setBodyText(e.target.value)}
          style={{ flex: 1, minHeight: 200, border: 'none', resize: 'none', padding: 'var(--space-2) 0' }}
          variant="soft"
        />

        {error && <Text size="1" color="red">{error}</Text>}
        {draftStatus && !error && <Text size="1" color="gray">{draftStatus}</Text>}

        <Flex justify="between" align="center" pt="2" style={{ borderTop: '1px solid var(--gray-4)' }}>
          <Button
            size="2"
            onClick={handleSend}
            loading={sending}
            disabled={closing}
          >
            Send
          </Button>
          <IconButton variant="ghost" color="red" size="2" onClick={handleDiscard} disabled={busy} title="Discard draft" aria-label="Discard draft">
            🗑
          </IconButton>
        </Flex>
      </Flex>
    </Box>
  )
}
