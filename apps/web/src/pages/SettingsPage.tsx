import { useState, type CSSProperties, type ReactNode } from 'react'
import { DndContext, closestCenter, PointerSensor, useSensor, useSensors } from '@dnd-kit/core'
import type { DragEndEvent } from '@dnd-kit/core'
import { SortableContext, verticalListSortingStrategy, useSortable, arrayMove } from '@dnd-kit/sortable'
import { CSS } from '@dnd-kit/utilities'
import { useQuery, useMutation, useQueryClient, useQueries } from '@tanstack/react-query'
import {
  Box, Flex, Heading, Text, Switch, Separator, Spinner,
  Button, Dialog, TextField, TextArea, IconButton, Badge,
  SegmentedControl, Callout, AlertDialog,
} from '@radix-ui/themes'
import { listNotificationPrefs, updateNotificationPref } from '../api/settings'
import { listSignatures, createSignature, updateSignature, deleteSignature } from '../api/signatures'
import {
  listFilters, createFilter, updateFilter, deleteFilter, runFilter, exportFilters, importFilters, reorderFilters, runAllFilters,
} from '../api/filters'
import type { FilterImportResult } from '../api/filters'
import { isAPIError } from '../api/client'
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
import { isNoselect } from '../utils/mailbox'
import { t, useLanguagePref, useT } from '../i18n'
import type { LanguagePref } from '../i18n'
import { filterRunMessage, finishFilterRun, startFilterRun, useRunningFilters } from '../utils/filterRuns'

// Folders per account that may have new-mail notifications (each is watched
// with its own IMAP IDLE connection); the server refuses more with 409
// IDLE_LIMIT_REACHED.
const MAX_NOTIFY_FOLDERS = 5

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
  const t = useT()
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
        <Dialog.Title>{sig ? t('Edit Signature') : t('New Signature')}</Dialog.Title>
        <Flex direction="column" gap="3" mt="3">
          <Box>
            <Text as="label" size="2" weight="medium">{t('Name')}</Text>
            <TextField.Root
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder={t('My signature')}
              mt="1"
            />
          </Box>
          <Box>
            <Text as="label" size="2" weight="medium">{t('Body')}</Text>
            <TextArea
              value={body}
              onChange={(e) => setBody(e.target.value)}
              placeholder={t('Your name\nCompany')}
              rows={6}
              mt="1"
            />
            <Text size="1" color="gray">{t('The "-- " separator line is added automatically.')}</Text>
          </Box>
          <Flex align="center" justify="between">
            <Text size="2">{t('Set as default')}</Text>
            <Switch checked={isDefault} onCheckedChange={setIsDefault} />
          </Flex>
          {error && <Text size="2" color="red">{error}</Text>}
          <Flex gap="2" justify="end">
            <Dialog.Close>
              <Button variant="soft" color="gray">{t('Cancel')}</Button>
            </Dialog.Close>
            <Button onClick={() => saveMutation.mutate()} loading={saveMutation.isPending}>
              {t('Save')}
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
  // Only the To header (not Cc / Bcc).
  { value: 'to', label: 'To header' },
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

/** Folders a filter can watch or move to (\Noselect nodes hold no mail). */
function filterMailboxes(mailboxes: Mailbox[]): Mailbox[] {
  return mailboxes.filter((m) => !isNoselect(m))
}

/** An extra option keeping a value that isn't among the folders visible. */
function MissingOption({ value, options }: { value: string; options: Mailbox[] }) {
  const t = useT()
  if (!value || options.some((m) => m.id === value)) return null
  return <option value={value}>{t('(missing folder)')}</option>
}

function conditionSummary(condition: FilterCondition, mailboxNameByID: Map<string, string>): string {
  if (condition.field === 'mailbox') return t('Mailbox is {name}', { name: mailboxName(condition.value, mailboxNameByID) })
  if (condition.field === 'header') return t('{field} contains {value}', { field: condition.header_name || t('Header'), value: condition.value })
  const option = CONDITION_FIELD_OPTIONS.find((o) => o.value === condition.field)
  const label = option ? t(option.label) : condition.field
  return t('{field} contains {value}', { field: label, value: condition.value })
}

/**
 * One-line summary of a filter's conditions, as the server evaluates them:
 * the source folders are alternatives (any of them), the other conditions
 * are combined by the match mode: "In INBOX, Work: From contains x AND ...".
 */
function filterSummary(filter: MailFilter, mailboxNameByID: Map<string, string>): string {
  const sources = filter.conditions
    .filter((c) => c.field === 'mailbox')
    .map((c) => mailboxName(c.value, mailboxNameByID))
  const others = filter.conditions
    .filter((c) => c.field !== 'mailbox')
    .map((c) => conditionSummary(c, mailboxNameByID))
  const rest = others.length > 0 ? others.join(filter.match_mode === 'all' ? ' AND ' : ' OR ') : t('every message')
  return sources.length > 0 ? t('In {folders}: {conditions}', { folders: sources.join(', '), conditions: rest }) : rest
}

