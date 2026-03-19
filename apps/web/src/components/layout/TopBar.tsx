import { Flex, Text, Button, DropdownMenu, Avatar, Tooltip } from '@radix-ui/themes'
import { useNavigate } from 'react-router-dom'
import { logout } from '../../api/auth'
import { useApp } from '../../store/AppContext'
import type { LayoutMode } from '../../store/AppContext'
import { useQueryClient } from '@tanstack/react-query'

const LAYOUT_OPTIONS: { mode: LayoutMode; label: string; icon: string }[] = [
  { mode: 'three-pane',      label: '3-pane',         icon: '⬜⬜⬜' },
  { mode: 'two-pane-switch', label: '2-pane switch',  icon: '⬜⬜'   },
  { mode: 'two-pane-split',  label: '2-pane split',   icon: '⬜⬛'   },
]

export default function TopBar() {
  const { user, setUser, layoutMode, setLayoutMode } = useApp()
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
        {/* Layout mode toggle */}
        <Flex
          gap="1"
          align="center"
          style={{
            background: 'rgba(255,255,255,0.15)',
            borderRadius: 'var(--radius-2)',
            padding: '2px 4px',
          }}
        >
          {LAYOUT_OPTIONS.map(({ mode, label, icon }) => (
            <Tooltip key={mode} content={label}>
              <Button
                variant="ghost"
                size="1"
                onClick={() => setLayoutMode(mode)}
                style={{
                  background: layoutMode === mode ? 'rgba(255,255,255,0.3)' : 'transparent',
                  color: 'white',
                  cursor: 'pointer',
                  fontSize: 11,
                  padding: '2px 6px',
                  minWidth: 0,
                }}
              >
                {icon}
              </Button>
            </Tooltip>
          ))}
        </Flex>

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
