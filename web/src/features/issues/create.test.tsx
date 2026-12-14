import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { GraphQLRequestError } from '../../api/client'
import { conn, issueRow, labelsData, owner, signedInAs } from '../../test/fixtures'
import { renderAt } from '../../test/render'
import { callsOf, mocked, serve } from '../../test/serve'
import { uploadFile } from '../markdown/upload'

vi.mock('../../api/client', async (orig) => {
  const actual = await orig<typeof import('../../api/client')>()
  return { ...actual, request: vi.fn() }
})
vi.mock('../markdown/upload', async (orig) => {
  const actual = await orig<typeof import('../markdown/upload')>()
  return { ...actual, uploadFile: vi.fn() }
})

beforeEach(() => {
  mocked.mockReset()
})

let created = 2
function handlers(extra = {}) {
  created = 2
  return {
    ...signedInAs(owner),
    Labels: () => labelsData(),
    Limits: () => ({ limits: { maxUploadMb: 25 } }),
    IssueGroup: (v: Record<string, unknown> | undefined) =>
      conn((v?.filter as { state?: { eq?: string } })?.state?.eq === 's-todo' ? [issueRow(1)] : []),
    CreateLabel: (v: Record<string, unknown> | undefined) => {
      const input = v?.input as { name: string; color: string }
      return { createLabel: { id: 'new-label', name: input.name, color: input.color, description: '', isGroup: false, exclusive: false, position: 9000, parent: null, children: [] } }
    },
    CreateIssue: () => {
      created++
      return { createIssue: { id: `i${created}`, identifier: `YLK-${created}`, project: { id: 'p1' } } }
    },
    ...extra,
  }
}

const openDialogs = () => document.querySelectorAll('dialog[open]').length
const pressC = () => fireEvent.keyDown(document.body, { key: 'c', code: 'KeyC' })

async function openCreate() {
  renderAt('/p/YLK')
  await screen.findByText('Issue 1')
  pressC()
  return screen.findByRole('dialog', { name: 'New issue' })
}

/** Opens the Labels picker and picks the named options; the picker stays open. */
async function pickLabels(dialog: HTMLElement, ...names: string[]) {
  await userEvent.click(await within(dialog).findByRole('button', { name: 'Labels' }))
  for (const name of names) await userEvent.click(await screen.findByRole('option', { name: new RegExp(name) }))
  await userEvent.keyboard('{Escape}')
}

const chipNames = (dialog: HTMLElement) => within(dialog).queryAllByTestId('label-chip').map((c) => c.textContent)

