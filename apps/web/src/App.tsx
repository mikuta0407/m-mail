import { lazy, Suspense, useEffect } from 'react'
import { Routes, Route, Navigate } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { Spinner, Flex } from '@radix-ui/themes'
import { getMe } from './api/auth'
import { APIError, clearCSRFToken } from './api/client'
import { useApp } from './store/AppContext'
import AppShell from './components/layout/AppShell'
import LoginPage from './pages/LoginPage'
import RegisterPage from './pages/RegisterPage'
import MailboxPage from './pages/MailboxPage'
import SettingsPage from './pages/SettingsPage'
import FiltersPage from './pages/FiltersPage'
// The JSON editor (CodeMirror) is loaded only when opened.
const FiltersJsonPage = lazy(() => import('./pages/FiltersJsonPage'))
import AccountsPage from './pages/AccountsPage'
import SearchPage from './pages/SearchPage'
import IndexedMessagePage from './pages/IndexedMessagePage'

function AuthGate({ children }: { children: React.ReactNode }) {
  const { user, setUser } = useApp()

  const { isPending, isError, error, data: meData } = useQuery({
    queryKey: ['me'],
    queryFn: getMe,
    retry: false,
  })

  // A refetch (e.g. on window focus) found the session gone while the app
  // was in use. Reload into /login like a 401 from any other request does:
  // a client-side redirect would keep the previous user's cached data (and
  // the cached error, which bounced the next sign-in back to /login).
  const sessionExpired =
    isError && meData !== undefined && error instanceof APIError && error.status === 401

  useEffect(() => {
    if (sessionExpired) {
      clearCSRFToken()
      window.location.href = '/login'
    }
  }, [sessionExpired])

  // Sync meData into context so the rest of the app can access the user object.
  useEffect(() => {
    if (meData && !user) {
      setUser(meData)
    }
  }, [meData, user, setUser])

  // Show spinner while the session check is in-flight.
  if (isPending || sessionExpired) {
    return (
      <Flex align="center" justify="center" style={{ height: '100vh' }}>
        <Spinner size="3" />
      </Flex>
    )
  }

  // Use meData (query result) rather than user (context state) to gate access.
  // user is set via useEffect which runs after render, so checking !user here
  // would cause a spurious redirect to /login on every hard reload.
  // A failed refetch that is not a 401 (e.g. a network blip) keeps the
  // last known user rather than signing them out.
  if (!meData) {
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
        <Route path="filters" element={<FiltersPage />} />
        <Route
          path="filters/json"
          element={
            <Suspense fallback={<Flex align="center" justify="center" style={{ height: '100%' }}><Spinner size="3" /></Flex>}>
              <FiltersJsonPage />
            </Suspense>
          }
        />
        <Route path="accounts" element={<AccountsPage />} />
        <Route path="search" element={<SearchPage />} />
        <Route path="search/message" element={<IndexedMessagePage />} />
      </Route>
      <Route path="*" element={<Navigate to="/" replace />} />
    </Routes>
  )
}
