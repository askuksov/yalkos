import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from 'react-router'

import { request } from '../api/client'
import { LogoutMutation } from '../api/operations'
import { startSession } from './session'

/** Signs out, drops everything cached and leaves for the sign-in page. */
export function useLogout() {
  const qc = useQueryClient()
  const navigate = useNavigate()
  return useMutation({
    mutationFn: () => request(LogoutMutation),
    onSuccess: () => {
      startSession()
      qc.clear()
      navigate('/login', { replace: true })
    },
  })
}
