import { useEffect, useMemo, useRef, useState } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import {
  Flex,
  Box,
  Text,
  Button,
  Heading,
  Spinner,
  IconButton,
  Badge,
  Dialog,
  DropdownMenu,
  ScrollArea,
} from '@radix-ui/themes'
import { getMessage, updateFlags, attachmentURL, inlineURL, rawURL, sourceURL } from '../../api/messages'
import {
  getIndexedMessage, indexedAttachmentURL, indexedInlineURL, indexedRawURL, locateIndexedMessage,
} from '../../api/search'
import type { IndexedLocation } from '../../api/search'
import { listAccounts } from '../../api/accounts'
import { listMailboxes } from '../../api/mailboxes'
import { APIError, handleUnauthorized, isAPIError } from '../../api/client'
import { useApp } from '../../store/AppContext'
import { MAILBOX_NOT_FOUND, useLeaveGoneMailbox, useMailboxErrorHandler, useOpenDraft } from '../../hooks/useMessageActions'
import { messageText } from '../../utils/htmlToText'
import RedirectDialog from './RedirectDialog'
import { editAsNewOptions, formatAddresses, forwardOptions, replyThreading } from '../../utils/forward'
import type { MessageLocation } from '../../utils/forward'
import { isDraftsMailbox } from '../../utils/drafts'
import { afterFlagsChanged, applyFlagsToIndexResults, cachedUidValidity } from '../../utils/messageCache'
import { useT, dateLocale } from '../../i18n'
import type { EmailAddress, MessageDetail, MessageSource } from '../../api/types'

// 413 for a message over the server's MAX_MESSAGE_SIZE_MB.
const MESSAGE_TOO_LARGE = 'MESSAGE_TOO_LARGE'

interface Props {
  /** With indexedId: the folder the index knows, '' if not on the server. */
  mailboxId: string
  uid: number
  accountId: string
  /**
   * Message-ID of a message to show from the search index instead of the
   * mail server (uid is then unused). What needs the server (flags, opening
   * the folder) is offered once the message was found there.
   */
  indexedId?: string
}

/** Normalize Re: prefix: collapse multiple Re:/RE:/re: into a single "Re: " */
function normalizeReSubject(subject: string): string {
  const stripped = subject.replace(/^(Re:\s*)+/i, '').trim()
  return `Re: ${stripped}`
}

/** Build quoted text for reply */
function buildQuote(dateStr: string, from: EmailAddress[], text: string): string {
  // Goes into the outgoing mail: not translated.
  const dateLabel = new Date(dateStr).toLocaleString()
  const fromLabel = formatAddresses(from)
  const quotedLines = text
    .split('\n')
    .map((line) => `> ${line}`)
    .join('\n')
  return `\n\n---\nOn ${dateLabel}, ${fromLabel} wrote:\n${quotedLines}`
}

