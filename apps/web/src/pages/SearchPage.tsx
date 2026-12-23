import { useEffect, useMemo, useState } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Box, Flex, Text, Button, TextField, Heading, Spinner,
  Badge, Separator, Callout,
} from '@radix-ui/themes'
import { listAccounts } from '../api/accounts'
import { isAPIError } from '../api/client'
import { listMailboxes } from '../api/mailboxes'
import { searchMessages } from '../api/search'
import type { SearchResultItem } from '../api/search'
import type { Mailbox } from '../api/types'
import { isNoselect, mailboxLeafName } from '../utils/mailbox'
import { t, useT } from '../i18n'

const SEARCH_PAGE_SIZE = 50

/** User-facing message for a failed search request. */
function searchErrorMessage(error: unknown): string {
  if (isAPIError(error, 'SEARCH_CHARSET_UNSUPPORTED')) {
    return t('The mail server cannot search for this text (non-ASCII search is not supported). Try different words.')
  }
  if (isAPIError(error, 'MAILBOX_NOT_FOUND')) {
    return t('This folder no longer exists on the mail server. The folder list is being refreshed.')
  }
  if (isAPIError(error, 'MAILBOX_NOT_SELECTABLE')) {
    return t('This folder cannot contain messages. Choose another folder.')
  }
  if (isAPIError(error, 'ACCOUNT_NOT_CONNECTED')) {
    return t('The account is not connected to the mail server. Try again later.')
  }
  return error instanceof Error ? error.message : t('please try again.')
}

/** Whether two search param sets are equal, regardless of their order. */
function sameParams(a: Record<string, string>, b: Record<string, string>): boolean {
  const ka = Object.keys(a)
  return ka.length === Object.keys(b).length && ka.every((k) => b[k] === a[k])
}

