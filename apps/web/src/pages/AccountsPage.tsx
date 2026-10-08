import { useState } from 'react'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import {
  Box, Flex, Heading, Text, Button, Dialog, TextField,
  Select, Spinner, Card, IconButton, Badge,
} from '@radix-ui/themes'
import { listAccounts, createAccount, updateAccount, deleteAccount, testConnection } from '../api/accounts'
import { getAppConfig } from '../api/config'
import type { CreateAccountRequest, UpdateAccountRequest } from '../api/accounts'
import type { Account } from '../api/types'
import { useT } from '../i18n'

type FormData = CreateAccountRequest & { id?: string }

const defaultForm: FormData = {
  display_name: '',
  sender_name: '',
  imap_host: '',
  imap_port: 993,
  imap_tls: 'tls',
  smtp_host: '',
  smtp_port: 587,
  smtp_tls: 'starttls',
  username: '',
  email_address: '',
  password: '',
}

/** A port number typed by the user, or null when it isn't one (1-65535). */
function parsePort(value: string): number | null {
  if (!/^\d+$/.test(value.trim())) return null
  const port = parseInt(value, 10)
  return port >= 1 && port <= 65535 ? port : null
}

function AccountForm({
  initial,
  isEdit,
  onSubmit,
  onClose,
  isPending,
  error,
}: {
  initial: FormData
  isEdit: boolean
  onSubmit: (form: FormData) => void
  onClose: () => void
  isPending: boolean
  error: string | null
}) {
  const t = useT()
  const [form, setForm] = useState<FormData>(initial)
  const [testStatus, setTestStatus] = useState<'idle' | 'loading' | 'ok' | 'error'>('idle')
  const [testError, setTestError] = useState<string | null>(null)
  // Ports as typed: a cleared field stays empty while editing and is only
  // validated on test / submit.
  const [imapPort, setImapPort] = useState(String(initial.imap_port))
  const [smtpPort, setSmtpPort] = useState(String(initial.smtp_port))
  const [portError, setPortError] = useState<string | null>(null)

  function field(key: keyof FormData, value: string | number) {
    setForm((prev) => ({ ...prev, [key]: value }))
  }

  /** The ports as numbers, or null (with the error shown) when one is invalid. */
  function validPorts(): { imap_port: number; smtp_port: number } | null {
    const imap = parsePort(imapPort)
    const smtp = parsePort(smtpPort)
    if (imap === null || smtp === null) {
      setPortError(t('Enter a valid {protocol} port (1-65535).', { protocol: imap === null ? 'IMAP' : 'SMTP' }))
      return null
    }
    setPortError(null)
    return { imap_port: imap, smtp_port: smtp }
  }

  function handleSubmit() {
    const ports = validPorts()
    if (ports) onSubmit({ ...form, ...ports })
  }

  async function handleTest() {
    const ports = validPorts()
    if (!ports) return
    setTestStatus('loading')
    setTestError(null)
    try {
      await testConnection({
        imap_host: form.imap_host,
        imap_port: ports.imap_port,
        imap_tls: form.imap_tls,
        smtp_host: form.smtp_host,
        smtp_port: ports.smtp_port,
        smtp_tls: form.smtp_tls,
        username: form.username,
        password: form.password || '',
        // Editing without a new password: the server tests with the stored one.
        account_id: isEdit ? form.id : undefined,
      })
      setTestStatus('ok')
    } catch (e: unknown) {
      setTestStatus('error')
      setTestError(e instanceof Error ? e.message : t('Connection failed'))
    }
  }

  return (
    <Flex direction="column" gap="3" mt="3">
      <Box>
        <Text size="2" weight="medium">{t('Account Label')}</Text>
        <Text size="1" color="gray">{t('Shown only in this app (e.g. "Work Gmail")')}</Text>
        <TextField.Root mt="1" placeholder={t('Work Gmail')} value={form.display_name} onChange={(e) => field('display_name', e.target.value)} />
      </Box>
      <Box>
        <Text size="2" weight="medium">{t('Sender Name')}</Text>
        <Text size="1" color="gray">{t('Shown to recipients in From: (e.g. "John Doe")')}</Text>
        <TextField.Root mt="1" placeholder={t('John Doe')} value={form.sender_name} onChange={(e) => field('sender_name', e.target.value)} />
      </Box>
      <Box>
        <Text size="2" weight="medium">{t('Username')}</Text>
        <Text size="1" color="gray">{t('IMAP/SMTP login name')}</Text>
        <TextField.Root mt="1" placeholder="you@example.com" value={form.username} onChange={(e) => field('username', e.target.value)} />
      </Box>
      <Box>
        <Text size="2" weight="medium">{t('Email Address')}</Text>
        <Text size="1" color="gray">{t('Used as the From: address (leave blank if same as username)')}</Text>
        <TextField.Root mt="1" type="email" placeholder={form.username.includes('@') ? form.username : 'you@example.com'} value={form.email_address} onChange={(e) => field('email_address', e.target.value)} />
      </Box>
      <Box>
        <Text size="2" weight="medium">{t('Password')} {isEdit && <Text size="1" color="gray">{t('(leave blank to keep current)')}</Text>}</Text>
        <TextField.Root mt="1" type="password" value={form.password} onChange={(e) => field('password', e.target.value)} />
      </Box>

      <Flex gap="3">
        <Box style={{ flex: 1 }}>
          <Text size="2" weight="medium">{t('IMAP Host')}</Text>
          <TextField.Root mt="1" placeholder="imap.gmail.com" value={form.imap_host} onChange={(e) => field('imap_host', e.target.value)} />
        </Box>
        <Box style={{ width: 80 }}>
          <Text size="2" weight="medium">{t('Port')}</Text>
          <TextField.Root mt="1" type="number" placeholder="993" value={imapPort} onChange={(e) => setImapPort(e.target.value)} />
        </Box>
        <Box style={{ width: 110 }}>
          <Text size="2" weight="medium">TLS</Text>
          <Select.Root value={form.imap_tls} onValueChange={(v) => field('imap_tls', v)} size="2">
            <Select.Trigger mt="1" style={{ width: '100%' }} />
            <Select.Content>
              <Select.Item value="tls">TLS</Select.Item>
              <Select.Item value="starttls">STARTTLS</Select.Item>
              <Select.Item value="none">{t('None')}</Select.Item>
            </Select.Content>
          </Select.Root>
        </Box>
      </Flex>

      <Flex gap="3">
        <Box style={{ flex: 1 }}>
          <Text size="2" weight="medium">{t('SMTP Host')}</Text>
          <TextField.Root mt="1" placeholder="smtp.gmail.com" value={form.smtp_host} onChange={(e) => field('smtp_host', e.target.value)} />
        </Box>
        <Box style={{ width: 80 }}>
          <Text size="2" weight="medium">{t('Port')}</Text>
          <TextField.Root mt="1" type="number" placeholder="587" value={smtpPort} onChange={(e) => setSmtpPort(e.target.value)} />
        </Box>
        <Box style={{ width: 110 }}>
          <Text size="2" weight="medium">TLS</Text>
          <Select.Root value={form.smtp_tls} onValueChange={(v) => field('smtp_tls', v)} size="2">
            <Select.Trigger mt="1" style={{ width: '100%' }} />
            <Select.Content>
              <Select.Item value="tls">TLS</Select.Item>
              <Select.Item value="starttls">STARTTLS</Select.Item>
              <Select.Item value="none">{t('None')}</Select.Item>
            </Select.Content>
          </Select.Root>
        </Box>
      </Flex>

      {/* Connection test */}
      <Flex align="center" gap="2">
        <Button size="2" variant="soft" color="gray" onClick={handleTest} loading={testStatus === 'loading'}>
          {t('Test Connection')}
        </Button>
        {testStatus === 'ok' && <Badge color="green">{t('Connected ✓')}</Badge>}
        {testStatus === 'error' && <Text size="2" color="red">{testError}</Text>}
      </Flex>

      {portError && <Text color="red" size="2">{portError}</Text>}
      {error && <Text color="red" size="2">{error}</Text>}

      <Flex justify="end" gap="2" mt="2">
        <Button variant="soft" color="gray" onClick={onClose}>{t('Cancel')}</Button>
        <Button onClick={handleSubmit} loading={isPending}>
          {isEdit ? t('Save Changes') : t('Add Account')}
        </Button>
      </Flex>
    </Flex>
  )
}

