import { useState, useCallback, useEffect, useMemo } from 'react'
import { NavLink, useParams } from 'react-router-dom'
import { Box, Flex, Text, Badge, Separator, ContextMenu, Button } from '@radix-ui/themes'
import {
  closestCenter,
  PointerSensor,
  useSensor,
  useSensors,
  useDndMonitor,
} from '@dnd-kit/core'
import {
  SortableContext,
  verticalListSortingStrategy,
  useSortable,
  arrayMove,
} from '@dnd-kit/sortable'
import { CSS } from '@dnd-kit/utilities'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { listAccounts } from '../../api/accounts'
import { listMailboxes, refreshUnread } from '../../api/mailboxes'
import { syncMailbox, markAllRead } from '../../api/messages'
import { useApp } from '../../store/AppContext'
import type { Account, Mailbox, MailboxRole } from '../../api/types'
import { isNoselect, mailboxPath, mailboxRole } from '../../utils/mailbox'
import { readStorage, writeStorage } from '../../utils/storage'
import { useT } from '../../i18n'

// ── Tree types ───────────────────────────────────────────────────────────────

interface MailboxTreeNode {
  mailbox: Mailbox
  displayName: string
  children: MailboxTreeNode[]
}

// ── Special folder metadata ──────────────────────────────────────────────────

const SPECIAL_ROLES: Record<Exclude<MailboxRole, ''>, { order: number; icon: string }> = {
  inbox:   { order: 0, icon: '📥' },
  sent:    { order: 1, icon: '📤' },
  drafts:  { order: 2, icon: '📝' },
  trash:   { order: 3, icon: '🗑️' },
  junk:    { order: 4, icon: '⚠️' },
  archive: { order: 5, icon: '📦' },
}

/** Special folder metadata from the server's role (name heuristics on old servers). */
function getSpecialMeta(m: Mailbox): { order: number; icon: string } | null {
  const role = mailboxRole(m)
  return role ? SPECIAL_ROLES[role] : null
}

// ── Tree building ─────────────────────────────────────────────────────────────

function buildTree(mailboxes: Mailbox[]): MailboxTreeNode[] {
  const nodeMap = new Map<string, MailboxTreeNode>()
  const roots: MailboxTreeNode[] = []

  const sorted = [...mailboxes].sort((a, b) => a.name.localeCompare(b.name))

  for (const mb of sorted) {
    // Split on the server's hierarchy delimiter ('.' on many servers).
    const parts = mailboxPath(mb)
    const displayName = parts[parts.length - 1] || mb.name
    const node: MailboxTreeNode = { mailbox: mb, displayName, children: [] }
    nodeMap.set(mb.name, node)

    // Special folders (Sent, Trash, ...) always sit at the root, in the
    // fixed-order section with their icons, also where the server nests
    // them (INBOX.Sent on "INBOX."-namespace servers, [Gmail]/Sent Mail).
    // Their own children still nest under them.
    if (parts.length > 1 && !getSpecialMeta(mb)) {
      const parentName = parts.slice(0, -1).join(mb.delimiter ?? '/')
      const parent = nodeMap.get(parentName)
      if (parent) {
        parent.children.push(node)
      } else {
        roots.push(node)
      }
    } else {
      roots.push(node)
    }
  }

  return roots
}

function applyOrder(nodes: MailboxTreeNode[], order: string[]): MailboxTreeNode[] {
  if (order.length === 0) return nodes
  const indexed = new Map(nodes.map((n) => [n.mailbox.id, n]))
  const result: MailboxTreeNode[] = []
  for (const id of order) {
    const n = indexed.get(id)
    if (n) result.push(n)
  }
  for (const n of nodes) {
    if (!order.includes(n.mailbox.id)) result.push(n)
  }
  return result
}

// ── localStorage helpers ──────────────────────────────────────────────────────

function collapseKey(accountId: string, mailboxName: string) {
  return `collapse:${accountId}:${mailboxName}`
}
function sortKey(accountId: string, parentName: string) {
  return `sort:${accountId}:${parentName}`
}

function loadCollapsed(accountId: string, mailboxName: string): boolean {
  return readStorage(collapseKey(accountId, mailboxName)) === 'true'
}
function saveCollapsed(accountId: string, mailboxName: string, value: boolean) {
  writeStorage(collapseKey(accountId, mailboxName), String(value))
}

