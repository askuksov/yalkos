import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { member, owner, project, signedInAs } from '../../test/fixtures'
import { renderAt } from '../../test/render'
import { callsOf, deferred, mocked, serve } from '../../test/serve'

vi.mock('../../api/client', async (orig) => {
  const actual = await orig<typeof import('../../api/client')>()
  return { ...actual, request: vi.fn() }
})

const broken = vi.hoisted(() => ({ names: false, wait: null as Promise<void> | null }))

// Real icons, but the bucket with "badge" never loads, and the names on demand.
vi.mock('virtual:lucide-icons', async (orig) => {
  const actual = await orig<typeof import('virtual:lucide-icons')>()
  const bad = actual.firstNames.findLastIndex((n) => n <= 'badge')
  return {
    ...actual,
    loaders: actual.loaders.map((load, i) => (i === bad ? () => Promise.reject(new Error('gone')) : load)),
    loadNames: async () => {
      await broken.wait
      if (broken.names) throw new Error('gone')
      return actual.loadNames()
    },
  }
})

beforeEach(() => {
  mocked.mockReset()
  broken.names = false
  broken.wait = null
})

async function openSettings(icon: string | null, viewer = owner) {
  serve({
    ...signedInAs(viewer, [project({ icon })]),
    UpdateProject: () => ({ updateProject: { id: 'p1', key: 'YLK', name: 'Yalkos', description: '', icon, color: null } }),
  })
  renderAt('/p/YLK/settings')
  return screen.findByRole('button', { name: `Icon: ${icon ?? 'No icon'}` })
}

async function openPicker(icon: string | null) {
  await userEvent.click(await openSettings(icon))
  return screen.findByRole('combobox', { name: 'Search icons' })
}

const active = (search: HTMLElement) => document.getElementById(search.getAttribute('aria-activedescendant') ?? '')?.getAttribute('aria-label')
// Selects on the page have options too.
const cells = () => within(screen.getByRole('listbox', { name: 'Icons' })).getAllByRole('option')
const save = () => userEvent.click(screen.getByRole('button', { name: 'Save' }))