function formatDate(dateStr: string): string {
  const d = new Date(dateStr)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

export default function SearchPage() {
  const t = useT()
  const navigate = useNavigate()
  const [searchParams, setSearchParams] = useSearchParams()

  // form state (initialized from URL params)
  const [q, setQ] = useState(searchParams.get('q') ?? '')
  const [from, setFrom] = useState(searchParams.get('from') ?? '')
  const [subject, setSubject] = useState(searchParams.get('subject') ?? '')
  const [to, setTo] = useState(searchParams.get('to') ?? '')
  const [since, setSince] = useState(searchParams.get('since') ?? '')
  const [before, setBefore] = useState(searchParams.get('before') ?? '')
  const [accountId, setAccountId] = useState(searchParams.get('account_id') ?? '')
  const [mailboxId, setMailboxId] = useState(searchParams.get('mailbox_id') ?? '')
  const [showAdvanced, setShowAdvanced] = useState(
    !!(searchParams.get('from') || searchParams.get('subject') || searchParams.get('to') || searchParams.get('since') || searchParams.get('before') || searchParams.get('mailbox_id'))
  )

  // Submitted params come from the URL, so Back/Forward re-run the search.
  const paramsKey = searchParams.toString()
  const submitted = useMemo<Record<string, string> | null>(() => {
    const p = Object.fromEntries(new URLSearchParams(paramsKey).entries())
    return Object.keys(p).length > 1 ? p : null  // >1 because account_id alone is not enough
  }, [paramsKey])

  // Reset the form whenever the URL changes (history navigation or submit).
  const [formParamsKey, setFormParamsKey] = useState(paramsKey)
  if (formParamsKey !== paramsKey) {
    setFormParamsKey(paramsKey)
    setQ(searchParams.get('q') ?? '')
    setFrom(searchParams.get('from') ?? '')
    setSubject(searchParams.get('subject') ?? '')
    setTo(searchParams.get('to') ?? '')
    setSince(searchParams.get('since') ?? '')
    setBefore(searchParams.get('before') ?? '')
    setAccountId(searchParams.get('account_id') ?? '')
    setMailboxId(searchParams.get('mailbox_id') ?? '')
    if (['from', 'subject', 'to', 'since', 'before', 'mailbox_id'].some((k) => searchParams.get(k))) {
      setShowAdvanced(true)
    }
  }

  const { data: accounts = [] } = useQuery({
    queryKey: ['accounts'],
    queryFn: listAccounts,
  })

  // Set default accountId when accounts load
  const effectiveAccountId = accountId || accounts[0]?.id || ''

  const { data: mailboxes = [], isSuccess: mailboxesLoaded } = useQuery({
    queryKey: ['mailboxes', effectiveAccountId],
    queryFn: () => listMailboxes(effectiveAccountId),
    enabled: !!effectiveAccountId,
  })

  // A folder (from the URL or a stale form) the account no longer has: the
  // select would show "All folders" while searching the unknown id. Fall
  // back to all folders for real, in the form and in the URL.
  const unknownMailbox = mailboxesLoaded && !!mailboxId && !mailboxes.some((m) => m.id === mailboxId)
  if (unknownMailbox) setMailboxId('')
  const urlMailboxId = searchParams.get('mailbox_id') ?? ''
  const unknownUrlMailbox = mailboxesLoaded && !!urlMailboxId &&
    (searchParams.get('account_id') ?? '') === effectiveAccountId &&
    !mailboxes.some((m) => m.id === urlMailboxId)
  useEffect(() => {
    if (!unknownUrlMailbox) return
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev)
      next.delete('mailbox_id')
      return next
    }, { replace: true })
  }, [unknownUrlMailbox, setSearchParams])

  // Folders of the searched account (may differ from the form's selection).
  const resultAccountId = submitted?.account_id ?? ''
  const { data: resultMailboxes = [] } = useQuery({
    queryKey: ['mailboxes', resultAccountId],
    queryFn: () => listMailboxes(resultAccountId),
    enabled: !!resultAccountId,
  })

  const hasQuery = submitted && (submitted.q || submitted.from || submitted.subject || submitted.to || submitted.since || submitted.before)

  const { data: results, isLoading, isError, error, refetch } = useQuery({
    queryKey: ['search', submitted],
    queryFn: () => searchMessages({
      accountId: submitted!.account_id,
      mailboxId: submitted!.mailbox_id || undefined,
      q: submitted!.q || undefined,
      from: submitted!.from || undefined,
      subject: submitted!.subject || undefined,
      to: submitted!.to || undefined,
      since: submitted!.since || undefined,
      before: submitted!.before || undefined,
      offset: Number(submitted!.offset ?? 0),
      limit: Number(submitted!.limit ?? SEARCH_PAGE_SIZE),
    }),
    enabled: !!hasQuery,
  })

  // The searched folder is gone: refresh the folder list, which then drops
  // the folder from the search (see unknownUrlMailbox).
  const queryClient = useQueryClient()
  const searchedGoneFolder = isAPIError(error, 'MAILBOX_NOT_FOUND')
  useEffect(() => {
    if (searchedGoneFolder && resultAccountId) {
      queryClient.invalidateQueries({ queryKey: ['mailboxes', resultAccountId] })
    }
  }, [searchedGoneFolder, resultAccountId, queryClient])

  function handleSubmit(e: React.FormEvent) {
    e.preventDefault()
    const aid = effectiveAccountId
    if (!aid) return
    const params: Record<string, string> = { account_id: aid }
    if (q) params.q = q
    if (from) params.from = from
    if (subject) params.subject = subject
    if (to) params.to = to
    if (since) params.since = since
    if (before) params.before = before
    if (mailboxId) params.mailbox_id = mailboxId
    params.offset = '0'
    params.limit = String(SEARCH_PAGE_SIZE)
    // The same search again: the URL (and so the query) doesn't change,
    // run it anew instead.
    if (submitted && sameParams(submitted, params)) {
      if (hasQuery) void refetch()
      return
    }
    setSearchParams(params)
  }

  function handlePage(offset: number) {
    if (!submitted) return
    const next = { ...submitted, offset: String(Math.max(0, offset)), limit: String(SEARCH_PAGE_SIZE) }
    setSearchParams(next)
  }

  function handleResultClick(item: SearchResultItem) {
    if (item.message_id) {
      const params = new URLSearchParams({ account_id: item.account_id, message_id: item.message_id })
      if (item.mailbox_id) params.set('mailbox_id', item.mailbox_id)
      navigate(`/search/message?${params.toString()}`)
      return
    }
    navigate(`/mailbox/${item.account_id}/${item.mailbox_id}/${item.uid}`)
  }

  return (
    <Box style={{ height: '100%', overflowY: 'auto' }}>
      <Box p="5" style={{ maxWidth: 800, margin: '0 auto' }}>
        <Heading size="5" mb="4">{t('Search')}</Heading>

        <form onSubmit={handleSubmit}>
          <Flex direction="column" gap="3">
            {/* Account selector (if multiple accounts) */}
            {accounts.length > 1 && (
              <Flex align="center" gap="2">
                <Text size="2" color="gray" style={{ minWidth: 80 }}>{t('Account')}</Text>
                <select
                  value={effectiveAccountId}
                  onChange={(e) => { setAccountId(e.target.value); setMailboxId('') }}
                  style={{ flex: 1, padding: '4px 8px', borderRadius: 'var(--radius-2)', border: '1px solid var(--gray-6)', background: 'var(--color-background)', color: 'var(--gray-12)', fontSize: 13 }}
                >
                  {accounts.map((a) => (
                    <option key={a.id} value={a.id}>{a.display_name || a.username}</option>
                  ))}
                </select>
              </Flex>
            )}

            {/* Main query */}
            <Flex gap="2">
              <TextField.Root
                style={{ flex: 1 }}
                placeholder={t('Search mail...')}
                value={q}
                onChange={(e) => setQ(e.target.value)}
                size="3"
              />
              <Button type="submit" size="3">{t('Search')}</Button>
              <Button
                type="button"
                variant="soft"
                color="gray"
                size="3"
                onClick={() => setShowAdvanced((v) => !v)}
              >
                {showAdvanced ? t('Simple') : t('Advanced')}
              </Button>
            </Flex>

            {/* Advanced options */}
            {showAdvanced && (
              <Box
                style={{
                  border: '1px solid var(--gray-4)',
                  borderRadius: 'var(--radius-3)',
                  padding: 'var(--space-3)',
                }}
              >
                <Flex direction="column" gap="2">
                  <Flex align="center" gap="2">
                    <Text size="2" color="gray" style={{ minWidth: 80 }}>{t('From')}</Text>
                    <TextField.Root
                      style={{ flex: 1 }}
                      placeholder="sender@example.com"
                      value={from}
                      onChange={(e) => setFrom(e.target.value)}
                    />
                  </Flex>
                  <Flex align="center" gap="2">
                    <Text size="2" color="gray" style={{ minWidth: 80 }}>{t('To')}</Text>
                    <TextField.Root
                      style={{ flex: 1 }}
                      placeholder="recipient@example.com"
                      value={to}
                      onChange={(e) => setTo(e.target.value)}
                    />
                  </Flex>
                  <Flex align="center" gap="2">
                    <Text size="2" color="gray" style={{ minWidth: 80 }}>{t('Subject')}</Text>
                    <TextField.Root
                      style={{ flex: 1 }}
                      placeholder={t('Subject contains...')}
                      value={subject}
                      onChange={(e) => setSubject(e.target.value)}
                    />
                  </Flex>
                  <Flex align="center" gap="2">
                    <Text size="2" color="gray" style={{ minWidth: 80 }}>{t('Folder')}</Text>
                    <select
                      value={mailboxId}
                      onChange={(e) => setMailboxId(e.target.value)}
                      style={{ flex: 1, padding: '4px 8px', borderRadius: 'var(--radius-2)', border: '1px solid var(--gray-6)', background: 'var(--color-background)', color: 'var(--gray-12)', fontSize: 13 }}
                    >
                      <option value="">{t('All folders')}</option>
                      {mailboxes.filter((mb) => !isNoselect(mb)).map((mb) => (
                        <option key={mb.id} value={mb.id}>{mb.name}</option>
                      ))}
                    </select>
                  </Flex>
                  <Flex align="center" gap="2">
                    <Text size="2" color="gray" style={{ minWidth: 80 }}>{t('Date from')}</Text>
                    <input
                      type="date"
                      value={since}
                      onChange={(e) => setSince(e.target.value)}
                      style={{ flex: 1, padding: '4px 8px', borderRadius: 'var(--radius-2)', border: '1px solid var(--gray-6)', background: 'var(--color-background)', color: 'var(--gray-12)', fontSize: 13 }}
                    />
                    <Text size="2" color="gray">{t('to')}</Text>
                    <input
                      type="date"
                      value={before}
                      onChange={(e) => setBefore(e.target.value)}
                      style={{ flex: 1, padding: '4px 8px', borderRadius: 'var(--radius-2)', border: '1px solid var(--gray-6)', background: 'var(--color-background)', color: 'var(--gray-12)', fontSize: 13 }}
                    />
                  </Flex>
                </Flex>
              </Box>
            )}
          </Flex>
        </form>

        <Separator size="4" my="4" />

        {/* Results */}
        {isLoading && (
          <Flex justify="center" py="6">
            <Spinner size="3" />
          </Flex>
        )}
        {isError && (
          <Callout.Root color="red" size="1" mb="3" role="alert">
            <Callout.Text>{t('Search failed: {reason}', { reason: searchErrorMessage(error) })}</Callout.Text>
          </Callout.Root>
        )}
        {results && (
          <>
            {results.partial && (
              <Callout.Root color="amber" size="1" mb="3" role="status">
                <Callout.Text>
                  {results.failed_mailboxes && results.failed_mailboxes.length > 0
                    ? t('Some folders could not be searched, so results may be incomplete: {folders}', { folders: results.failed_mailboxes.join(', ') })
                    : t('Some folders could not be searched, so results may be incomplete.')}
                </Callout.Text>
              </Callout.Root>
            )}
            {results.index_unavailable && (
              <Callout.Root color="amber" size="1" mb="3" role="status">
                <Callout.Text>{t('The search index is not available, so the mail server was searched instead. Archived mail is not included.')}</Callout.Text>
              </Callout.Root>
            )}
            {results.recent_incomplete && (
              <Callout.Root color="amber" size="1" mb="3" role="status">
                <Callout.Text>{t('Mail received recently could not all be searched, so new messages may be missing.')}</Callout.Text>
              </Callout.Root>
            )}
            <Flex align="center" justify="between" mb="3">
              <Text size="2" color="gray" style={{ display: 'block' }}>
                {results.total === 0
                  ? t('0 results')
                  : results.results.length === 0
                  // A page past the end (e.g. an old link): no range to show.
                  ? t('{n} results', { n: results.total })
                  : t('Showing {start}-{end} of {total}', { start: results.offset + 1, end: results.offset + results.results.length, total: results.total })}
              </Text>
              <Flex gap="2">
                <Button
                  size="1"
                  variant="soft"
                  color="gray"
                  disabled={results.offset === 0}
                  onClick={() => handlePage(results.offset - SEARCH_PAGE_SIZE)}
                >
                  {t('Previous')}
                </Button>
                <Button
                  size="1"
                  variant="soft"
                  color="gray"
                  disabled={!results.has_more}
                  onClick={() => handlePage(results.offset + results.limit)}
                >
                  {t('Next')}
                </Button>
              </Flex>
            </Flex>
            {results.results.length === 0 && results.total > 0 ? (
              <Flex align="center" gap="2">
                <Text color="gray" size="2">{t('No messages on this page.')}</Text>
                <Button size="1" variant="ghost" onClick={() => handlePage(0)}>
                  {t('Go to the first page')}
                </Button>
              </Flex>
            ) : results.results.length === 0 ? (
              <Text color="gray" size="2">{t('No messages found.')}</Text>
            ) : (
              <Flex direction="column" gap="0">
                {results.results.map((item) => (
                  <ResultRow
                    key={item.message_id ? `id-${item.message_id}` : `${item.mailbox_id}-${item.uid}`}
                    item={item}
                    mailbox={resultMailboxes.find((m) => m.id === item.mailbox_id)}
                    onClick={handleResultClick}
                  />
                ))}
              </Flex>
            )}
          </>
        )}
      </Box>
    </Box>
  )
}

