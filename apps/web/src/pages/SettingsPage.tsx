import { useState } from 'react'
import { Link } from 'react-router-dom'
import { useQuery, useMutation, useQueryClient, useQueries } from '@tanstack/react-query'
import {
  Box, Flex, Heading, Text, Switch, Separator, Spinner,
  Button, Dialog, TextField, TextArea, IconButton, Badge,
  SegmentedControl, Callout,
} from '@radix-ui/themes'
import { listNotificationPrefs, updateNotificationPref } from '../api/settings'
import { listSignatures, createSignature, updateSignature, deleteSignature } from '../api/signatures'
import { isAPIError } from '../api/client'
import { listAccounts } from '../api/accounts'
import { listMailboxes } from '../api/mailboxes'
import { getAdminSettings, updateAdminSettings } from '../api/admin'
import type { Signature } from '../api/signatures'
import type { Account, Mailbox, NotificationPref } from '../api/types'
import { useApp } from '../store/AppContext'
import type { ColorScheme, LayoutMode } from '../store/AppContext'
import { isNoselect } from '../utils/mailbox'
import { useLanguagePref, useT } from '../i18n'
import type { LanguagePref } from '../i18n'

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
  // Folder attributes, to hide notification prefs of \Noselect folders.
  const mailboxesByAccount = new Map<string, Mailbox[]>()
  accounts.forEach((account, index) => {
    mailboxesByAccount.set(account.id, mailboxQueries[index]?.data ?? [])
  })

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

      {/* ── Filters (own page) ── */}
      <Flex justify="between" align="center" gap="3">
        <Box>
          <Heading size="5">{t('Filters')}</Heading>
          <Text size="1" color="gray" as="p" mt="1">
            {t('Move incoming mail to folders automatically.')}
          </Text>
        </Box>
        <Button size="2" variant="soft" asChild>
          <Link to="/filters">{t('Filter settings')} →</Link>
        </Button>
      </Flex>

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
    </Box>
  )
}
