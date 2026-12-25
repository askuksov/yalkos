import { cleanup, createEvent, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { i18n } from '../../i18n'
import { comment, event, labelsData, member, milestone, owner, pageIssue, project, signedInAs, timeline } from '../../test/fixtures'
import { renderAt } from '../../test/render'
import { callsOf, mocked, serve } from '../../test/serve'
import { uploadFile } from '../markdown/upload'
import { describe as describeEntry, type DescribeContext } from './history'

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
  vi.mocked(uploadFile).mockReset()
})

type Vars = Record<string, unknown> | undefined

const shot = {
  id: 'a1', name: 'shot.png', size: 2048, contentType: 'image/png', url: '/api/attachments/a1/shot.png', inline: true, usedInText: false,
  createdAt: '2026-10-30T12:10:00Z', uploader: { id: owner.id, name: owner.name },
}

function handlers(extra = {}, issue = pageIssue(1)) {
  return {
    ...signedInAs(owner),
    Labels: () => labelsData(),
    Limits: () => ({ limits: { maxUploadMb: 25 } }),
    Milestones: () => ({ project: { id: 'p1', milestones: [milestone(1, { name: 'Bank APIs' })] } }),
    IssuePage: () => ({ issue }),
    IssueChildren: () => ({ issue: { id: 'i1', children: { nodes: [] } } }),
    IssueTimeline: () => timeline([]),
    IssueAttachments: () => ({ issue: { id: 'i1', attachments: [] } }),
    ...extra,
  }
}

async function openIssue() {
  renderAt('/issue/YLK-1')
  return screen.findByRole('region', { name: 'Activity' })
}

