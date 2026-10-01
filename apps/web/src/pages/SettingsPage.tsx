import { useState, type CSSProperties } from 'react'
import { useQuery, useMutation, useQueryClient, useQueries } from '@tanstack/react-query'
import {
  Box, Flex, Heading, Text, Switch, Separator, Spinner,
  Button, Dialog, TextField, TextArea, IconButton, Badge,
  SegmentedControl, Callout,
} from '@radix-ui/themes'
import { listNotificationPrefs, updateNotificationPref } from '../api/settings'
import { listSignatures, createSignature, updateSignature, deleteSignature } from '../api/signatures'
import { listFilters, createFilter, updateFilter, deleteFilter } from '../api/filters'
import { listAccounts } from '../api/accounts'
import { listMailboxes } from '../api/mailboxes'
import { getAdminSettings, updateAdminSettings } from '../api/admin'
import type { Signature } from '../api/signatures'
import type {
  Account,
  FilterCondition,
  FilterConditionField,
  FilterMatchMode,
  FilterRequest,
  Mailbox,
  MailFilter,
  NotificationPref,
} from '../api/types'
import { useApp } from '../store/AppContext'
import type { ColorScheme, LayoutMode } from '../store/AppContext'

async function requestDesktopPermission(): Promise<boolean> {
  if (!('Notification' in window)) return false
  if (Notification.permission === 'granted') return true
  if (Notification.permission === 'denied') return false
  const result = await Notification.requestPermission()
  return result === 'granted'
}

// ── Signature editor dialog ──────────────────────────────────────────────────

function SignatureDialog({
  sig,
  onClose,
}: {
  sig: Signature | null  // null = create new
  onClose: () => void
}) {
  const queryClient = useQueryClient()
  const [name, setName] = useState(sig?.name ?? '')
  const [body, setBody] = useState(sig?.body ?? '')
  const [isDefault, setIsDefault] = useState(sig?.is_default ?? false)
  const [error, setError] = useState<string | null>(null)

  const saveMutation = useMutation({
    mutationFn: () =>
      sig
        ? updateSignature(sig.id, { name, body, is_default: isDefault })
        : createSignature({ name, body, is_default: isDefault }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['signatures'] })
      onClose()
    },
    onError: (e: Error) => setError(e.message),
  })

  return (
    <Dialog.Root open onOpenChange={(open) => !open && onClose()}>
      <Dialog.Content style={{ maxWidth: 500 }}>
        <Dialog.Title>{sig ? 'Edit Signature' : 'New Signature'}</Dialog.Title>
        <Flex direction="column" gap="3" mt="3">
          <Box>
            <Text as="label" size="2" weight="medium">Name</Text>
            <TextField.Root
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="My signature"
              mt="1"
            />
          </Box>
          <Box>
            <Text as="label" size="2" weight="medium">Body</Text>
            <TextArea
              value={body}
              onChange={(e) => setBody(e.target.value)}
              placeholder="-- &#10;Your name"
              rows={6}
              mt="1"
            />
          </Box>
          <Flex align="center" justify="between">
            <Text size="2">Set as default</Text>
            <Switch checked={isDefault} onCheckedChange={setIsDefault} />
          </Flex>
          {error && <Text size="2" color="red">{error}</Text>}
          <Flex gap="2" justify="end">
            <Dialog.Close>
              <Button variant="soft" color="gray">Cancel</Button>
            </Dialog.Close>
            <Button onClick={() => saveMutation.mutate()} loading={saveMutation.isPending}>
              Save
            </Button>
          </Flex>
        </Flex>
      </Dialog.Content>
    </Dialog.Root>
  )
}

// ── Filter editor dialog ────────────────────────────────────────────────────

const MAX_FILTER_CONDITIONS = 64

const CONDITION_FIELD_OPTIONS: { value: FilterConditionField; label: string }[] = [
  { value: 'mailbox', label: 'Mailbox' },
  { value: 'from', label: 'From' },
  { value: 'to', label: 'To' },
  { value: 'subject', label: 'Subject' },
  { value: 'header', label: 'Header' },
]

const selectStyle: CSSProperties = {
  height: 30,
  border: '1px solid var(--gray-7)',
  borderRadius: 'var(--radius-2)',
  background: 'var(--color-panel-solid)',
  color: 'var(--gray-12)',
  padding: '0 8px',
}

function mailboxName(mailboxID: string, mailboxNameByID: Map<string, string>): string {
  return mailboxNameByID.get(mailboxID) ?? mailboxID
}

