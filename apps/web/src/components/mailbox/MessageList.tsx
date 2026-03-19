import { useState, useCallback, useRef, useEffect } from 'react'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { Flex, Box, Text, Badge, Spinner, IconButton, ContextMenu } from '@radix-ui/themes'
import { useDraggable } from '@dnd-kit/core'
import { listMessages, updateFlags, moveMessage, syncMailbox, rawURL, getMessage } from '../../api/messages'
import { listMailboxes } from '../../api/mailboxes'
import { useApp } from '../../store/AppContext'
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
  const now = new Date()
  const isToday =
    d.getFullYear() === now.getFullYear() &&
    d.getMonth() === now.getMonth() &&
    d.getDate() === now.getDate()
  const timeStr = d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
  if (isToday) return timeStr
  return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' }) + ' ' + timeStr
}

function isSentMailbox(mailboxes: Mailbox[], mailboxId: string): boolean {
  const mb = mailboxes.find((m) => m.id === mailboxId)
  if (!mb) return false
  const nameLower = mb.name.split('/').pop()?.toLowerCase() ?? ''
  if (nameLower === 'sent' || nameLower === 'sent items') return true
  return mb.attributes?.some((a) => a.toLowerCase() === '\\sent') ?? false
}

function sortMessages(msgs: MessageHeader[], field: SortField, dir: SortDir): MessageHeader[] {
  const sorted = [...msgs].sort((a, b) => {
    let cmp = 0
    if (field === 'date') {
      cmp = new Date(a.date).getTime() - new Date(b.date).getTime()
    } else if (field === 'subject') {
      cmp = (a.subject || '').localeCompare(b.subject || '')
    } else if (field === 'from') {
      const aFrom = a.from?.[0]?.name || a.from?.[0]?.address || ''
      const bFrom = b.from?.[0]?.name || b.from?.[0]?.address || ''
      cmp = aFrom.localeCompare(bFrom)
    }
    return dir === 'asc' ? cmp : -cmp
  })
  return sorted
}

function loadPref<T>(key: string, defaultVal: T, valid: T[]): T {
  const saved = localStorage.getItem(key) as T
  return valid.includes(saved) ? saved : defaultVal
}