describe('create issue dialog', () => {
  it('opens with C and creates in the current project', async () => {
    serve(handlers())
    renderAt('/p/YLK')
    await screen.findByText('Issue 1')
    pressC()
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    await userEvent.type(within(dialog).getByLabelText('Title'), 'Fix login')
    fireEvent.keyDown(within(dialog).getByLabelText('Title'), { key: 'Enter', ctrlKey: true })
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
    expect(callsOf('CreateIssue')[0].input).toMatchObject({ projectId: 'p1', title: 'Fix login' })
    expect(await screen.findByText('YLK-3 created')).toBeInTheDocument()
    await waitFor(() => expect(openDialogs()).toBe(0))
  })

  it('typing c in the create dialog does not reopen it', async () => {
    serve(handlers())
    renderAt('/p/YLK')
    await screen.findByText('Issue 1')
    pressC()
    const title = await screen.findByLabelText('Title')
    await userEvent.type(title, 'abc')
    expect(title).toHaveValue('abc')
    expect(openDialogs()).toBe(1)
  })

  it('prefills the parent and state from the page', async () => {
    serve(handlers())
    renderAt('/p/YLK')
    await screen.findByText('Issue 1')
    await userEvent.click(screen.getByRole('button', { name: 'Create issue in Todo' }))
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    expect(within(dialog).getByRole('button', { name: 'State' })).toHaveTextContent('Todo')
    await userEvent.type(within(dialog).getByLabelText('Title'), 'In todo')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')[0]?.input).toMatchObject({ stateId: 's-todo' }))
  })

  it('create more keeps properties and clears the title', async () => {
    serve(handlers())
    renderAt('/p/YLK')
    await screen.findByText('Issue 1')
    pressC()
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Priority' }))
    await userEvent.click(screen.getByRole('option', { name: 'High' }))
    await pickLabels(dialog, 'Performance')
    await userEvent.click(within(dialog).getByLabelText('Create more'))
    await userEvent.type(within(dialog).getByLabelText('Title'), 'First')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
    await waitFor(() => expect(within(dialog).getByLabelText('Title')).toHaveValue(''))
    expect(within(dialog).getByLabelText('Title')).toHaveFocus()
    await userEvent.type(within(dialog).getByLabelText('Title'), 'Second')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(2))
    expect(callsOf('CreateIssue')[1].input).toMatchObject({ title: 'Second', priority: 2, projectId: 'p1', labelIds: ['task', 'perf'] })
    expect(chipNames(dialog)).toEqual(['Performance'])
    expect(openDialogs()).toBe(1)
  })

  it('creates with chosen labels and the type', async () => {
    serve(handlers())
    const dialog = await openCreate()
    await pickLabels(dialog, 'Performance', 'Security')
    expect(chipNames(dialog)).toEqual(['Performance', 'Security'])
    await userEvent.type(within(dialog).getByLabelText('Title'), 'Labelled')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
    expect(callsOf('CreateIssue')[0].input).toMatchObject({ labelIds: ['task', 'perf', 'security'] })
  })

  it('an exclusive group keeps one label', async () => {
    serve(handlers())
    const dialog = await openCreate()
    await pickLabels(dialog, 'Frontend')
    await pickLabels(dialog, 'Backend')
    expect(chipNames(dialog)).toEqual(['Backend'])
    await userEvent.type(within(dialog).getByLabelText('Title'), 'One area')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
    expect(callsOf('CreateIssue')[0].input.labelIds).toEqual(['task', 'backend'])
  })

  it('creates a label from the picker and adds it', async () => {
    serve(handlers())
    const dialog = await openCreate()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Labels' }))
    await userEvent.type(await screen.findByRole('combobox'), 'newone')
    await userEvent.click(await screen.findByRole('option', { name: 'Create label "newone"' }))
    await waitFor(() => expect(callsOf('CreateLabel')).toHaveLength(1))
    expect(callsOf('CreateLabel')[0].input).toMatchObject({ name: 'newone' })
    await waitFor(() => expect(chipNames(dialog)).toEqual(['newone']))
    await userEvent.keyboard('{Escape}')
    await userEvent.type(within(dialog).getByLabelText('Title'), 'With new label')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
    expect(callsOf('CreateIssue')[0].input.labelIds).toEqual(['task', 'new-label'])
  })

  it('shows an error and adds no chip when creating a label fails', async () => {
    serve(
      handlers({
        CreateLabel: () => {
          throw new GraphQLRequestError('INVALID_INPUT', 'label name is taken', { field: 'name', reason: 'taken' })
        },
      }),
    )
    const dialog = await openCreate()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Labels' }))
    await userEvent.type(await screen.findByRole('combobox'), 'newone')
    await userEvent.click(await screen.findByRole('option', { name: 'Create label "newone"' }))
    await waitFor(() => expect(callsOf('CreateLabel')).toHaveLength(1))
    expect(await screen.findByText('Already taken')).toBeInTheDocument()
    expect(chipNames(dialog)).toEqual([])
    await userEvent.keyboard('{Escape}')
    await userEvent.type(within(dialog).getByLabelText('Title'), 'No label')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
    expect(callsOf('CreateIssue')[0].input.labelIds).toEqual(['task'])
  })

  it('removes a chosen label with its chip button', async () => {
    serve(handlers())
    const dialog = await openCreate()
    await pickLabels(dialog, 'Performance', 'Security')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Remove label Performance' }))
    expect(chipNames(dialog)).toEqual(['Security'])
    await userEvent.type(within(dialog).getByLabelText('Title'), 'Fewer')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
    expect(callsOf('CreateIssue')[0].input.labelIds).toEqual(['task', 'security'])
  })

  it('shows a server field error under the field', async () => {
    serve(
      handlers({
        CreateIssue: () => {
          throw new GraphQLRequestError('INVALID_INPUT', 'title must be at most 255 characters', { field: 'title', reason: 'too_long', params: { max: 255 } })
        },
      }),
    )
    renderAt('/p/YLK')
    await screen.findByText('Issue 1')
    pressC()
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    const title = within(dialog).getByLabelText('Title')
    await userEvent.type(title, 'x')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    const err = await within(dialog).findByText('Must be at most 255 characters')
    expect(title).toHaveAttribute('aria-describedby', err.id)
    expect(title).toHaveAttribute('aria-invalid', 'true')
  })

  it('opens from the sidebar with the last used project on My issues', async () => {
    localStorage.setItem('yalkos.lastProject', 'p1')
    serve(handlers())
    renderAt('/my-issues')
    await userEvent.click(await screen.findByRole('button', { name: /New issue/ }))
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    expect(await within(dialog).findByRole('button', { name: 'Project' })).toHaveTextContent('YLK')
  })

  it('sends uploads pasted into the description as attachmentIds', async () => {
    vi.mocked(uploadFile).mockResolvedValue({ id: 'a1', url: '/api/attachments/a1/shot.png', name: 'shot.png', size: 3, contentType: 'image/png', inline: true })
    serve(handlers())
    renderAt('/p/YLK')
    await screen.findByText('Issue 1')
    pressC()
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    await userEvent.type(within(dialog).getByLabelText('Title'), 'With screenshot')
    const desc = within(dialog).getByRole('textbox', { name: 'Description' })
    fireEvent.paste(desc, { clipboardData: { files: [new File(['abc'], 'shot.png', { type: 'image/png' })], types: ['Files'], getData: () => '' } })
    await waitFor(() => expect(desc).toHaveValue('![shot.png](/api/attachments/a1/shot.png)'))
    expect(vi.mocked(uploadFile)).toHaveBeenCalledWith(expect.any(File), undefined)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }))
    await waitFor(() => expect(callsOf('CreateIssue')).toHaveLength(1))
    expect(callsOf('CreateIssue')[0].input).toMatchObject({ description: '![shot.png](/api/attachments/a1/shot.png)', attachmentIds: ['a1'] })
  })

  it('waits for uploads before creating', async () => {
    let finish!: (r: Awaited<ReturnType<typeof uploadFile>>) => void
    vi.mocked(uploadFile).mockReturnValue(new Promise((r) => { finish = r }))
    serve(handlers())
    renderAt('/p/YLK')
    await screen.findByText('Issue 1')
    pressC()
    const dialog = await screen.findByRole('dialog', { name: 'New issue' })
    await userEvent.type(within(dialog).getByLabelText('Title'), 'Busy')
    const desc = within(dialog).getByRole('textbox', { name: 'Description' })
    fireEvent.paste(desc, { clipboardData: { files: [new File(['x'], 'a.png', { type: 'image/png' })], types: ['Files'], getData: () => '' } })
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Create issue' })).toBeDisabled())
    fireEvent.keyDown(desc, { key: 'Enter', ctrlKey: true })
    expect(callsOf('CreateIssue')).toHaveLength(0)
    finish({ id: 'a1', url: '/api/attachments/a1/a.png', name: 'a.png', size: 1, contentType: 'image/png', inline: true })
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Create issue' })).toBeEnabled())
  })
})
