import { useQuery } from '@tanstack/react-query'
import { NavLink, useParams } from 'react-router-dom'
import { Box, Button, Flex, Text, Badge, Separator } from '@radix-ui/themes'
import { listAccounts } from '../../api/accounts'
import { listMailboxes } from '../../api/mailboxes'
import { useApp } from '../../store/AppContext'
import type { Account, Mailbox } from '../../api/types'

const SPECIAL_ORDER: Record<string, number> = {
  '\\Inbox': 0,
  '\\Sent': 2,
  '\\Drafts': 3,
  '\\Trash': 4,
  '\\Junk': 5,
  '\\Archive': 6,
}

function mailboxOrder(m: Mailbox): number {
  for (const attr of m.attributes ?? []) {
    const key = attr.charAt(0).toUpperCase() + attr.slice(1)
    const order = SPECIAL_ORDER['\\' + key] ?? SPECIAL_ORDER[attr]
    if (order !== undefined) return order
  }
  if (m.name.toLowerCase() === 'inbox') return 0
  return 10
}

function sortMailboxes(mailboxes: Mailbox[]): Mailbox[] {
  return [...mailboxes].sort((a, b) => mailboxOrder(a) - mailboxOrder(b))
}

function MailboxItem({ mailbox, accountId }: { mailbox: Mailbox; accountId: string }) {
  const { mailboxId } = useParams()
  const isActive = mailboxId === mailbox.id

  return (
    <NavLink
      to={`/mailbox/${accountId}/${mailbox.id}`}
      style={{ textDecoration: 'none' }}
    >
      <Flex
        align="center"
        justify="between"
        px="3"
        py="1"
        style={{
          borderRadius: 'var(--radius-2)',
          background: isActive ? 'var(--accent-3)' : 'transparent',
          cursor: 'pointer',
        }}
        className="sidebar-item"
      >
        <Text
          size="2"
          weight={mailbox.unread_count > 0 ? 'bold' : 'regular'}
          style={{ color: isActive ? 'var(--accent-11)' : 'var(--gray-12)' }}
        >
          {mailbox.name}
        </Text>
        {mailbox.unread_count > 0 && (
          <Badge color="blue" size="1" variant="soft">{mailbox.unread_count}</Badge>
        )}
      </Flex>
    </NavLink>
  )
}

function AccountSection({ account }: { account: Account }) {
  const { data: mailboxes } = useQuery({
    queryKey: ['mailboxes', account.id],
    queryFn: () => listMailboxes(account.id),
  })

  const sorted = mailboxes ? sortMailboxes(mailboxes) : []

  return (
    <Box>
      <Text size="1" color="gray" weight="medium" style={{ textTransform: 'uppercase', letterSpacing: '0.05em', padding: '0 var(--space-3)' }}>
        {account.display_name || account.username}
      </Text>
      <Flex direction="column" gap="1" mt="1">
        {sorted.map((m) => (
          <MailboxItem key={m.id} mailbox={m} accountId={account.id} />
        ))}
      </Flex>
    </Box>
  )
}

export default function Sidebar() {
  const { openCompose } = useApp()

  const { data: accounts } = useQuery({
    queryKey: ['accounts'],
    queryFn: listAccounts,
  })

  const firstAccountId = accounts?.[0]?.id ?? ''

  return (
    <Flex
      direction="column"
      style={{
        width: 220,
        minWidth: 220,
        height: '100vh',
        background: 'var(--gray-1)',
        borderRight: '1px solid var(--gray-4)',
        padding: 'var(--space-3)',
        overflowY: 'auto',
      }}
      gap="4"
    >
      <Box px="1" pt="1">
        <Button
          size="2"
          style={{ width: '100%' }}
          onClick={() => openCompose({ accountId: firstAccountId })}
        >
          Compose
        </Button>
      </Box>

      <Separator size="4" />

      <Flex direction="column" gap="4">
        {accounts?.map((account) => (
          <AccountSection key={account.id} account={account} />
        ))}
      </Flex>

      <Separator size="4" />

      <Flex direction="column" gap="1">
        <NavLink to="/accounts" style={{ textDecoration: 'none' }}>
          {({ isActive }) => (
            <Box
              style={{
                borderRadius: 'var(--radius-2)',
                background: isActive ? 'var(--accent-3)' : 'transparent',
                padding: 'var(--space-1) var(--space-3)',
                cursor: 'pointer',
              }}
            >
              <Text size="2" style={{ color: isActive ? 'var(--accent-11)' : 'var(--gray-11)' }}>
                ⚙ Accounts
              </Text>
            </Box>
          )}
        </NavLink>
        <NavLink to="/settings" style={{ textDecoration: 'none' }}>
          {({ isActive }) => (
            <Box
              style={{
                borderRadius: 'var(--radius-2)',
                background: isActive ? 'var(--accent-3)' : 'transparent',
                padding: 'var(--space-1) var(--space-3)',
                cursor: 'pointer',
              }}
            >
              <Text size="2" style={{ color: isActive ? 'var(--accent-11)' : 'var(--gray-11)' }}>
                🔔 Notifications
              </Text>
            </Box>
          )}
        </NavLink>
      </Flex>
    </Flex>
  )
}
