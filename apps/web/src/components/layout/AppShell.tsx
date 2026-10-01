import { useState } from 'react'
import { Flex, Box, Text } from '@radix-ui/themes'
import { Outlet } from 'react-router-dom'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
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
import { moveMessage } from '../../api/messages'
import ComposeModal from '../compose/ComposeModal'

interface ActiveDragData {
  type: string
  uid: number
  mailboxId: string
}

export default function AppShell() {
  const { user, compose, composeKey, checkedUids, clearChecked } = useApp()
  const queryClient = useQueryClient()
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

  const moveMutation = useMutation({
    mutationFn: ({ uids, sourceMailboxId, targetMailboxId }: { uids: number[]; sourceMailboxId: string; targetMailboxId: string }) =>
      Promise.all(uids.map((uid) => moveMessage(sourceMailboxId, uid, targetMailboxId))),
    onSuccess: (_, vars) => {
      queryClient.invalidateQueries({ queryKey: ['messages', vars.sourceMailboxId] })
      queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
      clearChecked(vars.sourceMailboxId)
    },
  })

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
      // Only move if dropped on a different mailbox (not another message)
      if (targetMailboxId && targetMailboxId !== sourceMailboxId && !targetMailboxId.startsWith('msg-')) {
        const checked = checkedUids.get(sourceMailboxId)
        const uids = checked && checked.has(uid) && checked.size > 1
          ? Array.from(checked)
          : [uid]
        moveMutation.mutate({ uids, sourceMailboxId, targetMailboxId })
      }
    }
  }

  // Compute label for drag overlay
  let dragLabel = ''
  if (activeDrag?.type === 'message') {
    const checked = checkedUids.get(activeDrag.mailboxId)
    const count = checked && checked.has(activeDrag.uid) && checked.size > 1 ? checked.size : 1
    dragLabel = count === 1 ? '1 message' : `${count} messages`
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
            <ErrorBoundary>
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
