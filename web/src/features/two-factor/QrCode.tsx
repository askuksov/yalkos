import { useTranslation } from 'react-i18next'
import { encode } from 'uqr'

/** Light modules around the code that scanners need. */
const QUIET_ZONE = 4

/**
 * value as a QR code. Always dark on light, whatever the theme: not every
 * scanner reads an inverted code.
 */
export function QrCode({ value }: { value: string }) {
  const { t } = useTranslation('settings')
  const { size, data } = encode(value, { ecc: 'M', border: QUIET_ZONE })
  return (
    <svg role="img" aria-label={t('security.qrLabel')} viewBox={`0 0 ${size} ${size}`} width={220} height={220} shapeRendering="crispEdges">
      <rect width={size} height={size} fill="#fff" />
      {data.flatMap((row, y) => row.map((dark, x) => dark && <rect key={`${x}.${y}`} x={x} y={y} width={1} height={1} fill="#000" />))}
    </svg>
  )
}
