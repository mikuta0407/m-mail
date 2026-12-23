import { useRef, useState } from 'react'
import { Flex, Text } from '@radix-ui/themes'
import { looksLikeAddress, splitAddrs, splitTyped } from '../../utils/addresses'
import { t } from '../../i18n'

/** The part of a typed address to show in a chip: the name, if it has one. */
function chipLabel(a: string): string {
  const m = /^\s*(.*?)\s*<[^>]*>\s*$/.exec(a)
  return m?.[1] ? m[1].replace(/^"(.*)"$/, '$1').replace(/\\(.)/g, '$1') : a
}

/**
 * One address-list row (To / CC / BCC). value is the comma-separated list;
 * its addresses become chips as they are completed: with a comma, semicolon,
 * Enter, Tab, a space after an address, or on leaving the field. Clicking a
 * chip (or Backspace in the empty input) turns it back into text.
 */
export default function RecipientField({ label, value, onChange, placeholder, inputRef, autoFocus }: {
  label: string
  /** Read once: afterwards the field owns the list and reports it. */
  value: string
  onChange: (v: string) => void
  placeholder?: string
  inputRef?: React.RefObject<HTMLInputElement | null>
  autoFocus?: boolean
}) {
  const [chips, setChips] = useState(() => splitAddrs(value))
  const [text, setText] = useState('')
  const ownRef = useRef<HTMLInputElement>(null)
  const ref = inputRef ?? ownRef
  const composing = useRef(false)

  function set(nextChips: string[], nextText: string) {
    setChips(nextChips)
    setText(nextText)
    onChange([...nextChips, nextText.trim()].filter(Boolean).join(', '))
  }

  /** Take typed or pasted text, making chips of what is complete. */
  function handleText(raw: string) {
    // While an IME converts, changing the text would break the conversion.
    if (composing.current) {
      set(chips, raw)
      return
    }
    // Separators typed with a Japanese IME count after an address.
    const { done, rest } = splitTyped(raw.replace(/(@[^\s@<>,;，、；]+>?)\s*[，、；]/g, '$1,'))
    if (/\s$/.test(rest) && looksLikeAddress(rest)) set([...chips, ...done, rest.trim()], '')
    else set([...chips, ...done], done.length ? rest.trimStart() : rest)
  }

  function commit() {
    if (text.trim()) set([...chips, ...splitAddrs(text)], '')
  }

  function edit(i: number) {
    const rest = chips.filter((_, j) => j !== i)
    set(text.trim() ? [...rest, ...splitAddrs(text)] : rest, chips[i])
    ref.current?.focus()
  }

  function handleKeyDown(e: React.KeyboardEvent<HTMLInputElement>) {
    if (e.nativeEvent.isComposing) return
    if (e.key === 'Enter') {
      e.preventDefault()
      commit()
    } else if (e.key === 'Backspace' && !text && chips.length) {
      e.preventDefault()
      edit(chips.length - 1)
    }
  }

  return (
    <Flex align="start" gap="2" py="1" style={{ borderBottom: '1px solid var(--gray-4)' }}>
      <Text size="2" color="gray" style={{ minWidth: 44, lineHeight: 'var(--space-5)' }}>{label}</Text>
      <Flex
        gap="1"
        wrap="wrap"
        align="center"
        role="group"
        aria-label={t('{label}: {count} recipients', { label, count: chips.length })}
        onClick={(e) => { if (e.target === e.currentTarget) ref.current?.focus() }}
        style={{ flex: 1, minWidth: 0, maxHeight: 110, overflowY: 'auto', cursor: 'text' }}
      >
        {chips.map((a, i) => {
          const ok = looksLikeAddress(a)
          return (
            <span
              key={`${i}-${a}`}
              style={{
                display: 'inline-flex', alignItems: 'center', maxWidth: '100%', borderRadius: 999, fontSize: 12, lineHeight: '20px',
                background: ok ? 'var(--gray-4)' : 'var(--red-4)', color: ok ? 'var(--gray-12)' : 'var(--red-11)',
              }}
            >
              <button
                type="button"
                onClick={() => edit(i)}
                title={ok ? a : `${a} - ${t('Not an email address')}`}
                style={{ all: 'unset', cursor: 'pointer', paddingLeft: 8, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}
              >
                {chipLabel(a)}
              </button>
              <button
                type="button"
                tabIndex={-1}
                onClick={() => { set(chips.filter((_, j) => j !== i), text); ref.current?.focus() }}
                aria-label={t('Remove {name}', { name: a })}
                style={{ all: 'unset', cursor: 'pointer', padding: '0 7px 0 5px', color: 'var(--gray-10)' }}
              >
                ×
              </button>
            </span>
          )
        })}
        <input
          ref={ref}
          aria-label={label}
          autoFocus={autoFocus}
          placeholder={chips.length ? undefined : placeholder}
          value={text}
          onChange={(e) => handleText(e.target.value)}
          onCompositionStart={() => { composing.current = true }}
          onCompositionEnd={(e) => { composing.current = false; handleText(e.currentTarget.value) }}
          onKeyDown={handleKeyDown}
          onBlur={commit}
          style={{ flex: 1, minWidth: chips.length ? 60 : 120, height: 22, border: 'none', outline: 'none', background: 'transparent', color: 'var(--gray-12)', fontSize: 13, fontFamily: 'inherit' }}
        />
      </Flex>
    </Flex>
  )
}
