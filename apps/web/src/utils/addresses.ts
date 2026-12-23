/**
 * Split an address list on ',' / ';' outside quoted strings, <...> and
 * (comments), so `"Doe, John" <j@x>` stays one address.
 */
export function splitAddrs(s: string): string[] {
  const { done, rest } = splitTyped(s)
  return rest.trim() ? [...done, rest.trim()] : done
}

/**
 * Like splitAddrs, but the text after the last separator, which may still
 * be typed on, is returned as rest.
 */
export function splitTyped(s: string): { done: string[]; rest: string } {
  const out: string[] = []
  let cur = ''
  let inQuote = false
  let angle = 0
  let paren = 0
  for (let i = 0; i < s.length; i += 1) {
    const c = s[i]
    if (inQuote) {
      cur += c
      if (c === '\\' && i + 1 < s.length) {
        cur += s[++i]
      } else if (c === '"') {
        inQuote = false
      }
      continue
    }
    if (c === '"') inQuote = true
    else if (c === '<') angle += 1
    else if (c === '>' && angle > 0) angle -= 1
    else if (c === '(') paren += 1
    else if (c === ')' && paren > 0) paren -= 1
    else if ((c === ',' || c === ';') && angle === 0 && paren === 0) {
      out.push(cur)
      cur = ''
      continue
    }
    cur += c
  }
  return { done: out.map((a) => a.trim()).filter(Boolean), rest: cur }
}

/** Looks like one mailbox: addr@domain, bare or as "Name <addr@domain>". */
export function looksLikeAddress(a: string): boolean {
  const m = /<([^>]*)>\s*$/.exec(a)
  return /^[^\s@<>]+@[^\s@<>]+$/.test((m ? m[1] : a).trim())
}

/** An address as it would be typed: `Name <a@x>`, quoting the name if needed. */
export function typedAddress(a: { name?: string; address: string }): string {
  if (!a.name) return a.address
  const name = /[()<>[\]:;@\\,."]/.test(a.name) ? `"${a.name.replace(/(["\\])/g, '\\$1')}"` : a.name
  return `${name} <${a.address}>`
}
