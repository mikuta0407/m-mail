import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { useQueries, useQuery, useQueryClient } from '@tanstack/react-query'
import { AlertDialog, Box, Button, Callout, Flex, Heading, Spinner, Text, useThemeContext } from '@radix-ui/themes'
import { exportFilters, listFilters, replaceFilters } from '../api/filters'
import type { FilterIssue } from '../api/filters'
import { APIError, isAPIError } from '../api/client'
import { listAccounts } from '../api/accounts'
import { listMailboxes } from '../api/mailboxes'
import { useApp } from '../store/AppContext'
import { useT } from '../i18n'
import { readStorage, writeStorage } from '../utils/storage'
import { isNoselect } from '../utils/mailbox'
import { parseIssuePath, validateFilterDoc } from '../utils/filterJson'
import type { JsonIssue } from '../utils/filterJson'
import FilterJsonEditor from '../components/filters/FilterJsonEditor'
import type { EditorStatus, FilterJsonEditorHandle } from '../components/filters/FilterJsonEditor'

// Edit all filters as one JSON document (the export format) and replace
// them with it. Unsaved text is kept in the browser as a draft.

const DRAFT_KEY = 'm-mail:filters-json-draft'

function docText(doc: object): string {
  // exported_at only describes a file; it means nothing here.
  const copy: Record<string, unknown> = { ...doc }
  delete copy.exported_at
  return JSON.stringify(copy, null, 2) + '\n'
}