function defaultMailboxCondition(mailboxes: Mailbox[]): FilterCondition {
  return { field: 'mailbox', value: mailboxes[0]?.id ?? '', sort_order: 0 }
}

function conditionSummary(condition: FilterCondition, mailboxNameByID: Map<string, string>): string {
  if (condition.field === 'mailbox') return `Mailbox is ${mailboxName(condition.value, mailboxNameByID)}`
  if (condition.field === 'header') return `${condition.header_name || 'Header'} contains ${condition.value}`
  const label = CONDITION_FIELD_OPTIONS.find((o) => o.value === condition.field)?.label ?? condition.field
  return `${label} contains ${condition.value}`
}

function FilterDialog({
  filter,
  accounts,
  mailboxesByAccount,
  onClose,
}: {
  filter: MailFilter | null
  accounts: Account[]
  mailboxesByAccount: Map<string, Mailbox[]>
  onClose: () => void
}) {
  const queryClient = useQueryClient()
  const initialAccountID = filter?.account_id ?? accounts[0]?.id ?? ''
  const initialMailboxes = mailboxesByAccount.get(initialAccountID) ?? []
  const [name, setName] = useState(filter?.name ?? '')
  const [enabled, setEnabled] = useState(filter?.enabled ?? true)
  const [accountID, setAccountID] = useState(initialAccountID)
  const [targetMailboxID, setTargetMailboxID] = useState(filter?.target_mailbox_id ?? initialMailboxes[0]?.id ?? '')
  const [matchMode, setMatchMode] = useState<FilterMatchMode>(filter?.match_mode ?? 'all')
  const [conditions, setConditions] = useState<FilterCondition[]>(
    filter?.conditions?.length ? filter.conditions : [defaultMailboxCondition(initialMailboxes)],
  )
  const [error, setError] = useState<string | null>(null)

  const accountMailboxes = mailboxesByAccount.get(accountID) ?? []

  const saveMutation = useMutation({
    mutationFn: () => {
      const payload: FilterRequest = {
        account_id: accountID,
        name,
        enabled,
        match_mode: matchMode,
        target_mailbox_id: targetMailboxID,
        sort_order: filter?.sort_order ?? 0,
        conditions: conditions.map((condition, index) => ({
          field: condition.field,
          header_name: condition.field === 'header' ? condition.header_name ?? '' : '',
          value: condition.value,
          sort_order: index,
        })),
      }
      return filter ? updateFilter(filter.id, payload) : createFilter(payload)
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['filters'] })
      onClose()
    },
    onError: (e: Error) => setError(e.message),
  })

  function handleAccountChange(nextAccountID: string) {
    const nextMailboxes = mailboxesByAccount.get(nextAccountID) ?? []
    setAccountID(nextAccountID)
    setTargetMailboxID(nextMailboxes[0]?.id ?? '')
    setConditions([defaultMailboxCondition(nextMailboxes)])
  }

  function updateCondition(index: number, patch: Partial<FilterCondition>) {
    setConditions((prev) => prev.map((condition, i) => {
      if (i !== index) return condition
      const next = { ...condition, ...patch }
      if (patch.field) {
        next.header_name = patch.field === 'header' ? condition.header_name ?? '' : ''
        next.value = patch.field === 'mailbox' ? accountMailboxes[0]?.id ?? '' : ''
      }
      return next
    }))
  }

  function addCondition() {
    if (conditions.length >= MAX_FILTER_CONDITIONS) return
    setConditions((prev) => [...prev, { field: 'from', value: '', sort_order: prev.length }])
  }

  function removeCondition(index: number) {
    setConditions((prev) => prev.filter((_, i) => i !== index))
  }

  return (
    <Dialog.Root open onOpenChange={(open) => !open && onClose()}>
      <Dialog.Content style={{ maxWidth: 760 }}>
        <Dialog.Title>{filter ? 'Edit Filter' : 'New Filter'}</Dialog.Title>
        <Flex direction="column" gap="3" mt="3">
          <Flex gap="3" align="end" wrap="wrap">
            <Box style={{ flex: '1 1 220px' }}>
              <Text as="label" size="2" weight="medium">Name</Text>
              <TextField.Root value={name} onChange={(e) => setName(e.target.value)} placeholder="Move invoices" mt="1" />
            </Box>
            <Box>
              <Text as="label" size="2" weight="medium">Account</Text>
              <Box mt="1">
                <select value={accountID} onChange={(e) => handleAccountChange(e.target.value)} style={{ ...selectStyle, minWidth: 180 }}>
                  {accounts.map((account) => (
                    <option key={account.id} value={account.id}>{account.display_name || account.username}</option>
                  ))}
                </select>
              </Box>
            </Box>
            <Flex align="center" gap="2" style={{ height: 30 }}>
              <Text size="2">Enabled</Text>
              <Switch checked={enabled} onCheckedChange={setEnabled} />
            </Flex>
          </Flex>

          <Flex gap="3" align="end" wrap="wrap">
            <Box>
              <Text as="label" size="2" weight="medium">Match</Text>
              <Box mt="1">
                <select value={matchMode} onChange={(e) => setMatchMode(e.target.value as FilterMatchMode)} style={selectStyle}>
                  <option value="all">All conditions</option>
                  <option value="any">Any condition</option>
                </select>
              </Box>
            </Box>
            <Box style={{ flex: '1 1 220px' }}>
              <Text as="label" size="2" weight="medium">Move to</Text>
              <Box mt="1">
                <select value={targetMailboxID} onChange={(e) => setTargetMailboxID(e.target.value)} style={{ ...selectStyle, width: '100%' }}>
                  {accountMailboxes.map((mailbox) => (
                    <option key={mailbox.id} value={mailbox.id}>{mailbox.name}</option>
                  ))}
                </select>
              </Box>
            </Box>
          </Flex>

          <Box>
            <Flex align="center" justify="between" mb="2">
              <Text size="2" weight="medium">Conditions</Text>
              <Button size="1" variant="soft" onClick={addCondition} disabled={conditions.length >= MAX_FILTER_CONDITIONS}>
                Add Condition
              </Button>
            </Flex>
            <Flex direction="column" gap="2">
              {conditions.map((condition, index) => (
                <Flex key={index} gap="2" align="center" wrap="wrap">
                  <select
                    value={condition.field}
                    onChange={(e) => updateCondition(index, { field: e.target.value as FilterConditionField })}
                    style={selectStyle}
                  >
                    {CONDITION_FIELD_OPTIONS.map((option) => (
                      <option key={option.value} value={option.value}>{option.label}</option>
                    ))}
                  </select>
                  {condition.field === 'header' && (
                    <TextField.Root
                      value={condition.header_name ?? ''}
                      onChange={(e) => updateCondition(index, { header_name: e.target.value })}
                      placeholder="Header name"
                      style={{ width: 150 }}
                    />
                  )}
                  {condition.field === 'mailbox' ? (
                    <select
                      value={condition.value}
                      onChange={(e) => updateCondition(index, { value: e.target.value })}
                      style={{ ...selectStyle, minWidth: 220 }}
                    >
                      {accountMailboxes.map((mailbox) => (
                        <option key={mailbox.id} value={mailbox.id}>{mailbox.name}</option>
                      ))}
                    </select>
                  ) : (
                    <TextField.Root
                      value={condition.value}
                      onChange={(e) => updateCondition(index, { value: e.target.value })}
                      placeholder="Contains"
                      style={{ flex: '1 1 180px' }}
                    />
                  )}
                  <IconButton variant="ghost" size="1" color="red" onClick={() => removeCondition(index)} disabled={conditions.length <= 1}>
                    x
                  </IconButton>
                </Flex>
              ))}
            </Flex>
            <Text size="1" color="gray" mt="2" as="p">{conditions.length}/{MAX_FILTER_CONDITIONS} conditions</Text>
          </Box>

          {error && <Text size="2" color="red">{error}</Text>}
          {accountMailboxes.length === 0 && <Text size="2" color="red">No mailboxes are available for this account.</Text>}
          <Flex gap="2" justify="end">
            <Dialog.Close>
              <Button variant="soft" color="gray">Cancel</Button>
            </Dialog.Close>
            <Button onClick={() => saveMutation.mutate()} loading={saveMutation.isPending} disabled={accountMailboxes.length === 0}>
              Save
            </Button>
          </Flex>
        </Flex>
      </Dialog.Content>
    </Dialog.Root>
  )
}

