const pad = (n: number) => String(n).padStart(2, '0')

/** Formats an ISO timestamp as "YYYY-MM-DD HH:mm" in local time. */
export function formatDateTime(iso: string): string {
  const d = new Date(iso)
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

export type Age = { unit: 'now' | 'minute' | 'hour' | 'day'; n: number }

/** How long before `now` a time (ms since epoch) was, in whole units: under a minute is "now". */
export function ageOf(at: number, now: number): Age {
  const minutes = Math.floor(Math.max(0, now - at) / 60_000)
  if (minutes < 1) return { unit: 'now', n: 0 }
  if (minutes < 60) return { unit: 'minute', n: minutes }
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return { unit: 'hour', n: hours }
  return { unit: 'day', n: Math.floor(hours / 24) }
}
