/** A hosting URL is a link only when it is http or https. */
export const isWebURL = (url: string) => /^https?:\/\//i.test(url)

/** Short label of a git object: "#70", the branch name or the short SHA. */
export function gitRef(i: { kind: string; number?: number | null; branch?: string | null; sha?: string | null; title: string }) {
  if (i.kind === 'PULL_REQUEST') return `#${i.number ?? ''}`
  if (i.kind === 'BRANCH') return i.branch ?? i.title
  return (i.sha ?? '').slice(0, 7)
}
