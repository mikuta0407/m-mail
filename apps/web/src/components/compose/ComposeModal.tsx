import { useState, useEffect, useRef } from 'react'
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
import { useApp } from '../../store/AppContext'
import type { SendRequest } from '../../api/types'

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

export default function ComposeModal() {
  const { compose, closeCompose, addToast } = useApp()

  const [accountId, setAccountId] = useState(compose.accountId)
  const [to, setTo] = useState(compose.replyTo?.to.join(', ') ?? '')
  const [cc, setCc] = useState(compose.replyTo?.cc?.join(', ') ?? '')
  const [bcc, setBcc] = useState('')
  const [subject, setSubject] = useState(compose.replyTo?.subject ?? '')
  const [bodyText, setBodyText] = useState(compose.replyTo?.quoteText ?? '')
  const [error, setError] = useState<string | null>(null)
  const [draftStatus, setDraftStatus] = useState<string | null>(null)

  // Draft ref: tracks the most recent auto-saved draft (mailboxId + uid).
  // Initialized from compose state when editing an existing draft.
  const draftRef = useRef<{ mailboxId: string; uid: number } | null>(
    compose.draftMailboxId && compose.draftUid != null
      ? { mailboxId: compose.draftMailboxId, uid: compose.draftUid }
      : null
  )

  // Keep a ref to current form values to use inside interval (avoids stale closure)
  const formRef = useRef({ accountId, to, cc, subject, bodyText })
  useEffect(() => {
    formRef.current = { accountId, to, cc, subject, bodyText }
  })

  const { data: accounts } = useQuery({
    queryKey: ['accounts'],
    queryFn: listAccounts,
  })

  const { data: signatures } = useQuery({
    queryKey: ['signatures'],
    queryFn: listSignatures,
  })

  // Append default signature once when signatures are loaded (new message only)
  const sigAppended = useRef(false)
  useEffect(() => {
    if (sigAppended.current || compose.replyTo || !signatures) return
    const defaultSig = signatures.find((s) => s.is_default)
    if (defaultSig) {
      setBodyText((prev) => prev + `\n\n-- \n${defaultSig.body}`)
    }
    sigAppended.current = true
  }, [signatures]) // eslint-disable-line react-hooks/exhaustive-deps

  // Auto-save draft every 30 seconds
  useEffect(() => {
    async function saveDraft() {
      const { accountId, to, cc, subject, bodyText } = formRef.current
      const req = {
        account_id: accountId,
        to: to.split(',').map((s) => s.trim()).filter(Boolean),
        cc: cc.split(',').map((s) => s.trim()).filter(Boolean),
        subject,
        body_text: bodyText,
      }
      try {
        let res
        if (draftRef.current) {
          res = await updateDraft(draftRef.current.mailboxId, draftRef.current.uid, req)
        } else {
          res = await createDraft(req)
        }
        draftRef.current = { mailboxId: res.mailbox_id, uid: res.uid }
        setDraftStatus('Draft saved')
        setTimeout(() => setDraftStatus(null), 2000)
      } catch {
        // silently ignore draft save failures
      }
    }

    const interval = setInterval(saveDraft, DRAFT_INTERVAL_MS)
    return () => clearInterval(interval)
  }, []) // stable — reads from formRef and draftRef

  const sendMutation = useMutation({
    mutationFn: (req: SendRequest) => sendMessage(req),
    onSuccess: (res) => {
      addToast('Message queued', 'm-mail will send it from the outbox.')
      void watchOutbox(res.outbox_id, addToast)
      closeCompose()
    },
    onError: (err: Error) => {
      setError(err.message)
    },
  })

  function handleSend() {
    setError(null)
    const toList = to.split(',').map((s) => s.trim()).filter(Boolean)
    const ccList = cc.split(',').map((s) => s.trim()).filter(Boolean)
    const bccList = bcc.split(',').map((s) => s.trim()).filter(Boolean)

    if (!toList.length || !subject) {
      setError('To and Subject are required')
      return
    }

    sendMutation.mutate({
      account_id: accountId,
      to: toList,
      cc: ccList.length ? ccList : undefined,
      bcc: bccList.length ? bccList : undefined,
      subject,
      body_text: bodyText,
      in_reply_to: compose.replyTo?.inReplyTo,
      references: compose.replyTo?.references,
      // Include the auto-saved (or pre-existing) draft so the server can delete it
      draft_mailbox_id: draftRef.current?.mailboxId ?? compose.draftMailboxId,
      draft_uid: draftRef.current?.uid ?? compose.draftUid,
    })
  }

  function hasContent(): boolean {
    return [to, cc, bcc, subject, bodyText].some((value) => value.trim() !== '')
  }

  function handleClose() {
    if (hasContent() && !confirm('Close compose? Your draft will remain only if auto-save has completed.')) {
      return
    }
    closeCompose()
  }

  function handleDiscard() {
    if (hasContent() && !confirm('Discard this draft?')) {
      return
    }
    // Delete the auto-saved draft if one was created
    if (draftRef.current) {
      deleteDraft(draftRef.current.mailboxId, draftRef.current.uid).catch(() => {})
      draftRef.current = null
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
          {compose.replyTo
            ? compose.replyTo.cc !== undefined
              ? 'Reply All'
              : 'Reply'
            : 'New Message'}
        </Heading>
        <IconButton
          variant="ghost"
          size="1"
          onClick={handleClose}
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
          >
            Send
          </Button>
          <IconButton variant="ghost" color="red" size="2" onClick={handleDiscard} title="Discard draft">
            🗑
          </IconButton>
        </Flex>
      </Flex>
    </Box>
  )
}