function FilterDialog({
  filter,
  accounts,
  mailboxesByAccount,
  mailboxesLoading,
  onClose,
}: {
  filter: MailFilter | null
  accounts: Account[]
  mailboxesByAccount: Map<string, Mailbox[]>
  /** Accounts whose folder list is still loading. */
  mailboxesLoading: Set<string>
  onClose: () => void
}) {
  const t = useT()
  const queryClient = useQueryClient()
  const initialAccountID = filter?.account_id ?? accounts[0]?.id ?? ''
  const initialMailboxes = filterMailboxes(mailboxesByAccount.get(initialAccountID) ?? [])
  const [name, setName] = useState(filter?.name ?? '')
  const [enabled, setEnabled] = useState(filter?.enabled ?? true)
  const [accountID, setAccountID] = useState(initialAccountID)
  const [targetMailboxID, setTargetMailboxID] = useState(filter?.target_mailbox_id ?? initialMailboxes[0]?.id ?? '')
  const [matchMode, setMatchMode] = useState<FilterMatchMode>(filter?.match_mode ?? 'all')
  const [conditions, setConditions] = useState<FilterCondition[]>(
    filter?.conditions?.length ? filter.conditions : [defaultMailboxCondition(initialMailboxes)],
  )
  const [error, setError] = useState<string | null>(null)

  const accountMailboxes = filterMailboxes(mailboxesByAccount.get(accountID) ?? [])
  const loadingMailboxes = mailboxesLoading.has(accountID)

  // Opened before the folders loaded: the empty target / mailbox-condition
  // values would show the first option while saving ''. Fill them in once
  // the folders are known (adjusted during render).
  // An existing filter has no target only when its folder was removed on
  // the server (the filter was disabled): make the user choose a new one.
  const targetCleared = !!filter && filter.target_mailbox_id === '' && targetMailboxID === ''
  const firstMailboxID = accountMailboxes[0]?.id ?? ''
  if (firstMailboxID && targetMailboxID === '' && !targetCleared) {
    setTargetMailboxID(firstMailboxID)
  }
  if (firstMailboxID && conditions.some((c) => c.field === 'mailbox' && c.value === '')) {
    setConditions(conditions.map((c) => (c.field === 'mailbox' && c.value === '' ? { ...c, value: firstMailboxID } : c)))
  }

  // A value that isn't among the folders (deleted / renamed folder).
  const isMissing = (id: string) => !loadingMailboxes && !!id && !accountMailboxes.some((m) => m.id === id)
  const targetMissing = isMissing(targetMailboxID)
  const conditionMissing = conditions.some((c) => c.field === 'mailbox' && isMissing(c.value))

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
    const nextMailboxes = filterMailboxes(mailboxesByAccount.get(nextAccountID) ?? [])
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
        <Dialog.Title>{filter ? t('Edit Filter') : t('New Filter')}</Dialog.Title>
        <Flex direction="column" gap="3" mt="3">
          <Flex gap="3" align="end" wrap="wrap">
            <Box style={{ flex: '1 1 220px' }}>
              <Text as="label" size="2" weight="medium">{t('Name')}</Text>
              <TextField.Root value={name} onChange={(e) => setName(e.target.value)} placeholder={t('Move invoices')} mt="1" />
            </Box>
            <Box>
              <Text as="label" size="2" weight="medium">{t('Account')}</Text>
              <Box mt="1">
                <select value={accountID} onChange={(e) => handleAccountChange(e.target.value)} style={{ ...selectStyle, minWidth: 180 }}>
                  {accounts.map((account) => (
                    <option key={account.id} value={account.id}>{account.display_name || account.username}</option>
                  ))}
                </select>
              </Box>
            </Box>
            <Flex align="center" gap="2" style={{ height: 30 }}>
              <Text size="2">{t('Enabled')}</Text>
              <Switch checked={enabled} onCheckedChange={setEnabled} />
            </Flex>
          </Flex>

          <Flex gap="3" align="end" wrap="wrap">
            <Box>
              <Text as="label" size="2" weight="medium">{t('Match')}</Text>
              <Box mt="1">
                <select value={matchMode} onChange={(e) => setMatchMode(e.target.value as FilterMatchMode)} style={selectStyle}>
                  <option value="all">{t('All conditions')}</option>
                  <option value="any">{t('Any condition')}</option>
                </select>
              </Box>
            </Box>
            <Box style={{ flex: '1 1 220px' }}>
              <Text as="label" size="2" weight="medium">{t('Move to')}</Text>
              <Box mt="1">
                <select value={targetMailboxID} onChange={(e) => setTargetMailboxID(e.target.value)} style={{ ...selectStyle, width: '100%' }}>
                  {targetCleared && <option value="" disabled>{t('Choose a folder')}</option>}
                  <MissingOption value={targetMailboxID} options={accountMailboxes} />
                  {accountMailboxes.map((mailbox) => (
                    <option key={mailbox.id} value={mailbox.id}>{mailbox.name}</option>
                  ))}
                </select>
                {(targetMissing || targetCleared) && (
                  <Text size="1" color="red" as="p" mt="1">{t('This folder no longer exists. Choose another target.')}</Text>
                )}
              </Box>
            </Box>
          </Flex>

          <Box>
            <Flex align="center" justify="between" mb="2">
              <Text size="2" weight="medium">{t('Conditions')}</Text>
              <Button size="1" variant="soft" onClick={addCondition} disabled={conditions.length >= MAX_FILTER_CONDITIONS}>
                {t('Add Condition')}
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
                      <option key={option.value} value={option.value}>{t(option.label)}</option>
                    ))}
                  </select>
                  {condition.field === 'header' && (
                    <TextField.Root
                      value={condition.header_name ?? ''}
                      onChange={(e) => updateCondition(index, { header_name: e.target.value })}
                      placeholder={t('Header name')}
                      style={{ width: 150 }}
                    />
                  )}
                  {condition.field === 'mailbox' ? (
                    <select
                      value={condition.value}
                      onChange={(e) => updateCondition(index, { value: e.target.value })}
                      style={{
                        ...selectStyle,
                        minWidth: 220,
                        ...(isMissing(condition.value) ? { border: '1px solid var(--red-9)' } : {}),
                      }}
                    >
                      <MissingOption value={condition.value} options={accountMailboxes} />
                      {accountMailboxes.map((mailbox) => (
                        <option key={mailbox.id} value={mailbox.id}>{mailbox.name}</option>
                      ))}
                    </select>
                  ) : (
                    <TextField.Root
                      value={condition.value}
                      onChange={(e) => updateCondition(index, { value: e.target.value })}
                      placeholder={t('Contains')}
                      style={{ flex: '1 1 180px' }}
                    />
                  )}
                  <IconButton variant="ghost" size="1" color="red" onClick={() => removeCondition(index)} disabled={conditions.length <= 1}>
                    x
                  </IconButton>
                </Flex>
              ))}
            </Flex>
            <Text size="1" color="gray" mt="2" as="p">{t('{n}/{max} conditions', { n: conditions.length, max: MAX_FILTER_CONDITIONS })}</Text>
          </Box>

          {/* Server-side validation errors (e.g. a filter cycle) show here. */}
          {error && <Text size="2" color="red">{error}</Text>}
          {conditionMissing && (
            <Text size="2" color="red">{t('A Mailbox condition refers to a folder that no longer exists.')}</Text>
          )}
          {loadingMailboxes ? (
            <Text size="2" color="gray">{t('Loading folders…')}</Text>
          ) : accountMailboxes.length === 0 && (
            <Text size="2" color="red">{t('No mailboxes are available for this account.')}</Text>
          )}
          <Flex gap="2" justify="end">
            <Dialog.Close>
              <Button variant="soft" color="gray">{t('Cancel')}</Button>
            </Dialog.Close>
            <Button
              onClick={() => saveMutation.mutate()}
              loading={saveMutation.isPending}
              disabled={accountMailboxes.length === 0 || !targetMailboxID || targetMissing || conditionMissing}
            >
              {t('Save')}
            </Button>
          </Flex>
        </Flex>
      </Dialog.Content>
    </Dialog.Root>
  )
}