function DraggableMessageRow({
  msg,
  mailboxId,
  otherMailboxes,
  isSent,
  selected,
  checked,
  viewMode,
  onClick,
  onCheck,
}: {
  msg: MessageHeader
  mailboxId: string
  otherMailboxes: Mailbox[]
  isSent: boolean
  selected: boolean
  checked: boolean
  viewMode: ListViewMode
  onClick: () => void
  onCheck: (e: React.MouseEvent) => void
}) {
  const queryClient = useQueryClient()
  const { openCompose } = useApp()
  const [hovered, setHovered] = useState(false)

  const { attributes, listeners, setNodeRef, isDragging } = useDraggable({
    id: `msg-${msg.uid}`,
    data: { type: 'message', uid: msg.uid, mailboxId },
  })

  const fromName = msg.from?.[0]?.name || msg.from?.[0]?.address || '(no sender)'

  const flagMutation = useMutation({
    mutationFn: ({ add, remove }: { add?: string[]; remove?: string[] }) =>
      updateFlags(mailboxId, msg.uid, { add, remove }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['messages', mailboxId] })
      queryClient.invalidateQueries({ queryKey: ['message', mailboxId, msg.uid] })
    },
  })

  const moveMutation = useMutation({
    mutationFn: (targetMailboxId: string) => moveMessage(mailboxId, msg.uid, targetMailboxId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['messages', mailboxId] })
      queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
    },
  })

  const isSeen = msg.seen
  const isFlagged = msg.flags?.includes('\\Flagged')
  const safeSubject = (msg.subject || 'message').replace(/[/\\:*?"<>|]/g, '_')

  async function handleEditAsNew() {
    try {
      const detail = await getMessage(mailboxId, msg.uid)
      openCompose({
        accountId: '',
        replyTo: {
          messageId: '',
          inReplyTo: '',
          references: '',
          subject: detail.subject || '',
          to: detail.to?.map((a) => a.address) ?? [],
          cc: detail.cc?.map((a) => a.address),
          quoteText: detail.text_body || '',
        },
      })
    } catch {
      // silently ignore
    }
  }

  const rowBg = selected ? 'var(--accent-2)' : isSeen ? 'transparent' : 'var(--blue-1)'
  const rowBorderLeft = selected ? '3px solid var(--accent-9)' : '3px solid transparent'

  const checkboxEl = (
    <input
      type="checkbox"
      checked={checked}
      onChange={() => {}}
      onClick={(e) => { e.stopPropagation(); onCheck(e) }}
      style={{
        opacity: checked || hovered ? 1 : 0,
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
            onMouseEnter={() => setHovered(true)}
            onMouseLeave={() => setHovered(false)}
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
            onMouseEnter={() => setHovered(true)}
            onMouseLeave={() => setHovered(false)}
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
        <ContextMenu.Item onClick={() => flagMutation.mutate(isSeen ? { add: ['\\Seen'] } : { remove: ['\\Seen'] })}>
          {isSeen ? 'Mark as Unread' : 'Mark as Read'}
        </ContextMenu.Item>
        <ContextMenu.Item onClick={() => flagMutation.mutate(isFlagged ? { remove: ['\\Flagged'] } : { add: ['\\Flagged'] })}>
          {isFlagged ? 'Unflag' : 'Flag'}
        </ContextMenu.Item>
        <ContextMenu.Separator />
        <ContextMenu.Item onClick={() => flagMutation.mutate({ add: ['\\Deleted'] })}>
          Delete
        </ContextMenu.Item>
        <ContextMenu.Separator />

        {/* Move to folder submenu */}
        {otherMailboxes.length > 0 && (
          <ContextMenu.Sub>
            <ContextMenu.SubTrigger>Move to folder</ContextMenu.SubTrigger>
            <ContextMenu.SubContent>
              {otherMailboxes.map((mb) => (
                <ContextMenu.Item key={mb.id} onClick={() => moveMutation.mutate(mb.id)}>
                  {mb.name}
                </ContextMenu.Item>
              ))}
            </ContextMenu.SubContent>
          </ContextMenu.Sub>
        )}

        <ContextMenu.Separator />
        <ContextMenu.Item asChild>
          <a href={rawURL(mailboxId, msg.uid)} download={`${safeSubject}.eml`} style={{ textDecoration: 'none', color: 'inherit' }}>
            Save as .eml
          </a>
        </ContextMenu.Item>
        <ContextMenu.Separator />

        {isSent ? (
          <ContextMenu.Item onClick={handleEditAsNew}>
            Edit as New Message
          </ContextMenu.Item>
        ) : (
          <ContextMenu.Item onClick={() => openCompose({ accountId: '' })}>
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
  const { checkedUids, toggleCheck, rangeCheck, clearChecked } = useApp()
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
      localStorage.setItem('msgSortDir', next)
    } else {
      setSortField(field)
      localStorage.setItem('msgSortField', field)
      const next: SortDir = field === 'date' ? 'desc' : 'asc'
      setSortDir(next)
      localStorage.setItem('msgSortDir', next)
    }
  }, [sortField, sortDir])

  const handleViewMode = useCallback((mode: ListViewMode) => {
    setViewMode(mode)
    localStorage.setItem('msgViewMode', mode)
  }, [])

  const messagesRef = useRef<MessageHeader[]>([])

  const { data, isLoading, isError } = useQuery({
    queryKey: ['messages', mailboxId, page, sortField, sortDir],
    queryFn: () => listMessages(mailboxId, { page, sort: sortField, dir: sortDir }),
    placeholderData: (prev) => prev,
    // Poll every 5 minutes so folders without IDLE also get fresh mail.
    // Disabled in background tabs to avoid unnecessary traffic.
    refetchInterval: 5 * 60 * 1000,
    refetchIntervalInBackground: false,
  })

  const { data: mailboxes = [] } = useQuery({
    queryKey: ['mailboxes', accountId],
    queryFn: () => listMailboxes(accountId),
    enabled: !!accountId,
  })

  const otherMailboxes = mailboxes.filter((m) => m.id !== mailboxId)
  const currentIsSent = isSentMailbox(mailboxes, mailboxId)

  const syncMutation = useMutation({
    mutationFn: () => syncMailbox(mailboxId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['messages', mailboxId] })
      queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
    },
  })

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
  messagesRef.current = messages
  const checkedSet = checkedUids.get(mailboxId) ?? new Set<number>()

  function handleCheck(uid: number, e: React.MouseEvent) {
    if (e.shiftKey && lastCheckedUid.current !== null) {
      const msgs = messagesRef.current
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
          {totalPages > 1 && (
            <>
              <Text size="1" color="gray" style={{ marginLeft: 4 }}>{page}/{totalPages}</Text>
              <Badge
                style={{ cursor: page > 1 ? 'pointer' : 'default' }}
                color={page > 1 ? 'blue' : 'gray'}
                onClick={() => page > 1 && onPageChange(page - 1)}
              >
                ‹
              </Badge>
              <Badge
                style={{ cursor: page < totalPages ? 'pointer' : 'default' }}
                color={page < totalPages ? 'blue' : 'gray'}
                onClick={() => page < totalPages && onPageChange(page + 1)}
              >
                ›
              </Badge>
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

      <Box style={{ flex: 1, overflowY: 'auto' }}>
        {messages.length === 0 ? (
          <Flex align="center" justify="center" style={{ height: '100%' }}>
            <Text color="gray">No messages</Text>
          </Flex>
        ) : (
          messages.map((msg) => (
            <DraggableMessageRow
              key={msg.uid}
              msg={msg}
              mailboxId={mailboxId}
              otherMailboxes={otherMailboxes}
              isSent={currentIsSent}
              selected={msg.uid === selectedUid}
              checked={checkedSet.has(msg.uid)}
              viewMode={viewMode}
              onClick={() => onSelect(msg.uid)}
              onCheck={(e) => handleCheck(msg.uid, e)}
            />
          ))
        )}
      </Box>
    </Flex>
  )
}