describe('icon picker', () => {
  it('picks an icon and saves it', async () => {
    const search = await openPicker(null)
    await userEvent.type(search, 'rocket{Enter}')
    expect(screen.getByRole('button', { name: 'Icon: rocket' })).toHaveFocus()
    expect(screen.queryByRole('combobox', { name: 'Search icons' })).not.toBeInTheDocument()
    expect(callsOf('UpdateProject')).toEqual([])
    await save()
    await waitFor(() => expect(callsOf('UpdateProject')).toEqual([{ id: 'p1', input: { icon: 'rocket' } }]))
  })

  it('picks with a click', async () => {
    const search = await openPicker(null)
    await userEvent.type(search, 'rocket')
    await userEvent.click(screen.getByRole('option', { name: 'rocket' }))
    expect(screen.getByRole('button', { name: 'Icon: rocket' })).toBeInTheDocument()
  })

  it('clears the icon', async () => {
    await openPicker('rocket')
    await userEvent.click(screen.getByRole('button', { name: 'No icon' }))
    expect(screen.getByRole('button', { name: 'Icon: No icon' })).toBeInTheDocument()
    await save()
    await waitFor(() => expect(callsOf('UpdateProject')).toEqual([{ id: 'p1', input: { icon: null } }]))
  })

  it('renders only the visible part and opens on the saved icon', async () => {
    const search = await openPicker('rocket')
    const options = cells()
    expect(options.length).toBeLessThanOrEqual(104)
    expect(Number(options[0].getAttribute('aria-setsize'))).toBeGreaterThan(1500)
    expect(Number(options[0].getAttribute('aria-posinset'))).toBeGreaterThan(1)
    expect(screen.getByRole('option', { name: 'rocket', selected: true })).toBeInTheDocument()
    expect(active(search)).toBe('rocket')
  })

  it('a query starts from the top and no match picks nothing', async () => {
    const search = await openPicker(null)
    fireEvent.scroll(screen.getByRole('listbox', { name: 'Icons' }), { target: { scrollTop: 6000 } })
    expect(screen.queryByRole('option', { name: 'a-arrow-down' })).not.toBeInTheDocument()
    await userEvent.type(search, 'rocket')
    expect(screen.getByRole('listbox', { name: 'Icons' }).scrollTop).toBe(0)
    expect(active(search)).toBe('rocket')
    await userEvent.type(search, 'qqqq')
    expect(screen.getByText('No results')).toBeInTheDocument()
    await userEvent.keyboard('{Enter}')
    expect(search).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Icon: No icon' })).toBeInTheDocument()
  })

  it('finds names typed with spaces', async () => {
    const search = await openPicker(null)
    await userEvent.type(search, ' Alarm Clock')
    expect(active(search)).toBe('alarm-clock')
  })

  it('moves by one and by a row with the arrows and stops at the ends', async () => {
    const search = await openPicker(null)
    const all = cells().map((o) => o.getAttribute('aria-label'))
    expect(active(search)).toBe(all[0])
    await userEvent.keyboard('{ArrowLeft}')
    expect(active(search)).toBe(all[0])
    await userEvent.keyboard('{ArrowRight}{ArrowDown}')
    expect(active(search)).toBe(all[9])
    await userEvent.keyboard('{ArrowUp}{ArrowLeft}')
    expect(active(search)).toBe(all[0])
    for (let i = 0; i < 20; i++) await userEvent.keyboard('{ArrowDown}')
    expect(active(search)).not.toBeUndefined()
    expect(screen.getByRole('listbox', { name: 'Icons' }).scrollTop).toBe(21 * 32 - 240)
  })

  it('Escape closes the picker only', async () => {
    await openPicker('rocket')
    await userEvent.keyboard('{Escape}')
    expect(screen.queryByRole('combobox', { name: 'Search icons' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Icon: rocket' })).toHaveFocus()
  })

  it('keeps and explains text that is no icon', async () => {
    await openSettings(':smile:')
    expect(screen.getByText('“:smile:” is not in the icon library, so a square is shown.')).toBeInTheDocument()
    const name = screen.getByLabelText('Name')
    await userEvent.clear(name)
    await userEvent.type(name, 'Renamed')
    await save()
    await waitFor(() => expect(callsOf('UpdateProject')).toEqual([{ id: 'p1', input: { name: 'Renamed' } }]))
  })

  it('does not explain an icon that failed to load', async () => {
    const button = await openSettings('badge')
    await waitFor(() => expect(button.querySelector('[data-icon]')).toHaveAttribute('data-icon', 'square'))
    expect(screen.queryByText(/is not in the icon library/)).not.toBeInTheDocument()
  })

  it('says when the icons in view did not load', async () => {
    const search = await openPicker(null)
    await userEvent.type(search, 'badge')
    expect(await screen.findByText('Some icons did not load. Reload the page.')).toBeInTheDocument()
  })

  it('says when the names did not load', async () => {
    broken.names = true
    await userEvent.click(await openSettings(null))
    expect(await screen.findByText('Some icons did not load. Reload the page.')).toBeInTheDocument()
  })

  it('Escape closes the picker when the names did not load', async () => {
    broken.names = true
    const button = await openSettings(null)
    await userEvent.click(button)
    await screen.findByText('Some icons did not load. Reload the page.')
    await userEvent.keyboard('{Escape}')
    expect(screen.queryByText('Some icons did not load. Reload the page.')).not.toBeInTheDocument()
    expect(button).toHaveFocus()
  })

  it('searches what was typed while the names were loading', async () => {
    const loading = deferred<void>()
    broken.wait = loading.promise
    await userEvent.click(await openSettings(null))
    const search = screen.getByRole('combobox', { name: 'Search icons' })
    expect(search).toHaveFocus()
    await userEvent.keyboard('rocket{Enter}{ArrowDown}')
    expect(screen.queryByText('No results')).not.toBeInTheDocument()
    loading.resolve()
    expect(await screen.findByRole('option', { name: 'rocket' })).toBeInTheDocument()
    expect(active(search)).toBe('rocket')
  })

  it('opens on the saved icon when the names come late', async () => {
    const loading = deferred<void>()
    broken.wait = loading.promise
    const search = await openPicker('rocket')
    await userEvent.keyboard('{ArrowDown}')
    loading.resolve()
    expect(await screen.findByRole('option', { name: 'rocket' })).toBeInTheDocument()
    expect(active(search)).toBe('rocket')
    expect(screen.getByRole('listbox', { name: 'Icons' }).scrollTop).toBeGreaterThan(0)
  })

  it('keeps the focus in the search when the rest of the panel is pressed', async () => {
    const search = await openPicker('rocket')
    await userEvent.click(screen.getByRole('listbox', { name: 'Icons' }))
    expect(search).toHaveFocus()
    await userEvent.click(screen.getByText('rocket', { selector: 'span[class*="name"]' }))
    expect(search).toHaveFocus()
  })

  it('members cannot open it', async () => {
    expect(await openSettings('rocket', member)).toBeDisabled()
  })
})
