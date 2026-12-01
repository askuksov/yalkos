import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { conn, owner, pageIssue, project, signedInAs } from '../../test/fixtures'
import { renderAt } from '../../test/render'
import { mocked, serve } from '../../test/serve'
import { ProjectPicker } from '../pickers/ProjectPicker'
import { ProjectIcon } from './ProjectIcon'

vi.mock('../../api/client', async (orig) => {
  const actual = await orig<typeof import('../../api/client')>()
  return { ...actual, request: vi.fn() }
})

// Real icons, but the bucket with "badge" fails to load.
vi.mock('virtual:lucide-icons', async (orig) => {
  const actual = await orig<typeof import('virtual:lucide-icons')>()
  const broken = actual.firstNames.findLastIndex((n) => n <= 'badge')
  return { ...actual, loaders: actual.loaders.map((load, i) => (i === broken ? () => Promise.reject(new Error('gone')) : load)) }
})

beforeEach(() => {
  mocked.mockReset()
})

const slotIn = (el: Element) => el.querySelector('[data-icon]')
const rendered = (icon: string | null, color: string | null = null) => {
  const { container } = render(<ProjectIcon project={{ id: 'p1', icon, color }} />)
  return slotIn(container)!
}

describe('ProjectIcon', () => {
  // First: React warns about missing keys once per file.
  it('gives React no reason to complain', async () => {
    const complaints = vi.spyOn(console, 'error').mockImplementation(() => {})
    const slot = rendered('anchor')
    await waitFor(() => expect(slot).toHaveAttribute('data-icon', 'icon'))
    expect(complaints).not.toHaveBeenCalled()
    complaints.mockRestore()
  })

  it('draws the icon in the project color', async () => {
    const slot = rendered('rocket', '#f2994a')
    expect(slot).toHaveAttribute('data-icon', 'loading')
    expect(slot).toBeEmptyDOMElement()
    await waitFor(() => expect(slot).toHaveAttribute('data-icon', 'icon'))
    expect(slot.querySelector('svg')).toHaveAttribute('stroke', '#f2994a')
    expect(slot.querySelector('svg path')).not.toBeNull()
    expect(slot).toHaveAttribute('aria-hidden', 'true')
  })

  it.each([null, ':smile:'])('keeps the square for %s from the first render', (icon) => {
    const slot = rendered(icon, '#f2994a')
    expect(slot).toHaveAttribute('data-icon', 'square')
    expect(slot.firstElementChild).toHaveStyle({ backgroundColor: '#f2994a' })
  })

  it.each(['constructor', 'badge'])('falls back to the square for %s', async (icon) => {
    const slot = rendered(icon)
    await waitFor(() => expect(slot).toHaveAttribute('data-icon', 'square'))
  })
})

describe('project lists', () => {
  const withIcon = (over = {}) => project({ icon: 'rocket', color: '#f2994a', ...over })
  const drawn = (el: Element) => waitFor(() => expect(slotIn(el)).toHaveAttribute('data-icon', 'icon'))

  it('the sidebar shows the icon', async () => {
    serve({ ...signedInAs(owner, [withIcon()]), IssueGroup: () => conn([]) })
    renderAt('/my-issues')
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    await drawn(await within(nav).findByRole('link', { name: /^Yalkos ?YLK$/ }))
  })

  it('the Projects page shows the icon of active and archived projects', async () => {
    const all = [withIcon(), withIcon({ id: 'p2', key: 'OLD', name: 'Old', archivedAt: '2026-01-01T00:00:00Z' })]
    serve({ ...signedInAs(owner, []), BrowseProjects: () => ({ projects: { nodes: all } }) })
    renderAt('/projects')
    for (const name of ['Yalkos', 'Old']) {
      await drawn((await screen.findByRole('link', { name })).closest('li')!)
    }
  })

  it('the project picker shows the icon', async () => {
    serve(signedInAs(owner, [withIcon()]))
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ProjectPicker value={null} onSelect={() => {}} onClose={() => {}} />
      </QueryClientProvider>,
    )
    await drawn(await screen.findByRole('option', { name: /^YLK ?Yalkos$/ }))
  })

  it('the palette shows the icon when going to a project and when moving an issue', async () => {
    serve({
      ...signedInAs(owner, [withIcon(), withIcon({ id: 'p2', key: 'WEB', name: 'Site' })]),
      IssuePage: () => ({ issue: pageIssue(1) }),
      PaletteSearch: () => ({ issues: { nodes: [] } }),
      PaletteChildCount: () => ({ issue: { children: { totalCount: 0 }, milestone: null } }),
    })
    renderAt('/issue/YLK-1')
    await screen.findByRole('complementary', { name: 'Properties' })
    fireEvent.keyDown(document.body, { key: 'k', code: 'KeyK', ctrlKey: true })
    const dialog = await screen.findByRole('dialog', { name: 'Command palette' })
    await drawn(await within(dialog).findByRole('option', { name: 'Site' }))
    await userEvent.click(within(dialog).getByRole('option', { name: 'Move to project…' }))
    await drawn(await within(dialog).findByRole('option', { name: /^WEB ?Site$/ }))
  })
})