function ResultRow({ item, mailbox, onClick }: {
  item: SearchResultItem
  /** The result's folder, for its hierarchy delimiter (when loaded). */
  mailbox?: Mailbox
  onClick: (item: SearchResultItem) => void
}) {
  const t = useT()
  const [hovered, setHovered] = useState(false)

  return (
    <Box
      onClick={() => onClick(item)}
      onMouseEnter={() => setHovered(true)}
      onMouseLeave={() => setHovered(false)}
      style={{
        padding: 'var(--space-3) var(--space-2)',
        borderBottom: '1px solid var(--gray-4)',
        cursor: 'pointer',
        borderRadius: 'var(--radius-2)',
        background: hovered ? 'var(--gray-2)' : 'transparent',
      }}
    >
      <Flex justify="between" align="start" gap="2">
        <Flex direction="column" gap="1" style={{ flex: 1, minWidth: 0 }}>
          <Flex align="center" gap="2">
            {!item.seen && <Box style={{ width: 6, height: 6, borderRadius: '50%', background: 'var(--accent-9)', flexShrink: 0 }} />}
            <Text
              size="2"
              weight={item.seen ? 'regular' : 'bold'}
              style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}
            >
              {item.from[0]?.name || item.from[0]?.address || t('(unknown)')}
            </Text>
            <Badge color="gray" size="1" variant="soft" style={{ flexShrink: 0 }}>
              {mailbox ? mailboxLeafName(mailbox) : item.mailbox_name}
            </Badge>
          </Flex>
          <Text
            size="2"
            style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', color: 'var(--gray-12)' }}
          >
            {item.subject || t('(no subject)')}
          </Text>
        </Flex>
        <Text size="1" color="gray" style={{ flexShrink: 0, whiteSpace: 'nowrap' }}>
          {formatDate(item.date)}
        </Text>
      </Flex>
    </Box>
  )
}
