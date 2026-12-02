import { useTranslation } from 'react-i18next'

import st from '../../app/settings.module.css'
import { useCopy } from '../../lib/clipboard'
import { Button } from '../../ui/Button'

/** The webhook URL and a secret that is shown only now, each with Copy. */
export function SecretBanner({ url, secret, onDone }: { url: string; secret: string; onDone: () => void }) {
  const { t } = useTranslation(['integrations', 'common'])
  const { copy, failed } = useCopy()
  return (
    <section className={st.banner} data-stack="">
      <p>
        <strong>{t('once')}</strong>
      </p>
      <div className={st.inlineRow}>
        <span>{t('webhookUrl')}</span>
        <code>{url}</code>
        <Button size="sm" aria-label={t('copyUrl')} onClick={() => void copy(url)}>
          {t('common:actions.copy')}
        </Button>
      </div>
      <div className={st.inlineRow}>
        <span>{t('secret')}</span>
        <code>{secret}</code>
        <Button size="sm" aria-label={t('copySecret')} onClick={() => void copy(secret)}>
          {t('common:actions.copy')}
        </Button>
      </div>
      {failed && <span role="status">{t('common:status.copyFailed')}</span>}
      <div>
        <Button variant="primary" onClick={onDone}>
          {t('common:actions.done')}
        </Button>
      </div>
    </section>
  )
}
