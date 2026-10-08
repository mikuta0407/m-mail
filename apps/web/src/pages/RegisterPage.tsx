import { useState } from 'react'
import { useNavigate, Link } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Box, Card, Flex, Heading, Text, TextField, Button, Spinner } from '@radix-ui/themes'
import { register, getRegistrationStatus } from '../api/auth'
import { getAppConfig } from '../api/config'
import { useApp } from '../store/AppContext'
import { useT } from '../i18n'

const MAX_PASSWORD_BYTES = 72

export default function RegisterPage() {
  const navigate = useNavigate()
  const { setUser } = useApp()
  const t = useT()
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [loading, setLoading] = useState(false)
  const queryClient = useQueryClient()
  const { data: appConfig } = useQuery({
    queryKey: ['app-config'],
    queryFn: getAppConfig,
    staleTime: Infinity,
  })
  const { data: registration, isPending: statusPending } = useQuery({
    queryKey: ['registration'],
    queryFn: getRegistrationStatus,
  })

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault()
    setError(null)
    // bcrypt only uses the first 72 bytes; the server rejects longer passwords.
    if (new TextEncoder().encode(password).length > MAX_PASSWORD_BYTES) {
      setError(t('Password is too long (max {n} bytes).', { n: MAX_PASSWORD_BYTES }))
      return
    }
    setLoading(true)
    try {
      const { user } = await register(email, password)
      // Registration signs the user in; drop an earlier session's cache and
      // seed the session query so AuthGate doesn't bounce to /login on a
      // stale cached error.
      queryClient.removeQueries({ predicate: (q) => q.queryKey[0] !== 'app-config' })
      queryClient.setQueryData(['me'], user)
      queryClient.invalidateQueries({ queryKey: ['registration'] })
      setUser(user)
      navigate('/', { replace: true })
    } catch (err: unknown) {
      const message = err instanceof Error ? err.message : t('Registration failed')
      setError(message)
    } finally {
      setLoading(false)
    }
  }

  return (
    <Flex align="center" justify="center" style={{ minHeight: '100vh', background: 'var(--gray-2)' }}>
      <Card style={{ width: 360, padding: 'var(--space-6)' }}>
        <Flex direction="column" gap="5">
          <Heading size="6" align="center">{appConfig?.app_name ?? 'm-mail'}</Heading>
          {statusPending ? (
            <Flex justify="center"><Spinner /></Flex>
          ) : !registration?.enabled ? (
            <Text size="2" align="center" color="gray">
              {t('Registration is disabled. Ask an administrator to enable it.')}
            </Text>
          ) : (
          <form onSubmit={handleSubmit}>
            <Flex direction="column" gap="3">
              <Box>
                <Text as="label" size="2" weight="medium" htmlFor="email">{t('Email')}</Text>
                <TextField.Root
                  id="email"
                  type="email"
                  placeholder="you@example.com"
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                  required
                  mt="1"
                />
              </Box>
              <Box>
                <Text as="label" size="2" weight="medium" htmlFor="password">{t('Password')}</Text>
                <TextField.Root
                  id="password"
                  type="password"
                  placeholder={t('At least 8 characters')}
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  required
                  minLength={8}
                  mt="1"
                />
              </Box>
              {error && (
                <Text size="2" color="red">{error}</Text>
              )}
              <Button type="submit" loading={loading} style={{ width: '100%' }}>
                {t('Create account')}
              </Button>
            </Flex>
          </form>
          )}
          <Text size="2" align="center" color="gray">
            {t('Already have an account?')}{' '}
            <Link to="/login" style={{ color: 'var(--accent-9)' }}>{t('Sign in')}</Link>
          </Text>
        </Flex>
      </Card>
    </Flex>
  )
}
