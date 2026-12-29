/**
 * A change handler that also drops the error of the last submission, which is
 * about what was sent. A running request is not in error, so it is never reset.
 */
export function clearingError(mutation: { isError: boolean; reset: () => void }, set: (value: string) => void) {
  return (value: string) => {
    set(value)
    if (mutation.isError) mutation.reset()
  }
}
