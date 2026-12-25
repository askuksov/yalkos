import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { member, owner, project, signedInAs } from '../test/fixtures'
import { callsOf, deferred, mocked, serve } from '../test/serve'
import { GraphQLRequestError } from './client'
import { useProjectUsers } from './hooks'

vi.mock('./client', async (orig) => {
  const actual = await orig<typeof import('./client')>()
  return { ...actual, request: vi.fn() }
})

beforeEach(() => {
  mocked.mockReset()
})

// Bob is a Member in no project.
const bob = { id: 'u3', name: 'Bob', email: 'b@example.com', role: 'MEMBER' }
const people = [owner, member, bob].map((u) => ({ ...u, disabled: false }))
// SEC is private, and Andrii is its only member.
const sec = project({ id: 'p2', key: 'SEC', name: 'Secret', visibility: 'PRIVATE', members: [{ id: member.id, name: member.name }] })

function hook(projectId: string) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>
  return renderHook(() => useProjectUsers(projectId)?.map((u) => u.name), { wrapper })
}

describe('useProjectUsers', () => {
  it('looks up a private project missing from the loaded list instead of taking it for a workspace one', async () => {
    const found = deferred<unknown>()
    serve({ ...signedInAs(owner, [sec]), Members: () => ({ members: people }), Projects: () => ({ projects: { nodes: [project()] } }), Project: () => found.promise })
    const { result } = hook('p2')
    await waitFor(() => expect(callsOf('Project')).toEqual([{ id: 'p2' }]))
    // Nobody extra while the project loads.
    expect(result.current).toBeUndefined()
    found.resolve({ project: sec })
    await waitFor(() => expect(result.current).toEqual(['Olga', 'Andrii']))
  })

  it('control: a listed workspace project offers every user without a lookup', async () => {
    serve({ ...signedInAs(owner), Members: () => ({ members: people }) })
    const { result } = hook('YLK')
    await waitFor(() => expect(result.current).toEqual(['Olga', 'Andrii', 'Bob']))
    expect(callsOf('Project')).toEqual([])
  })

  it('offers only Owners, Admins and the viewer when the private project cannot be loaded', async () => {
    serve({
      ...signedInAs(member, [sec]),
      Members: () => ({ members: people }),
      Project: () => {
        throw new GraphQLRequestError('INTERNAL', 'boom')
      },
    })
    const { result } = hook('p2')
    await waitFor(() => expect(result.current).toEqual(['Olga', 'Andrii']))
  })

  it('offers only Owners, Admins and the viewer when neither the list nor the project loads', async () => {
    serve({
      ...signedInAs(member),
      Members: () => ({ members: people }),
      Projects: () => {
        throw new GraphQLRequestError('INTERNAL', 'boom')
      },
      Project: () => {
        throw new GraphQLRequestError('INTERNAL', 'boom')
      },
    })
    const { result } = hook('p2')
    await waitFor(() => expect(result.current).toEqual(['Olga', 'Andrii']))
  })
})
