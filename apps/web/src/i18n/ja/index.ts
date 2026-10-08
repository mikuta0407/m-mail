// Japanese texts, keyed by the English text passed to t(). One file per
// area of the UI; keep the {placeholders} of the key.
import { common } from './common'
import { compose } from './compose'
import { jsonEditor } from './jsonEditor'
import { layout } from './layout'
import { messages } from './messages'
import { settings } from './settings'

export const ja: Record<string, string> = {
  ...common,
  ...layout,
  ...messages,
  ...compose,
  ...settings,
  ...jsonEditor,
}
