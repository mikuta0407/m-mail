import { useSyncExternalStore } from 'react'
import { readStorage, writeStorage } from '../utils/storage'
import { ja } from './ja'

// UI translation. Texts are written in English in the code and passed
// through t(); the English text is the key into the Japanese dictionary
// (src/i18n/ja/*.ts). A text missing from it shows in English.
//
//   const t = useT()                       // in components (re-renders on change)
//   t('Delete the filter "{name}"?', { name: filter.name })
//
// Outside components (toasts from event handlers, utils) import t directly:
// it uses the current language at call time.

export type Language = 'en' | 'ja'
/** The language setting: 'auto' follows the browser. */
export type LanguagePref = 'auto' | Language

const STORAGE_KEY = 'm-mail:language'

function readPref(): LanguagePref {
  const v = readStorage(STORAGE_KEY)
  return v === 'en' || v === 'ja' ? v : 'auto'
}

function resolve(pref: LanguagePref): Language {
  if (pref !== 'auto') return pref
  const langs = typeof navigator !== 'undefined' ? navigator.languages ?? [navigator.language] : []
  return langs.some((l) => l?.toLowerCase().startsWith('ja')) ? 'ja' : 'en'
}

let pref: LanguagePref = readPref()
let language: Language = resolve(pref)
const listeners = new Set<() => void>()

function applyDocumentLang() {
  if (typeof document !== 'undefined') document.documentElement.lang = language
}
applyDocumentLang()

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

export function setLanguagePref(next: LanguagePref) {
  pref = next
  if (next === 'auto') writeStorage(STORAGE_KEY, '')
  else writeStorage(STORAGE_KEY, next)
  language = resolve(next)
  applyDocumentLang()
  listeners.forEach((l) => l())
}

/** The language texts are shown in now. */
export function currentLanguage(): Language {
  return language
}

/** Locale for toLocaleString() and Intl formatters. */
export function dateLocale(): string {
  return language === 'ja' ? 'ja-JP' : 'en-US'
}

/**
 * Translate text (English) into the current language and fill in {name}
 * placeholders from vars.
 */
export function t(text: string, vars?: Record<string, string | number>): string {
  const translated = language === 'ja' ? (ja[text] ?? text) : text
  if (!vars) return translated
  return translated.replace(/\{(\w+)\}/g, (m, key: string) => (key in vars ? String(vars[key]) : m))
}

/** t, re-rendering the component when the language changes. */
export function useT(): typeof t {
  useSyncExternalStore(subscribe, currentLanguage)
  return t
}

/** The language setting and its setter (re-renders on change). */
export function useLanguagePref(): [LanguagePref, (next: LanguagePref) => void] {
  useSyncExternalStore(subscribe, () => pref)
  return [pref, setLanguagePref]
}
