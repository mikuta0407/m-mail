import { forwardRef, useEffect, useImperativeHandle, useRef } from 'react'
import { EditorState, Compartment } from '@codemirror/state'
import type { Extension } from '@codemirror/state'
import {
  EditorView, keymap, lineNumbers, highlightActiveLine, highlightActiveLineGutter,
  drawSelection, highlightSpecialChars, rectangularSelection, crosshairCursor,
} from '@codemirror/view'
import { defaultKeymap, history, historyKeymap, indentWithTab } from '@codemirror/commands'
import { searchKeymap, highlightSelectionMatches } from '@codemirror/search'
import {
  bracketMatching, foldGutter, foldKeymap, indentOnInput, syntaxHighlighting,
  defaultHighlightStyle, syntaxTree, ensureSyntaxTree,
} from '@codemirror/language'
import {
  autocompletion, closeBrackets, closeBracketsKeymap, completionKeymap,
} from '@codemirror/autocomplete'
import type { Completion, CompletionContext, CompletionResult } from '@codemirror/autocomplete'
import { forceLinting, linter, lintGutter, lintKeymap, openLintPanel } from '@codemirror/lint'
import type { Diagnostic } from '@codemirror/lint'
import { json, jsonParseLinter } from '@codemirror/lang-json'
import { oneDark } from '@codemirror/theme-one-dark'
import type { SyntaxNode } from '@lezer/common'
import {
  ACCOUNT_KEYS, CONDITION_FIELDS, CONDITION_KEYS, CONDITION_OPERATORS, DOC_KEYS, FILTER_DOC_FORMAT,
  FILTER_KEYS, MATCH_MODES,
} from '../../utils/filterJson'
import type { JsonIssue, JsonPath } from '../../utils/filterJson'

// CodeMirror 6 editor for a filter export document: JSON highlighting,
// folding, bracket matching, search, lint markers with a problems panel
// (Ctrl/Cmd-Shift-M) and completion of keys, values and folder names
// (Ctrl-Space).

export type EditorStatus =
  | { state: 'checking' }
  | { state: 'syntax'; errors: number }
  | { state: 'checked'; errors: number; warnings: number }

export interface FilterJsonEditorHandle {
  /** Replace the whole text (an undoable change). */
  setText: (text: string) => void
  getText: () => string
  openProblems: () => void
  /** Check the text again now (e.g. after a refused save). */
  recheck: () => void
}

interface Props {
  initialText: string
  dark: boolean
  onChange: (text: string) => void
  onStatus: (status: EditorStatus) => void
  /**
   * Problems of the syntactically valid text. Called again after edits; an
   * earlier call's result is dropped (its signal is aborted).
   */
  check: (text: string, signal: AbortSignal) => Promise<JsonIssue[]>
  /** Folder names of the account with this address (all accounts' if unknown). */
  folderNames: (email: string | undefined) => string[]
  accountEmails: () => string[]
}

const COMMON_HEADERS = [
  'List-Id', 'List-Unsubscribe', 'List-Post', 'Precedence', 'Auto-Submitted', 'X-Spam-Flag', 'X-Spam-Status',
  'X-Mailer', 'Return-Path', 'Reply-To', 'Delivered-To', 'X-Original-To', 'Sender',
]

