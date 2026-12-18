import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import s from '../app/app.module.css'
import { useLiveStatus } from './context'

/** How long the stream may be down before the note shows. */
const NOTE_AFTER_MS = 10_000

/** "Reconnecting…" once the live stream has been down for 10 s. */
export function ConnectionNote() {
  const { t } = useTranslation()
  const { connected, since } = useLiveStatus()
  // The outage (by its start) that has lasted long enough to show.
  const [shownFor, setShownFor] = useState<number | null>(null)

  useEffect(() => {
    if (connected) return
    const timer = setTimeout(() => setShownFor(since), Math.max(0, since + NOTE_AFTER_MS - Date.now()))
    return () => clearTimeout(timer)
  }, [connected, since])

  if (connected || shownFor !== since) return null
  return (
    <p role="status" className={s.liveNote}>
      {t('live.reconnecting')}
    </p>
  )
}
