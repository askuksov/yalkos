import type { TFunction } from 'i18next'

import { ageOf, formatDateTime } from '../lib/date'
import type { ForeignChange } from './changes'

const knownChannels = ['mcp', 'api', 'cli', 'github', 'gitlab', 'forgejo', 'bitbucket']

/** Who changed it and how: "Oleksandr via MCP", "Oleksandr" for the web, "via GitHub" without an actor. */
export function liveLabel(t: TFunction<'issue'>, change: ForeignChange): string {
  const suffix =
    change.via === 'web'
      ? ''
      : knownChannels.includes(change.via)
        ? t(`live.via.${change.via}` as 'live.via.mcp')
        : t('live.via.other', { channel: change.via })
  if (change.name) return change.name + suffix
  return suffix ? suffix.trimStart() : t('live.someone')
}

/** How long ago: "just now", "2 min ago", "3 h ago", then the date. */
export function whenLabel(t: TFunction<'issue'>, at: number, now: number): string {
  const age = ageOf(at, now)
  switch (age.unit) {
    case 'now':
      return t('live.when.now')
    case 'minute':
      return t('live.when.minutes', { count: age.n })
    case 'hour':
      return t('live.when.hours', { count: age.n })
    default:
      return formatDateTime(new Date(at).toISOString())
  }
}
