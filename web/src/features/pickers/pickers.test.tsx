import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { mocked } from '../../test/serve'
import { IssuePicker } from './IssuePicker'

vi.mock('../../api/client', async (orig) => {
  const actual = await orig<typeof import('../../api/client')>()
  return { ...actual, request: vi.fn() }
})

beforeEach(() => {
  mocked.mockReset()
})

describe('IssuePicker', () => {
  it('keeps the identifier on one line and puts the full title in a tooltip', async () => {
    const title = 'A very long issue title that has to be cut with an ellipsis in the narrow picker'
    mocked.mockResolvedValue({ issues: { nodes: [{ id: 'i1', identifier: 'KOKOS-12345', title }] } })
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    render(
      <QueryClientProvider client={qc}>
        <IssuePicker projectId="p1" value={null} onSelect={() => {}} onClose={() => {}} />
      </QueryClientProvider>,
    )
    const identifier = await screen.findByText('KOKOS-12345')
    expect(identifier.className).toMatch(/identifier/)
    expect(screen.getByText(title)).toHaveAttribute('title', title)
    expect(screen.getByRole('combobox').parentElement?.className).toMatch(/pickerWide/)
  })
})
