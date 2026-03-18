import { Flex, Box } from '@radix-ui/themes'
import { Outlet } from 'react-router-dom'
import Sidebar from './Sidebar'
import TopBar from './TopBar'
import { useSSE } from '../../hooks/useSSE'
import { useApp } from '../../store/AppContext'
import ComposeModal from '../compose/ComposeModal'

export default function AppShell() {
  const { user, compose } = useApp()
  useSSE(!!user)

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
    </Flex>
  )
}
