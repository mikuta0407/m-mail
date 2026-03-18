import { useState, useCallback } from 'react'
import { NavLink, useParams } from 'react-router-dom'
import { Box, Flex, Text, Badge, Separator } from '@radix-ui/themes'
import {
  DndContext,
  closestCenter,
  PointerSensor,
  useSensor,
  useSensors,
} from '@dnd-kit/core'
import type { DragEndEvent } from '@dnd-kit/core'
import {
  SortableContext,
  verticalListSortingStrategy,
  useSortable,
  arrayMove,
} from '@dnd-kit/sortable'
import { CSS } from '@dnd-kit/utilities'
import { useQuery } from '@tanstack/react-query'
import { listAccounts } from '../../api/accounts'
import { listMailboxes } from '../../api/mailboxes'
import { useApp } from '../../store/AppContext'
import type { Account, Mailbox } from '../../api/types'

// ── Tree types ───────────────────────────────────────────────────────────────

interface MailboxTreeNode {
  mailbox: Mailbox
  displayName: string
  children: MailboxTreeNode[]
}

// ── Special folder metadata ──────────────────────────────────────────────────

const SPECIAL_ATTRS: Record<string, { order: number; icon: string }> = {
  '\\inbox':   { order: 0, icon: '📥' },
  '\\sent':    { order: 1, icon: '📤' },
  '\\drafts':  { order: 2, icon: '📝' },
  '\\trash':   { order: 3, icon: '🗑️' },
  '\\junk':    { order: 4, icon: '⚠️' },
  '\\archive': { order: 5, icon: '📦' },
}

const SPECIAL_NAMES: Record<string, { order: number; icon: string }> = {
  inbox:     { order: 0, icon: '📥' },
  sent:      { order: 1, icon: '📤' },
  'sent items': { order: 1, icon: '📤' },
  drafts:    { order: 2, icon: '📝' },
  trash:     { order: 3, icon: '🗑️' },
  deleted:   { order: 3, icon: '🗑️' },
  junk:      { order: 4, icon: '⚠️' },
  spam:      { order: 4, icon: '⚠️' },
  archive:   { order: 5, icon: '📦' },
}

function getSpecialMeta(m: Mailbox): { order: number; icon: string } | null {
  for (const attr of m.attributes ?? []) {
    const meta = SPECIAL_ATTRS[attr.toLowerCase()]
    if (meta) return meta
  }
  const meta = SPECIAL_NAMES[m.name.split('/').pop()!.toLowerCase()]
  return meta ?? null
}

// ── Tree building ─────────────────────────────────────────────────────────────

