const BLOCK_TAGS = new Set([
  'ADDRESS', 'ARTICLE', 'ASIDE', 'BLOCKQUOTE', 'DD', 'DIV', 'DL', 'DT', 'FIELDSET',
  'FIGCAPTION', 'FIGURE', 'FOOTER', 'FORM', 'H1', 'H2', 'H3', 'H4', 'H5', 'H6',
  'HEADER', 'HR', 'LI', 'MAIN', 'NAV', 'OL', 'P', 'PRE', 'SECTION', 'TABLE', 'TR', 'UL',
])
const PARAGRAPH_TAGS = new Set(['P', 'BLOCKQUOTE', 'H1', 'H2', 'H3', 'H4', 'H5', 'H6', 'TABLE', 'UL', 'OL'])
const SKIP_TAGS = new Set(['HEAD', 'SCRIPT', 'STYLE', 'TEMPLATE', 'NOSCRIPT', 'TITLE'])

/**
 * Plain-text rendering of an HTML mail body for quoting: text content with
 * line breaks for <br> and block elements (<p>, <div>, <li>, ...).
 */
export function htmlToText(html: string): string {
  // DOMParser documents are inert: nothing is fetched or executed.
  const doc = new DOMParser().parseFromString(html, 'text/html')
  let out = ''

  function newline(count: 1 | 2) {
    const trailing = out.match(/\n*$/)?.[0].length ?? 0
    if (out.length > 0 && trailing < count) out += '\n'.repeat(count - trailing)
  }

  function walk(node: Node, pre: boolean) {
    if (node.nodeType === Node.TEXT_NODE) {
      const text = node.textContent ?? ''
      out += pre ? text : text.replace(/\s+/g, ' ')
      return
    }
    if (node.nodeType !== Node.ELEMENT_NODE) return
    const el = node as Element
    const tag = el.tagName
    if (SKIP_TAGS.has(tag)) return
    if (tag === 'BR') {
      out += '\n'
      return
    }
    const block = BLOCK_TAGS.has(tag)
    const gap = PARAGRAPH_TAGS.has(tag) ? 2 : 1
    if (block) newline(gap)
    if (tag === 'LI') out += '- '
    const isPre = pre || tag === 'PRE'
    el.childNodes.forEach((child) => walk(child, isPre))
    if (tag === 'TD' || tag === 'TH') out += ' '
    if (block) newline(gap)
  }

  walk(doc.body, false)

  return out
    .split('\n')
    .map((line) => line.replace(/[ \t]+$/, '').replace(/^ (?=\S)/, ''))
    .join('\n')
    .replace(/\n{3,}/g, '\n\n')
    .trim()
}

/** The text to quote for a message: text/plain, else text extracted from HTML. */
export function messageText(msg: { text_body?: string; html_body?: string }): string {
  if (msg.text_body?.trim()) return msg.text_body
  return msg.html_body ? htmlToText(msg.html_body) : ''
}
