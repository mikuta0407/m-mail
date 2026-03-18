import { useState, useEffect, useRef } from 'react'
import { useParams } from 'react-router-dom'
import { Flex, Box, Text, IconButton } from '@radix-ui/themes'
import MessageList from '../components/mailbox/MessageList'
import MessageView from '../components/message/MessageView'
import { useApp } from '../store/AppContext'

export default function MailboxPage() {
  const { accountId = '', mailboxId = '' } = useParams()
  const { layoutMode } = useApp()

  // Per-mailbox selected UID: preserved when paging within same mailbox,
  // cleared only when switching to a different mailbox.
  const [selectedUids, setSelectedUids] = useState<Record<string, number | null>>({})
  const selectedUid = selectedUids[mailboxId] ?? null

  // Per-mailbox page: reset to 1 when switching to a different mailbox.
  const [pages, setPages] = useState<Record<string, number>>({})
  const page = pages[mailboxId] ?? 1

  // Track previous mailboxId to detect folder switches
  const prevMailboxId = useRef(mailboxId)
  useEffect(() => {
    if (prevMailboxId.current !== mailboxId) {
      // Reset page when switching folders (bug fix J-3)
      setPages((prev) => ({ ...prev, [mailboxId]: 1 }))
      prevMailboxId.current = mailboxId
    }
  }, [mailboxId])

  // two-pane-switch: show list or detail
  const [switchView, setSwitchView] = useState<'list' | 'detail'>('list')
  useEffect(() => {
    // Reset to list view when changing folders
    setSwitchView('list')
  }, [mailboxId])

  function handleSelect(uid: number) {
    setSelectedUids((prev) => ({ ...prev, [mailboxId]: uid }))
    if (layoutMode === 'two-pane-switch') setSwitchView('detail')
  }

  function handlePageChange(p: number) {
    // Bug fix J-2: do NOT clear selectedUid when paging (same mailbox)
    setPages((prev) => ({ ...prev, [mailboxId]: p }))
  }

  if (!mailboxId) {
    return (
      <Flex align="center" justify="center" style={{ height: '100%' }}>
        <Text color="gray">Select a mailbox</Text>
      </Flex>
    )
  }

  // ── three-pane (default) ──────────────────────────────────────────────────
  if (layoutMode === 'three-pane') {
    return (
      <Flex style={{ height: '100%', overflow: 'hidden' }}>
        <Box style={{ width: 300, minWidth: 300, borderRight: '1px solid var(--gray-4)', overflow: 'hidden', display: 'flex', flexDirection: 'column' }}>
          <MessageList
            accountId={accountId}
            mailboxId={mailboxId}
            selectedUid={selectedUid}
            onSelect={handleSelect}
            page={page}
            onPageChange={handlePageChange}
          />
        </Box>
        <Box style={{ flex: 1, overflow: 'hidden' }}>
          {selectedUid !== null ? (
            <MessageView key={`${mailboxId}-${selectedUid}`} mailboxId={mailboxId} uid={selectedUid} accountId={accountId} />
          ) : (
            <Flex align="center" justify="center" style={{ height: '100%' }}>
              <Text color="gray">Select a message</Text>
            </Flex>
          )}
        </Box>
      </Flex>
    )
  }

  // ── two-pane-switch ───────────────────────────────────────────────────────
  if (layoutMode === 'two-pane-switch') {
    return (
      <Box style={{ height: '100%', overflow: 'hidden' }}>
        {switchView === 'list' || selectedUid === null ? (
          <MessageList
            accountId={accountId}
            mailboxId={mailboxId}
            selectedUid={selectedUid}
            onSelect={handleSelect}
            page={page}
            onPageChange={handlePageChange}
          />
        ) : (
          <Flex direction="column" style={{ height: '100%', overflow: 'hidden' }}>
            {/* back button */}
            <Flex align="center" gap="2" px="3" style={{ height: 36, borderBottom: '1px solid var(--gray-4)', flexShrink: 0 }}>
              <IconButton
                variant="ghost"
                size="1"
                onClick={() => setSwitchView('list')}
                title="Back to list"
              >
                ←
              </IconButton>
              <Text size="2" color="gray">Back to list</Text>
            </Flex>
            <Box style={{ flex: 1, overflow: 'hidden' }}>
              <MessageView key={`${mailboxId}-${selectedUid}`} mailboxId={mailboxId} uid={selectedUid} accountId={accountId} />
            </Box>
          </Flex>
        )}
      </Box>
    )
  }

  // ── two-pane-split (top: list, bottom: detail) ────────────────────────────
  return (
    <Flex direction="column" style={{ height: '100%', overflow: 'hidden' }}>
      <Box style={{ height: '40%', minHeight: 120, borderBottom: '1px solid var(--gray-4)', overflow: 'hidden' }}>
        <MessageList
          accountId={accountId}
          mailboxId={mailboxId}
          selectedUid={selectedUid}
          onSelect={handleSelect}
          page={page}
          onPageChange={handlePageChange}
        />
      </Box>
      <Box style={{ flex: 1, overflow: 'hidden' }}>
        {selectedUid !== null ? (
          <MessageView key={`${mailboxId}-${selectedUid}`} mailboxId={mailboxId} uid={selectedUid} accountId={accountId} />
        ) : (
          <Flex align="center" justify="center" style={{ height: '100%' }}>
            <Text color="gray">Select a message</Text>
          </Flex>
        )}
      </Box>
    </Flex>
  )
}
