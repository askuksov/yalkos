import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import st from '../../app/settings.module.css'
import { useCopy } from '../../lib/clipboard'
import { Button } from '../../ui/Button'

const FILE_NAME = 'yalkos-recovery-codes.txt'

/** A new set of recovery codes. They cannot be read again, so leaving takes a confirmation. */
export function RecoveryCodes({ codes, onDone }: { codes: string[]; onDone: () => void }) {
  const { t } = useTranslation(['settings', 'common'])
  const [saved, setSaved] = useState(false)
  const { copy, failed } = useCopy()
  const text = `${codes.join('\n')}\n`
  return (
    <section className={st.section}>
      <p>{t('security.recoveryHint')}</p>
      <ul aria-label={t('security.recoveryList')}>
        {codes.map((code) => (
          <li key={code}>
            <code>{code}</code>
          </li>
        ))}
      </ul>
      <div className={st.inlineRow}>
        <Button size="sm" aria-label={t('security.copyCodes')} onClick={() => void copy(text)}>
          {t('common:actions.copy')}
        </Button>
        <a href={`data:text/plain;charset=utf-8,${encodeURIComponent(text)}`} download={FILE_NAME}>
          {t('security.download')}
        </a>
        {failed && <span role="status">{t('common:status.copyFailed')}</span>}
      </div>
      <div className={st.inlineRow}>
        <label>
          <input type="checkbox" checked={saved} onChange={(e) => setSaved(e.target.checked)} /> {t('security.saved')}
        </label>
      </div>
      <div className={st.inlineRow}>
        <Button variant="primary" disabled={!saved} onClick={onDone}>
          {t('common:actions.done')}
        </Button>
      </div>
    </section>
  )
}
