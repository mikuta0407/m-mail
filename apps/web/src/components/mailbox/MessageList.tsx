import { useState, useCallback, useRef, useEffect } from 'react'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { Flex, Box, Text, Spinner, IconButton, ContextMenu, AlertDialog, Button } from '@radix-ui/themes'
import { useDraggable } from '@dnd-kit/core'
import { listMessages, updateFlags, syncMailbox, rawURL, getMessage } from '../../api/messages'
import { listMailboxes } from '../../api/mailboxes'
import { useApp } from '../../store/AppContext'
import { useDeleteMessages, useMailboxErrorHandler, useMoveMessages } from '../../hooks/useMessageActions'
import { messageText } from '../../utils/htmlToText'
import { draftComposeOptions } from '../../utils/drafts'
import { isDraftsMailbox, isSentMailbox, moveTargets } from '../../utils/mailbox'
import { afterFlagsChanged } from '../../utils/messageCache'
import { readStorage, writeStorage } from '../../utils/storage'
import type { MessageHeader, Mailbox } from '../../api/types'

type SortField = 'date' | 'subject' | 'from'
type SortDir = 'asc' | 'desc'
type ListViewMode = 'card' | 'compact'

interface Props {
  accountId: string
  mailboxId: string
  selectedUid: number | null
  onSelect: (uid: number) => void
  page: number
  onPageChange: (page: number) => void
}

