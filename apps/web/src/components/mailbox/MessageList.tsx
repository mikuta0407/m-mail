import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { Flex, Box, Text, Badge, Spinner, IconButton, ContextMenu } from '@radix-ui/themes'
import { useDraggable } from '@dnd-kit/core'
import { listMessages, updateFlags, moveMessage, syncMailbox, rawURL, getMessage } from '../../api/messages'
import { listMailboxes } from '../../api/mailboxes'
import { useApp } from '../../store/AppContext'
import type { MessageHeader, Mailbox } from '../../api/types'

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
  if (isToday) return d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
  return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' })
}

function isSentMailbox(mailboxes: Mailbox[], mailboxId: string): boolean {
  const mb = mailboxes.find((m) => m.id === mailboxId)
  if (!mb) return false
  const nameLower = mb.name.split('/').pop()?.toLowerCase() ?? ''
  if (nameLower === 'sent' || nameLower === 'sent items') return true
  return mb.attributes?.some((a) => a.toLowerCase() === '\\sent') ?? false
}

function DraggableMessageRow({
  msg,
  mailboxId,
  otherMailboxes,
  isSent,
  selected,
  onClick,
}: {
  msg: MessageHeader
  mailboxId: string
  otherMailboxes: Mailbox[]
  isSent: boolean
  selected: boolean
  onClick: () => void
}) {
  const queryClient = useQueryClient()
  const { openCompose } = useApp()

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

  return (
    <ContextMenu.Root>
      <ContextMenu.Trigger>
        <Flex
          ref={setNodeRef}
          {...attributes}
          {...listeners}
          direction="column"
          gap="1"
          px="3"
          py="2"
          onClick={onClick}
          style={{
            cursor: 'pointer',
            borderBottom: '1px solid var(--gray-4)',
            background: selected ? 'var(--accent-2)' : isSeen ? 'transparent' : 'var(--blue-1)',
            borderLeft: selected ? '3px solid var(--accent-9)' : '3px solid transparent',
            opacity: isDragging ? 0.4 : 1,
          }}
        >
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
          <ContextMenu.Item
            onClick={() => openCompose({ accountId: '' })}
          >
            New Message
          </ContextMenu.Item>
        )}
      </ContextMenu.Content>
    </ContextMenu.Root>
  )
}

export default function MessageList({ accountId, mailboxId, selectedUid, onSelect, page, onPageChange }: Props) {
  const queryClient = useQueryClient()

  const { data, isLoading, isError } = useQuery({
    queryKey: ['messages', mailboxId, page],
    queryFn: () => listMessages(mailboxId, { page }),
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

  return (
    <Flex direction="column" style={{ height: '100%', overflow: 'hidden' }}>
      {/* Header with page info and refresh */}
      <Flex
        align="center"
        justify="between"
        px="3"
        py="2"
        style={{ borderBottom: '1px solid var(--gray-4)', flexShrink: 0 }}
      >
        <Text size="1" color="gray">{total} messages</Text>
        <Flex gap="2" align="center">
          {totalPages > 1 && (
            <>
              <Text size="1" color="gray">Page {page} of {totalPages}</Text>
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
              onClick={() => onSelect(msg.uid)}
            />
          ))
        )}
      </Box>
    </Flex>
  )
}