const REMOTE_URL = /^(https?:)?\/\//i
// url(...) whose target is remote (http(s): or protocol-relative)
const REMOTE_CSS_URL = /url\(\s*(['"]?)\s*(https?:)?\/\/[^)]*\)/gi
// @import "https://..." (the url(...) form is covered by REMOTE_CSS_URL)
const REMOTE_CSS_IMPORT = /@import\s+(['"])\s*(https?:)?\/\/[^'"]*\1[^;]*;?/gi

/**
 * Prepare sanitized message HTML for the sandboxed iframe:
 *  - rewrite cid: references to the inline-attachment endpoint
 *  - when blocking remote content, drop remote image sources (incl. CSS
 *    url() in style attributes and <style> blocks, which the server keeps
 *    so that loading remote images can show them)
 *  - inject a Content-Security-Policy as the hard guarantee: anything the
 *    stripping misses is still not fetched. The server sanitizer removes all
 *    <meta> tags from the mail itself, so this policy can't be overridden.
 */
function prepareMessageHTML(
  html: string,
  opts: { blockRemote: boolean; inlineSrc: (cid: string) => string },
): { html: string; blockedRemote: boolean } {
  // DOMParser documents are inert: nothing is fetched while we edit.
  const doc = new DOMParser().parseFromString(html, 'text/html')
  // Whether blocking actually removed anything: the banner is only noise
  // for a mail with no remote content.
  let blockedRemote = false

  doc.querySelectorAll('img').forEach((img) => {
    const src = img.getAttribute('src') ?? ''
    if (src.toLowerCase().startsWith('cid:')) {
      const cid = normalizeCID(src)
      if (cid) img.setAttribute('src', opts.inlineSrc(cid))
    } else if (opts.blockRemote && REMOTE_URL.test(src)) {
      img.removeAttribute('src')
      blockedRemote = true
    }
  })

  if (opts.blockRemote) {
    doc.querySelectorAll('[srcset]').forEach((el) => {
      // Candidates are comma-separated "url descriptor" pairs.
      const remote = (el.getAttribute('srcset') ?? '')
        .split(',')
        .some((c) => REMOTE_URL.test(c.trim()))
      if (remote) blockedRemote = true
      el.removeAttribute('srcset')
    })
    doc.querySelectorAll('[background]').forEach((el) => {
      if (REMOTE_URL.test(el.getAttribute('background') ?? '')) {
        el.removeAttribute('background')
        blockedRemote = true
      }
    })
    doc.querySelectorAll('[style]').forEach((el) => {
      const style = el.getAttribute('style') ?? ''
      if (REMOTE_CSS_URL.test(style)) {
        el.setAttribute('style', style.replace(REMOTE_CSS_URL, 'none'))
        blockedRemote = true
      }
      REMOTE_CSS_URL.lastIndex = 0
    })
    // cid: and data: urls are left alone.
    doc.querySelectorAll('style').forEach((el) => {
      const css = el.textContent ?? ''
      const cleaned = css.replace(REMOTE_CSS_URL, 'none').replace(REMOTE_CSS_IMPORT, '')
      if (cleaned !== css) {
        el.textContent = cleaned
        blockedRemote = true
      }
    })
  }

  // 'self' covers the inline-attachment endpoint (srcdoc inherits our origin).
  const imgSrc = opts.blockRemote ? "'self' data:" : "'self' data: https: http:"
  const csp = doc.createElement('meta')
  csp.setAttribute('http-equiv', 'Content-Security-Policy')
  csp.setAttribute(
    'content',
    `default-src 'none'; img-src ${imgSrc}; style-src 'unsafe-inline'; font-src data:`,
  )
  doc.head.prepend(csp)

  // Links open in a new tab: the sandbox (allow-popups) permits that, while
  // navigating the iframe itself would be blocked.
  doc.querySelectorAll('base').forEach((el) => el.remove())
  const base = doc.createElement('base')
  base.setAttribute('target', '_blank')
  csp.after(base)

  return { html: '<!doctype html>' + doc.documentElement.outerHTML, blockedRemote }
}

/**
 * In-page links (href="#sec") of the message: the <base target="_blank">
 * would open them as the app in a new tab. Scroll within the iframe instead;
 * other links still open in a new tab. Needs allow-same-origin (set on the
 * iframe) to reach its document; the listener runs in our realm, so the
 * sandbox's missing allow-scripts doesn't block it.
 */
function handleFragmentLinks(frame: HTMLIFrameElement) {
  const doc = frame.contentDocument
  if (!doc) return
  doc.addEventListener('click', (e) => {
    const t = e.target as Element | null
    const link = typeof t?.closest === 'function' ? t.closest('a[href]') : null
    const href = link?.getAttribute('href') ?? ''
    if (!href.startsWith('#')) return
    e.preventDefault()
    let id = href.slice(1)
    try {
      id = decodeURIComponent(id)
    } catch {
      // Keep the raw fragment.
    }
    const target = id ? doc.getElementById(id) ?? doc.getElementsByName(id)[0] : null
    if (target) target.scrollIntoView()
    else if (!id || id.toLowerCase() === 'top') frame.contentWindow?.scrollTo(0, 0)
  })
}

function normalizeCID(value: string): string {
  let cid = value.replace(/^cid:/i, '').trim().replace(/^<|>$/g, '')
  try {
    cid = decodeURIComponent(cid)
  } catch {
    // Keep the original CID when it is not URL-encoded.
  }
  return cid
}

export default function MessageView({ mailboxId, uid, accountId, indexedId }: Props) {
  const t = useT()
  const { openCompose, user, blockRemoteImages, addToast } = useApp()
  const { reportError, handleStale } = useMailboxErrorHandler()
  const queryClient = useQueryClient()
  const [showSource, setShowSource] = useState(false)
  const [sourceText, setSourceText] = useState('')
  const [redirecting, setRedirecting] = useState(false)
  // Reset per message: MailboxPage keys this component by mailbox + uid.
  const [imagesAllowed, setImagesAllowed] = useState(false)

  const navigate = useNavigate()
  const { search } = useLocation()
  const openDraft = useOpenDraft()

  // UIDVALIDITY this message was opened under, pinned for every refetch: once
  // the mailbox was reset, the refetched list already carries the new value,
  // which would let the server serve whatever message now has this uid.
  // The list / search result this was opened from knows the UIDVALIDITY,
  // so a uid from a since-reset mailbox is refused instead of misread.
  const [initialUidValidity] = useState(() =>
    queryClient.getQueryData<MessageDetail>(['message', mailboxId, uid])?.uid_validity
      ?? cachedUidValidity(queryClient, mailboxId),
  )
  const openedUidValidityRef = useRef(initialUidValidity)
  const { data: msg, isLoading, isError, error, isFetching } = useQuery({
    queryKey: indexedId ? ['indexed-message', accountId, indexedId] : ['message', mailboxId, uid],
    queryFn: async () => {
      if (indexedId) return getIndexedMessage(accountId, indexedId)
      const detail = await getMessage(mailboxId, uid, openedUidValidityRef.current)
      openedUidValidityRef.current ??= detail.uid_validity
      return detail
    },
  })

  // Where the message is on the server. The index only knows the folder it
  // was in at the last sync, and no UID.
  const locationKey = ['indexed-location', accountId, indexedId, mailboxId]
  const { data: indexedLocation, isError: locateFailed } = useQuery({
    queryKey: locationKey,
    queryFn: () => locateIndexedMessage(accountId, indexedId!, mailboxId),
    enabled: !!indexedId && !!mailboxId,
  })
  const found = indexedLocation?.status === 'found' ? indexedLocation : undefined
  const openedUidValidity = msg?.uid_validity
  const location = useMemo<MessageLocation | undefined>(
    () => !indexedId
      ? { mailboxId, uid, uidValidity: openedUidValidity }
      : found && { mailboxId: found.mailbox_id, uid: found.uid, uidValidity: found.uid_validity },
    [indexedId, mailboxId, uid, openedUidValidity, found],
  )
  const flags = indexedId ? found?.flags : msg?.flags

  // The mailbox was reset: the uid in the URL means nothing any more.
  // The mailbox is gone from the server: go to the INBOX (unless the
  // refreshed folder list still has it: renamed on the server).
  const leaveGoneMailbox = useLeaveGoneMailbox()
  useEffect(() => {
    if (indexedId) return
    if (isAPIError(error, 'UIDVALIDITY_CHANGED')) {
      handleStale(error, mailboxId)
      navigate(`/mailbox/${accountId}/${mailboxId}${search}`, { replace: true })
    } else if (isAPIError(error, MAILBOX_NOT_FOUND)) {
      void leaveGoneMailbox(accountId, mailboxId)
    }
  }, [error, handleStale, leaveGoneMailbox, mailboxId, accountId, navigate, search, indexedId])

  const { data: accounts } = useQuery({
    queryKey: ['accounts'],
    queryFn: listAccounts,
  })

  const { data: mailboxes = [] } = useQuery({
    queryKey: ['mailboxes', accountId],
    queryFn: () => listMailboxes(accountId),
    enabled: !!accountId,
  })
  const isDraft = !!location && isDraftsMailbox(mailboxes, location.mailboxId)

  const blockRemote = blockRemoteImages && !imagesAllowed
  const htmlBody = msg?.html_body
  const msgUidValidity = msg?.uid_validity
  const { html: srcDoc, blockedRemote } = useMemo(
    () =>
      htmlBody
        ? prepareMessageHTML(htmlBody, {
            blockRemote,
            inlineSrc: (cid) => indexedId
              ? indexedInlineURL(accountId, indexedId, cid)
              : inlineURL(mailboxId, uid, cid, msgUidValidity),
          })
        : { html: '', blockedRemote: false },
    [htmlBody, blockRemote, mailboxId, uid, msgUidValidity, accountId, indexedId],
  )

  const { mutate: markRead } = useMutation({
    mutationFn: (at: MessageLocation) => updateFlags(at.mailboxId, at.uid, { add: ['\\Seen'] }, at.uidValidity),
    onSuccess: (res, at) => flagsChanged(at, res.flags),
    onError: (err, at) => { handleStale(err, at.mailboxId) },
  })

  function flagsChanged(at: MessageLocation, next: string[]) {
    afterFlagsChanged(queryClient, at.mailboxId, at.uid, next)
    if (!indexedId) return
    applyFlagsToIndexResults(queryClient, accountId, indexedId, next)
    queryClient.setQueryData<IndexedLocation>(locationKey, (old) =>
      old?.status === 'found' ? { ...old, flags: next } : old,
    )
  }

  // Mark read once per open (this component is keyed by mailbox + uid),
  // decided on the first settled load: a fresh cached copy, or else the
  // refetch (a stale cached copy may say seen while the message was marked
  // unread meanwhile). Marking it unread later - here, in the list or from
  // another client - is then left alone.
  const readDecidedRef = useRef(false)
  useEffect(() => {
    if (readDecidedRef.current || !msg || isFetching || !location) return
    readDecidedRef.current = true
    if (!flags?.includes('\\Seen')) markRead(location)
  }, [msg, isFetching, markRead, location, flags])

  if (isLoading) {
    return (
      <Flex align="center" justify="center" style={{ height: '100%' }}>
        <Spinner size="3" />
      </Flex>
    )
  }

  if (isError || !msg) {
    // Over the server's MAX_MESSAGE_SIZE_MB: say so (the server's message
    // names the limit). The .eml download / source view are bounded by the
    // same limit, so there is nothing else to offer here.
    const tooLarge = isAPIError(error, MESSAGE_TOO_LARGE) || (error instanceof APIError && error.status === 413)
    return (
      <Flex direction="column" align="center" justify="center" gap="2" px="4" style={{ height: '100%', textAlign: 'center' }}>
        <Text color="red">{tooLarge ? t('This message is too large to display') : t('Failed to load message')}</Text>
        {error instanceof APIError && (
          <Text size="2" color="gray">{error.message}</Text>
        )}
        {tooLarge && (
          <Text size="2" color="gray">
            {t('Downloading it as .eml is limited the same way; open it in a desktop mail client instead.')}
          </Text>
        )}
      </Flex>
    )
  }

  function handleReply() {
    if (!msg) return
    const fromAddr = msg.from?.[0]?.address ?? ''
    const replyToAddr = msg.reply_to?.[0]?.address ?? fromAddr
    void openCompose({
      accountId,
      mode: 'reply',
      original: location && { ...location, action: 'reply' },
      replyTo: {
        messageId: msg.message_id ?? '',
        ...replyThreading(msg),
        subject: normalizeReSubject(msg.subject || ''),
        to: [replyToAddr],
        quoteText: buildQuote(msg.date, msg.from, messageText(msg)),
      },
    })
  }

  // Where the server takes the message (attachments, resend) from.
  const source: MessageSource = indexedId
    ? { account_id: accountId, message_id: indexedId }
    : { mailbox_id: mailboxId, uid, uid_validity: msg.uid_validity }

  function handleForward() {
    if (!msg) return
    void openCompose(forwardOptions(msg, accountId, source, location))
  }

  function handleReplyAll() {
    if (!msg) return
    // Own addresses: the mail account's address and the login email.
    const self = new Set(
      [accounts?.find((a) => a.id === accountId)?.email_address, user?.email]
        .filter((a): a is string => !!a)
        .map((a) => a.toLowerCase()),
    )
    const notSelf = (a: string) => !!a && !self.has(a.toLowerCase())
    const dedupe = (list: string[]) => {
      const seen = new Set<string>()
      return list.filter((a) => {
        const key = a.toLowerCase()
        if (seen.has(key)) return false
        seen.add(key)
        return true
      })
    }

    const fromAddr = msg.from?.[0]?.address ?? ''
    const replyToAddr = msg.reply_to?.[0]?.address ?? fromAddr

    // To: original From (reply-to), plus original To minus self. Replying to
    // a message we sent ourselves keeps the original recipients only.
    let toList = dedupe([replyToAddr, ...(msg.to ?? []).map((a) => a.address)].filter(notSelf))
    if (toList.length === 0 && replyToAddr) toList = [replyToAddr]
    // Cc: original Cc minus self and anyone already in To
    const toKeys = new Set(toList.map((a) => a.toLowerCase()))
    const ccList = dedupe((msg.cc ?? []).map((a) => a.address).filter(notSelf))
      .filter((a) => !toKeys.has(a.toLowerCase()))

    void openCompose({
      accountId,
      mode: 'replyAll',
      original: location && { ...location, action: 'reply' },
      replyTo: {
        messageId: msg.message_id ?? '',
        ...replyThreading(msg),
        subject: normalizeReSubject(msg.subject || ''),
        to: toList,
        cc: ccList.length ? ccList : undefined,
        quoteText: buildQuote(msg.date, msg.from, messageText(msg)),
      },
    })
  }

  async function handleShowSource() {
    const url = indexedId
      ? indexedRawURL(accountId, indexedId, true)
      : sourceURL(mailboxId, uid, msg?.uid_validity)
    try {
      const res = await fetch(url)
      if (res.status === 401 && handleUnauthorized(url)) return
      if (!res.ok) {
        const body = await res.json().catch(() => null)
        throw new Error(body?.error || res.statusText || `HTTP ${res.status}`)
      }
      setSourceText(await res.text())
      setShowSource(true)
    } catch (err) {
      addToast(t('Failed to load source'), err instanceof Error ? err.message : String(err))
    }
  }

  const safeSubject = (msg.subject || 'message').replace(/[/\\:*?"<>|]/g, '_')

  const isFlagged = !!flags?.includes('\\Flagged')

  function toggleFlag() {
    if (!location) return
    const at = location
    updateFlags(at.mailboxId, at.uid, isFlagged ? { remove: ['\\Flagged'] } : { add: ['\\Flagged'] }, at.uidValidity).then(
      (res) => flagsChanged(at, res.flags),
      (err: unknown) => reportError(err, at.mailboxId, t('Failed to update flag')),
    )
  }

  return (
    <Flex direction="column" style={{ height: '100%', overflow: 'hidden' }}>
      {/* Header */}
      <Box px="4" py="3" style={{ borderBottom: '1px solid var(--gray-4)', flexShrink: 0 }}>
        {/* Subject on its own line: beside the actions it gets squeezed in a narrow pane. */}
        <Heading size="4" style={{ overflowWrap: 'anywhere' }}>
          {msg.subject || t('(no subject)')}
        </Heading>
        <Flex justify="end" mt="2">
          <Flex gap="2" align="center" wrap="wrap" justify="end">
            {location && (
              <IconButton variant="ghost" color={isFlagged ? 'amber' : 'gray'} onClick={toggleFlag} title={isFlagged ? t('Unflag') : t('Flag')}>
                ★
              </IconButton>
            )}
            {isDraft && location && (
              <Button size="2" onClick={() => void openDraft(accountId, location.mailboxId, location.uid, location.uidValidity)}>
                {t('Edit draft')}
              </Button>
            )}
            <Button size="2" variant="soft" onClick={handleReply}>{t('Reply')}</Button>
            <Button size="2" variant="soft" onClick={handleReplyAll}>{t('Reply All')}</Button>
            <DropdownMenu.Root>
              <DropdownMenu.Trigger>
                <Button size="2" variant="soft">{t('Forward')}<DropdownMenu.TriggerIcon /></Button>
              </DropdownMenu.Trigger>
              <DropdownMenu.Content>
                <DropdownMenu.Item onSelect={handleForward}>{t('Forward (Fwd:, quoted)')}</DropdownMenu.Item>
                <DropdownMenu.Item onSelect={() => setRedirecting(true)}>{t('Resend unchanged…')}</DropdownMenu.Item>
                <DropdownMenu.Item onSelect={() => void openCompose(editAsNewOptions(msg, accountId, source))}>
                  {t('Edit as New Message')}
                </DropdownMenu.Item>
              </DropdownMenu.Content>
            </DropdownMenu.Root>
            <a href={indexedId ? indexedRawURL(accountId, indexedId) : rawURL(mailboxId, uid, msg.uid_validity)} download={`${safeSubject}.eml`} style={{ textDecoration: 'none' }}>
              <Button size="2" variant="soft" color="gray" asChild>
                <span>⬇ eml</span>
              </Button>
            </a>
            <Button size="2" variant="soft" color="gray" onClick={handleShowSource}>
              {t('Source')}
            </Button>
          </Flex>
        </Flex>

        <Flex direction="column" gap="1" mt="2">
          <Flex gap="2">
            <Text size="2" color="gray" style={{ minWidth: 50 }}>{t('From:')}</Text>
            <Text size="2">{formatAddresses(msg.from)}</Text>
          </Flex>
          <Flex gap="2">
            <Text size="2" color="gray" style={{ minWidth: 50 }}>{t('To:')}</Text>
            <Text size="2">{formatAddresses(msg.to)}</Text>
          </Flex>
          {(msg.cc?.length ?? 0) > 0 && (
            <Flex gap="2">
              <Text size="2" color="gray" style={{ minWidth: 50 }}>CC:</Text>
              <Text size="2">{formatAddresses(msg.cc)}</Text>
            </Flex>
          )}
          <Flex gap="2">
            <Text size="2" color="gray" style={{ minWidth: 50 }}>{t('Date:')}</Text>
            <Text size="2">{new Date(msg.date).toLocaleString(dateLocale())}</Text>
          </Flex>
        </Flex>

        {(msg.attachments?.length ?? 0) > 0 && (
          <Flex gap="2" mt="2" wrap="wrap">
            {msg.attachments.map((att) => (
              <a
                key={att.part_id}
                href={indexedId
                  ? indexedAttachmentURL(accountId, indexedId, att.part_id)
                  : attachmentURL(mailboxId, uid, att.part_id, msg.uid_validity)}
                download={att.filename}
                style={{ textDecoration: 'none' }}
              >
                <Badge color="gray" variant="outline">
                  📎 {att.filename || t('attachment')} ({Math.round(att.size / 1024)}KB)
                </Badge>
              </a>
            ))}
          </Flex>
        )}
      </Box>

      {/* Copy from the search index: where the message is on the server */}
      {indexedId && (
        <Flex
          align="center"
          gap="3"
          px="4"
          py="2"
          role="status"
          style={{ flexShrink: 0, background: 'var(--gray-3)', borderBottom: '1px solid var(--gray-5)' }}
        >
          <Text size="2" color="gray" style={{ flex: 1 }}>
            {!mailboxId
              ? t('This message is in the local archive, not on the mail server.')
              : found
              ? t('Copy from the search index. To move or delete the message, open its folder.')
              : indexedLocation?.status === 'missing'
              ? t('This message is no longer on the mail server. Showing the copy from the search index.')
              : indexedLocation || locateFailed
              ? t('Could not check whether this message is still on the mail server. Showing the copy from the search index.')
              : t('Looking for this message on the mail server…')}
          </Text>
          {found && (
            <Button size="1" variant="soft" onClick={() => navigate(`/mailbox/${accountId}/${found.mailbox_id}/${found.uid}`)}>
              {t('Open in folder')}
            </Button>
          )}
        </Flex>
      )}

      {/* Image blocking banner */}
      {blockedRemote && (
        <Flex
          align="center"
          gap="3"
          px="4"
          py="2"
          style={{
            flexShrink: 0,
            background: 'var(--amber-3)',
            borderBottom: '1px solid var(--amber-6)',
          }}
        >
          <Text size="2" color="amber" style={{ flex: 1 }}>
            {t('Remote images are blocked.')}
          </Text>
          <Button size="1" variant="soft" color="amber" onClick={() => setImagesAllowed(true)}>
            {t('Load images')}
          </Button>
        </Flex>
      )}

      {/* Body */}
      <Box style={{ flex: 1, overflowY: 'auto', padding: 'var(--space-4)' }}>
        {htmlBody ? (
          <iframe
            srcDoc={srcDoc}
            style={{ width: '100%', border: 'none', minHeight: 400, height: '100%' }}
            // No allow-scripts: mail HTML must never run code. allow-popups
            // lets links (<base target="_blank">) open in a new tab, and
            // escape-sandbox so the opened page isn't crippled by our sandbox.
            sandbox="allow-same-origin allow-popups allow-popups-to-escape-sandbox"
            title={t('message body')}
            onLoad={(e) => handleFragmentLinks(e.currentTarget)}
          />
        ) : (
          <Box style={{ whiteSpace: 'pre-wrap', fontFamily: 'monospace', fontSize: 14 }}>
            {msg.text_body}
          </Box>
        )}
      </Box>

      {redirecting && (
        <RedirectDialog
          accountId={accountId}
          source={source}
          original={location}
          subject={msg.subject}
          onClose={() => setRedirecting(false)}
        />
      )}

      {/* Source dialog */}
      <Dialog.Root open={showSource} onOpenChange={setShowSource}>
        <Dialog.Content style={{ maxWidth: '90vw', width: 800 }}>
          <Dialog.Title>{t('Message Source')}</Dialog.Title>
          <ScrollArea style={{ height: '70vh' }}>
            <Box
              style={{
                fontFamily: 'monospace',
                fontSize: 12,
                whiteSpace: 'pre-wrap',
                wordBreak: 'break-all',
                padding: 'var(--space-3)',
                background: 'var(--gray-2)',
                borderRadius: 'var(--radius-2)',
              }}
            >
              {sourceText}
            </Box>
          </ScrollArea>
          <Flex justify="end" mt="3">
            <Dialog.Close>
              <Button variant="soft" color="gray">{t('Close')}</Button>
            </Dialog.Close>
          </Flex>
        </Dialog.Content>
      </Dialog.Root>
    </Flex>
  )
}
