import { Flex, Text, Button, DropdownMenu, Avatar } from '@radix-ui/themes'
import { useNavigate } from 'react-router-dom'
import { logout } from '../../api/auth'
import { useApp } from '../../store/AppContext'
import { useQueryClient } from '@tanstack/react-query'

export default function TopBar() {
  const { user, setUser } = useApp()
  const navigate = useNavigate()
  const queryClient = useQueryClient()

  async function handleLogout() {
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
      <Text size="4" weight="bold" style={{ color: 'white' }}>m-mail</Text>

      <Flex align="center" gap="2">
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
              Accounts
            </DropdownMenu.Item>
            <DropdownMenu.Item onClick={() => navigate('/settings')}>
              Settings
            </DropdownMenu.Item>
            <DropdownMenu.Separator />
            <DropdownMenu.Item color="red" onClick={handleLogout}>
              Sign out
            </DropdownMenu.Item>
          </DropdownMenu.Content>
        </DropdownMenu.Root>
      </Flex>
    </Flex>
  )
}
