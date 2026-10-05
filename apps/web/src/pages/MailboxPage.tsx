import { useState, useEffect, useRef, useCallback } from 'react'
import { useParams, useNavigate } from 'react-router-dom'
import { Flex, Box, Text, IconButton } from '@radix-ui/themes'
import MessageList from '../components/mailbox/MessageList'
import MessageView from '../components/message/MessageView'
import { useApp } from '../store/AppContext'
import { readStorage, writeStorage } from '../utils/storage'

function loadListWidth(): number {
  const saved = parseFloat(readStorage('threePane.listWidth') ?? '')
  return isNaN(saved) ? 25 : Math.min(50, Math.max(15, saved))
}

function loadSplitPercent(): number {
  const saved = parseFloat(readStorage('twoPaneSplit.listHeight') ?? '')
  return isNaN(saved) ? 40 : Math.min(80, Math.max(15, saved))
}

export default function MailboxPage() {
  const { accountId = '', mailboxId = '', uid: uidParam } = useParams()
  const navigate = useNavigate()
  const { layoutMode } = useApp()

  const selectedUid = uidParam ? parseInt(uidParam, 10) : null

  // Page of the current mailbox. Reset to 1 whenever the mailbox changes
  // (adjusted during render), so every folder visit - including returning to
  // a folder visited before - starts at the first page.
  const [page, setPage] = useState(1)
  const [pageMailboxId, setPageMailboxId] = useState(mailboxId)
  if (pageMailboxId !== mailboxId) {
    setPageMailboxId(mailboxId)
    setPage(1)
  }

  // three-pane: draggable vertical divider (percent of total width)
  const [listWidthPct, setListWidthPct] = useState(loadListWidth)
  const threePaneRef = useRef<HTMLDivElement>(null)
  const isDraggingVert = useRef(false)

  const onVertMouseMove = useCallback((e: MouseEvent) => {
    if (!isDraggingVert.current || !threePaneRef.current) return
    const rect = threePaneRef.current.getBoundingClientRect()
    const pct = ((e.clientX - rect.left) / rect.width) * 100
    const clamped = Math.min(50, Math.max(15, pct))
    setListWidthPct(clamped)
    writeStorage('threePane.listWidth', String(clamped))
  }, [])

  const onVertMouseUp = useCallback(() => {
    isDraggingVert.current = false
    document.body.style.cursor = ''
    document.body.style.userSelect = ''
  }, [])

  // two-pane-split: draggable divider position (percent of total height)
  const [splitPercent, setSplitPercent] = useState(loadSplitPercent)
  const splitContainerRef = useRef<HTMLDivElement>(null)
  const isDraggingSplit = useRef(false)

  const onSplitMouseMove = useCallback((e: MouseEvent) => {
    if (!isDraggingSplit.current || !splitContainerRef.current) return
    const rect = splitContainerRef.current.getBoundingClientRect()
    const pct = ((e.clientY - rect.top) / rect.height) * 100
    const clamped = Math.min(80, Math.max(15, pct))
    setSplitPercent(clamped)
    writeStorage('twoPaneSplit.listHeight', String(clamped))
  }, [])

  const onSplitMouseUp = useCallback(() => {
    isDraggingSplit.current = false
    document.body.style.cursor = ''
    document.body.style.userSelect = ''
  }, [])

  useEffect(() => {
    window.addEventListener('mousemove', onVertMouseMove)
    window.addEventListener('mouseup', onVertMouseUp)
    window.addEventListener('mousemove', onSplitMouseMove)
    window.addEventListener('mouseup', onSplitMouseUp)
    return () => {
      window.removeEventListener('mousemove', onVertMouseMove)
      window.removeEventListener('mouseup', onVertMouseUp)
      window.removeEventListener('mousemove', onSplitMouseMove)
      window.removeEventListener('mouseup', onSplitMouseUp)
    }
  }, [onVertMouseMove, onVertMouseUp, onSplitMouseMove, onSplitMouseUp])

  function handleSelect(uid: number) {
    navigate(`/mailbox/${accountId}/${mailboxId}/${uid}`)
  }

  function handleBack() {
    navigate(`/mailbox/${accountId}/${mailboxId}`)
  }

  const handlePageChange = useCallback((p: number) => setPage(p), [])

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
      <Flex ref={threePaneRef} style={{ height: '100%', overflow: 'hidden' }}>
        <Box style={{ width: `${listWidthPct}%`, minWidth: 180, overflow: 'hidden', display: 'flex', flexDirection: 'column', flexShrink: 0 }}>
          <MessageList
            accountId={accountId}
            mailboxId={mailboxId}
            selectedUid={selectedUid}
            onSelect={handleSelect}
            page={page}
            onPageChange={handlePageChange}
          />
        </Box>
        {/* Draggable vertical divider */}
        <Box
          onMouseDown={(e) => {
            e.preventDefault()
            isDraggingVert.current = true
            document.body.style.cursor = 'col-resize'
            document.body.style.userSelect = 'none'
          }}
          style={{
            width: 5,
            background: 'var(--gray-5)',
            cursor: 'col-resize',
            flexShrink: 0,
            transition: 'background 0.1s',
          }}
          onMouseEnter={(e) => { (e.target as HTMLElement).style.background = 'var(--accent-6)' }}
          onMouseLeave={(e) => { if (!isDraggingVert.current) (e.target as HTMLElement).style.background = 'var(--gray-5)' }}
        />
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
        {selectedUid === null ? (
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
                onClick={handleBack}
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

  // ── two-pane-split (top: list, bottom: detail, draggable divider) ─────────
  return (
    <Flex ref={splitContainerRef} direction="column" style={{ height: '100%', overflow: 'hidden' }}>
      <Box style={{ height: `${splitPercent}%`, minHeight: 80, overflow: 'hidden' }}>
        <MessageList
          accountId={accountId}
          mailboxId={mailboxId}
          selectedUid={selectedUid}
          onSelect={handleSelect}
          page={page}
          onPageChange={handlePageChange}
        />
      </Box>
      {/* Draggable divider */}
      <Box
        onMouseDown={(e) => {
          e.preventDefault()
          isDraggingSplit.current = true
          document.body.style.cursor = 'row-resize'
          document.body.style.userSelect = 'none'
        }}
        style={{
          height: 5,
          background: 'var(--gray-5)',
          cursor: 'row-resize',
          flexShrink: 0,
          transition: 'background 0.1s',
        }}
        onMouseEnter={(e) => { (e.target as HTMLElement).style.background = 'var(--accent-6)' }}
        onMouseLeave={(e) => { if (!isDraggingSplit.current) (e.target as HTMLElement).style.background = 'var(--gray-5)' }}
      />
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
