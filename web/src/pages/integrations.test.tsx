import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { member, owner, signedInAs } from '../test/fixtures'
import { renderAt } from '../test/render'
import { callsOf, deferred, mocked, serve } from '../test/serve'

vi.mock('../api/client', async (orig) => {
  const actual = await orig<typeof import('../api/client')>()
  return { ...actual, request: vi.fn() }
})

beforeEach(() => {
  mocked.mockReset()
})

/** Local-time ISO timestamp, so the expected text does not depend on the time zone. */
const at = (day: number, hour: number, minute: number) => new Date(2026, 11, day, hour, minute).toISOString()

const secret = `yal_wh_${'s'.repeat(40)}`
const url = 'http://localhost:3000/api/git/c1'

function connection(over: Record<string, unknown> = {}) {
  return {
    id: 'c1', name: 'Forgejo', provider: 'FORGEJO', enabled: true, webhookUrl: url, createdAt: at(1, 9, 0),
    lastEventAt: at(3, 21, 15) as string | null,
    repositories: [{ id: 'r1', fullName: 'acme/app', url: 'https://forgejo.test/acme/app', lastEventAt: at(3, 21, 15) }],
    events: [] as unknown[],
    ...over,
  }
}

function event(over: Record<string, unknown> = {}) {
  return { id: 'e1', receivedAt: at(3, 21, 15), event: 'push', repository: 'acme/app', status: 'PROCESSED', error: null, ...over }
}

function handlers(extra: Record<string, (vars: Record<string, unknown> | undefined) => unknown> = {}, viewer = owner) {
  return { ...signedInAs(viewer), ...extra }
}