function loadOrder(accountId: string, parentName: string): string[] {
  try {
    const raw = readStorage(sortKey(accountId, parentName))
    const parsed: unknown = raw ? JSON.parse(raw) : []
    return Array.isArray(parsed) ? parsed.filter((x): x is string => typeof x === 'string') : []
  } catch {
    return []
  }
}
function saveOrder(accountId: string, parentName: string, ids: string[]) {
  writeStorage(sortKey(accountId, parentName), JSON.stringify(ids))
}

// ── Sortable mailbox item ─────────────────────────────────────────────────────

function SortableMailboxItem({
  node,
  accountId,
  depth,
  parentName,
}: {
  node: MailboxTreeNode
  accountId: string
  depth: number
  parentName: string
}) {
  const { mailboxId: activeMailboxId } = useParams()
  const queryClient = useQueryClient()
  const { addToast } = useApp()
  const t = useT()
  const isActive = activeMailboxId === node.mailbox.id
  const hasChildren = node.children.length > 0
  const meta = getSpecialMeta(node.mailbox)
  // \Noselect: a hierarchy node only (e.g. [Gmail]); can't be opened or receive messages.
  const selectable = !isNoselect(node.mailbox)

  // Blue indicator: new mail since folder was last opened
  const lastSeenKey = `lastSeen:${node.mailbox.id}`
  const [lastSeenUnread, setLastSeenUnread] = useState<number>(() => {
    const stored = parseInt(readStorage(lastSeenKey) ?? '', 10)
    return isNaN(stored) ? node.mailbox.unread_count : stored
  })
  // While this folder is open, its last-seen count follows the live count
  // (adjusted during render, so the indicator never flashes on).
  if (isActive && lastSeenUnread !== node.mailbox.unread_count) {
    setLastSeenUnread(node.mailbox.unread_count)
  }
  const hasNewMail = node.mailbox.unread_count > lastSeenUnread

  // Persist the last-seen count while this folder is open
  useEffect(() => {
    if (isActive) {
      writeStorage(lastSeenKey, String(node.mailbox.unread_count))
    }
  }, [isActive, node.mailbox.unread_count, lastSeenKey])

  const [collapsed, setCollapsed] = useState(() =>
    hasChildren ? loadCollapsed(accountId, node.mailbox.name) : false
  )

  const toggleCollapse = useCallback(
    (e: React.MouseEvent) => {
      e.preventDefault()
      e.stopPropagation()
      const next = !collapsed
      setCollapsed(next)
      saveCollapsed(accountId, node.mailbox.name, next)
    },
    [collapsed, accountId, node.mailbox.name]
  )

  const { attributes, listeners, setNodeRef, transform, transition, isDragging } =
    useSortable({
      id: node.mailbox.id,
      // Read by AppShell when a message is dropped here.
      data: { type: 'folder', accountId, parentName, selectable },
    })

  const style = {
    transform: CSS.Transform.toString(transform),
    transition,
    opacity: isDragging ? 0.4 : 1,
  }

  const [childOrder, setChildOrder] = useState<string[]>(() =>
    loadOrder(accountId, node.mailbox.name)
  )
  const orderedChildren = applyOrder(node.children, childOrder)

  // Listen for child folder sort events dispatched from AppShell
  useEffect(() => {
    function onSort(e: Event) {
      const detail = (e as CustomEvent).detail as {
        activeId: string; overId: string; accountId: string; parentName: string
      }
      if (detail.accountId !== accountId || detail.parentName !== node.mailbox.name) return
      setChildOrder((prev) => {
        const ids = applyOrder(node.children, prev).map((n) => n.mailbox.id)
        const oldIdx = ids.indexOf(detail.activeId)
        const newIdx = ids.indexOf(detail.overId)
        if (oldIdx === -1 || newIdx === -1) return prev
        const next = arrayMove(ids, oldIdx, newIdx)
        saveOrder(accountId, node.mailbox.name, next)
        return next
      })
    }
    window.addEventListener('m-mail:folder-sort', onSort)
    return () => window.removeEventListener('m-mail:folder-sort', onSort)
  }, [accountId, node.mailbox.name, node.children])

  // Highlight this folder when a message is dragged over it
  const [isDropOver, setIsDropOver] = useState(false)
  useDndMonitor({
    onDragOver({ active, over }) {
      const drag = active.data.current
      // Only highlight folders the message can actually be moved to.
      setIsDropOver(
        over?.id === node.mailbox.id &&
          drag?.type === 'message' &&
          drag.accountId === accountId &&
          drag.mailboxId !== node.mailbox.id &&
          selectable,
      )
    },
    onDragEnd() { setIsDropOver(false) },
    onDragCancel() { setIsDropOver(false) },
  })

  // Mutations for context menu actions
  const syncMutation = useMutation({
    mutationFn: () => syncMailbox(node.mailbox.id),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['messages', node.mailbox.id] })
      queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
    },
    onError: (err) => addToast(t('Resync failed'), `${node.mailbox.name}: ${err.message}`),
  })

  const markReadMutation = useMutation({
    mutationFn: () => markAllRead(node.mailbox.id),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['messages', node.mailbox.id] })
      queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
    },
    onError: (err) => addToast(t('Mark all as read failed'), `${node.mailbox.name}: ${err.message}`),
  })

  const row = (
    <Flex
      align="center"
      justify="between"
      style={{
        paddingLeft: `calc(var(--space-2) + ${depth * 14}px)`,
        paddingRight: 'var(--space-2)',
        paddingTop: 2,
        paddingBottom: 2,
        borderRadius: 'var(--radius-2)',
        background: isDropOver
          ? 'var(--accent-4)'
          : isActive
          ? 'var(--accent-3)'
          : 'transparent',
        cursor: selectable ? 'pointer' : 'default',
        userSelect: 'none',
        outline: isDropOver ? '2px solid var(--accent-7)' : 'none',
      }}
    >
      {/* drag handle + collapse toggle */}
      <Flex align="center" gap="1" style={{ flex: 1, minWidth: 0 }}>
        {/* drag handle */}
        <Box
          {...attributes}
          {...listeners}
          style={{
            cursor: 'grab',
            color: 'var(--gray-7)',
            fontSize: 10,
            flexShrink: 0,
            paddingRight: 2,
          }}
        >
          ⠿
        </Box>

        {/* collapse toggle (only for parents) */}
        {hasChildren ? (
          <Box
            onClick={toggleCollapse}
            style={{
              cursor: 'pointer',
              fontSize: 9,
              color: 'var(--gray-8)',
              flexShrink: 0,
              width: 12,
            }}
          >
            {collapsed ? '▶' : '▼'}
          </Box>
        ) : (
          <Box style={{ width: 12, flexShrink: 0 }} />
        )}

        {/* icon */}
        {meta && depth === 0 && (
          <Text style={{ fontSize: 12, flexShrink: 0 }}>{meta.icon}</Text>
        )}

        {/* name */}
        <Text
          size="1"
          weight={node.mailbox.unread_count > 0 ? 'bold' : 'regular'}
          style={{
            color: isActive
              ? 'var(--accent-11)'
              : !selectable
              ? 'var(--gray-10)'
              : hasNewMail
              ? 'var(--blue-11)'
              : 'var(--gray-12)',
            overflow: 'hidden',
            textOverflow: 'ellipsis',
            whiteSpace: 'nowrap',
          }}
        >
          {node.displayName}
        </Text>
      </Flex>

      {/* unread badge */}
      {node.mailbox.unread_count > 0 && (
        <Badge color="blue" size="1" variant="soft" style={{ flexShrink: 0 }}>
          {node.mailbox.unread_count}
        </Badge>
      )}
    </Flex>
  )

  const link = selectable ? (
    <NavLink to={`/mailbox/${accountId}/${node.mailbox.id}`} style={{ textDecoration: 'none' }}>
      {row}
    </NavLink>
  ) : (
    // Not a link: a \Noselect folder only groups its children.
    <Box aria-disabled="true" title={t('This folder only contains other folders')}>
      {row}
    </Box>
  )

  return (
    <ContextMenu.Root>
      <Box ref={setNodeRef} style={style}>
        <ContextMenu.Trigger>
          {link}
        </ContextMenu.Trigger>

        {/* children */}
        {hasChildren && !collapsed && (
          <SortableContext
            items={orderedChildren.map((n) => n.mailbox.id)}
            strategy={verticalListSortingStrategy}
          >
            {orderedChildren.map((child) => (
              <SortableMailboxItem
                key={child.mailbox.id}
                node={child}
                accountId={accountId}
                depth={depth + 1}
                parentName={node.mailbox.name}
              />
            ))}
          </SortableContext>
        )}
      </Box>

      <ContextMenu.Content>
        <ContextMenu.Item
          onClick={() => syncMutation.mutate()}
          disabled={!selectable || syncMutation.isPending}
        >
          {syncMutation.isPending ? t('Syncing…') : t('Resync folder')}
        </ContextMenu.Item>
        <ContextMenu.Item
          onClick={() => markReadMutation.mutate()}
          disabled={!selectable || markReadMutation.isPending}
        >
          {markReadMutation.isPending ? t('Marking…') : t('Mark all as read')}
        </ContextMenu.Item>
      </ContextMenu.Content>
    </ContextMenu.Root>
  )
}

