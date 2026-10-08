import { useState } from 'react'
import { useNavigate, Link } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Box, Card, Flex, Heading, Text, TextField, Button } from '@radix-ui/themes'
import { login, getRegistrationStatus } from '../api/auth'
import { getAppConfig } from '../api/config'
import { useApp } from '../store/AppContext'
import { useT } from '../i18n'

export default function LoginPage() {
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
  const { data: registration } = useQuery({
    queryKey: ['registration'],
    queryFn: getRegistrationStatus,
  })

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault()
    setError(null)
    setLoading(true)
    try {
      const { user } = await login(email, password)
      // Drop whatever an earlier session left in the cache (possibly another
      // user's) and seed the session query so AuthGate doesn't bounce back
      // to /login on a stale cached error.
      queryClient.removeQueries({ predicate: (q) => q.queryKey[0] !== 'app-config' })
      queryClient.setQueryData(['me'], user)
      setUser(user)
      navigate('/', { replace: true })
    } catch (err: unknown) {
      const message = err instanceof Error ? err.message : t('Login failed')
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
                  placeholder="••••••••"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  required
                  mt="1"
                />
              </Box>
              {error && (
                <Text size="2" color="red">{error}</Text>
              )}
              <Button type="submit" loading={loading} style={{ width: '100%' }}>
                {t('Sign in')}
              </Button>
            </Flex>
          </form>
          {registration?.enabled && (
            <Text size="2" align="center" color="gray">
              {t("Don't have an account?")}{' '}
              <Link to="/register" style={{ color: 'var(--accent-9)' }}>{t('Create account')}</Link>
            </Text>
          )}
        </Flex>
      </Card>
    </Flex>
  )
}
