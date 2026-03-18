import { useState } from 'react'
import { useParams } from 'react-router-dom'
import { Flex, Box, Text } from '@radix-ui/themes'
import MessageList from '../components/mailbox/MessageList'
import MessageView from '../components/message/MessageView'

export default function MailboxPage() {
  const { accountId = '', mailboxId = '' } = useParams()
  const [selectedUid, setSelectedUid] = useState<number | null>(null)
  const [page, setPage] = useState(1)

  function handleMailboxSelect(uid: number) {
    setSelectedUid(uid)
  }

  if (!mailboxId) {
    return (
      <Flex align="center" justify="center" style={{ height: '100%' }}>
        <Text color="gray">Select a mailbox</Text>
      </Flex>
    )
  }

  return (
    <Flex style={{ height: '100%', overflow: 'hidden' }}>
      {/* Message list pane */}
      <Box
        style={{
          width: 300,
          minWidth: 300,
          borderRight: '1px solid var(--gray-4)',
          overflow: 'hidden',
          display: 'flex',
          flexDirection: 'column',
        }}
      >
        <MessageList
          mailboxId={mailboxId}
          selectedUid={selectedUid}
          onSelect={handleMailboxSelect}
          page={page}
          onPageChange={(p) => { setPage(p); setSelectedUid(null) }}
        />
      </Box>

      {/* Message detail pane */}
      <Box style={{ flex: 1, overflow: 'hidden' }}>
        {selectedUid !== null ? (
          <MessageView
            key={`${mailboxId}-${selectedUid}`}
            mailboxId={mailboxId}
            uid={selectedUid}
            accountId={accountId}
          />
        ) : (
          <Flex align="center" justify="center" style={{ height: '100%' }}>
            <Text color="gray">Select a message</Text>
          </Flex>
        )}
      </Box>
    </Flex>
  )
}