// ── Account section ───────────────────────────────────────────────────────────

// useSensors must be called at component top level (not conditionally)
function useSortableSensors() {
  return useSensors(useSensor(PointerSensor, { activationConstraint: { distance: 5 } }))
}

function AccountSection({ account }: { account: Account }) {
  // sensors kept for future use (currently DndContext is in AppShell)
  useSortableSensors()

  const queryClient = useQueryClient()
  const { data: mailboxes } = useQuery({
    queryKey: ['mailboxes', account.id],
    queryFn: () => listMailboxes(account.id),
  })

  // Poll IMAP STATUS for all mailboxes every 60 s so sidebar badges and bold
  // folder names stay current without any manual sync.
  useEffect(() => {
    const doRefresh = () => {
      refreshUnread(account.id)
        .then(() => queryClient.invalidateQueries({ queryKey: ['mailboxes', account.id] }))
        .catch(() => {})
    }
    doRefresh() // run immediately on mount
    const timer = setInterval(doRefresh, 60_000)
    return () => clearInterval(timer)
  }, [account.id, queryClient])

  const tree = useMemo(() => (mailboxes ? buildTree(mailboxes) : []), [mailboxes])

  const [rootOrder, setRootOrder] = useState<string[]>(() =>
    loadOrder(account.id, '')
  )

  const ordered = applyOrder(tree, rootOrder)

  // Split special vs user folders
  const specials = ordered.filter((n) => getSpecialMeta(n.mailbox) !== null)
  const others = ordered.filter((n) => getSpecialMeta(n.mailbox) === null)

  // Sort specials by fixed order
  const sortedSpecials = [...specials].sort(
    (a, b) => (getSpecialMeta(a.mailbox)?.order ?? 99) - (getSpecialMeta(b.mailbox)?.order ?? 99)
  )

  // Listen for root-level folder sort events dispatched from AppShell
  useEffect(() => {
    function onSort(e: Event) {
      const detail = (e as CustomEvent).detail as {
        activeId: string; overId: string; accountId: string; parentName: string
      }
      if (detail.accountId !== account.id || detail.parentName !== '') return
      setRootOrder((prev) => {
        const current = applyOrder(tree, prev)
        const ids = current.map((n) => n.mailbox.id)
        const oldIdx = ids.indexOf(detail.activeId)
        const newIdx = ids.indexOf(detail.overId)
        if (oldIdx === -1 || newIdx === -1) return prev
        const next = arrayMove(ids, oldIdx, newIdx)
        saveOrder(account.id, '', next)
        return next
      })
    }
    window.addEventListener('m-mail:folder-sort', onSort)
    return () => window.removeEventListener('m-mail:folder-sort', onSort)
  }, [account.id, tree])

  // closestCenter imported for potential future use
  void closestCenter

  return (
    <Box>
      <Text
        size="1"
        color="gray"
        weight="medium"
        style={{
          textTransform: 'uppercase',
          letterSpacing: '0.05em',
          padding: '0 var(--space-2)',
          display: 'block',
          marginBottom: 2,
        }}
      >
        {account.display_name || account.username}
      </Text>

      {/* special folders (fixed order, not sortable) */}
      {sortedSpecials.map((node) => (
        <SortableContext key={node.mailbox.id} items={[node.mailbox.id]} strategy={verticalListSortingStrategy}>
          <SortableMailboxItem node={node} accountId={account.id} depth={0} parentName="" />
        </SortableContext>
      ))}

      {/* user folders (sortable) */}
      {others.length > 0 && (
        <>
          {sortedSpecials.length > 0 && <Separator size="4" my="1" />}
          <SortableContext
            items={others.map((n) => n.mailbox.id)}
            strategy={verticalListSortingStrategy}
          >
            {others.map((node) => (
              <SortableMailboxItem
                key={node.mailbox.id}
                node={node}
                accountId={account.id}
                depth={0}
                parentName=""
              />
            ))}
          </SortableContext>
        </>
      )}
    </Box>
  )
}

