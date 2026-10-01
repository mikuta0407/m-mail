import { useState, useEffect, useRef, useCallback } from 'react'
import { useMutation, useQuery } from '@tanstack/react-query'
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
import type { DraftRequest, SendRequest } from '../../api/types'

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

export default function ComposeModal() {
  const { compose, closeCompose, addToast } = useApp()

  const initialBody = compose.replyTo?.quoteText ?? ''
  const [accountId, setAccountId] = useState(compose.accountId)
  const [to, setTo] = useState(compose.replyTo?.to.join(', ') ?? '')
  const [cc, setCc] = useState(compose.replyTo?.cc?.join(', ') ?? '')
  const [bcc, setBcc] = useState('')
  const [subject, setSubject] = useState(compose.replyTo?.subject ?? '')
  const [bodyText, setBodyText] = useState(initialBody)
  // Body as initially populated (quote / signature). An unchanged new message
  // whose body is still just this is considered empty and not auto-saved.
  const [baseBody, setBaseBody] = useState(initialBody)
  const [error, setError] = useState<string | null>(null)
  const [draftStatus, setDraftStatus] = useState<string | null>(null)
  const [closing, setClosing] = useState(false)

  // Draft ref: tracks the most recent auto-saved draft (mailboxId + uid).
  // Initialized from compose state when editing an existing draft.
  const draftRef = useRef<{ mailboxId: string; uid: number } | null>(
    compose.draftMailboxId && compose.draftUid != null
      ? { mailboxId: compose.draftMailboxId, uid: compose.draftUid }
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
  const [initialSnapshot] = useState(() =>
    snapshot({ accountId, to, cc, bcc, subject, bodyText: initialBody })
  )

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
      const res = draftRef.current
        ? await updateDraft(draftRef.current.mailboxId, draftRef.current.uid, req)
        : await createDraft(req)
      draftRef.current = { mailboxId: res.mailbox_id, uid: res.uid }
      lastSavedRef.current = snap
      return true
    }
    const p = (savingRef.current ?? Promise.resolve()).then(run)
    savingRef.current = p.catch(() => {})
    return p
  }, [compose.replyTo, initialSnapshot])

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
    onSuccess: (res) => {
      addToast('Message queued', 'm-mail will send it from the outbox.')
      void watchOutbox(res.outbox_id, addToast)
      closeCompose()
    },
    onError: (err: Error) => {
      doneRef.current = false
      setError(err.message)
    },
  })

  async function handleSend() {
    setError(null)
    const toList = splitAddrs(to)
    const ccList = splitAddrs(cc)
    const bccList = splitAddrs(bcc)

    if (!toList.length || !subject) {
      setError('To and Subject are required')
      return
    }

    // Wait for an in-flight autosave so the draft we hand to the server for
    // deletion is the latest one (and no save lands after sending).
    await finishSaving()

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
    if (draftRef.current) {
      deleteDraft(draftRef.current.mailboxId, draftRef.current.uid).catch(() => {})
      draftRef.current = null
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

  return (
    <Box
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
        <Heading size="2" style={{ color: 'white' }}>
          {TITLES[compose.mode ?? 'new']}
        </Heading>
        <IconButton
          variant="ghost"
          size="1"
          onClick={handleClose}
          disabled={closing}
          title="Save draft and close"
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
            <Select.Trigger variant="ghost" />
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
            value={subject}
            onChange={(e) => setSubject(e.target.value)}
            style={{ flex: 1, border: 'none', background: 'transparent' }}
          />
        </Flex>

        <TextArea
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
            loading={sendMutation.isPending}
            disabled={closing}
          >
            Send
          </Button>
          <IconButton variant="ghost" color="red" size="2" onClick={handleDiscard} disabled={closing} title="Discard draft">
            🗑
          </IconButton>
        </Flex>
      </Flex>
    </Box>
  )
}
