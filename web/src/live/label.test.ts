import { describe, expect, it } from 'vitest'

import i18n from 'i18next'
import { liveLabel, whenLabel } from './label'

const t = i18n.getFixedT('en', 'issue')
const now = Date.UTC(2026, 11, 19, 10, 0, 0)

describe('liveLabel', () => {
  it.each([
    ['web', 'Oleksandr'],
    ['mcp', 'Oleksandr via MCP'],
    ['api', 'Oleksandr via API'],
    ['cli', 'Oleksandr via CLI'],
    ['github', 'Oleksandr via GitHub'],
    ['gitlab', 'Oleksandr via GitLab'],
    ['forgejo', 'Oleksandr via Forgejo'],
    ['bitbucket', 'Oleksandr via Bitbucket'],
  ])('names the actor and channel %s', (via, text) => {
    expect(liveLabel(t, { name: 'Oleksandr', via, at: now })).toBe(text)
  })

  it('shows the channel alone without an actor', () => {
    expect(liveLabel(t, { via: 'github', at: now })).toBe('via GitHub')
  })

  it('falls back for an unknown channel and a nameless web change', () => {
    expect(liveLabel(t, { name: 'Oleksandr', via: 'zapier', at: now })).toBe('Oleksandr via zapier')
    expect(liveLabel(t, { via: 'web', at: now })).toBe('someone')
  })
})

describe('whenLabel', () => {
  it('is relative, then a date after a day', () => {
    expect(whenLabel(t, now - 5_000, now)).toBe('just now')
    expect(whenLabel(t, now - 60_000, now)).toBe('1 min ago')
    expect(whenLabel(t, now - 2 * 60_000, now)).toBe('2 min ago')
    expect(whenLabel(t, now - 3 * 3_600_000, now)).toBe('3 h ago')
    expect(whenLabel(t, now - 2 * 86_400_000, now)).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/)
  })
})