// ── Sidebar ───────────────────────────────────────────────────────────────────

export default function Sidebar() {
  const { openCompose } = useApp()
  const t = useT()
  const { accountId: routeAccountId } = useParams()

  const { data: accounts } = useQuery({
    queryKey: ['accounts'],
    queryFn: listAccounts,
  })

  // Compose from the account being viewed, else the first account.
  const composeAccountId =
    (routeAccountId && accounts?.some((a) => a.id === routeAccountId) ? routeAccountId : accounts?.[0]?.id) ?? ''

  return (
    <Flex
      direction="column"
      style={{
        width: 220,
        minWidth: 220,
        height: '100vh',
        background: 'var(--gray-1)',
        borderRight: '1px solid var(--gray-4)',
        padding: 'var(--space-2)',
        overflowY: 'auto',
      }}
      gap="3"
    >
      <Box px="1" pt="1">
        <Button
          size="2"
          onClick={() => void openCompose({ accountId: composeAccountId })}
          style={{ width: '100%', cursor: 'pointer' }}
        >
          {t('Compose')}
        </Button>
      </Box>

      <Separator size="4" />

      <Flex direction="column" gap="3">
        {accounts?.map((account) => (
          <AccountSection key={account.id} account={account} />
        ))}
      </Flex>

      <Separator size="4" />

      <Flex direction="column" gap="1">
        <NavLink to="/search" style={{ textDecoration: 'none' }}>
          {({ isActive }) => (
            <Box
              style={{
                borderRadius: 'var(--radius-2)',
                background: isActive ? 'var(--accent-3)' : 'transparent',
                padding: '2px var(--space-2)',
                cursor: 'pointer',
              }}
            >
              <Text size="1" style={{ color: isActive ? 'var(--accent-11)' : 'var(--gray-11)' }}>
                🔍 {t('Search')}
              </Text>
            </Box>
          )}
        </NavLink>
        <NavLink to="/accounts" style={{ textDecoration: 'none' }}>
          {({ isActive }) => (
            <Box
              style={{
                borderRadius: 'var(--radius-2)',
                background: isActive ? 'var(--accent-3)' : 'transparent',
                padding: '2px var(--space-2)',
                cursor: 'pointer',
              }}
            >
              <Text size="1" style={{ color: isActive ? 'var(--accent-11)' : 'var(--gray-11)' }}>
                ⚙️ {t('Accounts')}
              </Text>
            </Box>
          )}
        </NavLink>
        <NavLink to="/filters" style={{ textDecoration: 'none' }}>
          {({ isActive }) => (
            <Box
              style={{
                borderRadius: 'var(--radius-2)',
                background: isActive ? 'var(--accent-3)' : 'transparent',
                padding: '2px var(--space-2)',
                cursor: 'pointer',
              }}
            >
              <Text size="1" style={{ color: isActive ? 'var(--accent-11)' : 'var(--gray-11)' }}>
                🗂️ {t('Filters')}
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
                padding: '2px var(--space-2)',
                cursor: 'pointer',
              }}
            >
              <Text size="1" style={{ color: isActive ? 'var(--accent-11)' : 'var(--gray-11)' }}>
                🔔 {t('Notifications')}
              </Text>
            </Box>
          )}
        </NavLink>
      </Flex>
    </Flex>
  )
}
