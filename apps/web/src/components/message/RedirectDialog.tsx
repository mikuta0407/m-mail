import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Button, Dialog, Flex, Text } from '@radix-ui/themes'
import RecipientField from '../compose/RecipientField'
import { redirectMessage } from '../../api/send'
import { useApp } from '../../store/AppContext'
import { splitAddrs } from '../../utils/addresses'
import { watchOutbox } from '../../utils/outbox'
import { useT } from '../../i18n'
import type { MessageSource } from '../../api/types'
import type { MessageLocation } from '../../utils/forward'

/** Asks for recipients and sends an existing message to them unchanged. */
export default function RedirectDialog({ accountId, source, original, subject, onClose }: {
  accountId: string
  source: MessageSource
  /** The message on the mail server, to flag it as forwarded. */
  original?: MessageLocation
  subject: string
  onClose: () => void
}) {
  const t = useT()
  const { addToast } = useApp()
  const queryClient = useQueryClient()
  const [to, setTo] = useState('')
  const { mutate, isPending, error } = useMutation({
    mutationFn: () => redirectMessage({
      account_id: accountId,
      to: splitAddrs(to),
      source,
      original_mailbox_id: original?.mailboxId,
      original_uid: original?.uid,
      original_uid_validity: original?.uidValidity,
    }),
    onSuccess: (res) => {
      addToast(t('Message queued'), t('m-mail will send it from the outbox.'))
      void watchOutbox(res.outbox_id, addToast, queryClient)
      onClose()
    },
  })

  return (
    <Dialog.Root open onOpenChange={(open) => { if (!open && !isPending) onClose() }}>
      {/* Keys typed here must not reach the message row this may be opened from. */}
      <Dialog.Content maxWidth="480px" onKeyDown={(e) => e.stopPropagation()} onClick={(e) => e.stopPropagation()}>
        <Dialog.Title size="4">{t('Resend unchanged')}</Dialog.Title>
        <Dialog.Description size="2" color="gray" mb="3">
          {t('Sends "{subject}" as it is, with its original sender, text and attachments. Replies go to the original sender. Some mail servers refuse messages with another sender; use a normal forward then.', { subject: subject || t('(no subject)') })}
        </Dialog.Description>
        <RecipientField label={t('To')} value="" onChange={setTo} placeholder="recipient@example.com" autoFocus />
        {error && <Text as="p" size="2" color="red" mt="2">{error.message}</Text>}
        <Flex justify="end" gap="2" mt="4">
          <Button variant="soft" color="gray" disabled={isPending} onClick={onClose}>{t('Cancel')}</Button>
          <Button loading={isPending} disabled={!to.trim()} onClick={() => mutate()}>{t('Send')}</Button>
        </Flex>
      </Dialog.Content>
    </Dialog.Root>
  )
}
