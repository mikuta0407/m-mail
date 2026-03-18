import { useState } from 'react'
import { useNavigate, Link } from 'react-router-dom'
import { Box, Card, Flex, Heading, Text, TextField, Button } from '@radix-ui/themes'
import { register } from '../api/auth'
import { useApp } from '../store/AppContext'

export default function RegisterPage() {
  const navigate = useNavigate()
  const { setUser } = useApp()
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [loading, setLoading] = useState(false)

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault()
    setError(null)
    setLoading(true)
    try {
      const { user } = await register(email, password)
      setUser(user)
      navigate('/', { replace: true })
    } catch (err: unknown) {
      const message = err instanceof Error ? err.message : 'Registration failed'
      setError(message)
    } finally {
      setLoading(false)
    }
  }

  return (
    <Flex align="center" justify="center" style={{ minHeight: '100vh', background: 'var(--gray-2)' }}>
      <Card style={{ width: 360, padding: 'var(--space-6)' }}>
        <Flex direction="column" gap="5">
          <Heading size="6" align="center">m-mail</Heading>
          <form onSubmit={handleSubmit}>
            <Flex direction="column" gap="3">
              <Box>
                <Text as="label" size="2" weight="medium" htmlFor="email">Email</Text>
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
                <Text as="label" size="2" weight="medium" htmlFor="password">Password</Text>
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
                Create account
              </Button>
            </Flex>
          </form>
          <Text size="2" align="center" color="gray">
            Already have an account?{' '}
            <Link to="/login" style={{ color: 'var(--accent-9)' }}>Sign in</Link>
          </Text>
        </Flex>
      </Card>
    </Flex>
  )
}
