import { useState } from 'react'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import {
  Box, Flex, Heading, Text, Switch, Separator, Spinner,
  Button, Dialog, TextField, TextArea, IconButton, Badge,
  SegmentedControl, Callout,
} from '@radix-ui/themes'
import { listNotificationPrefs, updateNotificationPref } from '../api/settings'
import { listSignatures, createSignature, updateSignature, deleteSignature } from '../api/signatures'
import type { Signature } from '../api/signatures'
import type { NotificationPref } from '../api/types'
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

// ── Main settings page ───────────────────────────────────────────────────────

const LAYOUT_OPTIONS: { mode: LayoutMode; label: string; description: string }[] = [
  { mode: 'three-pane',      label: '3-pane',        description: 'Folder / List / Message side by side' },
  { mode: 'two-pane-switch', label: '2-pane switch',  description: 'List and message switch views' },
  { mode: 'two-pane-split',  label: '2-pane split',   description: 'List on top, message below' },
]

export default function SettingsPage() {
  const queryClient = useQueryClient()
  const { colorScheme, setColorScheme, layoutMode, setLayoutMode, blockRemoteImages, setBlockRemoteImages } = useApp()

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
