import { useNavigate, useSearchParams } from 'react-router-dom'
import { Box, Flex, IconButton, Text } from '@radix-ui/themes'
import MessageView from '../components/message/MessageView'
import { useT } from '../i18n'

/** A search result opened from the search index (see MessageView's indexedId). */
export default function IndexedMessagePage() {
  const t = useT()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const accountId = params.get('account_id') ?? ''
  const messageId = params.get('message_id') ?? ''
  const mailboxId = params.get('mailbox_id') ?? ''

  if (!accountId || !messageId) {
    return (
      <Flex align="center" justify="center" style={{ height: '100%' }}>
        <Text color="gray">{t('No message to show.')}</Text>
      </Flex>
    )
  }
  return (
    <Flex direction="column" style={{ height: '100%', overflow: 'hidden' }}>
      <Flex align="center" gap="2" px="3" style={{ height: 36, borderBottom: '1px solid var(--gray-4)', flexShrink: 0 }}>
        <IconButton variant="ghost" size="1" onClick={() => navigate(-1)} title={t('Back to results')}>
          ←
        </IconButton>
        <Text size="2" color="gray">{t('Back to results')}</Text>
      </Flex>
      <Box style={{ flex: 1, overflow: 'hidden' }}>
        <MessageView key={`${accountId}-${messageId}`} accountId={accountId} mailboxId={mailboxId} uid={0} indexedId={messageId} />
      </Box>
    </Flex>
  )
}
