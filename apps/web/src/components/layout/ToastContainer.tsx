import { Flex, Box, Text, IconButton } from '@radix-ui/themes'
import { useApp, useToasts } from '../../store/AppContext'

export default function ToastContainer() {
  const { removeToast } = useApp()
  const toasts = useToasts()

  if (toasts.length === 0) return null

  return (
    <Flex
      direction="column"
      gap="2"
      style={{
        position: 'fixed',
        bottom: 'var(--space-5)',
        left: 'var(--space-5)',
        zIndex: 2000,
        maxWidth: 340,
      }}
    >
      {toasts.map((toast) => (
        <Box
          key={toast.id}
          style={{
            background: 'var(--gray-12)',
            color: 'white',
            borderRadius: 'var(--radius-3)',
            padding: 'var(--space-3) var(--space-4)',
            boxShadow: 'var(--shadow-4)',
            animation: 'slideIn 0.2s ease',
          }}
        >
          <Flex justify="between" align="start" gap="3">
            <Box>
              <Text size="2" weight="bold" style={{ color: 'white' }}>
                {toast.title}
              </Text>
              {toast.body && (
                <Text size="1" style={{ color: 'var(--gray-6)', display: 'block', marginTop: 2 }}>
                  {toast.body}
                </Text>
              )}
            </Box>
            <IconButton
              size="1"
              variant="ghost"
              onClick={() => removeToast(toast.id)}
              style={{ color: 'var(--gray-6)', flexShrink: 0, marginTop: -2 }}
            >
              ✕
            </IconButton>
          </Flex>
        </Box>
      ))}
    </Flex>
  )
}
