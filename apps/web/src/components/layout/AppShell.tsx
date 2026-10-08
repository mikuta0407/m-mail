import { useEffect, useRef, useState } from 'react'
import { Flex, Box, Text } from '@radix-ui/themes'
import { matchPath, Outlet, useLocation } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import {
  DndContext,
  DragOverlay,
  pointerWithin,
  PointerSensor,
  useSensor,
  useSensors,
} from '@dnd-kit/core'
import type { DragEndEvent, DragStartEvent } from '@dnd-kit/core'
import Sidebar from './Sidebar'
import TopBar from './TopBar'
import ToastContainer from './ToastContainer'
import { ErrorBoundary } from './ErrorBoundary'
import { useSSE } from '../../hooks/useSSE'
import { useApp } from '../../store/AppContext'
import { listNotificationPrefs } from '../../api/settings'
import { useMoveMessages } from '../../hooks/useMessageActions'
import ComposeModal from '../compose/ComposeModal'
import { useT } from '../../i18n'

interface ActiveDragData {
  type: string
  uid: number
  mailboxId: string
}

export default function AppShell() {
  const { user, compose, composeKey, checkedUids, clearChecked, checkedUidValidity } = useApp()
  const location = useLocation()
  const t = useT()

  // Leaving a folder drops its multi-selection. Done here rather than in
  // MessageList, which is not mounted in every layout (two-pane-switch hides
  // it while a message is open).
  const openMailboxId = matchPath('/mailbox/:accountId/:mailboxId/*', location.pathname)?.params.mailboxId
  const prevMailboxIdRef = useRef(openMailboxId)
  useEffect(() => {
    const prev = prevMailboxIdRef.current
    if (prev && prev !== openMailboxId) clearChecked(prev)
    prevMailboxIdRef.current = openMailboxId
  }, [openMailboxId, clearChecked])
  const moveMessages = useMoveMessages()
  const [activeDrag, setActiveDrag] = useState<ActiveDragData | null>(null)

  const { data: notifPrefs = [] } = useQuery({
    queryKey: ['notification-prefs'],
    queryFn: listNotificationPrefs,
    enabled: !!user,
  })

  useSSE(!!user, notifPrefs)

  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 8 } })
  )

  function handleDragStart(event: DragStartEvent) {
    const data = event.active.data.current
    if (data?.type === 'message') {
      setActiveDrag({ type: 'message', uid: data.uid as number, mailboxId: data.mailboxId as string })
    }
  }

  function handleDragEnd(event: DragEndEvent) {
    setActiveDrag(null)
    const { active, over } = event
    if (!over) return
    const data = active.data.current

    if (data?.type === 'folder') {
      window.dispatchEvent(
        new CustomEvent('m-mail:folder-sort', {
          detail: {
            activeId: String(active.id),
            overId: String(over.id),
            accountId: data.accountId as string,
            parentName: (data.parentName as string) ?? '',
          },
        })
      )
      return
    }

    if (data?.type === 'message') {
      const uid = data.uid as number
      const sourceMailboxId = data.mailboxId as string
      const targetMailboxId = String(over.id)
      const target = over.data.current
      // Only move when dropped on a different folder of the same account
      // (the server refuses cross-account moves) that can hold messages.
      const validTarget =
        target?.type === 'folder' &&
        target.accountId === data.accountId &&
        target.selectable !== false &&
        targetMailboxId !== sourceMailboxId
      if (validTarget) {
        const checked = checkedUids.get(sourceMailboxId)
        const useChecked = !!checked && checked.has(uid) && checked.size > 1
        void moveMessages({
          accountId: data.accountId as string,
          mailboxId: sourceMailboxId,
          uids: useChecked ? Array.from(checked) : [uid],
          // The checked uids are only valid under the UIDVALIDITY they were
          // picked from, not necessarily the one the list shows now.
          uidValidity: useChecked
            ? checkedUidValidity(sourceMailboxId)
            : data.uidValidity as number | undefined,
          targetMailboxId,
        })
      }
    }
  }

  // Compute label for drag overlay
  let dragLabel = ''
  if (activeDrag?.type === 'message') {
    const checked = checkedUids.get(activeDrag.mailboxId)
    const count = checked && checked.has(activeDrag.uid) && checked.size > 1 ? checked.size : 1
    dragLabel = count === 1 ? t('1 message') : t('{n} messages', { n: count })
  }

  return (
    <DndContext
      sensors={sensors}
      collisionDetection={pointerWithin}
      onDragStart={handleDragStart}
      onDragEnd={handleDragEnd}
    >
      <Flex direction="column" style={{ height: '100vh', overflow: 'hidden' }}>
        <TopBar />
        <Flex style={{ flex: 1, overflow: 'hidden' }}>
          <Sidebar />
          <Box style={{ flex: 1, overflow: 'hidden' }}>
            <ErrorBoundary resetKey={location.pathname}>
              <Outlet />
            </ErrorBoundary>
          </Box>
        </Flex>
        {compose.open && <ComposeModal key={composeKey} />}
        <ToastContainer />
      </Flex>

      <DragOverlay dropAnimation={null}>
        {activeDrag?.type === 'message' && dragLabel ? (
          <Text
            size="1"
            style={{
              background: 'var(--accent-9)',
              color: 'white',
              padding: '3px 10px',
              borderRadius: 'var(--radius-2)',
              fontWeight: 500,
              pointerEvents: 'none',
              whiteSpace: 'nowrap',
            }}
          >
            ✉ {dragLabel}
          </Text>
        ) : null}
      </DragOverlay>
    </DndContext>
  )
}
