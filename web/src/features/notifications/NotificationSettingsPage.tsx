import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { errorMessage } from '../../api/client'
import { PageHeader } from '../../app/PageHeader'
import st from '../../app/settings.module.css'
import { Button } from '../../ui/Button'
import { ChannelForm } from './ChannelForm'
import { ChannelList } from './ChannelList'
import { PrefsMatrix } from './PrefsMatrix'
import { useChannels, useNotificationSettings, useTelegramConnect, useTelegramInfo } from './notifications'
import s from './notifications.module.css'

/** What goes to the inbox, email and the viewer's own channels, and the channels themselves. */
export function NotificationSettingsPage() {
  const { t } = useTranslation(['notifications', 'common'])
  const settings = useNotificationSettings()
  const telegram = useTelegramInfo()
  const [adding, setAdding] = useState(false)
  const addRef = useRef<HTMLButtonElement>(null)
  // Relative times age while the page stays open.
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const id = setInterval(() => setNow(Date.now()), 60_000)
    return () => clearInterval(id)
  }, [])
  const channels = useChannels()
  const connect = useTelegramConnect()

  const loading = settings.isPending || channels.isPending
  const failed = (settings.error && !settings.data) || (channels.error && !channels.data)

  return (
    <>
      <PageHeader title={t('settings.title')} />
      <div className={st.content}>
        {loading && !failed ? (
          <p className={st.muted}>{t('common:status.loading')}</p>
        ) : failed || !settings.data || !channels.data ? (
          <p role="alert">{t('common:status.loadFailed')}</p>
        ) : (
          <>
            <section className={st.section}>
              <h2>{t('matrix.title')}</h2>
              <p className={st.muted}>{t('matrix.hint')}</p>
              <PrefsMatrix prefs={settings.data.prefs} channels={channels.data} emailAvailable={settings.data.emailAvailable} />
            </section>
            <section className={st.section}>
              <h2>{t('channels.title')}</h2>
              <p className={st.muted}>{t('channels.hint')}</p>
              <ChannelList channels={channels.data} now={now} fallbackFocus={() => addRef.current} />
              {adding ? (
                <ChannelForm onClose={() => setAdding(false)} />
              ) : (
                <div className={st.inlineRow}>
                  <Button ref={addRef} onClick={() => setAdding(true)}>
                    {t('channels.add')}
                  </Button>
                  {telegram.data?.configured && (
                    <Button disabled={connect.pending || connect.waiting} onClick={connect.start}>
                      {t('telegram.connect')}
                    </Button>
                  )}
                </div>
              )}
              {connect.waiting && (
                <p role="status" className={s.waiting}>
                  {t('telegram.waiting')}{' '}
                  <a href={connect.link} target="_blank" rel="noopener noreferrer">
                    {t('telegram.openAgain')}
                  </a>
                </p>
              )}
              {connect.error && (
                <p role="alert" className={st.error}>
                  {errorMessage(connect.error)}
                </p>
              )}
            </section>
          </>
        )}
      </div>
    </>
  )
}
