import { useState } from 'react'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import {
  Box,
  Flex,
  Heading,
  Text,
  Button,
  Dialog,
  TextField,
  Select,
  Spinner,
  Card,
  IconButton,
} from '@radix-ui/themes'
import { listAccounts, createAccount, deleteAccount } from '../api/accounts'
import type { CreateAccountRequest } from '../api/accounts'

const defaultForm: CreateAccountRequest = {
  display_name: '',
  imap_host: '',
  imap_port: 993,
  imap_tls: 'tls',
  smtp_host: '',
  smtp_port: 587,
  smtp_tls: 'starttls',
  username: '',
  password: '',
}

export default function AccountsPage() {
  const queryClient = useQueryClient()
  const [dialogOpen, setDialogOpen] = useState(false)
  const [form, setForm] = useState<CreateAccountRequest>(defaultForm)
  const [formError, setFormError] = useState<string | null>(null)

  const { data: accounts, isLoading } = useQuery({
    queryKey: ['accounts'],
    queryFn: listAccounts,
  })

  const createMutation = useMutation({
    mutationFn: createAccount,
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['accounts'] })
      setDialogOpen(false)
      setForm(defaultForm)
      setFormError(null)
    },
    onError: (err: Error) => {
      setFormError(err.message)
    },
  })

  const deleteMutation = useMutation({
    mutationFn: deleteAccount,
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['accounts'] })
      queryClient.invalidateQueries({ queryKey: ['mailboxes'] })
    },
  })

  function handleCreate() {
    setFormError(null)
    if (!form.username || !form.password || !form.imap_host || !form.smtp_host) {
      setFormError('All fields are required')
      return
    }
    createMutation.mutate(form)
  }

  function field(key: keyof CreateAccountRequest, value: string | number) {
    setForm((prev) => ({ ...prev, [key]: value }))
  }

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
        <Heading size="5">Mail Accounts</Heading>
        <Dialog.Root open={dialogOpen} onOpenChange={setDialogOpen}>
          <Dialog.Trigger>
            <Button size="2">Add Account</Button>
          </Dialog.Trigger>
          <Dialog.Content style={{ maxWidth: 480 }}>
            <Dialog.Title>Add Mail Account</Dialog.Title>
            <Flex direction="column" gap="3" mt="3">
              <Box>
                <Text size="2" weight="medium">Display Name</Text>
                <TextField.Root
                  mt="1"
                  placeholder="My Gmail"
                  value={form.display_name}
                  onChange={(e) => field('display_name', e.target.value)}
                />
              </Box>
              <Box>
                <Text size="2" weight="medium">Email / Username</Text>
                <TextField.Root
                  mt="1"
                  placeholder="you@example.com"
                  value={form.username}
                  onChange={(e) => field('username', e.target.value)}
                />
              </Box>
              <Box>
                <Text size="2" weight="medium">Password</Text>
                <TextField.Root
                  mt="1"
                  type="password"
                  value={form.password}
                  onChange={(e) => field('password', e.target.value)}
                />
              </Box>

              <Flex gap="3">
                <Box style={{ flex: 1 }}>
                  <Text size="2" weight="medium">IMAP Host</Text>
                  <TextField.Root
                    mt="1"
                    placeholder="imap.gmail.com"
                    value={form.imap_host}
                    onChange={(e) => field('imap_host', e.target.value)}
                  />
                </Box>
                <Box style={{ width: 80 }}>
                  <Text size="2" weight="medium">Port</Text>
                  <TextField.Root
                    mt="1"
                    type="number"
                    value={String(form.imap_port)}
                    onChange={(e) => field('imap_port', parseInt(e.target.value) || 993)}
                  />
                </Box>
                <Box style={{ width: 110 }}>
                  <Text size="2" weight="medium">TLS</Text>
                  <Select.Root
                    value={form.imap_tls}
                    onValueChange={(v) => field('imap_tls', v as 'tls' | 'starttls' | 'none')}
                    size="2"
                  >
                    <Select.Trigger mt="1" style={{ width: '100%' }} />
                    <Select.Content>
                      <Select.Item value="tls">TLS</Select.Item>
                      <Select.Item value="starttls">STARTTLS</Select.Item>
                      <Select.Item value="none">None</Select.Item>
                    </Select.Content>
                  </Select.Root>
                </Box>
              </Flex>

              <Flex gap="3">
                <Box style={{ flex: 1 }}>
                  <Text size="2" weight="medium">SMTP Host</Text>
                  <TextField.Root
                    mt="1"
                    placeholder="smtp.gmail.com"
                    value={form.smtp_host}
                    onChange={(e) => field('smtp_host', e.target.value)}
                  />
                </Box>
                <Box style={{ width: 80 }}>
                  <Text size="2" weight="medium">Port</Text>
                  <TextField.Root
                    mt="1"
                    type="number"
                    value={String(form.smtp_port)}
                    onChange={(e) => field('smtp_port', parseInt(e.target.value) || 587)}
                  />
                </Box>
                <Box style={{ width: 110 }}>
                  <Text size="2" weight="medium">TLS</Text>
                  <Select.Root
                    value={form.smtp_tls}
                    onValueChange={(v) => field('smtp_tls', v as 'tls' | 'starttls' | 'none')}
                    size="2"
                  >
                    <Select.Trigger mt="1" style={{ width: '100%' }} />
                    <Select.Content>
                      <Select.Item value="tls">TLS</Select.Item>
                      <Select.Item value="starttls">STARTTLS</Select.Item>
                      <Select.Item value="none">None</Select.Item>
                    </Select.Content>
                  </Select.Root>
                </Box>
              </Flex>

              {formError && <Text color="red" size="2">{formError}</Text>}

              <Flex justify="end" gap="2" mt="2">
                <Dialog.Close>
                  <Button variant="soft" color="gray">Cancel</Button>
                </Dialog.Close>
                <Button onClick={handleCreate} loading={createMutation.isPending}>
                  Add Account
                </Button>
              </Flex>
            </Flex>
          </Dialog.Content>
        </Dialog.Root>
      </Flex>

      <Flex direction="column" gap="3">
        {accounts?.length === 0 && (
          <Text color="gray">No accounts yet. Add one to get started.</Text>
        )}
        {accounts?.map((account) => (
          <Card key={account.id}>
            <Flex justify="between" align="center">
              <Box>
                <Text weight="medium">{account.display_name || account.username}</Text>
                <Text size="2" color="gray" as="p">{account.username}</Text>
                <Text size="1" color="gray">
                  IMAP: {account.imap_host}:{account.imap_port} ({account.imap_tls}) &bull;{' '}
                  SMTP: {account.smtp_host}:{account.smtp_port} ({account.smtp_tls})
                </Text>
              </Box>
              <IconButton
                color="red"
                variant="ghost"
                onClick={() => {
                  if (confirm(`Remove account ${account.username}?`)) {
                    deleteMutation.mutate(account.id)
                  }
                }}
              >
                🗑
              </IconButton>
            </Flex>
          </Card>
        ))}
      </Flex>
    </Box>
  )
}
