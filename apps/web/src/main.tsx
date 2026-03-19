import { StrictMode, useEffect, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { BrowserRouter } from 'react-router-dom'
import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query'
import { Theme } from '@radix-ui/themes'
import type { ThemeProps } from '@radix-ui/themes'
import '@radix-ui/themes/styles.css'
import './index.css'
import App from './App'
import { AppProvider, useApp } from './store/AppContext'
import { getAppConfig } from './api/config'

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      retry: 1,
      staleTime: 30_000,
    },
  },
})

function ThemedApp() {
  const { colorScheme } = useApp()
  const [systemDark, setSystemDark] = useState(
    () => window.matchMedia('(prefers-color-scheme: dark)').matches
  )

  const { data: appConfig } = useQuery({
    queryKey: ['app-config'],
    queryFn: getAppConfig,
    staleTime: Infinity,
  })

  useEffect(() => {
    const mq = window.matchMedia('(prefers-color-scheme: dark)')
    const handler = (e: MediaQueryListEvent) => setSystemDark(e.matches)
    mq.addEventListener('change', handler)
    return () => mq.removeEventListener('change', handler)
  }, [])

  const appearance =
    colorScheme === 'system' ? (systemDark ? 'dark' : 'light') : colorScheme

  const accentColor = (appConfig?.accent_color ?? 'blue') as ThemeProps['accentColor']

  return (
    <Theme accentColor={accentColor} grayColor="slate" radius="medium" appearance={appearance}>
      <BrowserRouter>
        <App />
      </BrowserRouter>
    </Theme>
  )
}

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <AppProvider>
        <ThemedApp />
      </AppProvider>
    </QueryClientProvider>
  </StrictMode>,
)