describe('integrations list', () => {
  it('lists connections with provider, repositories and last event', async () => {
    serve(handlers({ GitConnections: () => ({ gitConnections: [connection(), connection({ id: 'c2', name: 'Other', repositories: [], lastEventAt: null })] }) }))
    renderAt('/settings/integrations')
    const rows = await screen.findAllByRole('row')
    expect(rows).toHaveLength(3)
    expect(within(rows[1]).getByRole('link', { name: 'Forgejo' })).toHaveAttribute('href', '/settings/integrations/c1')
    expect(rows[1]).toHaveTextContent('ForgejoForgejo12026-12-03 21:15')
    expect(rows[2]).toHaveTextContent('Other')
    expect(within(rows[2]).getByText('No events yet')).toBeInTheDocument()
  })

  it('creates a connection and shows the secret once', async () => {
    const user = userEvent.setup()
    serve(handlers({
      GitConnections: () => ({ gitConnections: [] }),
      CreateGitConnection: () => ({ createGitConnection: { connection: connection({ repositories: [], lastEventAt: null }), secret } }),
      GitConnection: () => ({ gitConnection: connection() }),
    }))
    renderAt('/settings/integrations')
    expect(await screen.findByText('No connections yet.')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'New connection' }))
    const dialog = await screen.findByRole('dialog', { name: 'New connection' })
    await user.type(within(dialog).getByLabelText('Name'), '  Forgejo ')
    expect(within(dialog).getByLabelText('Provider')).toHaveValue('FORGEJO')
    await user.click(within(dialog).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(callsOf('CreateGitConnection')).toEqual([{ input: { name: 'Forgejo', provider: 'FORGEJO' } }]))
    expect(await within(dialog).findByText(secret)).toBeInTheDocument()
    expect(within(dialog).getByText(url)).toBeInTheDocument()
    expect(within(dialog).getByText('Copy the secret now. It is shown only once.')).toBeInTheDocument()
    expect(within(dialog).getByText(/Settings → Webhooks → Add webhook → Forgejo/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Done' }))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/settings\/integrations\/c1$/))
    expect(await screen.findByRole('heading', { name: 'Forgejo' })).toBeInTheDocument()
    expect(screen.queryByText(secret)).not.toBeInTheDocument()
  })

  it('creates a GitHub connection and shows its steps with an autolink line per project key', async () => {
    const user = userEvent.setup()
    const project = (key: string) => ({ id: key, key, name: key, icon: null, color: null, archivedAt: null, isMember: true })
    serve(handlers({
      GitConnections: () => ({ gitConnections: [] }),
      Projects: () => ({ projects: { nodes: [project('ENG'), project('API')] } }),
      CreateGitConnection: () => ({ createGitConnection: { connection: connection({ name: 'GitHub', provider: 'GITHUB', repositories: [], lastEventAt: null }), secret } }),
    }))
    renderAt('/settings/integrations')
    await user.click(await screen.findByRole('button', { name: 'New connection' }))
    const dialog = await screen.findByRole('dialog', { name: 'New connection' })
    await user.type(within(dialog).getByLabelText('Name'), 'GitHub')
    await user.selectOptions(within(dialog).getByLabelText('Provider'), 'GITHUB')
    await user.click(within(dialog).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(callsOf('CreateGitConnection')).toEqual([{ input: { name: 'GitHub', provider: 'GITHUB' } }]))
    expect(await within(dialog).findByText(/Settings → Webhooks → Add webhook\.$/)).toBeInTheDocument()
    expect(within(dialog).getByText(`Payload URL: ${url}. Content type: application/json.`)).toBeInTheDocument()
    expect(within(dialog).getByText(/Pushes, Pull requests, Workflow runs and Statuses/)).toBeInTheDocument()
    expect(within(dialog).getByText(/github\.com cannot reach it/)).toBeInTheDocument()
    expect(within(dialog).getByText('Reference prefix ENG-, target URL http://localhost:3000/issue/ENG-<num>')).toBeInTheDocument()
    expect(within(dialog).getByText('Reference prefix API-, target URL http://localhost:3000/issue/API-<num>')).toBeInTheDocument()
    expect(within(dialog).queryByText(/Forgejo/)).not.toBeInTheDocument()
  })

  it('creates a GitHub connection without projects and shows the KEY- placeholder autolink line', async () => {
    const user = userEvent.setup()
    serve(handlers({
      GitConnections: () => ({ gitConnections: [] }),
      Projects: () => ({ projects: { nodes: [] } }),
      CreateGitConnection: () => ({ createGitConnection: { connection: connection({ name: 'GitHub', provider: 'GITHUB', repositories: [], lastEventAt: null }), secret } }),
    }))
    renderAt('/settings/integrations')
    await user.click(await screen.findByRole('button', { name: 'New connection' }))
    const dialog = await screen.findByRole('dialog', { name: 'New connection' })
    await user.type(within(dialog).getByLabelText('Name'), 'GitHub')
    await user.selectOptions(within(dialog).getByLabelText('Provider'), 'GITHUB')
    await user.click(within(dialog).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(callsOf('CreateGitConnection')).toEqual([{ input: { name: 'GitHub', provider: 'GITHUB' } }]))
    expect(await within(dialog).findByText('Reference prefix KEY-, target URL http://localhost:3000/issue/KEY-<num>')).toBeInTheDocument()
  })

  it('creates a GitLab connection and shows its steps', async () => {
    const user = userEvent.setup()
    serve(handlers({
      GitConnections: () => ({ gitConnections: [] }),
      CreateGitConnection: () => ({ createGitConnection: { connection: connection({ name: 'GitLab', provider: 'GITLAB', repositories: [], lastEventAt: null }), secret } }),
    }))
    renderAt('/settings/integrations')
    await user.click(await screen.findByRole('button', { name: 'New connection' }))
    const dialog = await screen.findByRole('dialog', { name: 'New connection' })
    await user.type(within(dialog).getByLabelText('Name'), 'GitLab')
    await user.selectOptions(within(dialog).getByLabelText('Provider'), 'GITLAB')
    await user.click(within(dialog).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(callsOf('CreateGitConnection')).toEqual([{ input: { name: 'GitLab', provider: 'GITLAB' } }]))
    expect(await within(dialog).findByText(/Settings → Webhooks → Add new webhook\. Group webhooks need GitLab Premium or higher\.$/)).toBeInTheDocument()
    expect(within(dialog).getByText(`URL: ${url}.`)).toBeInTheDocument()
    expect(within(dialog).getByText(/Secret token: the secret shown/)).toBeInTheDocument()
    expect(within(dialog).getByText(/Push events \(all branches\), Merge request events and Pipeline events/)).toBeInTheDocument()
    expect(within(dialog).getByText(/Outbound requests → Allow requests to the local network/)).toBeInTheDocument()
    expect(within(dialog).getByText('Optional, links from GitLab back to Yalkos: Settings → Integrations → Custom issue tracker, issue URL http://localhost:3000/issue/KEY-:id, where KEY is the key of the Yalkos project. One GitLab project links to one Yalkos project key.')).toBeInTheDocument()
    expect(within(dialog).queryByText(/Forgejo|GitHub/)).not.toBeInTheDocument()
  })

  it('shows the steps of the created connection, not of the select changed meanwhile', async () => {
    const user = userEvent.setup()
    const response = deferred<unknown>()
    serve(handlers({
      GitConnections: () => ({ gitConnections: [] }),
      Projects: () => ({ projects: { nodes: [] } }),
      CreateGitConnection: () => response.promise,
    }))
    renderAt('/settings/integrations')
    await user.click(await screen.findByRole('button', { name: 'New connection' }))
    const dialog = await screen.findByRole('dialog', { name: 'New connection' })
    await user.type(within(dialog).getByLabelText('Name'), 'Hub')
    await user.selectOptions(within(dialog).getByLabelText('Provider'), 'GITHUB')
    await user.click(within(dialog).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(callsOf('CreateGitConnection')).toEqual([{ input: { name: 'Hub', provider: 'GITHUB' } }]))
    await user.selectOptions(within(dialog).getByLabelText('Provider'), 'GITLAB')
    response.resolve({ createGitConnection: { connection: connection({ name: 'Hub', provider: 'GITHUB', repositories: [], lastEventAt: null }), secret } })
    expect(await within(dialog).findByText(/Settings → Webhooks → Add webhook\.$/)).toBeInTheDocument()
    expect(within(dialog).queryByText(/Add new webhook/)).not.toBeInTheDocument()
  })

  it('creates a Bitbucket connection and shows its steps', async () => {
    const user = userEvent.setup()
    serve(handlers({
      GitConnections: () => ({ gitConnections: [] }),
      CreateGitConnection: () => ({ createGitConnection: { connection: connection({ name: 'Bitbucket', provider: 'BITBUCKET', repositories: [], lastEventAt: null }), secret } }),
    }))
    renderAt('/settings/integrations')
    await user.click(await screen.findByRole('button', { name: 'New connection' }))
    const dialog = await screen.findByRole('dialog', { name: 'New connection' })
    await user.type(within(dialog).getByLabelText('Name'), 'Bitbucket')
    await user.selectOptions(within(dialog).getByLabelText('Provider'), 'BITBUCKET')
    await user.click(within(dialog).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(callsOf('CreateGitConnection')).toEqual([{ input: { name: 'Bitbucket', provider: 'BITBUCKET' } }]))
    expect(await within(dialog).findByText(/Repository settings → Webhooks → Add webhook\.$/)).toBeInTheDocument()
    expect(within(dialog).getByText(`Title: Yalkos. URL: ${url}.`)).toBeInTheDocument()
    expect(within(dialog).getByText(/Secret: the secret shown/)).toBeInTheDocument()
    expect(within(dialog).getByText(/Repository: Push; Pull request: Created, Updated, Merged and Declined; Build status: Created and Updated/)).toBeInTheDocument()
    expect(within(dialog).getByText(/Bitbucket Cloud cannot reach it/)).toBeInTheDocument()
    expect(within(dialog).queryByText(/Forgejo|GitHub|GitLab/)).not.toBeInTheDocument()
  })

  it('shows the error of a failed create', async () => {
    const user = userEvent.setup()
    const { GraphQLRequestError } = await import('../api/client')
    serve(handlers({
      GitConnections: () => ({ gitConnections: [] }),
      CreateGitConnection: () => {
        throw new GraphQLRequestError('INVALID_INPUT', 'name: is too long', { field: 'name', reason: 'too_long', params: { max: 100 } })
      },
    }))
    renderAt('/settings/integrations')
    await user.click(await screen.findByRole('button', { name: 'New connection' }))
    const dialog = await screen.findByRole('dialog', { name: 'New connection' })
    await user.type(within(dialog).getByLabelText('Name'), 'x')
    await user.click(within(dialog).getByRole('button', { name: 'Create' }))
    expect(await within(dialog).findByRole('alert')).toBeInTheDocument()
    expect(within(dialog).queryByText(secret)).not.toBeInTheDocument()
  })
})