export default function FiltersJsonPage() {
  const t = useT()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const { addToast } = useApp()
  const dark = useThemeContext().appearance === 'dark'
  const editorRef = useRef<FilterJsonEditorHandle>(null)

  // Folder names for completion, by account address.
  const { data: accounts = [] } = useQuery({ queryKey: ['accounts'], queryFn: listAccounts })
  const mailboxQueries = useQueries({
    queries: accounts.map((account) => ({
      queryKey: ['mailboxes', account.id],
      queryFn: () => listMailboxes(account.id),
    })),
  })
  const foldersByEmail = new Map<string, string[]>()
  accounts.forEach((account, i) => {
    const names = (mailboxQueries[i]?.data ?? []).filter((m) => !isNoselect(m)).map((m) => m.name)
    foldersByEmail.set((account.email_address || account.username).toLowerCase(), names)
  })
  const foldersRef = useRef(foldersByEmail)
  foldersRef.current = foldersByEmail

  const { data: filters = [] } = useQuery({ queryKey: ['filters'], queryFn: listFilters })

  // The saved filters as text: the starting point and what "Revert" restores.
  const exportQuery = useQuery({
    queryKey: ['filters-export'],
    queryFn: exportFilters,
    gcTime: 0,
    staleTime: Infinity,
    refetchOnWindowFocus: false,
  })
  const [baseline, setBaseline] = useState<string | null>(null)
  const [text, setText] = useState('')
  const [draft, setDraft] = useState<string | null>(null)
  if (exportQuery.data && baseline === null) {
    const saved = docText(exportQuery.data)
    const stored = readStorage(DRAFT_KEY)
    setBaseline(saved)
    setText(saved)
    if (stored && stored !== saved) setDraft(stored)
  }
  const dirty = baseline !== null && text !== baseline

  const [status, setStatus] = useState<EditorStatus>({ state: 'checking' })
  const [confirmSave, setConfirmSave] = useState(false)
  const [saving, setSaving] = useState(false)

  function handleChange(next: string) {
    setText(next)
    if (next === baseline) writeStorage(DRAFT_KEY, '')
    else writeStorage(DRAFT_KEY, next)
  }

  useEffect(() => {
    if (!dirty) return
    const warn = (e: BeforeUnloadEvent) => e.preventDefault()
    window.addEventListener('beforeunload', warn)
    return () => window.removeEventListener('beforeunload', warn)
  }, [dirty])

  function serverIssue(issue: FilterIssue): JsonIssue {
    let message = issue.error
    if (issue.code === 'ACCOUNT_NOT_FOUND') message = t('None of your accounts matches this.')
    else if (issue.code === 'MAILBOX_NOT_FOUND') message = t('The account has no folder with this name.')
    return {
      path: issue.index < 0 ? ['filters'] : ['filters', issue.index, ...parseIssuePath(issue.path)],
      message,
      severity: 'error',
    }
  }

  // Structure first; the server's dry run (accounts, folders, loops) only
  // for a document that passes it.
  const check = async (value: string, signal: AbortSignal): Promise<JsonIssue[]> => {
    const doc: unknown = JSON.parse(value)
    const issues = validateFilterDoc(doc)
    if (issues.some((i) => i.severity === 'error')) return issues
    try {
      const res = await replaceFilters(doc, { dryRun: true, signal })
      return [...issues, ...res.errors.map(serverIssue)]
    } catch (err) {
      if (signal.aborted) throw err
      return [...issues, { path: [], message: err instanceof Error ? err.message : String(err), severity: 'error' }]
    }
  }

  const parsedOK = status.state !== 'syntax'
  const valid = status.state === 'checked' && status.errors === 0
  const newCount = useMemo(() => {
    try {
      const doc = JSON.parse(text) as { filters?: unknown[] }
      return Array.isArray(doc.filters) ? doc.filters.length : 0
    } catch {
      return 0
    }
  }, [text])

  function format() {
    try {
      editorRef.current?.setText(JSON.stringify(JSON.parse(text), null, 2) + '\n')
    } catch {
      // not valid JSON: nothing to format
    }
  }

  function revert() {
    if (baseline === null) return
    if (dirty && !confirm(t('Discard your changes and go back to the saved filters?'))) return
    editorRef.current?.setText(baseline)
    writeStorage(DRAFT_KEY, '')
  }

  function leave() {
    if (dirty && !confirm(t('Leave without saving? Your changes are kept as a draft in this browser.'))) return
    navigate('/filters')
  }

  async function save() {
    setSaving(true)
    try {
      const res = await replaceFilters(JSON.parse(text))
      if (!res.valid) {
        addToast(t('Not saved'), t('The document has {n} problems; see the marks in the editor.', { n: res.errors.length }))
        editorRef.current?.recheck()
        return
      }
      queryClient.setQueryData(['filters'], res.filters ?? [])
      setBaseline(text)
      writeStorage(DRAFT_KEY, '')
      addToast(t('Filters saved'), t('{n} filters are now in place.', { n: res.filters?.length ?? 0 }))
    } catch (err) {
      const body = isAPIError(err, 'FILTER_RUNNING')
        ? t('A filter is running. Save again when it is done.')
        : err instanceof APIError ? err.message : String(err)
      addToast(t('Not saved'), body)
    } finally {
      setSaving(false)
    }
  }

  let statusText: string
  let statusColor: 'gray' | 'green' | 'red' | 'amber' = 'gray'
  switch (status.state) {
    case 'checking':
      statusText = t('Checking…')
      break
    case 'syntax':
      statusText = t('JSON syntax error: {n}', { n: status.errors })
      statusColor = 'red'
      break
    case 'checked':
      if (status.errors > 0) {
        statusText = t('{n} problems', { n: status.errors })
        statusColor = 'red'
      } else if (status.warnings > 0) {
        statusText = t('No errors ({n} warnings)', { n: status.warnings })
        statusColor = 'amber'
      } else {
        statusText = t('No problems')
        statusColor = 'green'
      }
  }

  return (
    <Flex direction="column" p="4" gap="3" style={{ height: '100%', maxWidth: 1100 }}>
      <Flex justify="between" align="end" gap="3" wrap="wrap">
        <Box>
          <Link
            to="/filters"
            onClick={(e) => { e.preventDefault(); leave() }}
            style={{ fontSize: 'var(--font-size-1)', color: 'var(--accent-11)', textDecoration: 'none' }}
          >
            ← {t('Filter settings')}
          </Link>
          <Heading size="5">{t('Edit filters as JSON')}</Heading>
        </Box>
        <Flex gap="2" align="center">
          <Button size="2" variant="ghost" onClick={format} disabled={!parsedOK}>{t('Format')}</Button>
          <Button size="2" variant="ghost" onClick={revert} disabled={!dirty}>{t('Revert')}</Button>
          <Button size="2" onClick={() => setConfirmSave(true)} disabled={!dirty || !valid || saving} loading={saving}>
            {t('Save')}
          </Button>
        </Flex>
      </Flex>

      <Text size="1" color="gray">
        {t('Saving replaces all filters with this document, in its order. Ctrl+Space suggests keys, values and folder names; Ctrl+Shift+M lists the problems.')}
      </Text>

      {draft !== null && (
        <Callout.Root color="amber" size="1">
          <Callout.Text>
            {t('There is an unsaved draft from an earlier visit.')}{' '}
            <Button size="1" variant="soft" onClick={() => { editorRef.current?.setText(draft); setDraft(null) }}>
              {t('Restore it')}
            </Button>{' '}
            <Button size="1" variant="ghost" color="gray" onClick={() => { writeStorage(DRAFT_KEY, ''); setDraft(null) }}>
              {t('Discard')}
            </Button>
          </Callout.Text>
        </Callout.Root>
      )}

      <Flex align="center" gap="3">
        <Text size="2" color={statusColor} weight="medium">
          {status.state === 'checking' && <Spinner size="1" style={{ display: 'inline-block', marginRight: 6, verticalAlign: 'middle' }} />}
          {statusText}
        </Text>
        {status.state !== 'checking' && !(status.state === 'checked' && status.errors + status.warnings === 0) && (
          <Button size="1" variant="ghost" onClick={() => editorRef.current?.openProblems()}>{t('Show problems')}</Button>
        )}
        {dirty && <Text size="1" color="gray">{t('Unsaved changes')}</Text>}
      </Flex>

      <Box style={{ flex: 1, minHeight: 0, border: '1px solid var(--gray-6)', borderRadius: 'var(--radius-2)', overflow: 'hidden' }}>
        {exportQuery.isError ? (
          <Text color="red" m="3" as="p">{t('Failed to load the filters: {error}', { error: exportQuery.error.message })}</Text>
        ) : baseline === null ? (
          <Flex align="center" justify="center" style={{ height: '100%' }}><Spinner size="3" /></Flex>
        ) : (
          <FilterJsonEditor
            ref={editorRef}
            initialText={baseline}
            dark={dark}
            onChange={handleChange}
            onStatus={setStatus}
            check={check}
            folderNames={(email) => {
              const byEmail = foldersRef.current
              if (email && byEmail.has(email.toLowerCase())) return byEmail.get(email.toLowerCase()) ?? []
              return [...new Set([...byEmail.values()].flat())]
            }}
            accountEmails={() => accounts.map((a) => a.email_address || a.username)}
          />
        )}
      </Box>

      <AlertDialog.Root open={confirmSave} onOpenChange={setConfirmSave}>
        <AlertDialog.Content maxWidth="460px">
          <AlertDialog.Title>{t('Replace the filters?')}</AlertDialog.Title>
          <AlertDialog.Description size="2">
            {t('The {old} current filters are replaced by the {new} filters of this document.', { old: filters.length, new: newCount })}
          </AlertDialog.Description>
          <Flex gap="3" mt="4" justify="end">
            <AlertDialog.Cancel>
              <Button variant="soft" color="gray">{t('Cancel')}</Button>
            </AlertDialog.Cancel>
            <AlertDialog.Action>
              <Button onClick={() => void save()}>{t('Replace')}</Button>
            </AlertDialog.Action>
          </Flex>
        </AlertDialog.Content>
      </AlertDialog.Root>
    </Flex>
  )
}
