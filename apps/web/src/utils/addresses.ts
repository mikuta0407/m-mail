/**
 * Split an address list on ',' / ';' outside quoted strings, <...> and
 * (comments), so `"Doe, John" <j@x>` stays one address.
 */
export function splitAddrs(s: string): string[] {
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
  out.push(cur)
  return out.map((a) => a.trim()).filter(Boolean)
}
