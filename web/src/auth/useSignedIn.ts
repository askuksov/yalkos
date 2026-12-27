import { useQueryClient } from '@tanstack/react-query'
import { useLocation, useNavigate } from 'react-router'

import { startSession } from './session'

/** With this many recovery codes or fewer left, sign-in leads to Security. */
const FEW_RECOVERY_CODES = 3

/**
 * Enters the app once a session is open. recoveryCodesLeft is set when a
 * recovery code was used to sign in.
 */
export function useSignedIn() {
  const navigate = useNavigate()
  const location = useLocation()
  const qc = useQueryClient()
  return async (recoveryCodesLeft: number | null = null) => {
    startSession()
    // Reset (not just invalidate): RequireAuth is unmounted here, so stale
    // setupStatus/viewer entries would redirect back on the first render.
    // A reset link is left alone: read again, the used link would replace
    // its page with the invalid-link message before leaving.
    await qc.resetQueries({ predicate: (q) => q.queryKey[0] !== 'passwordReset' })
    if (recoveryCodesLeft !== null && recoveryCodesLeft <= FEW_RECOVERY_CODES) {
      navigate('/settings/security', { replace: true, state: { recoveryCodesLeft } })
      return
    }
    const from = (location.state as { from?: string } | null)?.from
    navigate(from ?? '/', { replace: true })
  }
}