const FilterJsonEditor = forwardRef<FilterJsonEditorHandle, Props>(function FilterJsonEditor(props, ref) {
  const hostRef = useRef<HTMLDivElement>(null)
  const viewRef = useRef<EditorView | null>(null)
  // Latest props for the extensions, which are created once.
  const propsRef = useRef(props)
  useEffect(() => {
    propsRef.current = props
  })
  const themeCompartment = useRef(new Compartment())

  useImperativeHandle(ref, () => ({
    setText: (text) => {
      const view = viewRef.current
      if (view) view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: text } })
    },
    getText: () => viewRef.current?.state.doc.toString() ?? '',
    openProblems: () => {
      if (viewRef.current) openLintPanel(viewRef.current)
    },
    recheck: () => {
      if (viewRef.current) forceLinting(viewRef.current)
    },
  }), [])

  useEffect(() => {
    if (!hostRef.current) return
    let pending: AbortController | null = null
    const lint = linter(async (view) => {
      pending?.abort()
      const syntax = jsonParseLinter()(view)
      if (syntax.length > 0) {
        propsRef.current.onStatus({ state: 'syntax', errors: syntax.length })
        return syntax
      }
      const controller = new AbortController()
      pending = controller
      propsRef.current.onStatus({ state: 'checking' })
      const state = view.state
      let issues: JsonIssue[]
      try {
        issues = await propsRef.current.check(state.doc.toString(), controller.signal)
      } catch {
        return []
      }
      if (controller.signal.aborted) return []
      const diagnostics = issues.map((issue): Diagnostic => {
        const { from, to } = locate(state, issue.path)
        return { from, to, severity: issue.severity, message: issue.message, source: 'm-mail' }
      })
      propsRef.current.onStatus({
        state: 'checked',
        errors: issues.filter((i) => i.severity === 'error').length,
        warnings: issues.filter((i) => i.severity === 'warning').length,
      })
      return diagnostics
    }, { delay: 500 })

    const extensions: Extension[] = [
      lineNumbers(),
      highlightActiveLineGutter(),
      highlightSpecialChars(),
      history(),
      foldGutter(),
      drawSelection(),
      EditorState.allowMultipleSelections.of(true),
      indentOnInput(),
      syntaxHighlighting(defaultHighlightStyle, { fallback: true }),
      bracketMatching(),
      closeBrackets(),
      autocompletion({ override: [(ctx) => complete(ctx, propsRef.current)] }),
      rectangularSelection(),
      crosshairCursor(),
      highlightActiveLine(),
      highlightSelectionMatches(),
      keymap.of([
        ...closeBracketsKeymap, ...defaultKeymap, ...searchKeymap, ...historyKeymap, ...foldKeymap,
        ...completionKeymap, ...lintKeymap, indentWithTab,
      ]),
      json(),
      lint,
      lintGutter(),
      EditorState.tabSize.of(2),
      EditorView.updateListener.of((update) => {
        if (update.docChanged) propsRef.current.onChange(update.state.doc.toString())
      }),
      EditorView.theme({
        '&': { height: '100%', fontSize: '13px' },
        '.cm-scroller': { fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace', lineHeight: '1.5' },
      }),
      themeCompartment.current.of(propsRef.current.dark ? oneDark : []),
    ]
    const view = new EditorView({
      state: EditorState.create({ doc: propsRef.current.initialText, extensions }),
      parent: hostRef.current,
    })
    viewRef.current = view
    return () => {
      pending?.abort()
      view.destroy()
      viewRef.current = null
    }
  }, [])

  useEffect(() => {
    viewRef.current?.dispatch({ effects: themeCompartment.current.reconfigure(props.dark ? oneDark : []) })
  }, [props.dark])

  return <div ref={hostRef} style={{ height: '100%', overflow: 'hidden' }} />
})

export default FilterJsonEditor

// ── Syntax tree helpers ──────────────────────────────────────────────────────

/** The value nodes of an Array or Property node (punctuation skipped). */
function valueChildren(node: SyntaxNode): SyntaxNode[] {
  const out: SyntaxNode[] = []
  for (let c = node.firstChild; c; c = c.nextSibling) {
    if (!['[', ']', '{', '}', ',', ':', 'PropertyName', '⚠'].includes(c.name)) out.push(c)
  }
  return out
}

function propertyKey(state: EditorState, property: SyntaxNode): string | undefined {
  const name = property.getChild('PropertyName')
  if (!name) return undefined
  try {
    return JSON.parse(state.sliceDoc(name.from, name.to)) as string
  } catch {
    return undefined
  }
}

function findProperty(state: EditorState, object: SyntaxNode, key: string): SyntaxNode | undefined {
  for (const p of object.getChildren('Property')) {
    if (propertyKey(state, p) === key) return p
  }
  return undefined
}

/** The string value of key in an Object node, if it is a string. */
function propertyString(state: EditorState, object: SyntaxNode, key: string): string | undefined {
  const value = findProperty(state, object, key)?.lastChild
  if (value?.name !== 'String') return undefined
  try {
    return JSON.parse(state.sliceDoc(value.from, value.to)) as string
  } catch {
    return undefined
  }
}

/**
 * Range to mark for a problem at path: the value there (for an object or
 * array its key, or its opening bracket), or, if the path does not exist,
 * the closest object or array that does.
 */
function locate(state: EditorState, path: JsonPath): { from: number; to: number } {
  const tree = ensureSyntaxTree(state, state.doc.length, 1000) ?? syntaxTree(state)
  let node: SyntaxNode | null = tree.topNode.firstChild
  let keyNode: SyntaxNode | null = null
  for (const seg of path) {
    if (!node) break
    let next: SyntaxNode | undefined
    if (typeof seg === 'string' && node.name === 'Object') {
      const property = findProperty(state, node, seg)
      if (property) {
        keyNode = property.getChild('PropertyName')
        next = valueChildren(property)[0]
      }
    } else if (typeof seg === 'number' && node.name === 'Array') {
      next = valueChildren(node)[seg]
      keyNode = null
    }
    if (!next) break
    node = next
  }
  if (!node) return { from: 0, to: Math.min(1, state.doc.length) }
  if (node.name === 'Object' || node.name === 'Array') {
    if (keyNode && keyNode.to <= node.from) return { from: keyNode.from, to: keyNode.to }
    return { from: node.from, to: node.from + 1 }
  }
  return { from: node.from, to: node.to }
}

