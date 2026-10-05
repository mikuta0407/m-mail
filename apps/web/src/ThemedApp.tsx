import { useEffect, useState } from 'react'
import { BrowserRouter } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { Theme } from '@radix-ui/themes'
import type { ThemeProps } from '@radix-ui/themes'
import App from './App'
import { useApp } from './store/AppContext'
import { getAppConfig } from './api/config'

export default function ThemedApp() {
  const { colorScheme } = useApp()
  const [systemDark, setSystemDark] = useState(
    () => window.matchMedia('(prefers-color-scheme: dark)').matches
  )

  const { data: appConfig } = useQuery({
    queryKey: ['app-config'],
    queryFn: getAppConfig,
    staleTime: Infinity,
  })

  // index.html ships with the default name; apply APP_NAME once known.
  useEffect(() => {
    if (appConfig?.app_name) document.title = appConfig.app_name
  }, [appConfig?.app_name])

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
