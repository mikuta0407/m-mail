import { t } from '../i18n'

// Checks of a filter export document as edited in the JSON editor: the
// structure the server accepts (PUT /api/filters), so most mistakes show
// while typing. Whether accounts and folders exist and whether filters
// form a loop is left to the server's dry run.

/** Location of a value in the document: keys and array indexes. */
export type JsonPath = (string | number)[]

export interface JsonIssue {
  path: JsonPath
  message: string
  severity: 'error' | 'warning'
}

export const FILTER_DOC_FORMAT = 'm-mail-filters'
export const MAX_DOC_FILTERS = 500
export const MAX_FILTER_CONDITIONS = 64

export const CONDITION_FIELDS = ['mailbox', 'from', 'to', 'subject', 'header'] as const
export const CONDITION_OPERATORS = ['contains', 'exists', 'not_exists'] as const
export const MATCH_MODES = ['all', 'any'] as const

export const DOC_KEYS = ['format', 'version', 'exported_at', 'filters']
export const FILTER_KEYS = ['name', 'enabled', 'match_mode', 'account', 'target_mailbox', 'conditions']
export const ACCOUNT_KEYS = ['email_address', 'username', 'imap_host']
export const CONDITION_KEYS = ['field', 'header_name', 'operator', 'value']

const isObject = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)
const isNonEmptyString = (v: unknown): v is string => typeof v === 'string' && v.trim() !== ''

function unknownKeys(obj: Record<string, unknown>, known: string[], path: JsonPath, issues: JsonIssue[]) {
  for (const key of Object.keys(obj)) {
    if (!known.includes(key)) {
      issues.push({ path: [...path, key], message: t('Unknown property "{key}" (ignored).', { key }), severity: 'warning' })
    }
  }
}

/** Problems of doc (already parsed JSON) as a filter export document. */
export function validateFilterDoc(doc: unknown): JsonIssue[] {
  const issues: JsonIssue[] = []
  const error = (path: JsonPath, message: string) => issues.push({ path, message, severity: 'error' })

  if (!isObject(doc)) {
    error([], t('The document must be an object.'))
    return issues
  }
  unknownKeys(doc, DOC_KEYS, [], issues)
  if (doc.format !== FILTER_DOC_FORMAT) error(['format'], t('"format" must be "{format}".', { format: FILTER_DOC_FORMAT }))
  if (doc.version !== 1) error(['version'], t('"version" must be 1.'))
  if (!Array.isArray(doc.filters)) {
    error(['filters'], t('"filters" must be an array.'))
    return issues
  }
  if (doc.filters.length > MAX_DOC_FILTERS) error(['filters'], t('At most {max} filters.', { max: MAX_DOC_FILTERS }))

  doc.filters.forEach((filter, i) => {
    const at: JsonPath = ['filters', i]
    if (!isObject(filter)) {
      error(at, t('A filter must be an object.'))
      return
    }
    unknownKeys(filter, FILTER_KEYS, at, issues)
    if (!isNonEmptyString(filter.name)) error([...at, 'name'], t('"name" is required.'))
    if ('enabled' in filter && typeof filter.enabled !== 'boolean') error([...at, 'enabled'], t('"enabled" must be true or false.'))
    if ('match_mode' in filter && !(MATCH_MODES as readonly unknown[]).includes(filter.match_mode)) {
      error([...at, 'match_mode'], t('"match_mode" must be "all" or "any".'))
    }
    const account = filter.account
    if (!isObject(account)) {
      error([...at, 'account'], t('"account" is required: {"email_address": "..."}.'))
    } else {
      unknownKeys(account, ACCOUNT_KEYS, [...at, 'account'], issues)
      for (const key of ACCOUNT_KEYS) {
        if (key in account && typeof account[key] !== 'string') error([...at, 'account', key], t('"{key}" must be a string.', { key }))
      }
      if (!isNonEmptyString(account.email_address) && !isNonEmptyString(account.username)) {
        error([...at, 'account'], t('Give the account\'s "email_address" (or "username" and "imap_host").'))
      }
    }
    if (!isNonEmptyString(filter.target_mailbox)) error([...at, 'target_mailbox'], t('"target_mailbox" (folder name) is required.'))

    const conditions = filter.conditions
    if (!Array.isArray(conditions)) {
      error([...at, 'conditions'], t('"conditions" must be an array.'))
      return
    }
    if (conditions.length > MAX_FILTER_CONDITIONS) error([...at, 'conditions'], t('At most {max} conditions.', { max: MAX_FILTER_CONDITIONS }))
    let hasMailbox = false
    conditions.forEach((condition, j) => {
      const cat: JsonPath = [...at, 'conditions', j]
      if (!isObject(condition)) {
        error(cat, t('A condition must be an object.'))
        return
      }
      unknownKeys(condition, CONDITION_KEYS, cat, issues)
      const field = condition.field
      if (!(CONDITION_FIELDS as readonly unknown[]).includes(field)) {
        error([...cat, 'field'], t('"field" must be one of {values}.', { values: CONDITION_FIELDS.join(', ') }))
        return
      }
      if (field === 'mailbox') hasMailbox = true
      const operator = condition.operator ?? 'contains'
      if (!(CONDITION_OPERATORS as readonly unknown[]).includes(operator)) {
        error([...cat, 'operator'], t('"operator" must be one of {values}.', { values: CONDITION_OPERATORS.join(', ') }))
        return
      }
      if (operator !== 'contains' && field !== 'header') {
        error([...cat, 'operator'], t('"{operator}" is only for header conditions.', { operator: String(operator) }))
      }
      if (field === 'header' && !isNonEmptyString(condition.header_name)) {
        error([...cat, 'header_name'], t('"header_name" is required for header conditions.'))
      }
      if (operator === 'contains' && !isNonEmptyString(condition.value)) {
        error([...cat, 'value'], field === 'mailbox' ? t('"value" must be a folder name.') : t('"value" is required.'))
      }
    })
    if (!hasMailbox) {
      error([...at, 'conditions'], t('Add at least one {"field": "mailbox"} condition: the source folder.'))
    }
  })
  return issues
}

/** "conditions[2].value" (a server issue path) as a JsonPath. */
export function parseIssuePath(path: string | undefined): JsonPath {
  if (!path) return []
  const out: JsonPath = []
  for (const part of path.split('.')) {
    const m = /^([^[]+)((?:\[\d+\])*)$/.exec(part)
    if (!m) return out
    out.push(m[1])
    for (const idx of m[2].matchAll(/\[(\d+)\]/g)) out.push(Number(idx[1]))
  }
  return out
}