function buildTree(mailboxes: Mailbox[]): MailboxTreeNode[] {
  const nodeMap = new Map<string, MailboxTreeNode>()
  const roots: MailboxTreeNode[] = []

  const sorted = [...mailboxes].sort((a, b) => a.name.localeCompare(b.name))

  for (const mb of sorted) {
    const parts = mb.name.split('/')
    const displayName = parts[parts.length - 1]
    const node: MailboxTreeNode = { mailbox: mb, displayName, children: [] }
    nodeMap.set(mb.name, node)

    if (parts.length > 1) {
      const parentName = parts.slice(0, -1).join('/')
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
  // append any nodes not in saved order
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
  return localStorage.getItem(collapseKey(accountId, mailboxName)) === 'true'
}
function saveCollapsed(accountId: string, mailboxName: string, value: boolean) {
  localStorage.setItem(collapseKey(accountId, mailboxName), String(value))
}

function loadOrder(accountId: string, parentName: string): string[] {
  try {
    const raw = localStorage.getItem(sortKey(accountId, parentName))
    return raw ? JSON.parse(raw) : []
  } catch {
    return []
  }
}
function saveOrder(accountId: string, parentName: string, ids: string[]) {
  localStorage.setItem(sortKey(accountId, parentName), JSON.stringify(ids))
}

// ── Sortable mailbox item ─────────────────────────────────────────────────────

function SortableMailboxItem({
  node,
  accountId,
  depth,
}: {
  node: MailboxTreeNode
  accountId: string
  depth: number
}) {
  const { mailboxId: activeMailboxId } = useParams()
  const isActive = activeMailboxId === node.mailbox.id
  const hasChildren = node.children.length > 0
  const meta = getSpecialMeta(node.mailbox)
  const childSensors = useSortableSensors()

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
    useSortable({ id: node.mailbox.id })

  const style = {
    transform: CSS.Transform.toString(transform),
    transition,
    opacity: isDragging ? 0.4 : 1,
  }

  const [childOrder, setChildOrder] = useState<string[]>(() =>
    loadOrder(accountId, node.mailbox.name)
  )
  const orderedChildren = applyOrder(node.children, childOrder)

  function handleChildDragEnd(event: DragEndEvent) {
    const { active, over } = event
    if (!over || active.id === over.id) return
    const ids = orderedChildren.map((n) => n.mailbox.id)
    const oldIndex = ids.indexOf(String(active.id))
    const newIndex = ids.indexOf(String(over.id))
    const next = arrayMove(ids, oldIndex, newIndex)
    setChildOrder(next)
    saveOrder(accountId, node.mailbox.name, next)
  }

  return (
    <Box ref={setNodeRef} style={style}>
      <NavLink to={`/mailbox/${accountId}/${node.mailbox.id}`} style={{ textDecoration: 'none' }}>
        <Flex
          align="center"
          justify="between"
          style={{
            paddingLeft: `calc(var(--space-2) + ${depth * 14}px)`,
            paddingRight: 'var(--space-2)',
            paddingTop: 2,
            paddingBottom: 2,
            borderRadius: 'var(--radius-2)',
            background: isActive ? 'var(--accent-3)' : 'transparent',
            cursor: 'pointer',
            userSelect: 'none',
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
                color: isActive ? 'var(--accent-11)' : 'var(--gray-12)',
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
      </NavLink>

      {/* children */}
      {hasChildren && !collapsed && (
        <DndContext
          sensors={childSensors}
          collisionDetection={closestCenter}
          onDragEnd={handleChildDragEnd}
        >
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
              />
            ))}
          </SortableContext>
        </DndContext>
      )}
    </Box>
  )
}

// ── Sensor hook (extracted to avoid hook-in-callback violation) ───────────────

function useSortableSensors() {
  return useSensors(useSensor(PointerSensor, { activationConstraint: { distance: 5 } }))
}

// ── Account section ───────────────────────────────────────────────────────────

function AccountSection({ account }: { account: Account }) {
  const sensors = useSortableSensors()

  const { data: mailboxes } = useQuery({
    queryKey: ['mailboxes', account.id],
    queryFn: () => listMailboxes(account.id),
  })

  const tree = mailboxes ? buildTree(mailboxes) : []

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

  function handleDragEnd(event: DragEndEvent) {
    const { active, over } = event
    if (!over || active.id === over.id) return
    const ids = ordered.map((n) => n.mailbox.id)
    const oldIndex = ids.indexOf(String(active.id))
    const newIndex = ids.indexOf(String(over.id))
    const next = arrayMove(ids, oldIndex, newIndex)
    setRootOrder(next)
    saveOrder(account.id, '', next)
  }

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
        <DndContext key={node.mailbox.id} sensors={sensors} collisionDetection={closestCenter} onDragEnd={() => {}}>
          <SortableContext items={[node.mailbox.id]} strategy={verticalListSortingStrategy}>
            <SortableMailboxItem node={node} accountId={account.id} depth={0} />
          </SortableContext>
        </DndContext>
      ))}

      {/* user folders (sortable) */}
      {others.length > 0 && (
        <>
          {sortedSpecials.length > 0 && <Separator size="4" my="1" />}
          <DndContext sensors={sensors} collisionDetection={closestCenter} onDragEnd={handleDragEnd}>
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
                />
              ))}
            </SortableContext>
          </DndContext>
        </>
      )}
    </Box>
  )
}

// ── Sidebar ───────────────────────────────────────────────────────────────────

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
        padding: 'var(--space-2)',
        overflowY: 'auto',
      }}
      gap="3"
    >
      <Box px="1" pt="1">
        <Box
          onClick={() => openCompose({ accountId: firstAccountId })}
          style={{
            width: '100%',
            padding: '5px 12px',
            borderRadius: 'var(--radius-2)',
            background: 'var(--accent-9)',
            color: 'white',
            fontSize: 13,
            fontWeight: 500,
            cursor: 'pointer',
            textAlign: 'center',
          }}
        >
          Compose
        </Box>
      </Box>

      <Separator size="4" />

      <Flex direction="column" gap="3">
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
                padding: '2px var(--space-2)',
                cursor: 'pointer',
              }}
            >
              <Text size="1" style={{ color: isActive ? 'var(--accent-11)' : 'var(--gray-11)' }}>
                ⚙️ Accounts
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
                🔔 Notifications
              </Text>
            </Box>
          )}
        </NavLink>
      </Flex>
    </Flex>
  )
}