// ── Main settings page ───────────────────────────────────────────────────────

const LAYOUT_OPTIONS: { mode: LayoutMode; label: string; description: string }[] = [
  { mode: 'three-pane',      label: '3-pane',        description: 'Folder / List / Message side by side' },
  { mode: 'two-pane-switch', label: '2-pane switch',  description: 'List and message switch views' },
  { mode: 'two-pane-split',  label: '2-pane split',   description: 'List on top, message below' },
]

// ── Admin section (instance-wide settings, admins only) ─────────────────────

function AdminSection() {
  const queryClient = useQueryClient()
  const { data: settings, isLoading } = useQuery({
    queryKey: ['admin-settings'],
    queryFn: getAdminSettings,
  })
  const updateMutation = useMutation({
    mutationFn: updateAdminSettings,
    onSuccess: (data) => {
      queryClient.setQueryData(['admin-settings'], data)
      queryClient.invalidateQueries({ queryKey: ['registration'] })
    },
  })

  return (
    <>
      <Separator size="4" my="5" />
      <Heading size="5" mb="3">Administration</Heading>
      {isLoading || !settings ? (
        <Spinner size="2" />
      ) : (
        <>
          <Flex align="center" justify="between" mb="2">
            <Box>
              <Text size="2" weight="medium">Allow new user registration</Text>
              <Text size="1" color="gray" as="p">
                Lets anyone who can reach this server create an account.
              </Text>
            </Box>
            <Switch
              checked={settings.registration_enabled}
              disabled={settings.registration_locked || updateMutation.isPending}
              onCheckedChange={(checked) => updateMutation.mutate({ registration_enabled: checked })}
            />
          </Flex>
          {settings.registration_locked && (
            <Callout.Root color="gray" size="1" mb="2">
              <Callout.Text>
                Fixed by the ALLOW_REGISTRATION environment variable. Unset it to control this here.
              </Callout.Text>
            </Callout.Root>
          )}
          {updateMutation.isError && (
            <Text size="2" color="red">{(updateMutation.error as Error).message}</Text>
          )}
        </>
      )}
    </>
  )
}