export default function AccountsPage() {
  const t = useT()
  const queryClient = useQueryClient()
  const [addOpen, setAddOpen] = useState(false)
  const [editAccount, setEditAccount] = useState<Account | null>(null)
  const [formError, setFormError] = useState<string | null>(null)

  const { data: accounts, isLoading } = useQuery({
    queryKey: ['accounts'],
    queryFn: listAccounts,
  })

  const { data: config } = useQuery({
    queryKey: ['app-config'],
    queryFn: getAppConfig,
  })
  // 0 means unlimited.
  const maxAccounts = config?.max_accounts_per_user ?? 3
  const atLimit = maxAccounts > 0 && (accounts?.length ?? 0) >= maxAccounts

  const createMutation = useMutation({
    mutationFn: (req: CreateAccountRequest) => createAccount(req),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['accounts'] })
      setAddOpen(false)
      setFormError(null)
    },
    onError: (e: Error) => setFormError(e.message),
  })

  const updateMutation = useMutation({
    mutationFn: ({ id, req }: { id: string; req: UpdateAccountRequest }) => updateAccount(id, req),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['accounts'] })
      queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
      setEditAccount(null)
      setFormError(null)
    },
    onError: (e: Error) => setFormError(e.message),
  })

  const deleteMutation = useMutation({
    mutationFn: deleteAccount,
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['accounts'] })
      queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
      setFormError(null)
    },
    onError: (e: Error) => setFormError(e.message),
  })

  if (isLoading) {
    return (
      <Flex align="center" justify="center" style={{ height: '100%' }}>
        <Spinner size="3" />
      </Flex>
    )
  }

  return (
    <Box p="5" style={{ maxWidth: 640 }}>
      <Flex justify="between" align="center" mb="4">
        <Heading size="5">{t('Mail Accounts')}</Heading>
        <Button size="2" disabled={atLimit} onClick={() => { setFormError(null); setAddOpen(true) }}>
          {t('Add Account')}
        </Button>
      </Flex>
      {atLimit && (
        <Text as="p" size="2" color="gray" mb="3">
          {maxAccounts === 1
            ? t('You can register up to 1 account.')
            : t('You can register up to {n} accounts.', { n: maxAccounts })}
        </Text>
      )}

      <Flex direction="column" gap="3">
        {formError && !addOpen && !editAccount && (
          <Text color="red" size="2">{formError}</Text>
        )}
        {accounts?.length === 0 && (
          <Text color="gray">{t('No accounts yet. Add one to get started.')}</Text>
        )}
        {accounts?.map((account) => (
          <Card key={account.id}>
            <Flex justify="between" align="center">
              <Box>
                <Text weight="medium">{account.display_name || account.username}</Text>
                <Text size="2" color="gray" as="p">
                  {account.email_address || account.username}
                  {account.sender_name && ` · ${account.sender_name}`}
                </Text>
                <Text size="1" color="gray">
                  IMAP: {account.imap_host}:{account.imap_port} ({account.imap_tls}) &bull;{' '}
                  SMTP: {account.smtp_host}:{account.smtp_port} ({account.smtp_tls})
                </Text>
              </Box>
              <Flex gap="2">
                <IconButton variant="ghost" size="2" onClick={() => { setFormError(null); setEditAccount(account) }}>
                  ✏️
                </IconButton>
                <IconButton
                  color="red"
                  variant="ghost"
                  size="2"
                  onClick={() => {
                    if (confirm(t('Remove account {name}?', { name: account.username }))) {
                      deleteMutation.mutate(account.id)
                    }
                  }}
                >
                  🗑
                </IconButton>
              </Flex>
            </Flex>
          </Card>
        ))}
      </Flex>

      {/* Add dialog */}
      <Dialog.Root open={addOpen} onOpenChange={setAddOpen}>
        <Dialog.Content style={{ maxWidth: 480 }}>
          <Dialog.Title>{t('Add Mail Account')}</Dialog.Title>
          <AccountForm
            initial={defaultForm}
            isEdit={false}
            onSubmit={(form) => createMutation.mutate(form)}
            onClose={() => setAddOpen(false)}
            isPending={createMutation.isPending}
            error={formError}
          />
        </Dialog.Content>
      </Dialog.Root>

      {/* Edit dialog */}
      {editAccount && (
        <Dialog.Root open onOpenChange={(open) => !open && setEditAccount(null)}>
          <Dialog.Content style={{ maxWidth: 480 }}>
            <Dialog.Title>{t('Edit Account')}</Dialog.Title>
            <AccountForm
              initial={{
                ...editAccount,
                password: '',
              }}
              isEdit
              onSubmit={(form) =>
                updateMutation.mutate({
                  id: editAccount.id,
                  req: { ...form, password: form.password || undefined },
                })
              }
              onClose={() => setEditAccount(null)}
              isPending={updateMutation.isPending}
              error={formError}
            />
          </Dialog.Content>
        </Dialog.Root>
      )}
    </Box>
  )
}
