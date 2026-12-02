import type { ReactNode } from 'react'

import { isWebURL } from './links'

/** A link to the git hosting in a new tab; plain text when the URL is not http(s). */
export function ExternalLink({ href, label, children, className }: { href: string; label?: string; children: ReactNode; className?: string }) {
  if (!isWebURL(href)) return <span className={className}>{children}</span>
  return (
    <a href={href} target="_blank" rel="noopener noreferrer" aria-label={label} className={className}>
      {children}
    </a>
  )
}
