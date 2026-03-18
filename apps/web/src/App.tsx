import { useEffect } from 'react'
import { Routes, Route, Navigate, useNavigate } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { Spinner, Flex } from '@radix-ui/themes'
import { getMe } from './api/auth'
import { AppProvider, useApp } from './store/AppContext'
import AppShell from './components/layout/AppShell'
import LoginPage from './pages/LoginPage'
import RegisterPage from './pages/RegisterPage'
import MailboxPage from './pages/MailboxPage'
import SettingsPage from './pages/SettingsPage'
import AccountsPage from './pages/AccountsPage'

function AuthGate({ children }: { children: React.ReactNode }) {
  const { user, setUser } = useApp()
  const navigate = useNavigate()

  const { isLoading, isError } = useQuery({
    queryKey: ['me'],
    queryFn: getMe,
    retry: false,
    enabled: !user,
  })

  useEffect(() => {
    if (isError) {
      navigate('/login', { replace: true })
    }
  }, [isError, navigate])

  // Sync query result into context
  const { data: meData } = useQuery({ queryKey: ['me'], queryFn: getMe, retry: false })
  useEffect(() => {
    if (meData && !user) {
      setUser(meData)
    }
  }, [meData, user, setUser])

  if (isLoading && !user) {
    return (
      <Flex align="center" justify="center" style={{ height: '100vh' }}>
        <Spinner size="3" />
      </Flex>
    )
  }

  if (!user && !isLoading) {
    return <Navigate to="/login" replace />
  }

  return <>{children}</>
}

export default function App() {
  return (
    <AppProvider>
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
          <Route path="settings" element={<SettingsPage />} />
          <Route path="accounts" element={<AccountsPage />} />
        </Route>
        <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
    </AppProvider>
  )
}
