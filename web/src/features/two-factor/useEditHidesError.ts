import { useState } from 'react'

/**
 * Hides the error of a submission, which is about what was sent, once a field is
 * edited. The mutation is not reset: that would detach the form from a request
 * that is already running. The next failure is a new error, so it shows again.
 */
export function useEditHidesError(error: Error | null) {
  const [edited, setEdited] = useState<Error | null>(null)
  return {
    error: error === edited ? null : error,
    onEdit: (set: (value: string) => void) => (value: string) => {
      set(value)
      setEdited(error)
    },
  }
}