// ── Sortable filter row ─────────────────────────────────────────────────────

/** A filter list row that can be dragged by the handle passed to children. */
function SortableFilterItem({ id, children }: { id: string; children: (handle: ReactNode) => ReactNode }) {
  const t = useT()
  const { attributes, listeners, setNodeRef, transform, transition, isDragging } = useSortable({ id })
  const handle = (
    <Box
      {...attributes}
      {...listeners}
      title={t('Drag to reorder')}
      style={{ cursor: 'grab', color: 'var(--gray-8)', padding: '0 2px', touchAction: 'none', userSelect: 'none', flexShrink: 0 }}
    >
      ⠿
    </Box>
  )
  return (
    <div
      ref={setNodeRef}
      style={{
        transform: CSS.Translate.toString(transform),
        transition,
        opacity: isDragging ? 0.5 : 1,
        position: 'relative',
        zIndex: isDragging ? 1 : undefined,
      }}
    >
      {children(handle)}
    </div>
  )
}

// ── Filter import dialog ────────────────────────────────────────────────────

function FilterImportDialog({ accounts, onClose }: { accounts: Account[]; onClose: () => void }) {
  const t = useT()
  const queryClient = useQueryClient()
  const [doc, setDoc] = useState<unknown>(null)
  const [fileError, setFileError] = useState<string | null>(null)
  // '' = each filter goes to the account it was exported from.
  const [accountID, setAccountID] = useState('')
  const [disable, setDisable] = useState(false)
  const [result, setResult] = useState<FilterImportResult | null>(null)

  async function handleFile(file: File | undefined) {
    setDoc(null)
    setFileError(null)
    setResult(null)
    if (!file) return
    try {
      const parsed: unknown = JSON.parse(await file.text())
      if (typeof parsed !== 'object' || parsed === null || (parsed as { format?: unknown }).format !== 'm-mail-filters') {
        setFileError(t('This is not an m-mail filter export.'))
        return
      }
      setDoc(parsed)
    } catch {
      setFileError(t('The file is not valid JSON.'))
    }
  }

  const importMutation = useMutation({
    mutationFn: () => importFilters(doc, { accountID: accountID || undefined, disable }),
    onSuccess: (res) => {
      setResult(res)
      if (res.imported.length > 0) queryClient.invalidateQueries({ queryKey: ['filters'] })
    },
  })
  const filterCount = Array.isArray((doc as { filters?: unknown } | null)?.filters)
    ? (doc as { filters: unknown[] }).filters.length
    : 0

  return (
    <Dialog.Root open onOpenChange={(open) => { if (!open) onClose() }}>
      <Dialog.Content maxWidth="520px">
        <Dialog.Title>{t('Import Filters')}</Dialog.Title>
        <Dialog.Description size="2" color="gray" mb="3">
          {t('Adds the filters of an exported JSON file after the existing ones. Folders are matched by name.')}
        </Dialog.Description>
        <Flex direction="column" gap="3">
          <input type="file" accept="application/json,.json" onChange={(e) => handleFile(e.target.files?.[0])} />
          {fileError && <Text size="2" color="red">{fileError}</Text>}
          {doc !== null && (
            <Text size="2" color="gray">
              {filterCount === 1 ? t('1 filter in the file.') : t('{n} filters in the file.', { n: filterCount })}
            </Text>
          )}
          <label>
            <Text size="2" weight="medium" as="div" mb="1">{t('Account')}</Text>
            <select value={accountID} onChange={(e) => setAccountID(e.target.value)} style={{ ...selectStyle, minWidth: 240 }}>
              <option value="">{t('Same account as exported (matched by address)')}</option>
              {accounts.map((account) => (
                <option key={account.id} value={account.id}>
                  {t('All into {account}', { account: account.display_name || account.email_address || account.username })}
                </option>
              ))}
            </select>
          </label>
          <Flex align="center" gap="2" asChild>
            <label>
              <Switch checked={disable} onCheckedChange={setDisable} />
              <Text size="2">{t('Import as disabled')}</Text>
            </label>
          </Flex>
          {importMutation.isError && <Text size="2" color="red">{importMutation.error.message}</Text>}
          {result && (
            <Callout.Root color={result.skipped.length > 0 ? 'orange' : 'green'} size="1">
              <Callout.Text>
                {result.skipped.length > 0
                  ? (result.imported.length === 1
                      ? t('Imported 1 filter, skipped {skipped}:', { skipped: result.skipped.length })
                      : t('Imported {n} filters, skipped {skipped}:', { n: result.imported.length, skipped: result.skipped.length }))
                  : (result.imported.length === 1
                      ? t('Imported 1 filter')
                      : t('Imported {n} filters', { n: result.imported.length }))}
              </Callout.Text>
              {result.skipped.length > 0 && (
                <Box asChild style={{ margin: 0, paddingLeft: 'var(--space-4)' }}>
                  <ul>
                    {result.skipped.map((s) => (
                      <li key={s.index}><Text size="1">{s.name || `#${s.index + 1}`}: {s.error}</Text></li>
                    ))}
                  </ul>
                </Box>
              )}
            </Callout.Root>
          )}
          <Flex gap="2" justify="end">
            <Dialog.Close>
              <Button variant="soft" color="gray">{result ? t('Close') : t('Cancel')}</Button>
            </Dialog.Close>
            <Button
              onClick={() => importMutation.mutate()}
              loading={importMutation.isPending}
              disabled={doc === null || filterCount === 0 || result !== null}
            >
              {t('Import')}
            </Button>
          </Flex>
        </Flex>
      </Dialog.Content>
    </Dialog.Root>
  )
}