export default function SettingsPage() {
  const queryClient = useQueryClient()
  const { colorScheme, setColorScheme, layoutMode, setLayoutMode, blockRemoteImages, setBlockRemoteImages, user } = useApp()

  // Notifications
  const { data: prefs, isLoading: prefsLoading } = useQuery({
    queryKey: ['notification-prefs'],
    queryFn: listNotificationPrefs,
  })
  const updatePrefMutation = useMutation({
    mutationFn: ({ mailboxId, pref }: { mailboxId: string; pref: { notify_enabled: boolean; desktop_enabled: boolean } }) =>
      updateNotificationPref(mailboxId, pref),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['notification-prefs'] }),
  })

  const { data: accounts = [] } = useQuery({
    queryKey: ['accounts'],
    queryFn: listAccounts,
  })
  const mailboxQueries = useQueries({
    queries: accounts.map((account) => ({
      queryKey: ['mailboxes', account.id],
      queryFn: () => listMailboxes(account.id),
    })),
  })
  const mailboxesByAccount = new Map<string, Mailbox[]>()
  const mailboxNameByID = new Map<string, string>()
  accounts.forEach((account, index) => {
    const mailboxes = mailboxQueries[index]?.data ?? []
    mailboxesByAccount.set(account.id, mailboxes)
    mailboxes.forEach((mailbox) => mailboxNameByID.set(mailbox.id, mailbox.name))
  })

  const { data: filters = [], isLoading: filtersLoading } = useQuery({
    queryKey: ['filters'],
    queryFn: listFilters,
  })
  const deleteFilterMutation = useMutation({
    mutationFn: (id: string) => deleteFilter(id),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['filters'] }),
  })
  const [editingFilter, setEditingFilter] = useState<MailFilter | null | 'new'>(null)

  async function handleDesktopToggle(pref: NotificationPref, checked: boolean) {
    if (checked) {
      const granted = await requestDesktopPermission()
      if (!granted) return
    }
    updatePrefMutation.mutate({ mailboxId: pref.mailbox_id, pref: { notify_enabled: pref.notify_enabled, desktop_enabled: checked } })
  }

  // Signatures
  const { data: signatures = [], isLoading: sigsLoading } = useQuery({
    queryKey: ['signatures'],
    queryFn: listSignatures,
  })
  const deleteMutation = useMutation({
    mutationFn: (id: string) => deleteSignature(id),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['signatures'] }),
  })
  const [editingSig, setEditingSig] = useState<Signature | null | 'new'>(null)
  const [notifOpen, setNotifOpen] = useState(false)

  return (
    <Box p="5" style={{ maxWidth: 640, overflowY: 'auto', height: '100%' }}>

      {/* ── Appearance ── */}
      <Heading size="5" mb="3">Appearance</Heading>
      <Flex align="center" justify="between" mb="2">
        <Box>
          <Text size="2" weight="medium">Color scheme</Text>
          <Text size="1" color="gray">Choose light, dark, or follow system setting</Text>
        </Box>
        <SegmentedControl.Root
          value={colorScheme}
          onValueChange={(v) => setColorScheme(v as ColorScheme)}
          size="2"
        >
          <SegmentedControl.Item value="light">Light</SegmentedControl.Item>
          <SegmentedControl.Item value="system">Auto</SegmentedControl.Item>
          <SegmentedControl.Item value="dark">Dark</SegmentedControl.Item>
        </SegmentedControl.Root>
      </Flex>

      <Flex align="center" justify="between" mb="2" mt="3">
        <Box>
          <Text size="2" weight="medium">Layout mode</Text>
          <Text size="1" color="gray">
            {LAYOUT_OPTIONS.find((o) => o.mode === layoutMode)?.description}
          </Text>
        </Box>
        <SegmentedControl.Root
          value={layoutMode}
          onValueChange={(v) => setLayoutMode(v as LayoutMode)}
          size="2"
        >
          {LAYOUT_OPTIONS.map(({ mode, label }) => (
            <SegmentedControl.Item key={mode} value={mode}>{label}</SegmentedControl.Item>
          ))}
        </SegmentedControl.Root>
      </Flex>

      <Flex align="center" justify="between" mb="2" mt="3">
        <Box>
          <Text size="2" weight="medium">Block remote images</Text>
          <Text size="1" color="gray">Do not load external images in HTML emails until allowed</Text>
        </Box>
        <Switch checked={blockRemoteImages} onCheckedChange={setBlockRemoteImages} />
      </Flex>

      <Separator size="4" my="4" />

      {/* ── Signatures ── */}
      <Flex justify="between" align="center" mb="3">
        <Heading size="5">Signatures</Heading>
        <Button size="2" variant="soft" onClick={() => setEditingSig('new')}>
          + New Signature
        </Button>
      </Flex>

      {sigsLoading ? (
        <Spinner size="2" />
      ) : signatures.length === 0 ? (
        <Text color="gray" size="2">No signatures yet.</Text>
      ) : (
        <Flex direction="column" gap="2" mb="4">
          {signatures.map((sig) => (
            <Box
              key={sig.id}
              style={{
                border: '1px solid var(--gray-5)',
                borderRadius: 'var(--radius-2)',
                padding: 'var(--space-3)',
              }}
            >
              <Flex justify="between" align="start">
                <Flex align="center" gap="2">
                  <Text size="2" weight="medium">{sig.name}</Text>
                  {sig.is_default && <Badge color="blue" size="1">Default</Badge>}
                </Flex>
                <Flex gap="1">
                  <IconButton variant="ghost" size="1" onClick={() => setEditingSig(sig)}>✏️</IconButton>
                  <IconButton
                    variant="ghost"
                    size="1"
                    color="red"
                    onClick={() => deleteMutation.mutate(sig.id)}
                  >
                    🗑️
                  </IconButton>
                </Flex>
              </Flex>
              <Text
                size="1"
                color="gray"
                style={{ whiteSpace: 'pre-wrap', marginTop: 'var(--space-1)', display: 'block' }}
              >
                {sig.body}
              </Text>
            </Box>
          ))}
        </Flex>
      )}

      <Separator size="4" my="4" />

      {/* ── Filters ── */}
      <Flex justify="between" align="center" mb="3">
        <Heading size="5">Filters</Heading>
        <Button size="2" variant="soft" onClick={() => setEditingFilter('new')} disabled={accounts.length === 0}>
          + New Filter
        </Button>
      </Flex>

      {filtersLoading ? (
        <Spinner size="2" />
      ) : filters.length === 0 ? (
        <Text color="gray" size="2">No filters yet.</Text>
      ) : (
        <Flex direction="column" gap="2" mb="4">
          {filters.map((filter) => {
            const account = accounts.find((item) => item.id === filter.account_id)
            const summaries = filter.conditions.map((condition) => conditionSummary(condition, mailboxNameByID))
            return (
              <Box
                key={filter.id}
                style={{
                  border: '1px solid var(--gray-5)',
                  borderRadius: 'var(--radius-2)',
                  padding: 'var(--space-3)',
                }}
              >
                <Flex justify="between" align="start" gap="3">
                  <Box style={{ minWidth: 0 }}>
                    <Flex align="center" gap="2" wrap="wrap">
                      <Text size="2" weight="medium">{filter.name}</Text>
                      <Badge color={filter.enabled ? 'green' : 'gray'} size="1">{filter.enabled ? 'Enabled' : 'Disabled'}</Badge>
                      <Badge color="blue" size="1">{filter.match_mode === 'all' ? 'AND' : 'OR'}</Badge>
                    </Flex>
                    <Text size="1" color="gray" as="p" mt="1">
                      {(account?.display_name || account?.username || filter.account_id)} to {mailboxName(filter.target_mailbox_id, mailboxNameByID)}
                    </Text>
                    <Text size="1" color="gray" as="p" mt="1">
                      {summaries.join(filter.match_mode === 'all' ? ' AND ' : ' OR ')}
                    </Text>
                  </Box>
                  <Flex gap="1" style={{ flexShrink: 0 }}>
                    <IconButton variant="ghost" size="1" onClick={() => setEditingFilter(filter)}>Edit</IconButton>
                    <IconButton variant="ghost" size="1" color="red" onClick={() => deleteFilterMutation.mutate(filter.id)}>
                      Delete
                    </IconButton>
                  </Flex>
                </Flex>
              </Box>
            )
          })}
        </Flex>
      )}

      <Separator size="4" my="4" />

      {/* ── Notifications ── */}
      <Flex align="center" justify="between" mb={notifOpen ? '2' : '0'}>
        <Heading size="5">Notifications</Heading>
        <button
          onClick={() => setNotifOpen((v) => !v)}
          style={{ background: 'none', border: 'none', cursor: 'pointer', fontSize: 13, color: 'var(--gray-10)', padding: '0 4px' }}
        >
          {notifOpen ? '▼' : '▶'}
        </button>
      </Flex>
      {notifOpen && (
        <>
          <Text size="2" color="gray" as="p" mb="3">
            Enable notifications per folder to receive alerts when new mail arrives.
            Folders with notifications enabled are monitored in real-time via IMAP IDLE.
          </Text>
          {typeof Notification !== 'undefined' && Notification.permission === 'denied' && (
            <Callout.Root color="red" mb="3" size="1">
              <Callout.Text>
                Desktop notification permission was denied. Please allow notifications for this site in your browser settings.
              </Callout.Text>
            </Callout.Root>
          )}
          {prefsLoading ? (
            <Spinner size="2" />
          ) : (
            <>
              {prefs?.map((pref: NotificationPref) => (
                <Box key={pref.mailbox_id} mb="4">
                  <Text weight="medium" size="3">{pref.mailbox_name}</Text>
                  <Separator size="4" my="2" />
                  <Flex direction="column" gap="3">
                    <Flex justify="between" align="center">
                      <Box>
                        <Text size="2" weight="medium">New mail notifications</Text>
                        <Text size="1" color="gray">Get notified when new mail arrives</Text>
                      </Box>
                      <Switch
                        checked={pref.notify_enabled}
                        onCheckedChange={(checked) =>
                          updatePrefMutation.mutate({ mailboxId: pref.mailbox_id, pref: { notify_enabled: checked, desktop_enabled: pref.desktop_enabled } })
                        }
                      />
                    </Flex>
                    <Flex justify="between" align="center">
                      <Box>
                        <Text size="2" weight="medium">Desktop notifications</Text>
                        <Text size="1" color="gray">Browser desktop notifications (requires permission)</Text>
                      </Box>
                      <Switch
                        checked={pref.desktop_enabled}
                        disabled={!pref.notify_enabled}
                        onCheckedChange={(checked) => handleDesktopToggle(pref, checked)}
                      />
                    </Flex>
                  </Flex>
                </Box>
              ))}
              {!prefs?.length && (
                <Text color="gray">No mailboxes configured. Add a mail account first.</Text>
              )}
            </>
          )}
        </>
      )}

      {user?.is_admin && <AdminSection />}

      {/* Signature editor dialog */}
      {editingSig !== null && (
        <SignatureDialog
          sig={editingSig === 'new' ? null : editingSig}
          onClose={() => setEditingSig(null)}
        />
      )}
      {editingFilter !== null && (
        <FilterDialog
          filter={editingFilter === 'new' ? null : editingFilter}
          accounts={accounts}
          mailboxesByAccount={mailboxesByAccount}
          onClose={() => setEditingFilter(null)}
        />
      )}
    </Box>
  )
}
