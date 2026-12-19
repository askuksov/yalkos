import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '../../ui/Button'
import { Markdown } from './Markdown'
import s from './issue-page.module.css'

/**
 * Shown above a field being edited when its saved text changed meanwhile:
 * who changed it, a read-only peek at their version and a way to take it.
 * The typed text is never touched until "Use theirs" is pressed.
 */
export function RemoteChangeBar({ field, by, theirs, onUseTheirs }: {
  field: 'title' | 'description' | 'comment'
  by?: string
  theirs: string
  onUseTheirs: () => void
}) {
  const { t } = useTranslation('issue')
  const [shown, setShown] = useState(false)
  return (
    <div className={s.remoteChange}>
      {/* Pressing a button must not take focus (and the blur-to-save) from the field. */}
      <div className={s.remoteBar} role="status" onMouseDown={(e) => e.preventDefault()}>
        <span className={s.remoteText}>{by ? t(`live.changedBy.${field}`, { by }) : t(`live.changedElsewhere.${field}`)}</span>
        <Button size="sm" variant="ghost" aria-expanded={shown} onClick={() => setShown(!shown)}>
          {shown ? t('live.hide') : t('live.show')}
        </Button>
        <Button size="sm" onClick={onUseTheirs}>
          {t('live.useTheirs')}
        </Button>
      </div>
      {shown &&
        (field === 'title' ? (
          // Focusable (not by Tab) so that clicking the text keeps focus inside the title block.
          <p className={s.remoteTheirs} tabIndex={-1}>{theirs}</p>
        ) : (
          <div className={s.remoteTheirs}>{theirs.trim() ? <Markdown source={theirs} /> : <span className={s.muted}>{t('live.empty')}</span>}</div>
        ))}
    </div>
  )
}
