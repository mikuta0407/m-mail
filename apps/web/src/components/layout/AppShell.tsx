import { Flex, Box } from '@radix-ui/themes'
import { Outlet } from 'react-router-dom'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import {
  DndContext,
  closestCenter,
  PointerSensor,
  useSensor,
  useSensors,
} from '@dnd-kit/core'
import type { DragEndEvent } from '@dnd-kit/core'
import Sidebar from './Sidebar'
import TopBar from './TopBar'
import ToastContainer from './ToastContainer'
import { ErrorBoundary } from './ErrorBoundary'
import { useSSE } from '../../hooks/useSSE'
import { useApp } from '../../store/AppContext'
import { listNotificationPrefs } from '../../api/settings'
import { moveMessage } from '../../api/messages'
import ComposeModal from '../compose/ComposeModal'

export default function AppShell() {
  const { user, compose, checkedUids, clearChecked } = useApp()
  const queryClient = useQueryClient()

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

  function handleDragEnd(event: DragEndEvent) {
    const { active, over } = event
    if (!over) return
    const data = active.data.current

    if (data?.type === 'folder') {
      // Dispatch to Sidebar sort handlers via custom event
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
        // If the dragged message is part of a multi-selection, move all checked
        const uids = checked && checked.has(uid) && checked.size > 1
          ? Array.from(checked)
          : [uid]
        moveMutation.mutate({ uids, sourceMailboxId, targetMailboxId })
      }
    }
  }

  return (
    <DndContext sensors={sensors} collisionDetection={closestCenter} onDragEnd={handleDragEnd}>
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
        {compose.open && <ComposeModal />}
        <ToastContainer />
      </Flex>
    </DndContext>
  )
}
