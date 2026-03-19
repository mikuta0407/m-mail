import { useEffect } from 'react'
import { Routes, Route, Navigate } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { Spinner, Flex } from '@radix-ui/themes'
import { getMe } from './api/auth'
import { useApp } from './store/AppContext'
import AppShell from './components/layout/AppShell'
import LoginPage from './pages/LoginPage'
import RegisterPage from './pages/RegisterPage'
import MailboxPage from './pages/MailboxPage'
import SettingsPage from './pages/SettingsPage'
import AccountsPage from './pages/AccountsPage'
import SearchPage from './pages/SearchPage'

function AuthGate({ children }: { children: React.ReactNode }) {
  const { user, setUser } = useApp()

  const { isPending, isError, data: meData } = useQuery({
    queryKey: ['me'],
    queryFn: getMe,
    retry: false,
  })

  // Sync meData into context so the rest of the app can access the user object.
  useEffect(() => {
    if (meData && !user) {
      setUser(meData)
    }
  }, [meData, user, setUser])

  // Show spinner while the session check is in-flight.
  if (isPending) {
    return (
      <Flex align="center" justify="center" style={{ height: '100vh' }}>
        <Spinner size="3" />
      </Flex>
    )
  }

  // Use meData (query result) rather than user (context state) to gate access.
  // user is set via useEffect which runs after render, so checking !user here
  // would cause a spurious redirect to /login on every hard reload.
  if (isError || !meData) {
    return <Navigate to="/login" replace />
  }

  return <>{children}</>
}

export default function App() {
  return (
    <Routes>
      <Route path="/login" element={<LoginPage />} />
      <Route path="/register" element={<RegisterPage />} />
      <Route
        path="/"
        element={
          <AuthGate>
            <AppShell />
          </AuthGate>
        }
      >
        <Route index element={<Navigate to="/accounts" replace />} />
        <Route path="mailbox/:accountId/:mailboxId" element={<MailboxPage />} />
        <Route path="mailbox/:accountId/:mailboxId/:uid" element={<MailboxPage />} />
        <Route path="settings" element={<SettingsPage />} />
        <Route path="accounts" element={<AccountsPage />} />
        <Route path="search" element={<SearchPage />} />
      </Route>
      <Route path="*" element={<Navigate to="/" replace />} />
    </Routes>
  )
}
