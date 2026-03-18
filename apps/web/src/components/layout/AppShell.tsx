import { Flex, Box } from '@radix-ui/themes'
import { Outlet } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import Sidebar from './Sidebar'
import TopBar from './TopBar'
import ToastContainer from './ToastContainer'
import { useSSE } from '../../hooks/useSSE'
import { useApp } from '../../store/AppContext'
import { listNotificationPrefs } from '../../api/settings'
import ComposeModal from '../compose/ComposeModal'

export default function AppShell() {
  const { user, compose } = useApp()

  const { data: notifPrefs = [] } = useQuery({
    queryKey: ['notification-prefs'],
    queryFn: listNotificationPrefs,
    enabled: !!user,
  })

  useSSE(!!user, notifPrefs)

  return (
    <Flex direction="column" style={{ height: '100vh', overflow: 'hidden' }}>
      <TopBar />
      <Flex style={{ flex: 1, overflow: 'hidden' }}>
        <Sidebar />
        <Box style={{ flex: 1, overflow: 'hidden' }}>
          <Outlet />
        </Box>
      </Flex>
      {compose.open && <ComposeModal />}
      <ToastContainer />
    </Flex>
  )
}
