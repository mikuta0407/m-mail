import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { Box, Flex, Heading, Text, Switch, Separator, Spinner } from '@radix-ui/themes'
import { listNotificationPrefs, updateNotificationPref } from '../api/settings'
import type { NotificationPref } from '../api/types'

async function requestDesktopPermission(): Promise<boolean> {
  if (!('Notification' in window)) return false
  if (Notification.permission === 'granted') return true
  if (Notification.permission === 'denied') return false
  const result = await Notification.requestPermission()
  return result === 'granted'
}

export default function SettingsPage() {
  const queryClient = useQueryClient()

  const { data: prefs, isLoading } = useQuery({
    queryKey: ['notification-prefs'],
    queryFn: listNotificationPrefs,
  })

  const updateMutation = useMutation({
    mutationFn: ({
      mailboxId,
      pref,
    }: {
      mailboxId: string
      pref: { notify_enabled: boolean; desktop_enabled: boolean }
    }) => updateNotificationPref(mailboxId, pref),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['notification-prefs'] })
    },
  })

  async function handleDesktopToggle(pref: NotificationPref, checked: boolean) {
    if (checked) {
      const granted = await requestDesktopPermission()
      if (!granted) return // user denied; don't save
    }
    updateMutation.mutate({
      mailboxId: pref.mailbox_id,
      pref: { notify_enabled: pref.notify_enabled, desktop_enabled: checked },
    })
  }

  if (isLoading) {
    return (
      <Flex align="center" justify="center" style={{ height: '100%' }}>
        <Spinner size="3" />
      </Flex>
    )
  }

  return (
    <Box p="5" style={{ maxWidth: 600 }}>
      <Heading size="5" mb="4">Notification Settings</Heading>

      {prefs?.map((pref: NotificationPref) => (
        <Box key={pref.mailbox_id} mb="4">
          <Text weight="medium" size="3">{pref.mailbox_name}</Text>
          <Separator size="4" my="2" />
          <Flex direction="column" gap="3">
            <Flex justify="between" align="center">
              <Box>
                <Text size="2" weight="medium">New mail notifications</Text>
                <Text size="1" color="gray">Get notified when new mail arrives in this mailbox</Text>
              </Box>
              <Switch
                checked={pref.notify_enabled}
                onCheckedChange={(checked) =>
                  updateMutation.mutate({
                    mailboxId: pref.mailbox_id,
                    pref: { notify_enabled: checked, desktop_enabled: pref.desktop_enabled },
                  })
                }
              />
            </Flex>
            <Flex justify="between" align="center">
              <Box>
                <Text size="2" weight="medium">Desktop notifications</Text>
                <Text size="1" color="gray">Show browser desktop notifications (requires permission)</Text>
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
    </Box>
  )
}