// ── Main settings page ───────────────────────────────────────────────────────

interface PrefGroup {
  accountId: string
  accountName: string
  prefs: NotificationPref[]
}

/** Notification prefs grouped by account, in server order. */
function groupPrefsByAccount(prefs: NotificationPref[], accounts: Account[]): PrefGroup[] {
  const groups = new Map<string, PrefGroup>()
  for (const pref of prefs) {
    const accountId = pref.account_id ?? ''
    let group = groups.get(accountId)
    if (!group) {
      const account = accounts.find((a) => a.id === accountId)
      group = {
        accountId,
        accountName: pref.account_name || account?.display_name || account?.username || '',
        prefs: [],
      }
      groups.set(accountId, group)
    }
    group.prefs.push(pref)
  }
  return [...groups.values()]
}

const LAYOUT_OPTIONS: { mode: LayoutMode; label: string; description: string }[] = [
  { mode: 'three-pane',      label: '3-pane',        description: 'Folder / List / Message side by side' },
  { mode: 'two-pane-switch', label: '2-pane switch',  description: 'List and message switch views' },
  { mode: 'two-pane-split',  label: '2-pane split',   description: 'List on top, message below' },
]

// ── Admin section (instance-wide settings, admins only) ─────────────────────

function AdminSection() {
  const t = useT()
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
      queryClient.invalidateQueries({ queryKey: ['app-config'] })
    },
  })
  // null = not edited: show the saved name.
  const [appNameDraft, setAppNameDraft] = useState<string | null>(null)
  const appName = appNameDraft ?? settings?.app_name ?? ''
  function saveAppName(name: string) {
    updateMutation.mutate({ app_name: name }, { onSuccess: () => setAppNameDraft(null) })
  }

  return (
    <>
      <Separator size="4" my="5" />
      <Heading size="5" mb="3">{t('Administration')}</Heading>
      {isLoading || !settings ? (
        <Spinner size="2" />
      ) : (
        <>
          <Box mb="4">
            <Text size="2" weight="medium" as="div">{t('App name')}</Text>
            <Text size="1" color="gray" as="p" mb="2">
              {t('Shown at the top left, on the sign-in page and as the page title.')}
            </Text>
            <Flex gap="2" align="center" wrap="wrap">
              <TextField.Root
                value={appName}
                onChange={(e) => setAppNameDraft(e.target.value)}
                onKeyDown={(e) => { if (e.key === 'Enter' && appName.trim()) saveAppName(appName) }}
                maxLength={64}
                placeholder={settings.app_name_default}
                style={{ width: 240 }}
              />
              <Button
                size="2"
                onClick={() => saveAppName(appName)}
                disabled={!appName.trim() || appName.trim() === settings.app_name || updateMutation.isPending}
              >
                {t('Save')}
              </Button>
              <Button
                size="2"
                variant="soft"
                color="gray"
                onClick={() => saveAppName('')}
                disabled={settings.app_name === settings.app_name_default || updateMutation.isPending}
              >
                {t('Reset to "{name}"', { name: settings.app_name_default })}
              </Button>
            </Flex>
          </Box>
          <Flex align="center" justify="between" mb="2">
            <Box>
              <Text size="2" weight="medium">{t('Allow new user registration')}</Text>
              <Text size="1" color="gray" as="p">
                {t('Lets anyone who can reach this server create an account.')}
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
                {t('Fixed by the ALLOW_REGISTRATION environment variable. Unset it to control this here.')}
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
  const t = useT()
  const queryClient = useQueryClient()
  const { colorScheme, setColorScheme, layoutMode, setLayoutMode, blockRemoteImages, setBlockRemoteImages, user, addToast } = useApp()
  const [languagePref, setLanguagePref] = useLanguagePref()

  // Notifications
  const { data: prefs, isLoading: prefsLoading } = useQuery({
    queryKey: ['notification-prefs'],
    queryFn: listNotificationPrefs,
  })
  // The switches show the saved prefs (no optimistic update), so a refused
  // change leaves them as they were.
  const updatePrefMutation = useMutation({
    mutationFn: ({ mailboxId, pref }: { mailboxId: string; pref: { notify_enabled: boolean; desktop_enabled: boolean } }) =>
      updateNotificationPref(mailboxId, pref),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['notification-prefs'] }),
    onError: (err) => {
      let body = err.message
      if (isAPIError(err, 'IDLE_LIMIT_REACHED')) {
        body = t('At most {max} folders per account can have notifications. Turn one off first.', { max: MAX_NOTIFY_FOLDERS })
      } else if (isAPIError(err, 'MAILBOX_NOT_SELECTABLE')) {
        body = t('This folder cannot hold messages, so it cannot be watched.')
      }
      addToast(t('Failed to update notifications'), body)
      queryClient.invalidateQueries({ queryKey: ['notification-prefs'] })
    },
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
  const mailboxesLoading = new Set<string>()
  accounts.forEach((account, index) => {
    if (mailboxQueries[index]?.isPending) mailboxesLoading.add(account.id)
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
  const [importingFilters, setImportingFilters] = useState(false)

  // Filters are tried from top to bottom: the first matching one moves a
  // message. The new order shows at once and is reverted if refused.
  const filterSensors = useSensors(useSensor(PointerSensor, { activationConstraint: { distance: 5 } }))
  const reorderMutation = useMutation({
    mutationFn: reorderFilters,
    onSuccess: (data) => queryClient.setQueryData(['filters'], data),
    onError: (err) => {
      addToast(t('Failed to reorder filters'), isAPIError(err, 'FILTER_ORDER_MISMATCH')
        ? t('The filters changed meanwhile; the list was reloaded. Try again.')
        : err.message)
      queryClient.invalidateQueries({ queryKey: ['filters'] })
    },
  })
  function moveFilter(from: number, to: number) {
    if (from === to || to < 0 || to >= filters.length) return
    // sort_order too: the edit dialog saves it back.
    const next = arrayMove(filters, from, to).map((f, i) => ({ ...f, sort_order: i }))
    queryClient.setQueryData(['filters'], next)
    reorderMutation.mutate(next.map((f) => f.id))
  }
  function handleFilterDragEnd({ active, over }: DragEndEvent) {
    if (!over) return
    moveFilter(filters.findIndex((f) => f.id === active.id), filters.findIndex((f) => f.id === over.id))
  }
  const [exportingFilters, setExportingFilters] = useState(false)

  async function handleExportFilters() {
    setExportingFilters(true)
    try {
      const doc = await exportFilters()
      const blob = new Blob([JSON.stringify(doc, null, 2) + '\n'], { type: 'application/json' })
      const url = URL.createObjectURL(blob)
      const link = document.createElement('a')
      link.href = url
      link.download = `m-mail-filters-${new Date().toISOString().slice(0, 10)}.json`
      link.click()
      URL.revokeObjectURL(url)
    } catch (err) {
      addToast(t('Failed to export filters'), err instanceof Error ? err.message : String(err))
    } finally {
      setExportingFilters(false)
    }
  }

  function handleDeleteFilter(filter: MailFilter) {
    if (!confirm(t('Delete the filter "{name}"?', { name: filter.name }))) return
    deleteFilterMutation.mutate(filter.id)
  }

  // "Run now": apply a filter to the existing messages (may take minutes).
  const [runConfirm, setRunConfirm] = useState<MailFilter | null>(null)
  // Running from the request until the filter.run_done event (handled in
  // useSSE, which also shows the result) or a timeout.
  const runningFilters = useRunningFilters()
  async function handleRunFilter(filter: MailFilter) {
    startFilterRun(filter.id, () => addToast(
      t('Filter "{name}"', { name: filter.name }),
      t('No result was received for this run; check its target folder.'),
    ))
    try {
      const res = await runFilter(filter.id)
      if (!('started' in res)) {
        // Older server: ran synchronously and answered with the result.
        finishFilterRun(filter.id)
        addToast(...filterRunMessage(filter.name, res))
        queryClient.invalidateQueries({ queryKey: ['messages'] })
        queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
      }
    } catch (err) {
      if (isAPIError(err, 'FILTER_RUNNING')) {
        // Still running on the server (e.g. its state here was reset after a
        // reconnect): keep it shown as running until filter.run_done.
        addToast(t('Filter "{name}"', { name: filter.name }), t('This filter is already running.'))
        return
      }
      finishFilterRun(filter.id)
      addToast(t('Filter "{name}" failed', { name: filter.name }), err instanceof Error ? err.message : String(err))
    }
  }
  // "Run all": every enabled filter, one after another from the top.
  const [runAllConfirm, setRunAllConfirm] = useState(false)
  const enabledFilters = filters.filter((f) => f.enabled && f.target_mailbox_id)
  const runAllRunning = enabledFilters.some((f) => runningFilters.has(f.id))
  async function handleRunAll() {
    const ids = enabledFilters.map((f) => f.id)
    ids.forEach((id, i) => startFilterRun(id, () => {}, i))
    try {
      await runAllFilters()
    } catch (err) {
      ids.forEach(finishFilterRun)
      addToast(t('Run all failed'), err instanceof Error ? err.message : String(err))
    }
  }

  const runSources = runConfirm
    ? runConfirm.conditions
        .filter((c) => c.field === 'mailbox' && c.value)
        .map((c) => mailboxName(c.value, mailboxNameByID))
    : []

  // \Noselect folders hold no messages and can't be watched; still list one
  // that somehow has notifications on, so it can be turned off.
  const prefIsNoselect = (pref: NotificationPref) => {
    const mailbox = pref.account_id
      ? mailboxesByAccount.get(pref.account_id)?.find((m) => m.id === pref.mailbox_id)
      : undefined
    return !!mailbox && isNoselect(mailbox)
  }
  const visiblePrefs = (prefs ?? []).filter((pref) => !prefIsNoselect(pref) || pref.notify_enabled)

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
      <Heading size="5" mb="3">{t('Appearance')}</Heading>
      <Flex align="center" justify="between" mb="2">
        <Box>
          <Text size="2" weight="medium">{t('Language')}</Text>
          <Text size="1" color="gray">{t('Auto follows the browser language')}</Text>
        </Box>
        <SegmentedControl.Root
          value={languagePref}
          onValueChange={(v) => setLanguagePref(v as LanguagePref)}
          size="2"
        >
          <SegmentedControl.Item value="auto">{t('Auto')}</SegmentedControl.Item>
          <SegmentedControl.Item value="en">English</SegmentedControl.Item>
          <SegmentedControl.Item value="ja">日本語</SegmentedControl.Item>
        </SegmentedControl.Root>
      </Flex>

      <Flex align="center" justify="between" mb="2" mt="3">
        <Box>
          <Text size="2" weight="medium">{t('Color scheme')}</Text>
          <Text size="1" color="gray">{t('Choose light, dark, or follow system setting')}</Text>
        </Box>
        <SegmentedControl.Root
          value={colorScheme}
          onValueChange={(v) => setColorScheme(v as ColorScheme)}
          size="2"
        >
          <SegmentedControl.Item value="light">{t('Light')}</SegmentedControl.Item>
          <SegmentedControl.Item value="system">{t('Auto')}</SegmentedControl.Item>
          <SegmentedControl.Item value="dark">{t('Dark')}</SegmentedControl.Item>
        </SegmentedControl.Root>
      </Flex>

      <Flex align="center" justify="between" mb="2" mt="3">
        <Box>
          <Text size="2" weight="medium">{t('Layout mode')}</Text>
          <Text size="1" color="gray">
            {t(LAYOUT_OPTIONS.find((o) => o.mode === layoutMode)?.description ?? '')}
          </Text>
        </Box>
        <SegmentedControl.Root
          value={layoutMode}
          onValueChange={(v) => setLayoutMode(v as LayoutMode)}
          size="2"
        >
          {LAYOUT_OPTIONS.map(({ mode, label }) => (
            <SegmentedControl.Item key={mode} value={mode}>{t(label)}</SegmentedControl.Item>
          ))}
        </SegmentedControl.Root>
      </Flex>

      <Flex align="center" justify="between" mb="2" mt="3">
        <Box>
          <Text size="2" weight="medium">{t('Block remote images')}</Text>
          <Text size="1" color="gray">{t('Do not load external images in HTML emails until allowed')}</Text>
        </Box>
        <Switch checked={blockRemoteImages} onCheckedChange={setBlockRemoteImages} />
      </Flex>

      <Separator size="4" my="4" />

      {/* ── Signatures ── */}
      <Flex justify="between" align="center" mb="3">
        <Heading size="5">{t('Signatures')}</Heading>
        <Button size="2" variant="soft" onClick={() => setEditingSig('new')}>
          {t('+ New Signature')}
        </Button>
      </Flex>

      {sigsLoading ? (
        <Spinner size="2" />
      ) : signatures.length === 0 ? (
        <Text color="gray" size="2">{t('No signatures yet.')}</Text>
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
                  {sig.is_default && <Badge color="blue" size="1">{t('Default')}</Badge>}
                </Flex>
                <Flex gap="1">
                  <IconButton variant="ghost" size="1" onClick={() => setEditingSig(sig)}>✏️</IconButton>
                  <IconButton
                    variant="ghost"
                    size="1"
                    color="red"
                    onClick={() => {
                      if (confirm(t('Delete the signature "{name}"?', { name: sig.name }))) deleteMutation.mutate(sig.id)
                    }}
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
        <Heading size="5">{t('Filters')}</Heading>
        <Flex gap="2">
          <Button
            size="2"
            variant="ghost"
            onClick={() => setRunAllConfirm(true)}
            loading={runAllRunning}
            disabled={enabledFilters.length === 0 || runAllRunning}
            title={t('Apply all enabled filters to the existing messages, from the top')}
          >
            {t('Run all')}
          </Button>
          <Button size="2" variant="ghost" onClick={handleExportFilters} loading={exportingFilters} disabled={filters.length === 0}>
            {t('Export')}
          </Button>
          <Button size="2" variant="ghost" onClick={() => setImportingFilters(true)} disabled={accounts.length === 0}>
            {t('Import…')}
          </Button>
          <Button size="2" variant="soft" onClick={() => setEditingFilter('new')} disabled={accounts.length === 0}>
            {t('+ New Filter')}
          </Button>
        </Flex>
      </Flex>

      {filtersLoading ? (
        <Spinner size="2" />
      ) : filters.length === 0 ? (
        <Text color="gray" size="2">{t('No filters yet.')}</Text>
      ) : (
        <>
          <Text size="1" color="gray" as="p" mb="2">
            {t('Filters are tried from top to bottom; the first one that matches moves the message. Drag ⠿ or use ↑ ↓ to reorder.')}
          </Text>
          <DndContext sensors={filterSensors} collisionDetection={closestCenter} onDragEnd={handleFilterDragEnd}>
            <SortableContext items={filters.map((f) => f.id)} strategy={verticalListSortingStrategy}>
              <Flex direction="column" gap="2" mb="4">
                {filters.map((filter, index) => {
                  const account = accounts.find((item) => item.id === filter.account_id)
                  return (
                    <SortableFilterItem key={filter.id} id={filter.id}>
                      {(handle) => (
                        <Box
                          style={{
                            border: '1px solid var(--gray-5)',
                            borderRadius: 'var(--radius-2)',
                            padding: 'var(--space-3)',
                            background: 'var(--color-panel-solid)',
                          }}
                        >
                          <Flex justify="between" align="start" gap="3">
                            <Flex direction="column" align="center" gap="1" style={{ flexShrink: 0 }}>
                              {handle}
                              <Text size="1" color="gray">{index + 1}</Text>
                            </Flex>
                            <Box style={{ minWidth: 0, flex: 1 }}>
                              <Flex align="center" gap="2" wrap="wrap">
                                <Text size="2" weight="medium">{filter.name}</Text>
                                <Badge color={filter.enabled ? 'green' : 'gray'} size="1">{filter.enabled ? t('Enabled') : t('Disabled')}</Badge>
                                <Badge color="blue" size="1">{filter.match_mode === 'all' ? 'AND' : 'OR'}</Badge>
                              </Flex>
                              <Text size="1" color="gray" as="p" mt="1">
                                {filter.target_mailbox_id
                                  ? t('{account} to {target}', {
                                      account: account?.display_name || account?.username || filter.account_id,
                                      target: mailboxName(filter.target_mailbox_id, mailboxNameByID),
                                    })
                                  : t('{account} to (target folder removed — edit to choose one)', {
                                      account: account?.display_name || account?.username || filter.account_id,
                                    })}
                              </Text>
                              <Text size="1" color="gray" as="p" mt="1">
                                {filterSummary(filter, mailboxNameByID)}
                              </Text>
                            </Box>
                            <Flex gap="2" align="center" style={{ flexShrink: 0 }}>
                              <IconButton
                                variant="ghost"
                                size="1"
                                color="gray"
                                onClick={() => moveFilter(index, index - 1)}
                                disabled={index === 0}
                                aria-label={t('Move up')}
                                title={t('Move up')}
                              >
                                ↑
                              </IconButton>
                              <IconButton
                                variant="ghost"
                                size="1"
                                color="gray"
                                onClick={() => moveFilter(index, index + 1)}
                                disabled={index === filters.length - 1}
                                aria-label={t('Move down')}
                                title={t('Move down')}
                              >
                                ↓
                              </IconButton>
                              <Button
                                variant="ghost"
                                size="1"
                                onClick={() => setRunConfirm(filter)}
                                loading={runningFilters.has(filter.id)}
                                disabled={runningFilters.has(filter.id) || !filter.target_mailbox_id}
                                title={t('Apply this filter to the existing messages')}
                              >
                                {t('Run now')}
                              </Button>
                              <Button variant="ghost" size="1" onClick={() => setEditingFilter(filter)}>{t('Edit')}</Button>
                              <Button
                                variant="ghost"
                                size="1"
                                color="red"
                                onClick={() => handleDeleteFilter(filter)}
                                loading={deleteFilterMutation.isPending && deleteFilterMutation.variables === filter.id}
                              >
                                {t('Delete')}
                              </Button>
                            </Flex>
                          </Flex>
                          {deleteFilterMutation.isError && deleteFilterMutation.variables === filter.id && (
                            <Text size="1" color="red" as="p" mt="1">
                              {t('Failed to delete: {error}', { error: deleteFilterMutation.error.message })}
                            </Text>
                          )}
                        </Box>
                      )}
                    </SortableFilterItem>
                  )
                })}
              </Flex>
            </SortableContext>
          </DndContext>
        </>
      )}

      <Separator size="4" my="4" />

      {/* ── Notifications ── */}
      <Flex align="center" justify="between" mb={notifOpen ? '2' : '0'}>
        <Heading size="5">{t('Notifications')}</Heading>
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
            {t('Enable notifications per folder to receive alerts when new mail arrives. Folders with notifications enabled are monitored in real-time via IMAP IDLE.')}
          </Text>
          {typeof Notification !== 'undefined' && Notification.permission === 'denied' && (
            <Callout.Root color="red" mb="3" size="1">
              <Callout.Text>
                {t('Desktop notification permission was denied. Please allow notifications for this site in your browser settings.')}
              </Callout.Text>
            </Callout.Root>
          )}
          {prefsLoading ? (
            <Spinner size="2" />
          ) : (
            <>
              {groupPrefsByAccount(visiblePrefs, accounts).map((group) => {
                // Like the server, count only folders that can be watched.
                const enabledCount = group.prefs.filter((p) => p.notify_enabled && !prefIsNoselect(p)).length
                const atLimit = enabledCount >= MAX_NOTIFY_FOLDERS
                return (
                  <Box key={group.accountId} mb="4">
                    {group.accountName && (
                      <Heading size="3" mb="2">{group.accountName}</Heading>
                    )}
                    <Text size="1" color={atLimit ? 'amber' : 'gray'} as="p" mb="2">
                      {t('Notifications on for {n} of at most {max} folders.', { n: enabledCount, max: MAX_NOTIFY_FOLDERS })}
                    </Text>
                    {group.prefs.map((pref: NotificationPref) => (
                      <Box key={pref.mailbox_id} mb="4" pl={group.accountName ? '3' : '0'}>
                        <Text weight="medium" size="3">{pref.mailbox_name}</Text>
                        <Separator size="4" my="2" />
                        <Flex direction="column" gap="3">
                          <Flex justify="between" align="center">
                            <Box>
                              <Text size="2" weight="medium">{t('New mail notifications')}</Text>
                              <Text size="1" color="gray">{t('Get notified when new mail arrives')}</Text>
                            </Box>
                            <Switch
                              checked={pref.notify_enabled}
                              // At the limit only turning off is possible.
                              disabled={atLimit && !pref.notify_enabled}
                              title={atLimit && !pref.notify_enabled ? t('At most {max} folders per account', { max: MAX_NOTIFY_FOLDERS }) : undefined}
                              onCheckedChange={(checked) =>
                                updatePrefMutation.mutate({ mailboxId: pref.mailbox_id, pref: { notify_enabled: checked, desktop_enabled: pref.desktop_enabled } })
                              }
                            />
                          </Flex>
                          <Flex justify="between" align="center">
                            <Box>
                              <Text size="2" weight="medium">{t('Desktop notifications')}</Text>
                              <Text size="1" color="gray">{t('Browser desktop notifications (requires permission)')}</Text>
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
                  </Box>
                )
              })}
              {!visiblePrefs.length && (
                <Text color="gray">{t('No mailboxes configured. Add a mail account first.')}</Text>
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
      <AlertDialog.Root open={runConfirm !== null} onOpenChange={(open) => !open && setRunConfirm(null)}>
        <AlertDialog.Content maxWidth="460px">
          <AlertDialog.Title>{t('Run filter "{name}"?', { name: runConfirm?.name ?? '' })}</AlertDialog.Title>
          <AlertDialog.Description size="2">
            {runSources.length > 0 ? (
              <>
                {t('Apply this filter to all existing messages in {folders}? Matching messages will be moved to {target}.', {
                  folders: runSources.join(', '),
                  target: runConfirm ? mailboxName(runConfirm.target_mailbox_id, mailboxNameByID) : '',
                })}
                {runConfirm && !runConfirm.enabled && ' ' + t('The filter is disabled, but it will still be applied once.')}
              </>
            ) : (
              t('This filter has no Mailbox condition, so there are no folders to apply it to.')
            )}
          </AlertDialog.Description>
          <Flex gap="3" mt="4" justify="end">
            <AlertDialog.Cancel>
              <Button variant="soft" color="gray">{t('Cancel')}</Button>
            </AlertDialog.Cancel>
            <AlertDialog.Action>
              <Button
                disabled={runSources.length === 0}
                onClick={() => {
                  if (runConfirm) void handleRunFilter(runConfirm)
                  setRunConfirm(null)
                }}
              >
                {t('Run now')}
              </Button>
            </AlertDialog.Action>
          </Flex>
        </AlertDialog.Content>
      </AlertDialog.Root>

      <AlertDialog.Root open={runAllConfirm} onOpenChange={setRunAllConfirm}>
        <AlertDialog.Content maxWidth="460px">
          <AlertDialog.Title>{t('Run all enabled filters?')}</AlertDialog.Title>
          <AlertDialog.Description size="2">
            {t('The {n} enabled filters are applied to all existing messages in their source folders, one after another from the top of the list. This may take a while; the result is shown when all are done.', { n: enabledFilters.length })}
          </AlertDialog.Description>
          <Flex gap="3" mt="4" justify="end">
            <AlertDialog.Cancel>
              <Button variant="soft" color="gray">{t('Cancel')}</Button>
            </AlertDialog.Cancel>
            <AlertDialog.Action>
              <Button onClick={() => void handleRunAll()}>{t('Run all')}</Button>
            </AlertDialog.Action>
          </Flex>
        </AlertDialog.Content>
      </AlertDialog.Root>

      {editingFilter !== null && (
        <FilterDialog
          filter={editingFilter === 'new' ? null : editingFilter}
          accounts={accounts}
          mailboxesByAccount={mailboxesByAccount}
          mailboxesLoading={mailboxesLoading}
          onClose={() => setEditingFilter(null)}
        />
      )}

      {importingFilters && (
        <FilterImportDialog accounts={accounts} onClose={() => setImportingFilters(false)} />
      )}
    </Box>
  )
}
