/**
 * This tab's id: 32 lowercase hex chars, sent as X-Yalkos-Client with every
 * change so that live events tell this tab's own changes apart. Made with
 * getRandomValues, which unlike randomUUID also works over plain HTTP.
 */
export const clientId: string = (() => {
  const bytes = new Uint8Array(16)
  crypto.getRandomValues(bytes)
  return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')
})()

/** The header that carries clientId on API requests. */
export const clientHeader = 'X-Yalkos-Client'
