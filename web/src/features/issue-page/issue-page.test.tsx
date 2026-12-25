import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { GraphQLRequestError } from '../../api/client'
import { clientId } from '../../live/clientId'
import { markForeign, resetChanges } from '../../live/changes'
import { comment, owner, pageIssue, project, signedInAs, states, timeline } from '../../test/fixtures'
import { refetchAndSettle, renderAt } from '../../test/render'
import { callsOf, deferred, mocked, serve } from '../../test/serve'
import { Markdown } from './Markdown'

vi.mock('../../api/client', async (orig) => {
  const actual = await orig<typeof import('../../api/client')>()
  return { ...actual, request: vi.fn() }
})

beforeEach(() => {
  mocked.mockReset()
  resetChanges()
})

afterEach(() => {
  vi.unstubAllGlobals()
})

type Vars = Record<string, unknown> | undefined

function withIssue(issue: ReturnType<typeof pageIssue>, extra = {}) {
  return {
    ...signedInAs(owner, [project(), project({ id: 'p2', key: 'WEB', name: 'Website' })]),
    IssuePage: () => ({ issue }),
    ...extra,
  }
}

describe('issue page', () => {
  describe('updated by', () => {
    const at = '2026-12-19T10:00:00.000Z'
    const open = async () => {
      serve(withIssue(pageIssue(1)))
      renderAt('/issue/YLK-1')
      await screen.findByRole('button', { name: 'Issue 1' })
    }

    it('shows who changed the issue and how', async () => {
      await open()
      expect(screen.queryByText(/^Updated (by |via )/)).not.toBeInTheDocument()
      act(() => markForeign({ kind: 'issue', action: 'update', id: 'i1', via: 'mcp', actorName: 'Oleksandr', at }))
      expect(screen.getByText('Updated by Oleksandr via MCP · just now')).toBeInTheDocument()
    })

    it('is plain text, not a live region', async () => {
      await open()
      act(() => markForeign({ kind: 'issue', action: 'update', id: 'i1', via: 'mcp', actorName: 'Oleksandr', at }))
      expect(screen.getByText('Updated by Oleksandr via MCP · just now')).not.toHaveAttribute('role')
    })

    it('shows a git hosting change without a person', async () => {
      await open()
      act(() => markForeign({ kind: 'gitlink', action: 'create', id: 'g1', issueId: 'i1', via: 'github', at }))
      expect(screen.getByText('Updated via GitHub · just now')).toBeInTheDocument()
    })

    it('shows nothing for this tab\'s own change', async () => {
      await open()
      act(() => markForeign({ kind: 'issue', action: 'update', id: 'i1', via: 'web', actorName: 'Me', client: clientId, at }))
      expect(screen.queryByText(/^Updated (by |via )/)).not.toBeInTheDocument()
    })
  })

  describe('text changed elsewhere while editing', () => {
    const at = '2026-12-19T10:00:00.000Z'
    // The page has other live regions; the bar is found by its text.
    const barOf = async (text: RegExp, root: HTMLElement = document.body) => (await within(root).findByText(text)).closest('[role="status"]') as HTMLElement
    const noBar = (root: HTMLElement = document.body) => expect(within(root).queryByText(/ changed (by|elsewhere)/)).not.toBeInTheDocument()
    const foreign = () => act(() => markForeign({ kind: 'issue', action: 'update', id: 'i1', via: 'mcp', actorName: 'Oleksandr', at }))

    /** Serves a mutable issue and comment; refetch() makes the page read the new values. */
    async function open(over: { title?: string; description?: string; body?: string } = {}) {
      const state = { title: over.title ?? 'Old title', description: over.description ?? 'First', body: over.body ?? 'Typo here' }
      serve(
        withIssue(pageIssue(1), {
          IssuePage: () => ({ issue: pageIssue(1, { title: state.title, description: state.description }) }),
          IssueTimeline: () => timeline([comment('c1', state.body)]),
        }),
      )
      const view = renderAt('/issue/YLK-1')
      await screen.findByRole('button', { name: state.title })
      const refetch = async (next: Partial<typeof state>) => {
        Object.assign(state, next)
        await act(() => view.client.invalidateQueries())
      }
      return { refetch }
    }

    describe('description', () => {
      const edit = async () => {
        await userEvent.click(await screen.findByRole('button', { name: 'Edit' }))
        const area = screen.getByRole('textbox', { name: 'Description' })
        await userEvent.type(area, ' mine')
        return area
      }

      it('shows the bar and keeps the draft', async () => {
        const { refetch } = await open()
        const area = await edit()
        foreign()
        await refetch({ description: 'Theirs' })
        const bar = await barOf(/^Description changed/)
        expect(bar).toHaveTextContent('Description changed by Oleksandr via MCP')
        expect(area).toHaveValue('First mine')
        await userEvent.click(within(bar).getByRole('button', { name: 'Show' }))
        expect(within(bar.parentElement as HTMLElement).getByText('Theirs')).toBeInTheDocument()
        expect(area).toHaveValue('First mine')
      })

      it('lets the peek take the mouse so its text can be selected', async () => {
        const { refetch } = await open()
        await edit()
        await refetch({ description: 'Theirs' })
        const bar = await barOf(/^Description changed/)
        await userEvent.click(within(bar).getByRole('button', { name: 'Show' }))
        const peek = within(bar.parentElement as HTMLElement).getByText('Theirs')
        expect(fireEvent.mouseDown(bar)).toBe(false)
        expect(fireEvent.mouseDown(peek)).toBe(true)
      })

      it('says elsewhere when nobody is known to have changed it', async () => {
        const { refetch } = await open()
        await edit()
        await refetch({ description: 'Theirs' })
        expect(await barOf(/^Description changed/)).toHaveTextContent('Description changed elsewhere')
      })

      it('replaces the draft with theirs and saves over it from there', async () => {
        const { refetch } = await open()
        const area = await edit()
        await refetch({ description: 'Theirs' })
        const bar = await barOf(/^Description changed/)
        await userEvent.click(within(bar).getByRole('button', { name: 'Use theirs' }))
        noBar()
        expect(area).toHaveValue('Theirs')
        // A second change after taking theirs warns again, against the new base.
        await userEvent.type(area, '!')
        await refetch({ description: 'Theirs 2' })
        await barOf(/^Description changed/)
        expect(area).toHaveValue('Theirs!')
      })

      it('lets the draft follow the new value when nothing was typed', async () => {
        const { refetch } = await open()
        await userEvent.click(await screen.findByRole('button', { name: 'Edit' }))
        const area = screen.getByRole('textbox', { name: 'Description' })
        await refetch({ description: 'Theirs' })
        await waitFor(() => expect(area).toHaveValue('Theirs'))
        noBar()
      })

      it('shows no bar when the refetched text is the draft being saved', async () => {
        const answer = deferred<never>()
        const { refetch } = await open()
        serve(
          withIssue(pageIssue(1), {
            IssuePage: () => ({ issue: pageIssue(1, { description: 'First mine' }) }),
            IssueTimeline: () => timeline([]),
            UpdateIssue: () => answer.promise,
          }),
        )
        const area = await edit()
        fireEvent.keyDown(area, { key: 'Enter', metaKey: true })
        await waitFor(() => expect(callsOf('UpdateIssue')).toHaveLength(1))
        await refetch({})
        // Let the refetched text reach the editor before looking for the bar.
        await waitFor(() => expect(callsOf('IssuePage')).toHaveLength(2))
        await act(() => new Promise((r) => setTimeout(r, 50)))
        noBar()
        expect(area).toHaveValue('First mine')
      })

      it('shows no bar outside an edit session', async () => {
        const { refetch } = await open()
        await refetch({ description: 'Theirs' })
        await screen.findByText('Theirs')
        noBar()
      })
    })

    describe('title', () => {
      const edit = async () => {
        await userEvent.click(await screen.findByRole('button', { name: 'Old title' }))
        const input = screen.getByRole('textbox', { name: 'Title' })
        await userEvent.type(input, ' mine')
        return input
      }

      it('shows the bar, keeps the draft, shows theirs and replaces the draft', async () => {
        const { refetch } = await open()
        const input = await edit()
        foreign()
        await refetch({ title: 'Their title' })
        const bar = await barOf(/^Title changed/)
        expect(bar).toHaveTextContent('Title changed by Oleksandr via MCP')
        expect(input).toHaveValue('Old title mine')
        // The title field is still being edited while the buttons are used.
        await userEvent.click(within(bar).getByRole('button', { name: 'Show' }))
        expect(within(bar.parentElement as HTMLElement).getByText('Their title')).toBeInTheDocument()
        expect(screen.getByRole('textbox', { name: 'Title' })).toBe(input)
        await userEvent.click(within(bar).getByRole('button', { name: 'Use theirs' }))
        noBar()
        expect(screen.getByRole('textbox', { name: 'Title' })).toHaveValue('Their title')
        expect(callsOf('UpdateIssue')).toEqual([])
      })

      it('focuses the field and saves when focus leaves the block', async () => {
        serve(withIssue(pageIssue(1, { title: 'Old title' }), { UpdateIssue: () => ({ updateIssue: pageIssue(1) }) }))
        renderAt('/issue/YLK-1')
        await userEvent.click(await screen.findByRole('button', { name: 'Old title' }))
        const input = screen.getByRole('textbox', { name: 'Title' })
        expect(input).toHaveFocus()
        await userEvent.type(input, ' mine')
        await userEvent.tab()
        await waitFor(() => expect(callsOf('UpdateIssue')).toEqual([{ id: 'i1', input: { title: 'Old title mine' } }]))
      })

      it('keeps editing when focus moves to the bar above the field', async () => {
        const { refetch } = await open()
        const input = await edit()
        await refetch({ title: 'Their title' })
        const bar = await barOf(/^Title changed/)
        expect(bar.compareDocumentPosition(input) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
        await userEvent.tab({ shift: true })
        expect(within(bar).getByRole('button', { name: 'Use theirs' })).toHaveFocus()
        expect(screen.getByRole('textbox', { name: 'Title' })).toBe(input)
        expect(callsOf('UpdateIssue')).toEqual([])
      })

      it('lets the peek take the mouse, so its text can be selected, without saving', async () => {
        const { refetch } = await open()
        const input = await edit()
        await refetch({ title: 'Their title' })
        const bar = await barOf(/^Title changed/)
        await userEvent.click(within(bar).getByRole('button', { name: 'Show' }))
        const peek = within(bar.parentElement as HTMLElement).getByText('Their title')
        // The bar row keeps focus in the field; the peek does not.
        expect(fireEvent.mouseDown(bar)).toBe(false)
        expect(fireEvent.mouseDown(peek)).toBe(true)
        expect(peek).toHaveAttribute('tabindex', '-1')
        await userEvent.click(peek)
        expect(peek).toHaveFocus()
        expect(screen.getByRole('textbox', { name: 'Title' })).toBe(input)
        expect(callsOf('UpdateIssue')).toEqual([])
      })

      it('lets the draft follow the new value when nothing was typed', async () => {
        const { refetch } = await open()
        await userEvent.click(await screen.findByRole('button', { name: 'Old title' }))
        await refetch({ title: 'Their title' })
        await waitFor(() => expect(screen.getByRole('textbox', { name: 'Title' })).toHaveValue('Their title'))
        noBar()
      })
    })

    describe('own comment', () => {
      const edit = async () => {
        const activity = await screen.findByRole('region', { name: 'Activity' })
        const mine = (await within(activity).findByText('Typo here')).closest('li') as HTMLElement
        await userEvent.click(within(mine).getByRole('button', { name: 'Edit comment' }))
        const box = within(mine).getByRole('textbox', { name: 'Edit comment' })
        await userEvent.type(box, ' mine')
        return { mine, box }
      }

      it('shows the bar, keeps the draft and replaces it with theirs', async () => {
        const { refetch } = await open()
        const { mine, box } = await edit()
        foreign()
        await refetch({ body: 'Fixed elsewhere' })
        const bar = await barOf(/^Comment changed/, mine)
        expect(bar).toHaveTextContent('Comment changed by Oleksandr via MCP')
        expect(box).toHaveValue('Typo here mine')
        await userEvent.click(within(bar).getByRole('button', { name: 'Show' }))
        expect(within(bar.parentElement as HTMLElement).getByText('Fixed elsewhere')).toBeInTheDocument()
        await userEvent.click(within(bar).getByRole('button', { name: 'Use theirs' }))
        expect(box).toHaveValue('Fixed elsewhere')
        noBar(mine)
      })

      it('lets the draft follow the new value when nothing was typed', async () => {
        const { refetch } = await open()
        const activity = await screen.findByRole('region', { name: 'Activity' })
        const mine = (await within(activity).findByText('Typo here')).closest('li') as HTMLElement
        await userEvent.click(within(mine).getByRole('button', { name: 'Edit comment' }))
        await refetch({ body: 'Fixed elsewhere' })
        await waitFor(() => expect(within(mine).getByRole('textbox', { name: 'Edit comment' })).toHaveValue('Fixed elsewhere'))
        noBar(mine)
      })
    })
  })

  it('keeps an open description draft when a background refetch fails', async () => {
    let fail = false
    serve(
      withIssue(pageIssue(1, { description: 'First' }), {
        IssuePage: () => {
          if (fail) throw new GraphQLRequestError('NETWORK_ERROR', 'offline')
          return { issue: pageIssue(1, { description: 'First' }) }
        },
      }),
    )
    const view = renderAt('/issue/YLK-1')
    await userEvent.click(await screen.findByRole('button', { name: 'Edit' }))
    const area = screen.getByRole('textbox', { name: 'Description' })
    await userEvent.type(area, ' mine')
    fail = true
    await refetchAndSettle(view.client, { queryKey: ['issue'] })
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(screen.getByRole('textbox', { name: 'Description' })).toBe(area)
    expect(area).toHaveValue('First mine')
  })

  it('redirects a former identifier', async () => {
    serve(withIssue(pageIssue(4, { identifier: 'WEB-4' })))
    renderAt('/issue/YLK-1')
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/issue\/WEB-4$/))
  })

  it('shows issue not found', async () => {
    serve({
      ...withIssue(pageIssue(1)),
      IssuePage: () => {
        throw new GraphQLRequestError('NOT_FOUND', 'Issue not found')
      },
    })
    renderAt('/issue/YLK-99')
    expect(await screen.findByText('Issue not found')).toBeInTheDocument()
  })

  it('renders markdown without raw HTML or javascript links', () => {
    const { container } = render(
      <Markdown source={'Hi <img src=x onerror="alert(1)"> <script>alert(2)</script>\n\n[x](javascript:alert(1)) [ok](https://example.com)\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n- [x] done'} />,
    )
    expect(container.querySelector('img')).toBeNull()
    expect(container.querySelector('script')).toBeNull()
    for (const a of container.querySelectorAll('a')) {
      expect(a.getAttribute('href') ?? '').not.toMatch(/^javascript:/i)
    }
    const ok = screen.getByRole('link', { name: 'ok' })
    expect(ok).toHaveAttribute('target', '_blank')
    expect(ok).toHaveAttribute('rel', 'noopener noreferrer')
    expect(container.querySelector('table')).not.toBeNull()
    expect(container.querySelector('input[type="checkbox"]')).not.toBeNull()
  })

  it('edits the title inline', async () => {
    serve(withIssue(pageIssue(1, { title: 'Old title' }), { UpdateIssue: (v: Vars) => ({ updateIssue: { ...pageIssue(1), title: (v?.input as { title?: string } | undefined)?.title } }) }))
    renderAt('/issue/YLK-1')
    await userEvent.click(await screen.findByRole('button', { name: 'Old title' }))
    const input = screen.getByRole('textbox', { name: 'Title' })
    await userEvent.clear(input)
    await userEvent.type(input, 'New title{Enter}')
    await waitFor(() => expect(callsOf('UpdateIssue')).toEqual([{ id: 'i1', input: { title: 'New title' } }]))
  })

  it('asks before discarding description edits', async () => {
    serve(withIssue(pageIssue(1, { description: 'First' })))
    renderAt('/issue/YLK-1')
    await screen.findByText('First')
    fireEvent.keyDown(document.body, { key: 'e', code: 'KeyE' })
    const area = await screen.findByRole('textbox', { name: 'Description' })
    await userEvent.type(area, ' more')
    fireEvent.keyDown(area, { key: 'Escape' })
    const dialog = await screen.findByRole('dialog', { name: 'Discard changes?' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Keep editing' }))
    expect(screen.getByRole('textbox', { name: 'Description' })).toHaveValue('First more')
    // Leaving the page asks too.
    await userEvent.click(within(screen.getByRole('navigation', { name: 'Breadcrumb' })).getByRole('link', { name: 'YLK' }))
    const again = await screen.findByRole('dialog', { name: 'Discard changes?' })
    expect(screen.getByTestId('where')).toHaveTextContent('/issue/YLK-1')
    await userEvent.click(within(again).getByRole('button', { name: 'Discard' }))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/p\/YLK$/))
  })

  it('opens the description editor with the caret at the end', async () => {
    serve(withIssue(pageIssue(1, { description: 'First' })))
    renderAt('/issue/YLK-1')
    await userEvent.click(await screen.findByRole('button', { name: 'Edit' }))
    const area = screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'Description' })
    expect(area.selectionStart).toBe('First'.length)
    expect(area.selectionEnd).toBe('First'.length)
  })

  it('saves the description with Cmd+Enter', async () => {
    serve(withIssue(pageIssue(1, { description: 'First' }), { UpdateIssue: () => ({ updateIssue: pageIssue(1) }) }))
    renderAt('/issue/YLK-1')
    await userEvent.click(await screen.findByRole('button', { name: 'Edit' }))
    const area = screen.getByRole('textbox', { name: 'Description' })
    await userEvent.type(area, '!')
    fireEvent.keyDown(area, { key: 'Enter', metaKey: true })
    await waitFor(() => expect(callsOf('UpdateIssue')).toEqual([{ id: 'i1', input: { description: 'First!' } }]))
  })

  it('changes state optimistically and rolls back on error', async () => {
    const answer = deferred<never>()
    serve(withIssue(pageIssue(1), { UpdateIssue: () => answer.promise }))
    renderAt('/issue/YLK-1')
    const props = await screen.findByRole('complementary', { name: 'Properties' })
    await userEvent.click(within(props).getByRole('button', { name: /Todo/ }))
    await userEvent.click(screen.getByRole('option', { name: 'Done' }))
    expect(within(props).getByRole('button', { name: /Done/ })).toBeInTheDocument()
    expect(callsOf('UpdateIssue')[0]).toEqual({ id: 'i1', input: { stateId: 's-done' } })
    answer.reject(new GraphQLRequestError('INVALID_INPUT', 'archived', { field: 'stateId', reason: 'archived' }))
    expect(await within(props).findByRole('button', { name: /Todo/ })).toBeInTheDocument()
    expect(await screen.findByRole('alert')).toHaveTextContent('The project is archived')
  })

  it('opens the state page of the palette with S', async () => {
    serve(withIssue(pageIssue(1)))
    renderAt('/issue/YLK-1')
    await screen.findByRole('complementary', { name: 'Properties' })
    fireEvent.keyDown(document.body, { key: 's', code: 'KeyS' })
    expect(await screen.findByPlaceholderText('Change state')).toHaveFocus()
  })

  it('saves the due date once, when the field is left', async () => {
    serve(withIssue(pageIssue(1), { UpdateIssue: () => ({ updateIssue: pageIssue(1) }) }))
    renderAt('/issue/YLK-1')
    const props = await screen.findByRole('complementary', { name: 'Properties' })
    const due = within(props).getByLabelText('Due date')
    due.focus()
    // Typing a year fires an input event per digit.
    for (const v of ['0002-11-04', '0020-11-04', '0202-11-04', '2026-11-04']) fireEvent.change(due, { target: { value: v } })
    expect(callsOf('UpdateIssue')).toEqual([])
    fireEvent.blur(due)
    await waitFor(() => expect(callsOf('UpdateIssue')).toEqual([{ id: 'i1', input: { dueDate: '2026-11-04' } }]))
  })

  it('moves the issue after confirmation', async () => {
    serve(
      withIssue(pageIssue(1, { children: { totalCount: 2 } }), {
        IssueMoveImpact: () => ({ issueMoveImpact: { unassigned: [], followersLosingAccess: 0 } }),
        MoveIssue: (v: Vars) => {
          expect(v).toEqual({ id: 'i1', projectId: 'p2' })
          return { moveIssue: { id: 'i1', identifier: 'WEB-5' } }
        },
      }),
    )
    renderAt('/issue/YLK-1')
    const props = await screen.findByRole('complementary', { name: 'Properties' })
    await userEvent.click(within(props).getByRole('button', { name: 'Move' }))
    const dialog = await screen.findByRole('dialog', { name: 'Move to project' })
    await userEvent.click(await within(dialog).findByRole('option', { name: /Website/ }))
    expect(within(dialog).getByText('YLK-1 and its sub-issues will get new identifiers in WEB.')).toBeInTheDocument()
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Move' })).toBeEnabled())
    // Nothing is lost: no warning.
    expect(within(dialog).queryByText(/will be unassigned|will lose access/)).toBeNull()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Move' }))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/issue\/WEB-5$/))
  })

  describe('move into a private project', () => {
    const pick = async () => {
      renderAt('/issue/YLK-1')
      const props = await screen.findByRole('complementary', { name: 'Properties' })
      await userEvent.click(within(props).getByRole('button', { name: 'Move' }))
      const dialog = await screen.findByRole('dialog', { name: 'Move to project' })
      await userEvent.click(await within(dialog).findByRole('option', { name: /Website/ }))
      return dialog
    }

    it('warns who will be unassigned and how many followers lose access', async () => {
      serve(withIssue(pageIssue(1), {
        IssueMoveImpact: (v: Vars) => {
          expect(v).toEqual({ issueId: 'i1', projectId: 'p2' })
          return { issueMoveImpact: { unassigned: [{ id: 'u2', name: 'Andrii' }, { id: 'u3', name: 'Bohdan' }], followersLosingAccess: 2 } }
        },
      }))
      const dialog = await pick()
      expect(await within(dialog).findByText('Andrii and Bohdan will be unassigned')).toBeInTheDocument()
      expect(within(dialog).getByText('2 followers will lose access')).toBeInTheDocument()
    })

    it('uses the singular for one person and one follower', async () => {
      serve(withIssue(pageIssue(1), {
        IssueMoveImpact: () => ({ issueMoveImpact: { unassigned: [{ id: 'u2', name: 'Andrii' }], followersLosingAccess: 1 } }),
      }))
      const dialog = await pick()
      expect(await within(dialog).findByText('Andrii will be unassigned')).toBeInTheDocument()
      expect(within(dialog).getByText('1 follower will lose access')).toBeInTheDocument()
    })

    it('shows only the followers line when nobody is unassigned', async () => {
      serve(withIssue(pageIssue(1), {
        IssueMoveImpact: () => ({ issueMoveImpact: { unassigned: [], followersLosingAccess: 3 } }),
      }))
      const dialog = await pick()
      expect(await within(dialog).findByText('3 followers will lose access')).toBeInTheDocument()
      expect(within(dialog).queryByText(/will be unassigned/)).toBeNull()
    })

    it('shows the error the move would get for a target it cannot use', async () => {
      serve(withIssue(pageIssue(1), {
        IssueMoveImpact: () => {
          throw new GraphQLRequestError('NOT_FOUND', 'Project not found')
        },
      }))
      const dialog = await pick()
      expect(await within(dialog).findByRole('alert')).toHaveTextContent('Not found.')
    })
  })

  it('deletes after confirmation and goes back to the project', async () => {
    serve(withIssue(pageIssue(1), { DeleteIssue: () => ({ deleteIssue: true }), IssueGroup: () => ({ issues: { totalCount: 0, nodes: [], pageInfo: { hasNextPage: false, endCursor: null } } }) }))
    renderAt('/issue/YLK-1')
    await userEvent.click(await screen.findByRole('button', { name: 'More actions' }))
    await userEvent.click(screen.getByRole('menuitem', { name: 'Delete' }))
    const dialog = await screen.findByRole('dialog', { name: 'Delete issue' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/p\/YLK$/))
    expect(await screen.findByText('Issue deleted')).toBeInTheDocument()
  })

  it('sends one deletion for two confirmations in the same tick, and allows a retry after a failure', async () => {
    const first = deferred<{ deleteIssue: boolean }>()
    let calls = 0
    serve(
      withIssue(pageIssue(1), {
        DeleteIssue: () => (++calls === 1 ? first.promise : { deleteIssue: true }),
        IssueGroup: () => ({ issues: { totalCount: 0, nodes: [], pageInfo: { hasNextPage: false, endCursor: null } } }),
      }),
    )
    renderAt('/issue/YLK-1')
    await userEvent.click(await screen.findByRole('button', { name: 'More actions' }))
    await userEvent.click(screen.getByRole('menuitem', { name: 'Delete' }))
    const dialog = await screen.findByRole('dialog', { name: 'Delete issue' })
    const confirm = within(dialog).getByRole('button', { name: 'Delete' })
    fireEvent.click(confirm)
    fireEvent.click(confirm)
    await waitFor(() => expect(callsOf('DeleteIssue')).toHaveLength(1))

    // The guard is released when the deletion settles: a retry goes out.
    first.reject(new GraphQLRequestError('INTERNAL_ERROR', 'boom'))
    expect(await screen.findByRole('alert')).toBeInTheDocument()
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Delete' })).toBeEnabled())
    await userEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/p\/YLK$/))
    expect(callsOf('DeleteIssue')).toHaveLength(2)
  })

  it('is read-only in an archived project', async () => {
    const archived = pageIssue(1, { description: 'Text', project: { id: 'p1', key: 'YLK', name: 'Yalkos', archivedAt: '2026-10-30T10:00:00Z', states } })
    serve(withIssue(archived))
    renderAt('/issue/YLK-1')
    expect(await screen.findByText('This project is archived')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Edit' })).not.toBeInTheDocument()
    const props = screen.getByRole('complementary', { name: 'Properties' })
    expect(within(props).queryByRole('button', { name: /Todo/ })).not.toBeInTheDocument()
    expect(within(props).getByLabelText('Due date')).toBeDisabled()
    expect(screen.queryByRole('button', { name: 'Issue 1' })).not.toBeInTheDocument()
  })

  it('shows sub-issue progress and adds a sub-issue', async () => {
    const kids = [1, 2, 3].map((k) => ({ ...pageIssue(10 + k), parent: { id: 'i1', identifier: 'YLK-1' } }))
    serve(
      withIssue(pageIssue(1, { subIssueProgress: { completed: 2, total: 3 } }), {
        IssueChildren: () => ({ issue: { id: 'i1', children: { nodes: kids } } }),
      }),
    )
    renderAt('/issue/YLK-1')
    const section = await screen.findByRole('region', { name: 'Sub-issues' })
    expect(within(section).getByText('2/3')).toBeInTheDocument()
    expect(await within(section).findByText('Issue 12')).toBeInTheDocument()
    await userEvent.click(within(section).getByRole('button', { name: 'Add sub-issue' }))
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    expect(within(dialog).getByText('Sub-issue of YLK-1')).toBeInTheDocument()
  })

  it('loads older activity', async () => {
    const entry = (id: string, title: string) => ({
      __typename: 'HistoryEntry', id, action: 'update', actor: { id: 'u1', name: 'Olga' }, createdAt: '2026-10-30T14:02:00Z',
      changes: [{ field: 'title', from: '"x"', to: JSON.stringify(title) }], names: [],
    })
    serve(
      withIssue(pageIssue(1), {
        IssueTimeline: (v: Vars) =>
          v?.before === 'c0'
            ? { issue: { id: 'i1', timeline: { nodes: [entry('h1', 'Older')], pageInfo: { hasPreviousPage: false, startCursor: 'c-1' } } } }
            : { issue: { id: 'i1', timeline: { nodes: [entry('h2', 'Newer')], pageInfo: { hasPreviousPage: true, startCursor: 'c0' } } } },
      }),
    )
    renderAt('/issue/YLK-1')
    const activity = await screen.findByRole('region', { name: 'Activity' })
    expect(await within(activity).findByText('Olga renamed the issue to "Newer"')).toBeInTheDocument()
    await userEvent.click(within(activity).getByRole('button', { name: 'Show older' }))
    const older = await within(activity).findByText('Olga renamed the issue to "Older"')
    const items = within(activity).getAllByRole('listitem').map((li) => li.textContent)
    expect(items[0]).toContain('Older')
    expect(items[1]).toContain('Newer')
    expect(older).toBeInTheDocument()
  })

  describe('upload size limit', () => {
    const sizeMb = (name: string, mb: number) => {
      const f = new File(['x'], name, { type: 'text/plain' })
      Object.defineProperty(f, 'size', { value: mb * 1024 * 1024 })
      return f
    }
    const stored = (name: string) => ({ id: `id-${name}`, url: `/api/attachments/id-${name}/${name}`, name, size: 1, contentType: 'text/plain', inline: false })

    async function openWithLimit() {
      const fetchMock = vi.fn(async (_url: string, init: RequestInit) => {
        const name = ((init.body as FormData).get('file') as File).name
        return { ok: true, status: 200, json: async () => stored(name) }
      })
      vi.stubGlobal('fetch', fetchMock)
      serve(
        withIssue(pageIssue(1), {
          Limits: () => ({ limits: { maxUploadMb: 25 } }),
          IssueChildren: () => ({ issue: { id: 'i1', children: { nodes: [] } } }),
          IssueTimeline: () => timeline([]),
          IssueAttachments: () => ({ issue: { id: 'i1', attachments: [] } }),
        }),
      )
      const view = renderAt('/issue/YLK-1')
      const files = await screen.findByRole('region', { name: 'Attachments' })
      await waitFor(() => expect(view.client.getQueryData(['limits'])).toBeDefined())
      return { fetchMock, files }
    }

    const attachInput = (files: HTMLElement) => files.querySelector('input[type=file]') as HTMLInputElement
    const uploadedNames = (fetchMock: ReturnType<typeof vi.fn>) => fetchMock.mock.calls.map(([, init]) => ((init as RequestInit).body as FormData).get('file')).map((f) => (f as File).name)

    it('skips an oversized file chosen with Attach file and shows the limit', async () => {
      const { fetchMock, files } = await openWithLimit()
      fireEvent.change(attachInput(files), { target: { files: [sizeMb('huge.bin', 26)] } })
      expect(await screen.findByRole('alert')).toHaveTextContent('File is larger than 25 MB')
      expect(fetchMock).not.toHaveBeenCalled()
    })

    it('uploads a large file chosen with Attach file before the size limit has loaded', async () => {
      const fetchMock = vi.fn(async (_url: string, init: RequestInit) => {
        const name = ((init.body as FormData).get('file') as File).name
        return { ok: true, status: 200, json: async () => stored(name) }
      })
      vi.stubGlobal('fetch', fetchMock)
      serve(
        withIssue(pageIssue(1), {
          Limits: () => new Promise(() => {}),
          IssueChildren: () => ({ issue: { id: 'i1', children: { nodes: [] } } }),
          IssueTimeline: () => timeline([]),
          IssueAttachments: () => ({ issue: { id: 'i1', attachments: [] } }),
        }),
      )
      const view = renderAt('/issue/YLK-1')
      const files = await screen.findByRole('region', { name: 'Attachments' })
      await waitFor(() => expect(callsOf('Limits')).toHaveLength(1))
      expect(view.client.getQueryData(['limits'])).toBeUndefined()
      fireEvent.change(attachInput(files), { target: { files: [sizeMb('huge.bin', 99)] } })
      await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1))
      expect(uploadedNames(fetchMock)).toEqual(['huge.bin'])
      expect(screen.queryByText(/larger than/)).toBeNull()
    })

    it('skips an oversized file dropped on the page and shows the limit', async () => {
      const { fetchMock, files } = await openWithLimit()
      const page = files.closest('[data-drop-zone]') as HTMLElement
      const dataTransfer = { files: [sizeMb('huge.bin', 26)], types: ['Files'] }
      fireEvent.dragOver(page, { dataTransfer })
      fireEvent.drop(page, { dataTransfer })
      expect(await screen.findByRole('alert')).toHaveTextContent('File is larger than 25 MB')
      expect(fetchMock).not.toHaveBeenCalled()
    })

    it('uploads the small files of a mixed batch and shows the limit once', async () => {
      const { fetchMock, files } = await openWithLimit()
      fireEvent.change(attachInput(files), { target: { files: [sizeMb('big1.bin', 30), sizeMb('small.txt', 1), sizeMb('big2.bin', 40)] } })
      await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1))
      expect(uploadedNames(fetchMock)).toEqual(['small.txt'])
      expect(await screen.findAllByText('File is larger than 25 MB')).toHaveLength(1)
    })
  })
})
