# Yalkos

Lightweight, self-hosted issue tracker with a Linear-compatible API.

> Status: 0.1.10. Accounts, invites, API keys, projects (open to the whole workspace or private to their members), issues, labels, milestones, comments and file attachments work in the browser and through the API, boards, lists and issue pages update live, and people are notified in an inbox, by email and in Telegram, Discord, ntfy or chat webhooks about the issues they follow; AI agents such as Claude Code and OpenCode work with issues over MCP; branches, commits and pull requests from GitHub, GitLab, Bitbucket and Forgejo show up on the issues they mention; invites and password resets can go out by email; accounts can be protected with [two-factor authentication](docs/two-factor.md), which the Owner can require for everyone.

## Install

```sh
mkdir yalkos && cd yalkos &&
curl -fsSLO https://github.com/askuksov/yalkos/releases/latest/download/docker-compose.yml &&
echo "YALKOS_DB_PASSWORD=$(openssl rand -hex 24)" > .env &&
docker compose up -d --wait
docker compose logs app | grep "setup required"
```

This starts two containers, `app` (the image `ghcr.io/askuksov/yalkos`) and `db` (PostgreSQL 18); migrations run on start. The last command prints a one-time setup link: open it, and whoever does so first becomes the Owner. The app listens on port 8080 (`YALKOS_PORT` changes it). [docs/install.md](docs/install.md) covers what the commands do, a domain with HTTPS, upgrades, backup and restore, and the [configuration](docs/install.md#configuration).

## API and integrations

### API keys

Create a key under **API keys** (it is shown once). Keys look like `yal_api_…` and work with these endpoints:

| Endpoint | For |
| :--- | :--- |
| `POST /graphql` | Linear-compatible API for `@linear/sdk` scripts and tools ([below](#linear-compatible-api)) |
| `POST /api/graphql` | Yalkos API |
| `POST /mcp` | AI agents (MCP): Claude Code, OpenCode |

Send the key as `Authorization: <key>` or `Authorization: Bearer <key>`. Keys act as their user but cannot manage credentials: creating or revoking keys, changing the password, managing two-factor authentication and inviting people need a signed-in browser session.

### AI agents (MCP)

`https://<host>/mcp` is an MCP server (Streamable HTTP) for AI coding agents. Connect it with an API key from **Settings → API keys**: the agent acts as the key's user, and every change it makes shows in the issue's history under that user. The endpoint accepts API keys only, not browser sessions. The **API keys** page shows both setups below with your address filled in.

The examples read the key from `YALKOS_API_KEY`; set it in the shell first:

```sh
export YALKOS_API_KEY=yal_api_...   # the key from Settings → API keys
```

**Claude Code:**

```sh
claude mcp add --transport http yalkos https://app.example.com/mcp --header "Authorization: Bearer $YALKOS_API_KEY"
```

This saves the server for you in this folder (scope `local`, the default). With `--scope project` Claude Code writes `.mcp.json` into the repository instead — then keep the key out of it with a variable:

```json
{
  "mcpServers": {
    "yalkos": {
      "type": "http",
      "url": "https://app.example.com/mcp",
      "headers": { "Authorization": "Bearer ${YALKOS_API_KEY}" }
    }
  }
}
```

**OpenCode** (`opencode.json`):

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "yalkos": {
      "type": "remote",
      "url": "https://app.example.com/mcp",
      "headers": { "Authorization": "Bearer {env:YALKOS_API_KEY}" },
      "oauth": false
    }
  }
}
```

Start OpenCode from a shell where `YALKOS_API_KEY` is set. `"oauth": false` tells OpenCode the server uses API keys, so a wrong key shows an error instead of an OAuth login.

Tools:

| Tool | Does |
| :--- | :--- |
| `list_projects` | Projects you can see, with keys and visibility; archived ones on request |
| `list_states` | Workflow states of a project in board order, with their type |
| `list_milestones` | Milestones of a project with status, progress, target date and lead |
| `list_labels` | Issue types and labels, with label groups |
| `list_users` | Active people with name, email and role; `"me": true` marks the key's owner |
| `search_issues` | Find issues by project, words, state, assignee, type, labels, milestone, priority or parent; paged |
| `get_issue` | One issue with description, sub-issues, files (the first 50, plus the total when there are more) and the latest comments |
| `list_comments` | Comments of an issue, newest page first |
| `create_issue` | Create an issue or a sub-issue |
| `update_issue` | Change fields of an issue; only the fields passed change |
| `add_comment` | Add a Markdown comment to an issue |
| `create_milestone` | Create a milestone in a project |
| `update_milestone` | Change a milestone, or pin or release its status |

Conventions: issues are named by identifier (`YLK-12`); states, labels, types, milestones and people by name (people also by email); `me` is the key's owner; `none` clears a value in updates and matches an empty one in searches. Times are UTC, written `YYYY-MM-DD HH:mm`.

### Linear-compatible API

`POST https://<host>/graphql` speaks a Linear-compatible GraphQL API, so scripts written for `@linear/sdk` work with Yalkos once `apiUrl` and the key change. Use an API key from **Settings → API keys**, sent as `Authorization: <key>` or `Authorization: Bearer <key>`.

```js
import { LinearClient } from "@linear/sdk";

const client = new LinearClient({
  apiKey: process.env.YALKOS_API_KEY,
  apiUrl: "https://tracker.example.com/graphql",
});

const me = await client.viewer;
const mine = await client.issues({ filter: { assignee: { isMe: { eq: true } } } });
```

- Tested with `@linear/sdk` 101.x and the newest release ([below](#compatibility)). The SDK requires an `https://` URL except on `localhost`.
- Names: a Team is a Yalkos project, a Project is a milestone, a WorkflowState is a state, an IssueLabel is a label (issue types are the labels of the Type group), the Organization is the workspace.
- Supported: the viewer, users, teams with their states, members and labels, workflow states, issues (read, filter, sort, search, create, update, move to another team with `teamId`, delete), comments, labels and label groups, projects with their statuses, webhooks (`webhooks`, `webhook`, `Team.webhooks`, `webhookCreate`, `webhookUpdate`, `webhookDelete`, `webhookRotateSecret`; [below](#webhooks)), and the files uploaded to an issue (read only). `issue(id:)` and `team(id:)` also take `YLK-12` and `YLK`.
- Not available: estimates, cycles, issue relations, archiving issues and link attachments. An input or filter field that is not supported is rejected with an error naming it, never ignored.
- Date filters (`createdAt`, `dueDate` and the like) take an ISO 8601 date, date-time or duration counted from now, such as `P1W`, `-P2D` or `PT36H`. Durations may use weeks, days, hours, minutes and seconds, with an optional leading `+` or `-`; months and years are rejected. Date-only fields such as `dueDate` take weeks and days only, and a result before year 1 is rejected. The weeks and days together are limited to 2 000 000 days (about 5 476 years) in either direction, and hours, minutes and seconds together to 9 223 372 036 seconds (about 292 years).
- After `deleteIssue` or `deleteProject` the deleted item can no longer be read: use `payload.success` and `payload.entityId`, not `await payload.entity`.
- Query cost: each query may cost up to 10 000 points (0.1 per field, 1 per object, times the page size for lists); the `X-Complexity` response header shows a query's cost. With the SDK's full selections keep `first` at 200 or below.
- Other tools need a configurable endpoint: `LINEAR_GRAPHQL_ENDPOINT=https://<host>/graphql` for linear-cli; SDK-based tools need `apiUrl`.
- API keys are limited to 5 000 requests per hour per user on every endpoint (`API_RATE_LIMIT`, `0` turns it off, at most 1 000 000). Responses carry `X-RateLimit-Requests-Limit`, `-Remaining` and `-Reset`; over the limit the answer is 429 with `Retry-After`.

### Projects and issues

Projects, workflow states and issues (with sub-issues) are available through the Yalkos API at `POST /api/graphql`; the schema is in `api/graphql/native/` and introspection is on. Owners and Admins manage projects and states; every user works with the issues of the projects they see and can join a workspace project and leave any project (`addProjectMember` / `removeProjectMember` with their own id). API keys can do both.

```sh
API=http://localhost:8080/api/graphql
KEY=yal_api_...

# Create a project: it gets the states Backlog, Todo (default), In Progress, Done, Canceled.
curl -s $API -H "Authorization: $KEY" -H 'Content-Type: application/json' \
  -d '{"query":"mutation { createProject(input: {key: \"YLK\", name: \"Yalkos\"}) { id key } }"}'

# Create an issue: it becomes YLK-1.
curl -s $API -H "Authorization: $KEY" -H 'Content-Type: application/json' \
  -d '{"query":"mutation($in: CreateIssueInput!) { createIssue(input: $in) { identifier state { name } } }",
       "variables":{"in":{"projectId":"<project id>","title":"First issue","priority":2,"dueDate":"2026-12-01"}}}'

# My open issues, highest priority first.
curl -s $API -H "Authorization: $KEY" -H 'Content-Type: application/json' \
  -d '{"query":"{ issues(filter: {assignee: {isMe: true}, stateType: {in: [UNSTARTED, STARTED]}}, orderBy: {field: PRIORITY}, first: 50) { nodes { identifier title priority } pageInfo { hasNextPage endCursor } } }"}'
```

- `issue(id:)` accepts a UUID or an identifier such as `YLK-1`. Identifiers keep working after the issue moves to another project or the project key changes.
- Lists are Relay connections: `first`/`after` or `last`/`before` (default 50, max 250). `issues { totalCount }` counts all matches.
- `filter: {search: "fix log"}` finds issues whose title or description has words starting with each term; an identifier such as `YLK-12` also finds that issue.
- Every change to a project, state or issue is recorded; read it with `issue { history { nodes { action actor { name } changes { field from to } } } }`.
- Validation errors carry `extensions.code: "INVALID_INPUT"`, `extensions.field`, `extensions.reason` (for example `required`, `too_long`, `taken`, `archived`) and optional `extensions.params`.

### Labels, milestones, comments and files

- **Labels** belong to the workspace: `labels`, `createLabel`, `updateLabel`, `deleteLabel`. A label with `isGroup: true` holds labels one level deep; in an `exclusive` group an issue carries at most one of its labels. The group **Type** (Bug, Feature, Task, Improvement) gives every issue its type: a new issue without one gets the default type (`labelSettings { defaultType }`, `setDefaultType`). On issues: `labels`, `type`; inputs `labelIds` (replace), `addLabelIds`, `removeLabelIds`; filters `label: {in, nin, null}` and `type: {in, null}`.
- **Milestones** belong to one project: `project { milestones }`, `milestone(id:)`, `createMilestone`, `updateMilestone`, `reorderMilestones`, `deleteMilestone`. The status follows the issues (planned → in progress → done) until set by hand; `updateMilestone(input: {statusAutomatic: true})` returns to automatic. `progress { completed total }` counts live issues, canceled ones aside. Issues have `milestone` and `milestoneId`; a moved issue leaves its milestone.
- **Comments** are flat Markdown: `issue { comments commentCount }`, `createComment`, `updateComment` (author only), `deleteComment` (author, Owner or Admin; the text is gone for good). `issue { timeline }` lists comments and changes by time.
- **Files** go over plain HTTP with a session or an API key; nothing is public:

```sh
# Upload (multipart; send issueId before the file). Without issueId the file waits for
# the issue or comment that links it, and is removed after 24 hours if nothing does.
curl -s http://localhost:8080/api/attachments -H "Authorization: $KEY" -F issueId=<issue id> -F file=@shot.png
# {"id":"…","url":"/api/attachments/…/shot.png","name":"shot.png","size":48213,"contentType":"image/png","inline":true}

curl -s -o shot.png -H "Authorization: $KEY" http://localhost:8080/api/attachments/<id>/shot.png
```

  The server detects the file type from its content. PNG, JPEG, GIF, WebP and PDF open in the browser; every other file (SVG and HTML included) downloads. Links in Markdown are stored relative (`/api/attachments/…`). Until a file is linked to an issue or comment, only its uploader can download it. `issue { attachments }` lists an issue's files, `deleteAttachment` removes one (uploader, Owner or Admin; a file not linked yet only by its uploader); `limits { maxUploadMb }` is the size limit.

### Webhooks

Owners and Admins can send changes to other services: **Settings → Webhooks**, the Yalkos API (`createWebhook` at `POST /api/graphql`) or the Linear-compatible API (`webhookCreate`). Events are issues, comments, labels and milestones (sent as `Issue`, `Comment`, `IssueLabel` and `Project`) on create, update and remove, for all projects or for one project (webhooks for all projects skip [private ones](docs/private-projects.md#webhooks)). Webhook management works with API keys too, so tools can register their own webhooks; Members cannot see or manage webhooks.

Create one in the app with **New webhook** (URL, events, an optional project, an optional secret), or from a script:

```sh
curl -s http://localhost:8080/api/graphql -H "Authorization: $KEY" -H 'Content-Type: application/json' \
  -d '{"query":"mutation($in: CreateWebhookInput!) { createWebhook(input: $in) { id secret } }",
       "variables":{"in":{"url":"https://example.com/hook","resources":["ISSUE","COMMENT"]}}}'
```

```js
import { LinearClient } from "@linear/sdk";

const client = new LinearClient({ apiKey: process.env.YALKOS_API_KEY, apiUrl: "http://localhost:8080/graphql" });
const { webhook } = await client.createWebhook({
  url: "https://example.com/hook",
  allPublicTeams: true, // or teamId: "YLK" for one project
  resourceTypes: ["Issue", "Comment", "IssueLabel", "Project"],
});
console.log((await webhook).secret); // generated when you do not pass `secret`
```

Without `secret` the server generates one (`yal_wh_…`); a secret you pass is used as is. Owners and Admins can read it on the webhook's page (hidden until **Show**) and through the API.

Requests use the Linear-compatible format, so a receiver written for it works unchanged. Each one is a `POST` with a compact JSON body (`action`, `type`, `actor`, `createdAt`, `data`, `url`, `updatedFrom` on updates, `organizationId`, `webhookId`, `webhookTimestamp`) and these headers:

| Header | Value |
| :--- | :--- |
| `Linear-Signature` | hex HMAC-SHA256 of the raw body, keyed with the webhook's secret |
| `Linear-Event` | the payload `type`: `Issue`, `Comment`, `IssueLabel` or `Project` |
| `Linear-Delivery` | delivery id; the same on every retry, so a receiver can drop duplicates |
| `Linear-Timestamp` | the body's `webhookTimestamp` (Unix ms) |
| `User-Agent` | `Yalkos-Webhook/<version>` |

Check the signature on the raw bytes, before parsing. With the SDK helper:

```js
import http from "node:http";
import { LinearWebhookClient } from "@linear/sdk/webhooks";

const handler = new LinearWebhookClient(process.env.WEBHOOK_SECRET).createHandler();
handler.on("Issue", (event) => console.log(event.action, event.data.identifier));
http.createServer(handler).listen(3000);
```

Without the SDK:

```js
import crypto from "node:crypto";

function verify(rawBody, signature, secret) {
  const expected = crypto.createHmac("sha256", secret).update(rawBody).digest("hex");
  const a = Buffer.from(expected), b = Buffer.from(signature ?? "");
  if (a.length !== b.length || !crypto.timingSafeEqual(a, b)) return false;
  const { webhookTimestamp } = JSON.parse(rawBody.toString());
  return typeof webhookTimestamp === "number" && Math.abs(Date.now() - webhookTimestamp) <= 60_000;
}
```

Every attempt gets a fresh `webhookTimestamp` and signature, so receivers may reject anything older than a minute.

What is sent and when:

| Change | `type` | `action` |
| :--- | :--- | :--- |
| Issue created, changed (moves and cascades included) or deleted | `Issue` | `create`, `update`, `remove` |
| Comment created, edited or deleted | `Comment` | `create`, `update`, `remove` |
| Label created, changed or deleted | `IssueLabel` | `create`, `update`, `remove` |
| Milestone created, changed (status included), reordered or deleted | `Project` | `create`, `update`, `remove` |

A change that cascades sends its own events: deleting a label or a milestone sends an `Issue` update for every issue that carried it. `updatedFrom` holds the previous values of the changed fields and always `updatedAt`. Events are delivered at least once and in no guaranteed order; use `data.updatedAt` to order them.

A delivery succeeds on any 2xx answer within 5 seconds; redirects are not followed and count as failures. A failed delivery is tried up to four times in total: at once, then after 1 minute, 1 hour and 6 hours. When a delivery fails all four attempts and nothing reached the receiver since it was created, the webhook is disabled; the page shows a banner, and **Enable** turns it on again (earlier deliveries are not resent). The webhook's page lists its newest 50 deliveries with status, response, attempts and error, and the same list is available as `Webhook.deliveries` in the Yalkos API. **Send test** posts a signed test delivery (`type: "WebhookTest"`, `action: "test"`) straight away; it works for disabled webhooks, appears in the log and never disables a webhook. **Rotate secret** replaces the secret at once; update the receiver as well, because deliveries signed with the new secret fail on the old one.

Destinations: `http` or `https` URLs. Webhooks may point at private networks (a receiver on the same host or LAN); `WEBHOOK_ALLOW_PRIVATE=false` forbids loopback and private ranges. Link-local and cloud metadata addresses (such as `169.254.169.254`) are always refused, the address is checked when the connection is made (so DNS tricks do not help), redirects are not followed and proxy settings from the environment are ignored. A workspace can have at most 50 webhooks. Changes to webhooks themselves are not recorded in issue history and send no webhooks.

### Import from Plane

`yalkos import plane` copies a Plane workspace into Yalkos through the Plane API (v1): projects, states, labels, modules (as milestones), issues with their parents, comments and files, with Plane's authors, numbers and times. Run it next to a running, set up Yalkos; it uses the same database and `DATA_DIR` as `serve`.

```sh
export PLANE_API_KEY=plane_api_…        # Plane → Profile settings → API tokens
docker compose exec -e PLANE_API_KEY app /yalkos import plane \
  --url https://plane.example.com --workspace my-team --dry-run
# then the same without --dry-run
```

`--dry-run` reads Plane, prints what would be created and skipped, and writes nothing. `--project KEY` (repeatable) chooses projects by Plane identifier; the default is all. `--as <email>` names the Yalkos user recorded as the actor (default the Owner). `--report <file>` also writes the report as JSON. The key is read only from the environment, never from a flag. Exit code: 0 finished (skipped items are in the report), 1 stopped (network, conflict, database, another import running, Yalkos not set up), 2 wrong usage (missing key, unknown flag or project).

- The key's owner must be a member of every project to import. Without `--project`, projects the owner is not a member of are skipped and listed; naming one with `--project` is an error.
- Plane allows 60 API requests a minute per key, and an import needs about 4 per issue (about 1 hour for 1000 issues). On self-hosted Plane set `API_KEY_RATE_LIMIT` (for example `600/minute`) in the environment of the API service and recreate its container for the import (`docker compose up -d api`; `docker compose restart` keeps the old value).
- Running it again adds what is new in Plane (projects, issues, labels, milestones, and new comments on issues changed in Plane) and never changes what was imported; nothing new goes into a project archived in Yalkos (it is listed in the report). A stopped run, Ctrl+C included, continues where it stopped. A Plane number already used in Yalkos gets the next free number and is listed in the report.
- A secret Plane project is imported as private; its members are the Plane members and the actor of the import, as for every imported project. A project whose visibility Plane does not report is imported as private too, and listed. An issue of a private project whose assignee cannot see the project (no member, no Owner or Admin) is imported unassigned and listed. Running the import again never changes the visibility of a project; it lists the secret Plane projects that the whole workspace can see in Yalkos. Relation text in issue descriptions may still name keys of private projects, and labels are shared by the whole workspace.
- Plane users without a Yalkos account are created disabled; enable them in **Settings → Members** and set a password with `yalkos user set-password`.
- Not imported: archived Plane projects, cycles (counted in the report), estimates, triage states, archived and draft work items, pages and views. An issue keeps only its first assignee and its first module; the other assignees and modules and work item start dates are dropped and listed in the report. Links and relations become text sections in the issue description; milestone start dates are dropped.
- Network: private-network addresses are reachable only on the Plane host itself. A file whose redirect leads to a private address on another host is refused and listed as failed; public storage hosts are followed. The import ignores `HTTP_PROXY` and `HTTPS_PROXY`. Link-local and cloud metadata addresses are always refused. Files larger than `MAX_UPLOAD_MB` are skipped and listed.

### Compatibility

Yalkos serves a Linear-compatible API at `/graphql` and sends webhooks in the Linear-compatible format. Two scripts check this against a fresh instance: one drives the official `@linear/sdk` client, the other receives webhooks with the SDK's `LinearWebhookClient` and with a hand-written signature check. Both live in `compat/`.

| Checked | When | Blocks pull requests |
| :--- | :--- | :--- |
| `@linear/sdk` 104.2.0 (pinned in `compat/package.json`) | every pull request and push to `main` (job `compat`) | yes |
| the newest `@linear/sdk` on npm | every day (workflow *Compat (latest SDK)*, in a container that gets no runner token) | no; opens an issue, closes the issues of older versions |

Older SDK versions are not tested: the pinned and the newest version are the whole policy.

Run it yourself:

```sh
make db-up          # the PostgreSQL the checks use (Docker); for another server run
                    # TOOLS=host COMPAT_DATABASE_URL=postgres://... make compat instead
make compat         # the pinned SDK
make compat-latest  # the newest SDK, installed in a throwaway copy; the lockfile is never touched
```

It needs Go, Node.js 24, pnpm and the `psql` client. Each run builds `bin/yalkos-host`, starts it on a private database that is dropped afterwards, and prints one line per step and a result. `COMPAT_PNPM` sets the pnpm command (default `pnpm`), `COMPAT_SDK_VERSION` the version for `make compat-latest` (default `latest`), `COMPAT_KEEP=1` keeps the database, `COMPAT_DEADLINE_MINUTES` bounds the whole run (default 12; a run past it ends as `TOOLING`), and `COMPAT_REPORT_DIR` sets where the report goes (default: a new temporary directory, printed at the end).

Results:

| Result | Meaning | Pull request check |
| :--- | :--- | :--- |
| `OK` | every step passes | green |
| `INFO` | the SDK changed outside what Yalkos supports; Yalkos is not affected | green |
| `DRIFT` | the SDK asks for a field, argument or type Yalkos does not have yet | red |
| `BREAK` | Yalkos answers differently than the SDK expects: a validation error of another kind, a failed scenario step, a changed webhook behavior | red |
| `TOOLING` | the check itself did not run (nothing extracted, install failed, a stage without steps) | red |

A red `compat` check on a pull request means the change broke what the pinned SDK relies on; the step list in the job summary names the failing step. The daily run reports `DRIFT`, `BREAK` and `TOOLING` as one issue per SDK version, titled `[compat] @linear/sdk <version>: <RESULT>`; it adds a comment when the result changes and closes the issue when the version passes. The workflow executes the newest SDK in one job and manages issues in a separate job that only reads the report.

Bumping the pin, when a new version appears:

1. Result `OK`: change `@linear/sdk` in `compat/package.json`, update `compat/pnpm-lock.yaml` (`pnpm --dir compat install`) and the version in this section.
2. Result `DRIFT`: first add what is missing in a normal pull request, then bump.
3. Result `BREAK`: decide in the issue whether it is a Yalkos bug or an SDK change Yalkos does not follow.

## Using Yalkos

- **My issues** lists everything assigned to you, grouped by state type. Each project has a **list** (grouped by state, sub-issues nested under their parent) and a **board** (one column per state; drag cards between columns or within one).
- Filters and display options live in the URL, so a filtered view can be bookmarked or shared.
- The issue page edits the title and the Markdown description in place; properties (state, type, labels, milestone, priority, assignee, due date, parent, project) open a picker. Moving an issue to another project gives it a new identifier and removes its milestone; old identifiers and old project keys keep working as links.
- Paste or drop a screenshot into a description or comment to upload it; drop files anywhere on an issue page or use **Attach file** to add them to its **Attachments**. `YLK-12` in any text links to that issue; `@` in an editor mentions a member.
- Images in Markdown load only from Yalkos itself; an image from another site is shown as a link instead, so that site does not learn the viewers' IP addresses, browsers or read times (tracking pixels). Open such an image through its link.
- Comments and changes share one timeline under the issue. `Cmd/Ctrl+Enter` posts a comment; an unsent comment is kept as a draft in the browser.
- Each project has **Milestones** (drag to reorder) with progress, target date and lead; a milestone's page lists its issues. Labels, groups and the default type are under **Settings → Labels**.
- `Cmd+K` (`Ctrl+K` on Windows and Linux) opens the command palette: search issues by text, type an identifier such as `YLK-12` to open it, jump to a project, or change the open issue.
- **Browse projects** lists the projects you can see; join or leave them there. Owners and Admins create projects and manage states, members and archiving under the project's **Settings**.
- **Private projects**: seen only by their members, Owners and Admins; see [docs/private-projects.md](docs/private-projects.md).
- **Notifications**: an inbox with a live unread count, and email or Telegram, Discord, ntfy, Slack-compatible and signed webhook messages for assignments, mentions, comments, state changes and due dates, batched per person; see [docs/notifications.md](docs/notifications.md).
- Theme: System, Light or Dark from the user menu at the bottom of the sidebar.

Keyboard shortcuts (shortcuts follow the physical key, so they work with any keyboard layout; `?` shows them in the app):

| Key | Where | Action |
| :--- | :--- | :--- |
| `Cmd/Ctrl+K` | anywhere | Command palette |
| `/` | anywhere | Search issues |
| `C` | anywhere | Create issue (in the current project, or as a sub-issue on an issue page) |
| `J` / `K` | list, board | Next / previous issue |
| `H` / `L` | board | Previous / next column |
| `Enter` | list, board | Open the selected issue |
| `X` | list, board | Select for bulk changes (state, assignee, priority, delete) |
| `S` / `A` / `P` | selected or open issue | Change state / assignee / priority |
| `T` / `M` | selected or open issue | Set type / milestone |
| `L` | list, issue page | Add a label |
| `E` | issue page | Edit the description |
| `F` | list, board | Focus the text filter |
| `[` | anywhere | Collapse the sidebar |
| `?` | anywhere | Shortcuts help |
| `Esc` | anywhere | Close the dialog, clear the selection, go back from an issue |

## Development

Requirements: **Docker only** (with the Compose plugin). Go 1.26, Node.js 24, pnpm, air and golangci-lint are installed in the development images, so nothing else needs to be installed locally.

```sh
make dev     # build the images and start PostgreSQL + Go + Vite + Mailpit
```

Open http://localhost:5173. The first run builds the images (a few minutes); later runs are fast. Saving a Go or SQL file rebuilds and restarts the server with [air](.air.toml); saving a frontend file hot-reloads it in Vite. The Go server serves the API on :8080 and Vite on :5173 proxies `/api`, `/graphql`, `/healthz` and `/readyz` to it. Uploaded files appear in `./data`. Every email the app sends (invites, password resets, test emails) is caught by [Mailpit](https://mailpit.axllent.org) at http://localhost:8025; nothing leaves the machine.

Optional settings live in `deploy/.env` (copy `deploy/.env.example`): the database password and the four ports. The defaults work without a file.

| Command | What it does |
| :--- | :--- |
| `make dev` / `make up` | Build and start PostgreSQL, the Go server, Vite and Mailpit in Docker |
| `make stop` / `make down` | Stop the stack / stop and remove its containers (data is kept) |
| `make restart` / `make rebuild` | Restart the containers / rebuild the images and recreate them |
| `make ps` / `make logs` | Show container state / follow all logs |
| `make logs-app` / `make logs-web` / `make logs-db` | Follow one service's logs |
| `make shell` / `make web-shell` | Open a shell in the Go / Node container |
| `make db-up` / `make db-down` | Start / stop only PostgreSQL |
| `make db-shell` / `make db-logs` | Open psql in the development database / follow its logs |
| `make migrate-up` / `make migrate-down` | Apply pending migrations / roll back the most recent one |
| `make migrate-status` | Show migration status of the development database (`serve` also applies migrations on start) |
| `make build` | Build the frontend and `bin/yalkos` with the UI embedded (in containers) |
| `make docker` | Build the production `yalkos:dev` image |
| `make generate` | Regenerate sqlc, gqlgen and web GraphQL types after editing `api/graphql/**` or `db/queries/**` |
| `make check-generated` | Fail if generated code is out of date |
| `make lint` | golangci-lint and oxlint in containers |
| `make check` | `lint` and `check-generated` together |
| `make fmt` | Format Go code |
| `make test` | Go tests (with `-race`, against PostgreSQL in Docker) and frontend tests |
| `make test-go` / `make test-web` | Only the Go tests / only the frontend tests |
| `make compat` / `make compat-latest` | SDK and webhook compatibility checks against a local build, with the pinned / the newest `@linear/sdk` (needs Go, Node 24, pnpm, `psql`) |
| `make clean` / `make clean-all` | Remove build outputs / also remove dev caches |

Run `make` with no target to list everything by group (`NO_COLOR=1` turns colors off). The `.githooks/` directory holds the maintainer's opt-in local hooks.

The stack is defined in `deploy/docker-compose.yml` plus `deploy/docker-compose.dev.yml`; the development images are the `dev` and `web-dev` stages of `deploy/Dockerfile`. If you do have a local Go/Node toolchain and prefer it for the one-off commands (`generate`, `lint`, `test`, `build`), add `TOOLS=host`:

```sh
make lint TOOLS=host
```

CI uses `TOOLS=host` as well. `make dev` always runs in Docker.

`make build` and `make docker` produce artifacts for deployment: the build itself runs in the Linux development container, so `bin/yalkos` is a Linux binary (use `make dev` for local work).

The server's configuration variables are listed in [docs/install.md](docs/install.md#configuration).

To run a locally built image with the release compose file, build it with `make docker`, tag it with `docker tag yalkos:dev ghcr.io/askuksov/yalkos:local`, then start it in a separate directory holding a copy of `deploy/docker-compose.yml` and a `.env` with `YALKOS_DB_PASSWORD`:

```sh
YALKOS_VERSION=local YALKOS_PORT=8081 docker compose -p yalkos-local up -d
```

`-p yalkos-local` keeps it from reusing the containers and volumes of `make dev` (both use the project name `yalkos` by default), and `YALKOS_PORT=8081` avoids port 8080, which `make dev` holds.

`deploy/docker-compose.yml` now pulls the published image instead of building it, so `cd deploy && docker compose up -d` from a clone no longer builds from source; use `make docker` and the command above to run your own build. The data volumes are unchanged.

Local ports used by `make dev` / `make test`, override if they are taken:

| Variable | Default | Used for |
| :--- | :--- | :--- |
| `YALKOS_PORT` | `8080` | Go server |
| `YALKOS_WEB_PORT` | `5173` | Vite dev server (127.0.0.1 only) |
| `YALKOS_DB_PORT` | `54320` | PostgreSQL container |
| `YALKOS_MAIL_PORT` | `8025` | Mailpit web UI (127.0.0.1 only) |

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Contributors sign the [Contributor License Agreement](CLA.md) once, on their first pull request.

## License

Yalkos is licensed under the [GNU Affero General Public License v3.0 only](LICENSE) (AGPL-3.0-only).

Versions 0.1.3 and earlier were released under the MIT License, and those releases stay under it.