describe('issue timeline', () => {
  it('renders comments and changes in time order', async () => {
    serve(handlers({
      IssueTimeline: () =>
        timeline([
          event('h1', [['title', null, 'Issue 1']], { action: 'create', at: '2026-10-30T12:00:00Z' }),
          comment('c1', 'First **comment**', { at: '2026-10-30T12:05:00Z', author: member }),
          event('h2', [['priority', 0, 2]], { at: '2026-10-30T12:07:00Z' }),
        ]),
    }))
    const activity = await openIssue()
    const items = await within(activity).findAllByRole('listitem')
    expect(items.map((li) => li.textContent)).toEqual([
      expect.stringContaining('Olga created the issue'),
      expect.stringContaining('First comment'),
      expect.stringContaining('Olga set priority to High'),
    ])
    expect(within(items[1]).getByText('Andrii')).toBeInTheDocument()
    expect(within(items[1]).getByText('comment').tagName).toBe('STRONG')
  })

  it('names a project the viewer cannot see "Private project"', async () => {
    const moved = {
      ...event('h1', []),
      changes: [
        { field: 'projectId', from: null, to: '"p1"', fromHidden: true, toHidden: false },
        { field: 'number', from: null, to: '1', fromHidden: true, toHidden: false },
      ],
      names: [{ id: null, name: null, type: false, hidden: true }],
    }
    serve(handlers({ IssueTimeline: () => timeline([moved]) }))
    const activity = await openIssue()
    expect(await within(activity).findByText('Olga moved the issue from Private project to YLK')).toBeInTheDocument()
  })

  describe('in a private project', () => {
    const admin = { id: 'u3', name: 'Bohdan', email: 'b@example.com', role: 'ADMIN' }
    const dana = { id: 'u4', name: 'Dana', email: 'd@example.com', role: 'MEMBER' }
    // Option labels without the avatar initials.
    const names = (list: HTMLElement) => within(list).getAllByRole('option').map((o) => o.querySelector('span:last-of-type')?.textContent)
    // Andrii (u2) is a workspace member outside the project; Bohdan is an Admin outside it.
    const privateHandlers = (visibility = 'PRIVATE') => {
      const base = signedInAs(owner, [project({ visibility, members: [{ id: owner.id, name: owner.name }, { id: dana.id, name: dana.name }] })])
      return handlers({ ...base, Members: () => ({ members: [owner, member, admin, dana].map((u) => ({ ...u, disabled: false })) }) })
    }

    it('offers as assignee only users who can see the project', async () => {
      serve(privateHandlers())
      renderAt('/issue/YLK-1')
      const props = await screen.findByRole('complementary', { name: 'Properties' })
      await userEvent.click(within(props).getByRole('button', { name: 'No assignee' }))
      const list = await screen.findByRole('listbox')
      await waitFor(() => expect(within(list).queryByRole('option', { name: 'Andrii' })).toBeNull())
      expect(names(list)).toEqual(['Me', 'Bohdan', 'Dana', 'No assignee'])
    })

    it('offers for mentions only users who can see the project', async () => {
      serve(privateHandlers())
      const activity = await openIssue()
      const box = within(activity).getByRole('textbox', { name: 'Comment' })
      await userEvent.type(box, '@')
      const list = await screen.findByRole('listbox')
      await waitFor(() => expect(within(list).queryByRole('option', { name: 'Andrii' })).toBeNull())
      expect(names(list)).toEqual(['Bohdan', 'Dana', 'Olga'])
    })

    it('control: a workspace project offers every user', async () => {
      serve(privateHandlers('WORKSPACE'))
      renderAt('/issue/YLK-1')
      const props = await screen.findByRole('complementary', { name: 'Properties' })
      await userEvent.click(within(props).getByRole('button', { name: 'No assignee' }))
      const list = await screen.findByRole('listbox')
      await waitFor(() => expect(names(list)).toEqual(['Me', 'Andrii', 'Bohdan', 'Dana', 'No assignee']))
    })
  })

  it('posts a comment with Cmd+Enter and clears the draft', async () => {
    serve(handlers({ CreateComment: (v: Vars) => ({ createComment: { id: 'c9', body: v?.body } }) }))
    const activity = await openIssue()
    const box = within(activity).getByRole('textbox', { name: 'Comment' })
    await userEvent.type(box, 'Hello there')
    expect(localStorage.getItem('yalkos.draft.comment.i1')).toBe('Hello there')
    fireEvent.keyDown(box, { key: 'Enter', metaKey: true })
    await waitFor(() => expect(callsOf('CreateComment')).toEqual([{ issueId: 'i1', body: 'Hello there' }]))
    // The editor starts afresh (its upload list too) after posting.
    await waitFor(() => expect(within(activity).getByRole('textbox', { name: 'Comment' })).toHaveValue(''))
    expect(localStorage.getItem('yalkos.draft.comment.i1')).toBeNull()
  })

  it('refreshes the Follow toggle after posting a comment', async () => {
    // The server subscribes the author with the comment.
    let following = false
    serve(handlers({
      IssuePage: () => ({ issue: { ...pageIssue(1), viewerSubscribed: following } }),
      CreateComment: (v: Vars) => {
        following = true
        return { createComment: { id: 'c9', body: v?.body } }
      },
    }))
    const activity = await openIssue()
    const followButton = await screen.findByRole('button', { name: 'Follow' })
    expect(followButton).toHaveAttribute('aria-pressed', 'false')
    const box = within(activity).getByRole('textbox', { name: 'Comment' })
    await userEvent.type(box, 'Me too')
    fireEvent.keyDown(box, { key: 'Enter', metaKey: true })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Follow' })).toHaveAttribute('aria-pressed', 'true'))
  })

  it('restores a comment draft after reload', async () => {
    localStorage.setItem('yalkos.draft.comment.i1', 'Half-written thought')
    serve(handlers())
    const activity = await openIssue()
    expect(within(activity).getByRole('textbox', { name: 'Comment' })).toHaveValue('Half-written thought')
  })

  it('drops unfinished upload placeholders from a restored draft and saves the cleaned text', async () => {
    const draft = 'before\n![Uploading a.png…]()\n![Uploading b\\[1\\].png…]()after'
    localStorage.setItem('yalkos.draft.comment.i1', draft)
    serve(handlers())
    const activity = await openIssue()
    expect(within(activity).getByRole('textbox', { name: 'Comment' })).toHaveValue('before\nafter')
    expect(localStorage.getItem('yalkos.draft.comment.i1')).toBe('before\nafter')
  })

  it('removes a lone placeholder and keeps the line breaks typed around it', async () => {
    localStorage.setItem('yalkos.draft.comment.i1', 'a\n![Uploading c\\\\d.png…]()\nb')
    serve(handlers())
    const activity = await openIssue()
    expect(within(activity).getByRole('textbox', { name: 'Comment' })).toHaveValue('a\n\nb')
  })

  it('keeps finished links and a draft without placeholders as they are (control)', async () => {
    const draft = 'see ![a.png](/api/attachments/a1/a.png) and [b.txt](/api/attachments/a2/b.txt)\n'
    localStorage.setItem('yalkos.draft.comment.i1', draft)
    serve(handlers())
    const activity = await openIssue()
    expect(within(activity).getByRole('textbox', { name: 'Comment' })).toHaveValue(draft)
    expect(localStorage.getItem('yalkos.draft.comment.i1')).toBe(draft)
  })

  describe('draft with an upload in progress', () => {
    const png = () => new File(['x'], 'a.png', { type: 'image/png' })
    const paste = (box: HTMLElement) =>
      fireEvent.paste(box, { clipboardData: { files: [png()], types: ['Files'], getData: () => '' } })

    it('stores the typed text without the placeholder while the field still shows it', async () => {
      vi.mocked(uploadFile).mockReturnValue(new Promise(() => {}))
      serve(handlers())
      const activity = await openIssue()
      const box = within(activity).getByRole('textbox', { name: 'Comment' })
      await userEvent.type(box, 'See ')
      paste(box)
      await waitFor(() => expect(box).toHaveValue('See ![Uploading a.png…]()'))
      expect(localStorage.getItem('yalkos.draft.comment.i1')).toBe('See ')
    })

    it('removes the stored draft when only a placeholder is in the field', async () => {
      vi.mocked(uploadFile).mockReturnValue(new Promise(() => {}))
      serve(handlers())
      const activity = await openIssue()
      const box = within(activity).getByRole('textbox', { name: 'Comment' })
      paste(box)
      await waitFor(() => expect(box).toHaveValue('![Uploading a.png…]()'))
      expect(localStorage.getItem('yalkos.draft.comment.i1')).toBeNull()
    })

    it('restores the clean text under another language', async () => {
      vi.mocked(uploadFile).mockReturnValue(new Promise(() => {}))
      serve(handlers())
      const activity = await openIssue()
      const box = within(activity).getByRole('textbox', { name: 'Comment' })
      await userEvent.type(box, 'See ')
      paste(box)
      await waitFor(() => expect(box).toHaveValue('See ![Uploading a.png…]()'))
      cleanup()
      try {
        await i18n.changeLanguage('pseudo')
        renderAt('/issue/YLK-1')
        const restored = await screen.findByRole('textbox', { name: i18n.t('issue:comments.label') })
        expect(restored).toHaveValue('See ')
      } finally {
        await i18n.changeLanguage('en')
      }
    })

    it('keeps the link of a finished upload in the stored draft (control)', async () => {
      vi.mocked(uploadFile).mockResolvedValue({ id: 'a1', url: '/api/attachments/a1/a.png', name: 'a.png', size: 1, contentType: 'image/png', inline: true })
      serve(handlers())
      const activity = await openIssue()
      const box = within(activity).getByRole('textbox', { name: 'Comment' })
      await userEvent.type(box, 'See ')
      paste(box)
      await waitFor(() => expect(box).toHaveValue('See ![a.png](/api/attachments/a1/a.png)'))
      expect(localStorage.getItem('yalkos.draft.comment.i1')).toBe('See ![a.png](/api/attachments/a1/a.png)')
    })
  })

  it('edits own comment and shows (edited)', async () => {
    let edited: string | null = null
    let body = 'Typo here'
    serve(handlers({
      IssueTimeline: () => timeline([comment('c1', body, { editedAt: edited }), comment('c2', 'Not mine', { author: member })]),
      UpdateComment: (v: Vars) => {
        body = String(v?.body)
        edited = '2026-10-30T13:00:00Z'
        return { updateComment: { id: 'c1', body, editedAt: edited } }
      },
    }))
    const activity = await openIssue()
    const mine = (await within(activity).findByText('Typo here')).closest('li') as HTMLElement
    const other = within(activity).getByText('Not mine').closest('li') as HTMLElement
    expect(within(other).queryByRole('button', { name: 'Edit comment' })).toBeNull()
    expect(within(other).getByRole('button', { name: 'Delete comment' })).toBeInTheDocument()
    await userEvent.click(within(mine).getByRole('button', { name: 'Edit comment' }))
    const box = within(mine).getByRole('textbox', { name: 'Edit comment' })
    await userEvent.clear(box)
    await userEvent.type(box, 'Fixed')
    await userEvent.click(within(mine).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(callsOf('UpdateComment')).toEqual([{ id: 'c1', body: 'Fixed' }]))
    expect(await within(activity).findByText('(edited)')).toBeInTheDocument()
    expect(within(activity).getByText('Fixed')).toBeInTheDocument()
  })

  it('opens the comment editor with the caret at the end', async () => {
    serve(handlers({ IssueTimeline: () => timeline([comment('c1', 'Typo here')]) }))
    const activity = await openIssue()
    const mine = (await within(activity).findByText('Typo here')).closest('li') as HTMLElement
    await userEvent.click(within(mine).getByRole('button', { name: 'Edit comment' }))
    const box = within(mine).getByRole<HTMLTextAreaElement>('textbox', { name: 'Edit comment' })
    expect(box.selectionStart).toBe('Typo here'.length)
    expect(box.selectionEnd).toBe('Typo here'.length)
  })

  it('describes label, type, milestone and attachment changes', () => {
    const ctx: DescribeContext = {
      t: i18n.getFixedT(null, ['issue', 'common']),
      users: new Map(), states: new Map(), issues: new Map(), projects: new Map(),
      labels: new Map([
        ['task', { name: 'Task', type: true }], ['bug', { name: 'Bug', type: true }],
        ['perf', { name: 'Performance', type: false }], ['sec', { name: 'Security', type: false }],
      ]),
      milestones: new Map([['m1', 'Bank APIs']]),
    }
    const lines = (changes: [string, unknown, unknown][]) => describeEntry(event('h', changes), ctx)
    expect(lines([['labelIds', ['task'], ['perf', 'task']]])).toEqual(['Olga added label Performance'])
    expect(lines([['labelIds', ['sec', 'task'], ['task']]])).toEqual(['Olga removed label Security'])
    expect(lines([['labelIds', [], ['bug']]])).toEqual(['Olga set type to Bug'])
    expect(lines([['labelIds', ['task', 'perf'], ['bug', 'perf']]])).toEqual(['Olga changed type from Task to Bug'])
    expect(lines([['labelIds', ['bug'], []]])).toEqual(['Olga removed type Bug'])
    expect(lines([['labelIds', ['gone'], []]])).toEqual(['Olga removed label a deleted label'])
    expect(lines([['milestoneId', null, 'm1']])).toEqual(['Olga added the issue to milestone Bank APIs'])
    expect(lines([['milestoneId', 'm1', null]])).toEqual(['Olga removed it from milestone Bank APIs'])
    expect(lines([['attachmentAdded', null, { id: 'a1', name: 'shot.png', size: 3 }]])).toEqual(['Olga attached shot.png'])
    expect(lines([['attachmentDeleted', { id: 'a1', name: 'shot.png' }, null]])).toEqual(['Olga deleted shot.png'])
    expect(lines([['commentDeleted', 'c1', null]])).toEqual(['Olga deleted a comment'])
  })

  it('warns before deleting a file the server reports as used in text', async () => {
    serve(handlers(
      { IssueAttachments: () => ({ issue: { id: 'i1', attachments: [{ ...shot, usedInText: true }] } }), DeleteAttachment: () => ({ deleteAttachment: true }) },
      pageIssue(1, { description: 'No link here' }),
    ))
    renderAt('/issue/YLK-1')
    const files = await screen.findByRole('region', { name: 'Attachments' })
    const row = (await within(files).findByRole('link', { name: 'shot.png' })).closest('li') as HTMLElement
    expect(within(row).getByText('2 KB')).toBeInTheDocument()
    await userEvent.click(within(row).getByRole('button', { name: 'Delete shot.png' }))
    const dialog = await screen.findByRole('dialog', { name: 'Delete shot.png?' })
    expect(within(dialog).getByText('This file is used in the description or comments.')).toBeInTheDocument()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(callsOf('DeleteAttachment')).toEqual([{ id: 'a1' }]))
  })

  it('does not warn when the server says the file is unused, even if a loaded comment links it', async () => {
    serve(handlers(
      {
        IssueAttachments: () => ({ issue: { id: 'i1', attachments: [{ ...shot, usedInText: false }] } }),
        IssueTimeline: () => timeline([comment('c1', 'see ![shot](/api/attachments/a1/shot.png)', { author: member })]),
      },
      pageIssue(1, { description: 'Look: ![shot](/api/attachments/a1/shot.png)' }),
    ))
    renderAt('/issue/YLK-1')
    const files = await screen.findByRole('region', { name: 'Attachments' })
    await userEvent.click(await within(files).findByRole('button', { name: 'Delete shot.png' }))
    const dialog = await screen.findByRole('dialog', { name: 'Delete shot.png?' })
    expect(within(dialog).getByText('The file is removed from the issue.')).toBeInTheDocument()
    expect(within(dialog).queryByText('This file is used in the description or comments.')).not.toBeInTheDocument()
  })

  it('shows the used-in-text warning when a refetch flips it while the delete dialog is open', async () => {
    let used = false
    serve(handlers(
      { IssueAttachments: () => ({ issue: { id: 'i1', attachments: [{ ...shot, usedInText: used }] } }) },
      pageIssue(1, { description: 'No link here' }),
    ))
    const { client } = renderAt('/issue/YLK-1')
    const files = await screen.findByRole('region', { name: 'Attachments' })
    await userEvent.click(await within(files).findByRole('button', { name: 'Delete shot.png' }))
    const dialog = await screen.findByRole('dialog', { name: 'Delete shot.png?' })
    expect(within(dialog).queryByText('This file is used in the description or comments.')).not.toBeInTheDocument()
    used = true
    await client.invalidateQueries({ queryKey: ['attachments', 'i1'] })
    expect(await within(dialog).findByText('This file is used in the description or comments.')).toBeInTheDocument()
  })

  it('closes the delete dialog when the refreshed list no longer has the file', async () => {
    let gone = false
    serve(handlers(
      { IssueAttachments: () => ({ issue: { id: 'i1', attachments: gone ? [] : [shot] } }) },
      pageIssue(1, { description: 'No link here' }),
    ))
    const { client } = renderAt('/issue/YLK-1')
    const files = await screen.findByRole('region', { name: 'Attachments' })
    await userEvent.click(await within(files).findByRole('button', { name: 'Delete shot.png' }))
    await screen.findByRole('dialog', { name: 'Delete shot.png?' })
    gone = true
    await client.invalidateQueries({ queryKey: ['attachments', 'i1'] })
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
  })

  it('drops a file on the page to attach it', async () => {
    vi.mocked(uploadFile).mockResolvedValue({ id: 'a2', url: '/api/attachments/a2/notes.txt', name: 'notes.txt', size: 5, contentType: 'text/plain', inline: false })
    serve(handlers())
    renderAt('/issue/YLK-1')
    const files = await screen.findByRole('region', { name: 'Attachments' })
    const page = files.closest('[data-drop-zone]') as HTMLElement
    const file = new File(['hello'], 'notes.txt', { type: 'text/plain' })
    fireEvent.dragOver(page, { dataTransfer: { files: [file], types: ['Files'] } })
    fireEvent.drop(page, { dataTransfer: { files: [file], types: ['Files'] } })
    await waitFor(() => expect(uploadFile).toHaveBeenCalledWith(file, 'i1'))
  })

  describe('page drop highlight', () => {
    const dt = { files: [new File(['x'], 'a.txt', { type: 'text/plain' })], types: ['Files'] }
    // jsdom has no DragEvent, so relatedTarget is set on the event by hand.
    function dragLeave(el: HTMLElement, relatedTarget: EventTarget | null) {
      const ev = createEvent.dragLeave(el)
      Object.defineProperty(ev, 'relatedTarget', { value: relatedTarget })
      fireEvent(el, ev)
    }
    function dragEnter(el: HTMLElement) {
      fireEvent.dragEnter(el, { dataTransfer: dt })
    }
    async function openZone() {
      serve(handlers())
      renderAt('/issue/YLK-1')
      const files = await screen.findByRole('region', { name: 'Attachments' })
      const page = files.closest('[data-drop-zone]') as HTMLElement
      const highlighted = () => /dragOver/.test(page.className)
      return { files, page, highlighted }
    }

    it('clears when a drag leaves the page from a child', async () => {
      const { files, page, highlighted } = await openZone()
      fireEvent.dragOver(files, { dataTransfer: dt })
      expect(highlighted()).toBe(true)
      dragLeave(files, document.body)
      expect(highlighted()).toBe(false)
      fireEvent.dragOver(page, { dataTransfer: dt })
      dragLeave(files, null)
      expect(highlighted()).toBe(false)
    })

    it('stays on while the drag moves between children', async () => {
      const { files, page, highlighted } = await openZone()
      const sibling = page.querySelector('header, h1') as HTMLElement
      expect(page.contains(sibling)).toBe(true)
      fireEvent.dragOver(files, { dataTransfer: dt })
      dragLeave(files, sibling)
      expect(highlighted()).toBe(true)
    })

    it('stays on when the browser omits the related target and the drag entered another element', async () => {
      const { files, page, highlighted } = await openZone()
      const other = page.querySelector('header, h1') as HTMLElement
      expect(page.contains(other)).toBe(true)
      dragEnter(files)
      fireEvent.dragOver(files, { dataTransfer: dt })
      expect(highlighted()).toBe(true)
      dragEnter(other)
      dragLeave(files, null)
      expect(highlighted()).toBe(true)
    })

    it('clears when the drag leaves the window and the left element was the last one entered', async () => {
      const { files, highlighted } = await openZone()
      dragEnter(files)
      fireEvent.dragOver(files, { dataTransfer: dt })
      expect(highlighted()).toBe(true)
      dragLeave(files, null)
      expect(highlighted()).toBe(false)
    })

    it('stays on when the drag enters a child of the element it leaves, then clears when it leaves the child', async () => {
      const { files, highlighted } = await openZone()
      const child = files.firstElementChild as HTMLElement
      expect(files.contains(child)).toBe(true)
      dragEnter(files)
      fireEvent.dragOver(files, { dataTransfer: dt })
      dragEnter(child)
      dragLeave(files, null)
      expect(highlighted()).toBe(true)
      dragLeave(child, null)
      expect(highlighted()).toBe(false)
    })

    it('forgets the entered element on drop', async () => {
      const { files, page, highlighted } = await openZone()
      const other = page.querySelector('header, h1') as HTMLElement
      expect(page.contains(other)).toBe(true)
      dragEnter(other)
      fireEvent.dragOver(other, { dataTransfer: dt })
      expect(highlighted()).toBe(true)
      fireEvent.drop(page, { dataTransfer: dt })
      expect(highlighted()).toBe(false)
      fireEvent.dragOver(files, { dataTransfer: dt })
      expect(highlighted()).toBe(true)
      dragLeave(files, null)
      expect(highlighted()).toBe(false)
    })

    it('clears on drop', async () => {
      const { page, highlighted } = await openZone()
      fireEvent.dragOver(page, { dataTransfer: dt })
      expect(highlighted()).toBe(true)
      fireEvent.drop(page, { dataTransfer: dt })
      expect(highlighted()).toBe(false)
    })

    it('clears when the drag moves over an editor', async () => {
      const { page, highlighted } = await openZone()
      fireEvent.dragOver(page, { dataTransfer: dt })
      expect(highlighted()).toBe(true)
      const box = await screen.findByRole('textbox', { name: 'Comment' })
      fireEvent.dragOver(box, { dataTransfer: dt })
      expect(highlighted()).toBe(false)
    })

    describe('drop frame', () => {
      const frame = () => document.querySelector('[data-drop-frame]') as HTMLElement | null

      it('shows an inert overlay while highlighted and removes it on leave and on drop', async () => {
        const { files, page } = await openZone()
        expect(frame()).toBeNull()
        fireEvent.dragOver(files, { dataTransfer: dt })
        expect(frame()).not.toBeNull()
        expect(frame()).toHaveAttribute('aria-hidden', 'true')
        dragLeave(files, null)
        expect(frame()).toBeNull()
        fireEvent.dragOver(files, { dataTransfer: dt })
        expect(frame()).not.toBeNull()
        fireEvent.drop(page, { dataTransfer: dt })
        expect(frame()).toBeNull()
      })

      it('takes its box from the scrolling ancestor, without the scrollbar', async () => {
        const { files, page } = await openZone()
        const scroller = page.closest('main') as HTMLElement
        scroller.style.overflowY = 'auto'
        scroller.getBoundingClientRect = () => new DOMRect(240, 0, 800, 600)
        // A 15px scrollbar: the client box is narrower than the border box.
        Object.defineProperty(scroller, 'clientWidth', { value: 785, configurable: true })
        Object.defineProperty(scroller, 'clientHeight', { value: 600, configurable: true })
        fireEvent.dragOver(files, { dataTransfer: dt })
        expect(frame()).toHaveStyle({ top: '0px', left: '240px', width: '785px', height: '600px' })
      })

      it('keeps the box measured when the highlight turned on', async () => {
        const { files, page } = await openZone()
        const scroller = page.closest('main') as HTMLElement
        scroller.style.overflowY = 'auto'
        scroller.getBoundingClientRect = () => new DOMRect(240, 0, 800, 600)
        Object.defineProperty(scroller, 'clientWidth', { value: 800, configurable: true })
        Object.defineProperty(scroller, 'clientHeight', { value: 600, configurable: true })
        fireEvent.dragOver(files, { dataTransfer: dt })
        scroller.getBoundingClientRect = () => new DOMRect(0, 0, 100, 100)
        fireEvent.dragOver(files, { dataTransfer: dt })
        expect(frame()).toHaveStyle({ left: '240px', width: '800px' })
      })

      it('falls back to the page box when nothing scrolls', async () => {
        const { files, page } = await openZone()
        page.getBoundingClientRect = () => new DOMRect(10, 20, 300, 400)
        fireEvent.dragOver(files, { dataTransfer: dt })
        expect(frame()).toHaveStyle({ top: '20px', left: '10px', width: '300px', height: '400px' })
      })
    })
  })

  it('has a single main landmark', async () => {
    serve(handlers())
    await openIssue()
    expect(document.querySelectorAll('main')).toHaveLength(1)
  })

  it('waits for a pasted file before posting', async () => {
    let finish!: (r: Awaited<ReturnType<typeof uploadFile>>) => void
    vi.mocked(uploadFile).mockReturnValue(new Promise((r) => { finish = r }))
    serve(handlers({ CreateComment: (v: Vars) => ({ createComment: { id: 'c9', body: v?.body } }) }))
    const activity = await openIssue()
    const box = within(activity).getByRole('textbox', { name: 'Comment' })
    await userEvent.type(box, 'See ')
    fireEvent.paste(box, { clipboardData: { files: [new File(['x'], 'a.png', { type: 'image/png' })], types: ['Files'], getData: () => '' } })
    await waitFor(() => expect(box).toHaveValue('See ![Uploading a.png…]()'))
    expect(within(activity).getByRole('button', { name: 'Comment' })).toBeDisabled()
    fireEvent.keyDown(box, { key: 'Enter', metaKey: true })
    expect(callsOf('CreateComment')).toHaveLength(0)
    finish({ id: 'a1', url: '/api/attachments/a1/a.png', name: 'a.png', size: 1, contentType: 'image/png', inline: true })
    await waitFor(() => expect(within(activity).getByRole('button', { name: 'Comment' })).toBeEnabled())
    fireEvent.keyDown(within(activity).getByRole('textbox', { name: 'Comment' }), { key: 'Enter', metaKey: true })
    await waitFor(() => expect(callsOf('CreateComment')).toEqual([{ issueId: 'i1', body: 'See ![a.png](/api/attachments/a1/a.png)', attachmentIds: ['a1'] }]))
  })
})
