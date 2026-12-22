import { reactive, readonly, ref } from 'vue'

export const refreshOptions = [5, 10, 15, 30, 60] as const
export const reportOptions = [10, 15, 30] as const
export const themes = ['system', 'light', 'dark'] as const
export const locales = ['zh-CN', 'en'] as const
type Preferences = {
  theme: typeof themes[number]
  locale: typeof locales[number]
  refresh: typeof refreshOptions[number]
}
const key = 'observer.appearance.v1'
export const storageUnavailable = ref(false)
export function parsePreferences(raw: string | null): Preferences {
  const defaults: Preferences = { theme: 'system', locale: 'zh-CN', refresh: 15 }
  if (!raw || raw.length > 128) return defaults
  try {
    const obj = JSON.parse(raw)
    if (themes.includes(obj?.theme)) defaults.theme = obj.theme
    if (locales.includes(obj?.locale)) defaults.locale = obj.locale
    if (refreshOptions.includes(obj?.refresh)) defaults.refresh = obj.refresh
  } catch { return defaults }
  return defaults
}
function load() {
  try { return parsePreferences(typeof window === 'undefined' ? null : window.localStorage.getItem(key)) }
  catch { storageUnavailable.value = true; return parsePreferences(null) }
}
const state = reactive(load())
export const display = readonly(state)
const system = typeof window !== 'undefined' && window.matchMedia ? window.matchMedia('(prefers-color-scheme: dark)') : null
function show() {
  if (typeof document === 'undefined') return
  document.documentElement.dataset.theme = state.theme === 'system' ? (system?.matches ? 'dark' : 'light') : state.theme
  document.documentElement.lang = state.locale
}
system?.addEventListener('change', show)
show()

// Store only three validated visual preferences. Access data never enters
// this function, including account names, graph data, tokens and form text.
export function prefer<K extends keyof Preferences>(field: K, value: Preferences[K]) {
  if (state[field] === value) return
  const next = parsePreferences(JSON.stringify({ ...state, [field]: value }))
  if (next[field] !== value) return
  Object.assign(state, next)
  show()
  try {
    window.localStorage.setItem(key, JSON.stringify(next))
    storageUnavailable.value = false
  } catch { storageUnavailable.value = true }
}
