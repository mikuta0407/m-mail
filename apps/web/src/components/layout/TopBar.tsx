import { Flex, Text, Button, DropdownMenu, Avatar } from '@radix-ui/themes'
import { useNavigate } from 'react-router-dom'
import { logout } from '../../api/auth'
import { useApp } from '../../store/AppContext'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { getAppConfig } from '../../api/config'
import { saveComposeBeforeSignOut } from '../../utils/drafts'
import { useT } from '../../i18n'

export default function TopBar() {
  const { user, setUser, closeCompose } = useApp()
  const t = useT()
  const { data: appConfig } = useQuery({
    queryKey: ['app-config'],
    queryFn: getAppConfig,
    staleTime: Infinity,
  })
  const appName = appConfig?.app_name ?? 'm-mail'
  const navigate = useNavigate()
  const queryClient = useQueryClient()

  async function handleLogout() {
    // Save the message being written while the session is still valid
    // (once signed out, the compose window could no longer save it).
    if (!(await saveComposeBeforeSignOut())) return
    // The window must not come back (stale, or for another user) on the
    // next sign-in in this tab.
    closeCompose()
    await logout()
    setUser(null)
    queryClient.clear()
    navigate('/login', { replace: true })
  }

  const initials = user?.email?.slice(0, 2).toUpperCase() ?? '??'

  return (
    <Flex
      align="center"
      justify="between"
      px="4"
      style={{
        height: 52,
        background: 'var(--accent-9)',
        color: 'white',
        flexShrink: 0,
      }}
    >
      <Text size="4" weight="bold" style={{ color: 'white' }}>{appName}</Text>

      <Flex align="center" gap="2">
        <Button
          variant="ghost"
          style={{ cursor: 'pointer', color: 'white' }}
          onClick={() => navigate('/search')}
          title={t('Search')}
        >
          🔍
        </Button>
        <DropdownMenu.Root>
          <DropdownMenu.Trigger>
            <Button variant="ghost" style={{ cursor: 'pointer' }}>
              <Avatar size="2" fallback={initials} radius="full" color="indigo" />
            </Button>
          </DropdownMenu.Trigger>
          <DropdownMenu.Content>
            <DropdownMenu.Label>
              <Text size="2" color="gray">{user?.email}</Text>
            </DropdownMenu.Label>
            <DropdownMenu.Separator />
            <DropdownMenu.Item onClick={() => navigate('/accounts')}>
              {t('Accounts')}
            </DropdownMenu.Item>
            <DropdownMenu.Item onClick={() => navigate('/settings')}>
              {t('Settings')}
            </DropdownMenu.Item>
            <DropdownMenu.Separator />
            <DropdownMenu.Item color="red" onClick={handleLogout}>
              {t('Sign out')}
            </DropdownMenu.Item>
          </DropdownMenu.Content>
        </DropdownMenu.Root>
      </Flex>
    </Flex>
  )
}