function formatDate(dateStr: string): string {
  const d = new Date(dateStr)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

function loadPref<T>(key: string, defaultVal: T, valid: T[]): T {
  const saved = readStorage(key) as T
  return valid.includes(saved) ? saved : defaultVal
}

function DraggableMessageRow({
  msg,
  accountId,
  mailboxId,
  uidValidity,
  otherMailboxes,
  isSent,
  selected,
  checked,
  viewMode,
  onClick,
  onOpen,
  onCheck,
  onDelete,
  onMove,
}: {
  msg: MessageHeader
  accountId: string
  mailboxId: string
  uidValidity?: number
  otherMailboxes: Mailbox[]
  isSent: boolean
  selected: boolean
  checked: boolean
  viewMode: ListViewMode
  onClick: (e: React.MouseEvent) => void
  onOpen: () => void
  onCheck: (e: React.MouseEvent) => void
  onDelete: () => void
  onMove: (targetMailboxId: string) => void
}) {
  const queryClient = useQueryClient()
  const { openCompose } = useApp()
  const { reportError } = useMailboxErrorHandler()

  const { attributes, listeners, setNodeRef, isDragging } = useDraggable({
    id: `msg-${msg.uid}`,
    data: { type: 'message', uid: msg.uid, accountId, mailboxId, uidValidity },
  })

  const fromName = msg.from?.[0]?.name || msg.from?.[0]?.address || '(no sender)'

  const flagMutation = useMutation({
    mutationFn: ({ add, remove }: { add?: string[]; remove?: string[] }) =>
      updateFlags(mailboxId, msg.uid, { add, remove }, uidValidity),
    // Patch the cached flags (no body refetch) and refresh list + unread badges.
    onSuccess: (res) => afterFlagsChanged(queryClient, mailboxId, msg.uid, res.flags),
    onError: (err) => reportError(err, mailboxId, 'Failed to update flags'),
  })

  const isSeen = msg.seen
  const isFlagged = msg.flags?.includes('\\Flagged')
  const safeSubject = (msg.subject || 'message').replace(/[/\\:*?"<>|]/g, '_')

  async function handleEditAsNew() {
    try {
      const detail = await getMessage(mailboxId, msg.uid, uidValidity)
      await openCompose({
        accountId,
        mode: 'new',
        replyTo: {
          messageId: '',
          inReplyTo: '',
          references: '',
          subject: detail.subject || '',
          to: detail.to?.map((a) => a.address) ?? [],
          cc: detail.cc?.map((a) => a.address),
          quoteText: messageText(detail),
        },
      })
    } catch (err) {
      reportError(err, mailboxId, 'Failed to open message')
    }
  }

  function handleRowKeyDown(e: React.KeyboardEvent) {
    if (e.target !== e.currentTarget) return
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault()
      onOpen()
    }
  }

  const rowBg = selected ? 'var(--accent-2)' : isSeen ? 'transparent' : 'var(--blue-1)'
  const rowBorderLeft = selected ? '3px solid var(--accent-9)' : '3px solid transparent'

  const checkboxEl = (
    <input
      type="checkbox"
      className="msg-row-check"
      aria-label={`Select message from ${fromName}: ${msg.subject || '(no subject)'}`}
      checked={checked}
      onChange={() => {}}
      onClick={(e) => { e.stopPropagation(); onCheck(e) }}
      onKeyDown={(e) => e.stopPropagation()}
      style={{
        cursor: 'pointer',
        width: 14,
        height: 14,
        flexShrink: 0,
        accentColor: 'var(--accent-9)',
      }}
    />
  )

  return (
    <ContextMenu.Root>
      <ContextMenu.Trigger>
        {viewMode === 'compact' ? (
          /* ── compact: 1-line layout ── */
          <Flex
            ref={setNodeRef}
            {...attributes}
            {...listeners}
            role="option"
            aria-selected={selected}
            tabIndex={0}
            className="msg-row"
            onKeyDown={handleRowKeyDown}
            align="center"
            gap="2"
            px="2"
            style={{
              cursor: 'pointer',
              borderBottom: '1px solid var(--gray-4)',
              background: checked ? 'var(--accent-3)' : rowBg,
              borderLeft: rowBorderLeft,
              opacity: isDragging ? 0.4 : 1,
              height: 30,
              minHeight: 30,
            }}
            onClick={onClick}
          >
            {checkboxEl}
            <Text size="1" style={{ color: isFlagged ? 'var(--amber-9)' : 'var(--gray-6)', flexShrink: 0 }}>★</Text>
            <Text
              size="1"
              weight={isSeen ? 'regular' : 'bold'}
              style={{ width: 140, minWidth: 140, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', flexShrink: 0 }}
            >
              {fromName}
            </Text>
            <Text
              size="1"
              weight={isSeen ? 'regular' : 'medium'}
              style={{ flex: 1, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', color: isSeen ? 'var(--gray-11)' : undefined }}
            >
              {msg.subject || '(no subject)'}
            </Text>
            <Text size="1" color="gray" style={{ flexShrink: 0, minWidth: 50, textAlign: 'right' }}>
              {formatDate(msg.date)}
            </Text>
          </Flex>
        ) : (
          /* ── card: 2-line layout (default) ── */
          <Flex
            ref={setNodeRef}
            {...attributes}
            {...listeners}
            role="option"
            aria-selected={selected}
            tabIndex={0}
            className="msg-row"
            onKeyDown={handleRowKeyDown}
            align="center"
            gap="2"
            px="2"
            py="2"
            onClick={onClick}
            style={{
              cursor: 'pointer',
              borderBottom: '1px solid var(--gray-4)',
              background: checked ? 'var(--accent-3)' : rowBg,
              borderLeft: rowBorderLeft,
              opacity: isDragging ? 0.4 : 1,
            }}
          >
            {checkboxEl}
            <Flex direction="column" gap="1" style={{ flex: 1, minWidth: 0 }}>
              <Flex justify="between" align="center">
                <Text
                  size="2"
                  weight={isSeen ? 'regular' : 'bold'}
                  style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', maxWidth: 180 }}
                >
                  {fromName}
                </Text>
                <Text size="1" color="gray">{formatDate(msg.date)}</Text>
              </Flex>
              <Text
                size="2"
                weight={isSeen ? 'regular' : 'medium'}
                color={isSeen ? 'gray' : undefined}
                style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}
              >
                {msg.subject || '(no subject)'}
              </Text>
            </Flex>
          </Flex>
        )}
      </ContextMenu.Trigger>

      <ContextMenu.Content>
        <ContextMenu.Item onClick={() => flagMutation.mutate(isSeen ? { remove: ['\\Seen'] } : { add: ['\\Seen'] })}>
          {isSeen ? 'Mark as Unread' : 'Mark as Read'}
        </ContextMenu.Item>
        <ContextMenu.Item onClick={() => flagMutation.mutate(isFlagged ? { remove: ['\\Flagged'] } : { add: ['\\Flagged'] })}>
          {isFlagged ? 'Unflag' : 'Flag'}
        </ContextMenu.Item>
        <ContextMenu.Separator />
        <ContextMenu.Item color="red" onClick={onDelete}>
          Delete
        </ContextMenu.Item>
        <ContextMenu.Separator />

        {/* Move to folder submenu */}
        {otherMailboxes.length > 0 && (
          <ContextMenu.Sub>
            <ContextMenu.SubTrigger>Move to folder</ContextMenu.SubTrigger>
            <ContextMenu.SubContent>
              {otherMailboxes.map((mb) => (
                <ContextMenu.Item key={mb.id} onClick={() => onMove(mb.id)}>
                  {mb.name}
                </ContextMenu.Item>
              ))}
            </ContextMenu.SubContent>
          </ContextMenu.Sub>
        )}

        <ContextMenu.Separator />
        <ContextMenu.Item asChild>
          <a href={rawURL(mailboxId, msg.uid, uidValidity)} download={`${safeSubject}.eml`} style={{ textDecoration: 'none', color: 'inherit' }}>
            Save as .eml
          </a>
        </ContextMenu.Item>
        <ContextMenu.Separator />

        {isSent ? (
          <ContextMenu.Item onClick={handleEditAsNew}>
            Edit as New Message
          </ContextMenu.Item>
        ) : (
          <ContextMenu.Item onClick={() => void openCompose({ accountId })}>
            New Message
          </ContextMenu.Item>
        )}
      </ContextMenu.Content>
    </ContextMenu.Root>
  )
}

// ── Sort header button ─────────────────────────────────────────────────────

function SortButton({
  label, field, current, dir, onClick,
}: {
  label: string
  field: SortField
  current: SortField
  dir: SortDir
  onClick: (f: SortField) => void
}) {
  const active = field === current
  return (
    <button
      onClick={() => onClick(field)}
      style={{
        background: 'none',
        border: 'none',
        cursor: 'pointer',
        padding: '0 4px',
        fontSize: 11,
        color: active ? 'var(--accent-11)' : 'var(--gray-11)',
        fontWeight: active ? 600 : 400,
        display: 'flex',
        alignItems: 'center',
        gap: 2,
      }}
    >
      {label}
      {active && <span>{dir === 'asc' ? '↑' : '↓'}</span>}
    </button>
  )
}

// ── Main component ─────────────────────────────────────────────────────────

export default function MessageList({ accountId, mailboxId, selectedUid, onSelect, page, onPageChange }: Props) {
  const queryClient = useQueryClient()
  const { checkedUids, toggleCheck, rangeCheck, clearChecked, openCompose } = useApp()
  const { reportError } = useMailboxErrorHandler()
  const moveMessages = useMoveMessages()
  const { deleteMessages, pendingPermanent, confirmPermanent, cancelPermanent } = useDeleteMessages()
  const lastCheckedUid = useRef<number | null>(null)
  const prevMailboxIdRef = useRef(mailboxId)

  useEffect(() => {
    if (prevMailboxIdRef.current !== mailboxId) {
      clearChecked(prevMailboxIdRef.current)
      lastCheckedUid.current = null
      prevMailboxIdRef.current = mailboxId
    }
  }, [mailboxId, clearChecked])

  const [sortField, setSortField] = useState<SortField>(() =>
    loadPref<SortField>('msgSortField', 'date', ['date', 'subject', 'from'])
  )
  const [sortDir, setSortDir] = useState<SortDir>(() =>
    loadPref<SortDir>('msgSortDir', 'desc', ['asc', 'desc'])
  )
  const [viewMode, setViewMode] = useState<ListViewMode>(() =>
    loadPref<ListViewMode>('msgViewMode', 'card', ['card', 'compact'])
  )

  const handleSort = useCallback((field: SortField) => {
    if (field === sortField) {
      const next: SortDir = sortDir === 'asc' ? 'desc' : 'asc'
      setSortDir(next)
      writeStorage('msgSortDir', next)
    } else {
      setSortField(field)
      writeStorage('msgSortField', field)
      const next: SortDir = field === 'date' ? 'desc' : 'asc'
      setSortDir(next)
      writeStorage('msgSortDir', next)
    }
    // A new order starts at the first page.
    onPageChange(1)
  }, [sortField, sortDir, onPageChange])

  const handleViewMode = useCallback((mode: ListViewMode) => {
    setViewMode(mode)
    writeStorage('msgViewMode', mode)
  }, [])

  const { data, isLoading, isError, isPlaceholderData } = useQuery({
    queryKey: ['messages', mailboxId, page, sortField, sortDir],
    queryFn: () => listMessages(mailboxId, { page, sort: sortField, dir: sortDir }),
    // Keep showing the previous page/sort while the next one loads, but never
    // another mailbox's messages (queryKey[1] is the mailbox id).
    placeholderData: (prev, prevQuery) =>
      prevQuery?.queryKey[1] === mailboxId ? prev : undefined,
    // Poll every minute so folders without IDLE also get fresh mail.
    // Disabled in background tabs to avoid unnecessary traffic.
    refetchInterval: 60_000,
    refetchIntervalInBackground: false,
  })

  const { data: mailboxes = [] } = useQuery({
    queryKey: ['mailboxes', accountId],
    queryFn: () => listMailboxes(accountId),
    enabled: !!accountId,
  })

  // Same account only (cross-account moves are refused) and no \Noselect nodes.
  const otherMailboxes = moveTargets(mailboxes, mailboxId)
  const currentIsSent = isSentMailbox(mailboxes, mailboxId)
  const currentIsDrafts = isDraftsMailbox(mailboxes, mailboxId)

  const syncMutation = useMutation({
    mutationFn: () => syncMailbox(mailboxId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['messages', mailboxId] })
      queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
    },
  })

  // The list shrank (e.g. the last item of the last page was deleted):
  // move back to the last existing page.
  const lastPage = data ? Math.max(1, Math.ceil(data.total / (data.page_size || 50))) : 1
  useEffect(() => {
    if (data && !isPlaceholderData && page > lastPage) onPageChange(lastPage)
  }, [data, isPlaceholderData, page, lastPage, onPageChange])

  if (isLoading) {
    return (
      <Flex align="center" justify="center" style={{ height: '100%' }}>
        <Spinner size="3" />
      </Flex>
    )
  }

  if (isError) {
    return (
      <Flex align="center" justify="center" style={{ height: '100%' }}>
        <Text color="red">Failed to load messages</Text>
      </Flex>
    )
  }

  const messages = data?.messages ?? []
  const total = data?.total ?? 0
  const pageSize = data?.page_size ?? 50
  const totalPages = Math.ceil(total / pageSize)
  const checkedSet = checkedUids.get(mailboxId) ?? new Set<number>()
  const uidValidity = data?.uid_validity

  /** The messages an action on uid applies to: the checked set if uid is in it. */
  function actionUids(uid: number): number[] {
    return checkedSet.has(uid) ? Array.from(checkedSet) : [uid]
  }

  async function openDraft(uid: number) {
    try {
      const detail = await queryClient.fetchQuery({
        queryKey: ['message', mailboxId, uid],
        queryFn: () => getMessage(mailboxId, uid, uidValidity),
      })
      await openCompose(draftComposeOptions(detail, accountId, mailboxId))
    } catch (err) {
      reportError(err, mailboxId, 'Failed to open draft')
    }
  }

  // Drafts open in the compose window, so editing and sending replace them.
  function openMessage(uid: number) {
    if (currentIsDrafts) void openDraft(uid)
    else onSelect(uid)
  }

  function handleCheck(uid: number, e: React.MouseEvent) {
    if (e.shiftKey && lastCheckedUid.current !== null) {
      const msgs = messages
      const idx1 = msgs.findIndex((m) => m.uid === lastCheckedUid.current)
      const idx2 = msgs.findIndex((m) => m.uid === uid)
      if (idx1 !== -1 && idx2 !== -1) {
        const [lo, hi] = idx1 < idx2 ? [idx1, idx2] : [idx2, idx1]
        rangeCheck(mailboxId, msgs.slice(lo, hi + 1).map((m) => m.uid))
      }
    } else {
      toggleCheck(mailboxId, uid)
    }
    lastCheckedUid.current = uid
  }

  return (
    <Flex direction="column" style={{ height: '100%', overflow: 'hidden' }}>
      {/* ── Toolbar row ── */}
      <Flex
        align="center"
        justify="between"
        px="2"
        style={{ borderBottom: '1px solid var(--gray-4)', flexShrink: 0, height: 32 }}
      >
        {/* Sort buttons / selection count */}
        <Flex align="center" gap="1">
          {checkedSet.size > 0 ? (
            <>
              <Text size="1" color="blue" weight="medium">{checkedSet.size} selected</Text>
              <button
                onClick={() => clearChecked(mailboxId)}
                style={{ background: 'none', border: 'none', cursor: 'pointer', padding: '0 4px', fontSize: 11, color: 'var(--gray-10)' }}
              >
                ✕ Clear
              </button>
            </>
          ) : (
            <>
              <Text size="1" color="gray" style={{ marginRight: 2 }}>Sort:</Text>
              <SortButton label="Date"    field="date"    current={sortField} dir={sortDir} onClick={handleSort} />
              <SortButton label="From"    field="from"    current={sortField} dir={sortDir} onClick={handleSort} />
              <SortButton label="Subject" field="subject" current={sortField} dir={sortDir} onClick={handleSort} />
            </>
          )}
        </Flex>

        <Flex align="center" gap="1">
          {/* View mode toggle */}
          <IconButton
            variant={viewMode === 'card' ? 'solid' : 'ghost'}
            size="1"
            onClick={() => handleViewMode('card')}
            title="Card view"
          >
            ☰
          </IconButton>
          <IconButton
            variant={viewMode === 'compact' ? 'solid' : 'ghost'}
            size="1"
            onClick={() => handleViewMode('compact')}
            title="Compact view"
          >
            ≡
          </IconButton>

          {/* Pagination */}
          {/* Visible on any page past the first, so there is always a way back. */}
          {(totalPages > 1 || page > 1) && (
            <>
              <Text size="1" color="gray" style={{ marginLeft: 4 }}>{page}/{Math.max(totalPages, 1)}</Text>
              <IconButton
                variant="soft"
                size="1"
                disabled={page <= 1}
                onClick={() => onPageChange(page - 1)}
                aria-label="Previous page"
                title="Previous page"
              >
                ‹
              </IconButton>
              <IconButton
                variant="soft"
                size="1"
                disabled={page >= totalPages}
                onClick={() => onPageChange(page + 1)}
                aria-label="Next page"
                title="Next page"
              >
                ›
              </IconButton>
            </>
          )}

          <Text size="1" color="gray" style={{ marginLeft: 2 }}>{total}</Text>
          <IconButton
            variant="ghost"
            size="1"
            onClick={() => syncMutation.mutate()}
            title="Refresh"
            loading={syncMutation.isPending}
          >
            🔄
          </IconButton>
        </Flex>
      </Flex>

      <Box
        role="listbox"
        aria-label="Messages"
        aria-multiselectable
        style={{ flex: 1, overflowY: 'auto' }}
      >
        {messages.length === 0 ? (
          <Flex align="center" justify="center" style={{ height: '100%' }}>
            <Text color="gray">No messages</Text>
          </Flex>
        ) : (
          messages.map((msg) => (
            <DraggableMessageRow
              key={msg.uid}
              msg={msg}
              accountId={accountId}
              mailboxId={mailboxId}
              uidValidity={uidValidity}
              otherMailboxes={otherMailboxes}
              isSent={currentIsSent}
              selected={msg.uid === selectedUid}
              checked={checkedSet.has(msg.uid)}
              viewMode={viewMode}
              onClick={(e) => {
                if (e.shiftKey || e.metaKey || e.ctrlKey) {
                  handleCheck(msg.uid, e)
                } else {
                  openMessage(msg.uid)
                }
              }}
              onOpen={() => openMessage(msg.uid)}
              onCheck={(e) => handleCheck(msg.uid, e)}
              onDelete={() => void deleteMessages({ accountId, mailboxId, uids: actionUids(msg.uid), uidValidity })}
              onMove={(target) => void moveMessages({ accountId, mailboxId, uids: actionUids(msg.uid), uidValidity, targetMailboxId: target })}
            />
          ))
        )}
      </Box>

      <AlertDialog.Root open={!!pendingPermanent} onOpenChange={(open) => !open && cancelPermanent()}>
        <AlertDialog.Content maxWidth="420px">
          <AlertDialog.Title>Delete permanently?</AlertDialog.Title>
          <AlertDialog.Description size="2">
            {pendingPermanent?.uids.length === 1
              ? 'This message'
              : `These ${pendingPermanent?.uids.length ?? 0} messages`}{' '}
            can't be moved to Trash and will be deleted permanently. This cannot be undone.
          </AlertDialog.Description>
          <Flex gap="3" mt="4" justify="end">
            <AlertDialog.Cancel>
              <Button variant="soft" color="gray">Cancel</Button>
            </AlertDialog.Cancel>
            <AlertDialog.Action>
              <Button color="red" onClick={confirmPermanent}>Delete permanently</Button>
            </AlertDialog.Action>
          </Flex>
        </AlertDialog.Content>
      </AlertDialog.Root>
    </Flex>
  )
}
