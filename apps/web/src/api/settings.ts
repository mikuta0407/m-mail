import { apiFetch } from './client'
import type { NotificationPref } from './types'

export function listNotificationPrefs(): Promise<NotificationPref[]> {
  return apiFetch('/api/settings/notifications')
}

export function updateNotificationPref(
  mailboxID: string,
  pref: { notify_enabled: boolean; desktop_enabled: boolean },
): Promise<NotificationPref> {
  return apiFetch(`/api/settings/notifications/${mailboxID}`, {
    method: 'PUT',
    body: JSON.stringify(pref),
  })
}
