import { useId } from 'react'
import { useTranslation } from 'react-i18next'

import st from '../../app/settings.module.css'
import { type Channel, categories, type Pref, useSetPref } from './notifications'
import s from './notifications.module.css'

type Props = {
  prefs: Pref[]
  channels: Channel[]
  emailAvailable: boolean
}

/** Event categories down, targets across: the inbox, email and each personal channel. */
export function PrefsMatrix({ prefs, channels, emailAvailable }: Props) {
  const { t } = useTranslation('notifications')
  const save = useSetPref()
  const emailHint = useId()
  const targets = [
    { id: 'inbox', name: t('matrix.inbox'), disabled: false },
    { id: 'email', name: t('matrix.email'), disabled: !emailAvailable },
    ...channels.map((c) => ({ id: c.id, name: c.name, disabled: false })),
  ]
  const enabled = (category: string, target: string) => prefs.some((p) => p.category === category && p.target === target && p.enabled)

  return (
    <>
      <div className={st.tableWrap}>
        <table className={`${st.table} ${s.matrix}`} aria-label={t('matrix.label')}>
          <thead>
            <tr>
              <th scope="col">
                <span className={st.srOnly}>{t('matrix.category')}</span>
              </th>
              {targets.map((target) => (
                <th key={target.id} scope="col" className={s.target}>
                  {target.name}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {categories.map((category) => (
              <tr key={category}>
                <th scope="row" className={s.category}>
                  {t(`categories.${category}`)}
                </th>
                {targets.map((target) => (
                  <td key={target.id} className={s.cell}>
                    <input
                      type="checkbox"
                      checked={enabled(category, target.id)}
                      disabled={target.disabled}
                      aria-label={t('matrix.cell', { category: t(`categories.${category}`), target: target.name })}
                      aria-describedby={target.id === 'email' && target.disabled ? emailHint : undefined}
                      onChange={(e) => save.mutate({ category, target: target.id, enabled: e.target.checked })}
                    />
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {!emailAvailable && (
        <p id={emailHint} className={st.hint}>
          {t('matrix.emailOff')}
        </p>
      )}
    </>
  )
}
