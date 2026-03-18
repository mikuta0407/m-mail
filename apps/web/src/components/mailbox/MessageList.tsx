import { useQuery } from '@tanstack/react-query'
import { Flex, Box, Text, Badge, Spinner } from '@radix-ui/themes'
import { listMessages } from '../../api/messages'
import type { MessageHeader } from '../../api/types'

interface Props {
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
  if (isToday) {
    return d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
  }
  return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' })
}

function MessageRow({
  msg,
  selected,
  onClick,
}: {
  msg: MessageHeader
  selected: boolean
  onClick: () => void
}) {
  const fromName =
    msg.from?.[0]?.name || msg.from?.[0]?.address || '(no sender)'

  return (
    <Flex
      direction="column"
      gap="1"
      px="3"
      py="2"
      onClick={onClick}
      style={{
        cursor: 'pointer',
        borderBottom: '1px solid var(--gray-4)',
        background: selected ? 'var(--accent-2)' : msg.seen ? 'transparent' : 'var(--blue-1)',
        borderLeft: selected ? '3px solid var(--accent-9)' : '3px solid transparent',
      }}
    >
      <Flex justify="between" align="center">
        <Text
          size="2"
          weight={msg.seen ? 'regular' : 'bold'}
          style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', maxWidth: 180 }}
        >
          {fromName}
        </Text>
        <Text size="1" color="gray">{formatDate(msg.date)}</Text>
      </Flex>
      <Text
        size="2"
        weight={msg.seen ? 'regular' : 'medium'}
        color={msg.seen ? 'gray' : undefined}
        style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}
      >
        {msg.subject || '(no subject)'}
      </Text>
    </Flex>
  )
}

export default function MessageList({ mailboxId, selectedUid, onSelect, page, onPageChange }: Props) {
  const { data, isLoading, isError } = useQuery({
    queryKey: ['messages', mailboxId, page],
    queryFn: () => listMessages(mailboxId, { page }),
    placeholderData: (prev) => prev,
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
      <Flex
        align="center"
        justify="between"
        px="3"
        py="2"
        style={{ borderBottom: '1px solid var(--gray-4)', flexShrink: 0 }}
      >
        <Text size="1" color="gray">{total} messages</Text>
        {totalPages > 1 && (
          <Flex gap="2" align="center">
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
          </Flex>
        )}
      </Flex>

      <Box style={{ flex: 1, overflowY: 'auto' }}>
        {messages.length === 0 ? (
          <Flex align="center" justify="center" style={{ height: '100%' }}>
            <Text color="gray">No messages</Text>
          </Flex>
        ) : (
          messages.map((msg) => (
            <MessageRow
              key={msg.uid}
              msg={msg}
              selected={msg.uid === selectedUid}
              onClick={() => onSelect(msg.uid)}
            />
          ))
        )}
      </Box>
    </Flex>
  )
}
