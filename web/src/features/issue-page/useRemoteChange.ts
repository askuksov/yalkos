import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { useLastForeignChange } from '../../live/changes'
import { liveLabel } from '../../live/label'

/**
 * Tracks one text field being edited while its server value may change
 * under the editor.
 *
 * `base` is the server value when the edit session started (or when the
 * user last took theirs). While the draft is untouched it follows the
 * server value; once the user typed something it stays as typed and
 * `conflict` is true until the server value is back to `base`, equals the
 * draft (the user's own save coming back) or the user takes theirs. `by`
 * names who made the change when this app saw it happen.
 */
export function useRemoteChange({ issueId, value, active, draft, setDraft }: {
  issueId: string
  value: string
  active: boolean
  draft: string
  setDraft: (v: string) => void
}) {
  const { t } = useTranslation('issue')
  const last = useLastForeignChange(issueId)
  const [base, setBase] = useState(value)
  const [seen, setSeen] = useState(value)
  const [wasActive, setWasActive] = useState(active)
  // The foreign change known when the session started; only a newer one is credited.
  const [before, setBefore] = useState(last)

  if (active !== wasActive) {
    setWasActive(active)
    setSeen(value)
    if (active) {
      setBase(value)
      setDraft(value)
      setBefore(last)
    }
  } else if (value !== seen) {
    setSeen(value)
    if (active && draft === base) {
      setBase(value)
      setDraft(value)
    }
  }

  // value === draft is this user's own save coming back; nothing to warn about.
  const conflict = active && value !== base && draft !== base && value !== draft
  const by = last && last !== before ? liveLabel(t, last) : undefined
  const useTheirs = () => {
    setBase(value)
    setDraft(value)
  }
  return { conflict, by, useTheirs }
}