describe('integration page', () => {
  it('regenerates the secret after confirm and shows it once', async () => {
    const user = userEvent.setup()
    serve(handlers({
      GitConnection: () => ({ gitConnection: connection() }),
      RotateGitConnectionSecret: () => ({ rotateGitConnectionSecret: secret }),
    }))
    renderAt('/settings/integrations/c1')
    expect(await screen.findByText(url)).toBeInTheDocument()
    expect(screen.queryByText(secret)).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Regenerate secret' }))
    const dialog = await screen.findByRole('dialog', { name: 'Regenerate the secret?' })
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(callsOf('RotateGitConnectionSecret')).toHaveLength(0)
    await user.click(screen.getByRole('button', { name: 'Regenerate secret' }))
    await user.click(within(await screen.findByRole('dialog', { name: 'Regenerate the secret?' })).getByRole('button', { name: 'Regenerate' }))
    expect(await screen.findByText(secret)).toBeInTheDocument()
    expect(callsOf('RotateGitConnectionSecret')).toEqual([{ id: 'c1' }])
    await user.click(screen.getByRole('button', { name: 'Done' }))
    expect(screen.queryByText(secret)).not.toBeInTheDocument()
  })

  it('shows the steps of the provider of the connection', async () => {
    const user = userEvent.setup()
    serve(handlers({
      GitConnection: () => ({ gitConnection: connection({ name: 'GitHub', provider: 'GITHUB' }) }),
      Projects: () => ({ projects: { nodes: [] } }),
    }))
    renderAt('/settings/integrations/c1')
    await user.click(await screen.findByText('How to connect'))
    expect(screen.getByText(/Settings → Webhooks → Add webhook\.$/)).toBeInTheDocument()
    expect(screen.queryByText(/Forgejo/)).not.toBeInTheDocument()
    expect(await screen.findByText('Reference prefix KEY-, target URL http://localhost:3000/issue/KEY-<num>')).toBeInTheDocument()
  })

  it('shows the Forgejo steps on the page of a Forgejo connection', async () => {
    const user = userEvent.setup()
    serve(handlers({ GitConnection: () => ({ gitConnection: connection() }) }))
    renderAt('/settings/integrations/c1')
    await user.click(await screen.findByText('How to connect'))
    expect(screen.getByText('In Forgejo open the repository or organization, then Settings → Webhooks → Add webhook → Forgejo.')).toBeInTheDocument()
    expect(screen.getByText(`Target URL: ${url}. HTTP method: POST. POST content type: application/json.`)).toBeInTheDocument()
    expect(screen.getByText(/URL format http:\/\/localhost:3000\/issue\/\{index\}/)).toBeInTheDocument()
    expect(screen.queryByText(/GitHub|GitLab|Bitbucket/)).not.toBeInTheDocument()
    expect(screen.queryByText(/Reference prefix/)).not.toBeInTheDocument()
  })

  it('shows the GitLab steps on the page of a GitLab connection', async () => {
    const user = userEvent.setup()
    serve(handlers({ GitConnection: () => ({ gitConnection: connection({ name: 'GitLab', provider: 'GITLAB' }) }) }))
    renderAt('/settings/integrations/c1')
    await user.click(await screen.findByText('How to connect'))
    expect(screen.getByText(/Settings → Webhooks → Add new webhook\. Group webhooks need GitLab Premium or higher\.$/)).toBeInTheDocument()
    expect(screen.queryByText(/Forgejo|GitHub/)).not.toBeInTheDocument()
  })

  it('shows the Bitbucket steps on the page of a Bitbucket connection', async () => {
    const user = userEvent.setup()
    serve(handlers({ GitConnection: () => ({ gitConnection: connection({ name: 'Bitbucket', provider: 'BITBUCKET' }) }) }))
    renderAt('/settings/integrations/c1')
    await user.click(await screen.findByText('How to connect'))
    expect(screen.getByText(/Repository settings → Webhooks → Add webhook\.$/)).toBeInTheDocument()
    expect(screen.queryByText(/Forgejo|GitHub|GitLab/)).not.toBeInTheDocument()
  })

  it('lists repositories and events and reprocesses a failed one', async () => {
    const user = userEvent.setup()
    serve(handlers({
      GitConnection: () => ({
        gitConnection: connection({
          events: [
            event({ id: 'e2', status: 'FAILED', error: 'decode payload: unexpected end of JSON input', receivedAt: at(3, 21, 20) }),
            event({ id: 'e3', status: 'REJECTED', repository: null, event: 'push' }),
            event(),
          ],
        }),
      }),
      ReprocessGitEvent: () => ({ reprocessGitEvent: event({ id: 'e2', status: 'PENDING' }) }),
    }))
    renderAt('/settings/integrations/c1')
    const repos = await screen.findByRole('table', { name: 'Repositories' })
    expect(within(repos).getByRole('link', { name: 'acme/app' })).toHaveAttribute('href', 'https://forgejo.test/acme/app')
    const log = screen.getByRole('table', { name: 'Event log' })
    const rows = within(log).getAllByRole('row')
    expect(rows[1]).toHaveTextContent('2026-12-03 21:20acme/apppushFailed')
    expect(rows[2]).toHaveTextContent('Rejected')
    expect(within(rows[3]).queryByRole('button', { name: 'Reprocess' })).not.toBeInTheDocument()
    await user.click(within(rows[1]).getByRole('button', { name: 'Show details' }))
    expect(within(log).getByText('decode payload: unexpected end of JSON input')).toBeInTheDocument()
    await user.click(within(rows[1]).getByRole('button', { name: 'Reprocess' }))
    await waitFor(() => expect(callsOf('ReprocessGitEvent')).toEqual([{ id: 'e2' }]))
    await waitFor(() => expect(callsOf('GitConnection').length).toBeGreaterThan(1))
  })

  it('shows why an event was ignored or dropped', async () => {
    serve(handlers({
      GitConnection: () => ({
        gitConnection: connection({
          events: [
            event({ id: 'e5', status: 'LIMITED', repository: null, error: 'over the hourly limit; some events were dropped' }),
            event({ id: 'e4', status: 'IGNORED', error: 'tag push' }),
            event({ id: 'e3', status: 'IGNORED', error: null }),
          ],
        }),
      }),
    }))
    renderAt('/settings/integrations/c1')
    const log = await screen.findByRole('table', { name: 'Event log' })
    const rows = within(log).getAllByRole('row')
    expect(rows[1]).toHaveTextContent('Limited')
    expect(rows[2]).toHaveTextContent('Ignored — tag push')
    expect(rows[3]).toHaveTextContent(/Ignored$/)
  })

  it('toggles enabled and saves', async () => {
    const user = userEvent.setup()
    serve(handlers({
      GitConnection: () => ({ gitConnection: connection() }),
      UpdateGitConnection: () => ({ updateGitConnection: connection({ enabled: false }) }),
    }))
    renderAt('/settings/integrations/c1')
    const enabled = await screen.findByRole('checkbox', { name: 'Enabled' })
    expect(screen.queryByRole('button', { name: 'Save' })).not.toBeInTheDocument()
    await user.click(enabled)
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(callsOf('UpdateGitConnection')).toEqual([{ id: 'c1', input: { enabled: false } }]))
  })

  it('deletes after confirm', async () => {
    const user = userEvent.setup()
    serve(handlers({
      GitConnection: () => ({ gitConnection: connection() }),
      GitConnections: () => ({ gitConnections: [] }),
      DeleteGitConnection: () => ({ deleteGitConnection: true }),
    }))
    renderAt('/settings/integrations/c1')
    await user.click(await screen.findByRole('button', { name: 'Delete connection' }))
    const dialog = await screen.findByRole('dialog', { name: 'Delete connection' })
    expect(within(dialog).getByText('Delete this connection? Its repositories and all their links are deleted too.')).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(callsOf('DeleteGitConnection')).toEqual([{ id: 'c1' }]))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent(/^\/settings\/integrations$/))
  })

  it('hides the sidebar link and the pages for members', async () => {
    serve(handlers({ GitConnections: () => ({ gitConnections: [] }), GitConnection: () => ({ gitConnection: connection() }) }, member))
    renderAt('/settings/integrations')
    expect(await screen.findByRole('heading', { name: 'Page not found' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'API keys' })).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Integrations' })).not.toBeInTheDocument()
    expect(callsOf('GitConnections')).toHaveLength(0)
  })

  it('shows the sidebar link to owners', async () => {
    serve(handlers({ GitConnections: () => ({ gitConnections: [] }) }))
    renderAt('/settings/integrations')
    expect(await screen.findByRole('link', { name: 'Integrations' })).toHaveAttribute('href', '/settings/integrations')
  })
})