// ── Completion ───────────────────────────────────────────────────────────────

type ObjectKind = 'doc' | 'filter' | 'condition' | 'account' | 'other'

function objectKind(state: EditorState, object: SyntaxNode): ObjectKind {
  const parent = object.parent
  if (!parent || parent.name === 'JsonText') return 'doc'
  const property = parent.name === 'Array' ? parent.parent : parent
  if (property?.name !== 'Property') return 'other'
  switch (propertyKey(state, property)) {
    case 'filters': return parent.name === 'Array' ? 'filter' : 'other'
    case 'conditions': return parent.name === 'Array' ? 'condition' : 'other'
    case 'account': return 'account'
    default: return 'other'
  }
}

const KEYS: Record<ObjectKind, string[]> = {
  doc: DOC_KEYS,
  filter: FILTER_KEYS,
  condition: CONDITION_KEYS,
  account: ACCOUNT_KEYS,
  other: [],
}

/** The filter object (in "filters") that node is inside of. */
function enclosingFilter(state: EditorState, node: SyntaxNode): SyntaxNode | undefined {
  for (let n: SyntaxNode | null = node; n; n = n.parent) {
    if (n.name === 'Object' && objectKind(state, n) === 'filter') return n
  }
  return undefined
}

function valueOptions(state: EditorState, key: string, object: SyntaxNode, props: Props): Completion[] {
  const plain = (values: readonly string[], type = 'enum') => values.map((label) => ({ label, type }))
  const folders = () => {
    const filter = enclosingFilter(state, object)
    const account = filter && findProperty(state, filter, 'account')?.lastChild
    const email = account?.name === 'Object' ? propertyString(state, account, 'email_address') : undefined
    return plain(props.folderNames(email), 'variable')
  }
  switch (objectKind(state, object)) {
    case 'doc':
      return key === 'format' ? plain([FILTER_DOC_FORMAT]) : []
    case 'filter':
      if (key === 'match_mode') return plain(MATCH_MODES)
      if (key === 'target_mailbox') return folders()
      return []
    case 'account':
      return key === 'email_address' ? plain(props.accountEmails(), 'variable') : []
    case 'condition':
      if (key === 'field') return plain(CONDITION_FIELDS)
      if (key === 'operator') return plain(CONDITION_OPERATORS)
      if (key === 'header_name') return plain(COMMON_HEADERS, 'constant')
      if (key === 'value' && propertyString(state, object, 'field') === 'mailbox') return folders()
      return []
    default:
      return []
  }
}

function complete(ctx: CompletionContext, props: Props): CompletionResult | null {
  const node = syntaxTree(ctx.state).resolveInner(ctx.pos, -1)
  const inQuotes = (n: SyntaxNode) => {
    const text = ctx.state.sliceDoc(n.from, n.to)
    const closed = text.length >= 2 && text.endsWith('"')
    return { from: n.from + 1, to: closed ? n.to - 1 : n.to }
  }

  // Inside a key: "na|"
  if (node.name === 'PropertyName' && node.parent?.parent?.name === 'Object') {
    const object = node.parent.parent
    const present = object.getChildren('Property').map((p) => propertyKey(ctx.state, p))
    const options = KEYS[objectKind(ctx.state, object)]
      .filter((k) => k === propertyKey(ctx.state, node.parent!) || !present.includes(k))
      .map((label) => ({ label, type: 'property' }))
    if (options.length === 0) return null
    return { ...inQuotes(node), options, validFor: /^[\w-]*$/ }
  }

  // Inside a string value: "field": "fr|"
  // (Nodes are compared by position: each access creates a new object.)
  if (node.name === 'String' && node.parent?.name === 'Property' && node.parent.lastChild?.from === node.from) {
    const property = node.parent
    const object = property.parent
    const key = propertyKey(ctx.state, property)
    if (!object || object.name !== 'Object' || !key) return null
    const options = valueOptions(ctx.state, key, object, props)
    if (options.length === 0) return null
    return { ...inQuotes(node), options, validFor: /^[^"]*$/ }
  }

  // Ctrl-Space where a key can start: offer whole "key": entries.
  if (ctx.explicit) {
    const object = node.name === 'Object' ? node : node.parent?.name === 'Object' ? node.parent : null
    if (!object) return null
    const present = object.getChildren('Property').map((p) => propertyKey(ctx.state, p))
    const options = KEYS[objectKind(ctx.state, object)]
      .filter((k) => !present.includes(k))
      .map((label) => ({ label, apply: `"${label}": `, type: 'property' }))
    if (options.length === 0) return null
    return { from: ctx.pos, options }
  }
  return null
}
