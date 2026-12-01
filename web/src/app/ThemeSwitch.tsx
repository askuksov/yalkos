import { Monitor, Moon, Sun } from 'lucide-react'
import { useSyncExternalStore } from 'react'
import { useTranslation } from 'react-i18next'

import { currentTheme, setTheme, subscribeTheme, type ThemeSetting } from '../theme/theme'
import s from './app.module.css'

const icons: Record<ThemeSetting, typeof Sun> = { system: Monitor, light: Sun, dark: Moon }

/** System, light and dark theme buttons; follows changes made elsewhere (command palette). */
export function ThemeSwitch() {
  const { t } = useTranslation()
  const theme = useSyncExternalStore(subscribeTheme, currentTheme)
  return (
    <div className={s.themes} role="group" aria-label={t('theme.label')}>
      {(['system', 'light', 'dark'] as const).map((v) => {
        const Icon = icons[v]
        return (
          <button key={v} type="button" aria-label={t(`theme.${v}`)} title={t(`theme.${v}`)} aria-pressed={theme === v} onClick={() => setTheme(v)}>
            <Icon size={14} aria-hidden />
          </button>
        )
      })}
    </div>
  )
}
