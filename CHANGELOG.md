# Changelog

All notable changes to this project are documented in this file.
The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]


### Fixed

- A long row of labels on a board card no longer wraps the due date; the labels are shortened instead.
- The button that clears the due date of an issue no longer runs past the edge of the page.
- The shell command on the API keys page has a title like the other snippets.
- Pressing Esc repeatedly no longer closes a dialog while it is saving.
- During two-factor sign-in the switch to a recovery code is disabled while a code is being checked.

## [0.1.10] - 2027-01-01

### Added

- Two-factor authentication with an authenticator app: every user can turn it on under **Settings → Security**, with recovery codes and security emails, and the Owner can require it for everyone. See [docs/two-factor.md](docs/two-factor.md).
- New setting `SECRET_KEY_FILE` (`YALKOS_SECRET_KEY_FILE` with compose): the key that protects two-factor data; two-factor authentication is unavailable without it. An existing install needs the new `docker-compose.yml`, which passes the setting on.
- `yalkos user reset-2fa --email <email> | --all` turns two-factor authentication off for a locked-out user, or for everyone when the key is lost.

### Changed

- In a private project only people who can see it can lead its milestones; a lead who loses access is removed from the milestone, and the confirmations say how many milestones lose their lead. `yalkos import plane` leaves such leads out and lists them in the report.
- The Yalkos API's `login` and `resetPassword` return `SignInResult`: either the signed-in user or, with two-factor authentication on, a `twoFactorChallenge` to send with `verifyTwoFactor`.

### Fixed

- A webhook delivery whose attempt took longer than its retry wait is retried right away instead of on a slower fallback schedule.
- Webhooks for all projects no longer receive the previous completion and cancellation times or the removed assignee of an issue moved out of a private project.

## [0.1.9] - 2026-12-26

### Added

- Private projects: Owners and Admins can make a project visible only to its members, Owners and Admins, who alone see it and its issues in the app, the APIs, MCP, notifications, live updates and webhooks; any member can invite others. See [docs/private-projects.md](docs/private-projects.md).
- The Yalkos API has `Project.visibility` and `Project.accessImpact`; the Linear-compatible API reports private projects as private teams.

### Changed

- `yalkos import plane` imports secret Plane projects as private.
- Mentioning or assigning someone who cannot see an issue no longer subscribes them to it.
- A Member who changes the membership of others in a project that does not exist gets "not found" instead of "forbidden".

### Fixed

- Webhook deliveries, emails, notifications and git hosting events interrupted by a crash or restart are retried instead of staying stuck.

## [0.1.8] - 2026-12-24

### Added

- An inbox lists notifications about issues you follow, with a live unread count in the sidebar; any issue can be followed or unfollowed from its page.
- Notification settings choose what goes to the inbox, email and personal channels — Telegram (through the instance's bot), Discord, ntfy, Slack-compatible and signed webhooks; changes are batched into one message.
- New settings: `TELEGRAM_BOT_TOKEN` (or `TELEGRAM_BOT_TOKEN_FILE`) turns on the instance's Telegram bot, and `NOTIFICATION_ALLOW_PRIVATE` lets notification channels reach addresses on a private network (off by default).

## [0.1.7] - 2026-12-20

### Added

- Boards, issue lists and issue pages update live when someone else, an agent or a git hosting changes them; changed cards and rows are highlighted and the issue page shows who changed it and how (for example "via MCP").

### Fixed

- When the server is briefly unreachable (for example during an upgrade), open tabs keep showing their data with "Reconnecting…" in the sidebar instead of an error page, and recover by themselves; issue, project and milestone pages keep unsaved edits through a failed background refresh.

## [0.1.6] - 2026-12-16

### Added

- Labels can be set in the New issue dialog, including creating a new label from the picker.
- A milestone can be chosen in the New issue dialog, and a new one can be created from the milestone picker there and on the issue page.
- The GraphQL issue filter takes `parentState`, the state of the parent issue.

### Changed

- In the GraphQL API, `createIssue` with an explicit `milestoneId: null` now creates a sub-issue without a milestone; leaving the field out still gives it the parent's milestone.

### Fixed

- Clients built on `@linear/sdk` 104 can load teams again: `Team.pinnedResources` and `Team.resourceSections` are answered, always empty.
- Pickers stay inside the window, including in the New issue dialog, and long issue identifiers in the parent picker no longer wrap.
- With sub-issues nested, an open sub-issue of a parent in another state is listed and counted in its own state group, with its parent shown next to it.
- While scrolling a long group in the issue list, its header stays visible under the page header.

## [0.1.5] - 2026-12-14

### Added

- Email over SMTP, configured with `SMTP_*` variables (`YALKOS_SMTP_*` with Docker Compose). Invites can go to an email address, users reset a forgotten password from the login page with a link that works once within one hour, and admins check the settings with a test email under **Settings → Email**. Without SMTP, invites and password resets work as before.

### Changed

- The web UI is served compressed with brotli or gzip, depending on what the browser accepts; the main script goes over the wire about four times smaller.
- Git hosting pings no longer use the hourly event budget; they have their own limit of 60 an hour.
- Built with Go 1.26.12 and golang.org/x/net 0.64.0, which fix security issues in the HTTP server and multipart parsing.

### Fixed

- A GitHub commit status and a workflow run with the same name no longer replace each other in the CI result.
- A GitLab pipeline reported as pending after it started running no longer shows as queued.
- Closing or merging a GitLab merge request whose last commit is missing from the webhook is no longer lost.
- A Bitbucket build status whose commit link has an uppercase hash now attaches to its commit.
- Invite and password reset links typed with capital letters no longer put their token into the server log.

## [0.1.4] - 2026-12-07

### Added

- Git hosting integration with GitHub, GitLab, Bitbucket and Forgejo. Admins create a connection under **Settings → Integrations** and add its webhook URL and secret to a repository or an organization; the page shows the setup steps for each hosting. Branches, commits and pull requests that mention an issue key or link to an issue, a milestone or a comment show up there, with the pull request state (open, merged, closed) and the CI result. Each connection lists its recent events and why an event was ignored or dropped. Linked activity is also available in the Yalkos API, the Linear-compatible API and MCP.
- Comments have a Copy link button; the link uses the instance's public address.
- Project icons: pick an icon from a searchable library; projects show their icon wherever they are listed.
- The color palette has the browser's color picker, with an eyedropper where the browser supports one.

### Changed

- Yalkos is now licensed under the GNU Affero General Public License v3.0 only (AGPL-3.0-only) instead of the MIT License. Versions 0.1.3 and earlier stay under the MIT License.
- Contributors sign a [Contributor License Agreement](CLA.md) on their first pull request; see [CONTRIBUTING.md](CONTRIBUTING.md).
- The theme switcher sits next to the user menu in the sidebar instead of inside it.
- The new label form is at the top of the Labels page.
- The milestone list shows the target date before the progress bar.
- Revoking an API key or an invite has clearer focus, labels and error messages.

### Fixed

- The arrow of select fields no longer touches the border.
- Name cells in settings tables keep room for at least 12 characters.

## [0.1.3] - 2026-11-30

### Changed

- The API keys and Members settings pages use the same layout as the Webhooks pages: bordered tables, forms on one line, and copyable commands in frames with Copy next to them.
- Revoking an API key asks for confirmation.

### Fixed

- Long names without spaces wrap in settings tables and dialog titles instead of widening them.

## [0.1.2] - 2026-11-29

### Fixed

- The text of the submit button on the sign-in, setup and invite pages is centred.
- The items of an open project in the sidebar no longer run together when two of them are highlighted.

## [0.1.1] - 2026-11-28

### Fixed

- Import from Plane:
  - A Type label (bug, feature, improvement) that loses to another Type label on an issue and had to be renamed is found again on a re-run instead of being created once more (`feature (2)`, `feature (3)`, …). A workspace imported with 0.1.0 gets one more copy on the first re-run that needs it.
  - The 20-label limit counts only the labels an issue actually gets, after labels deleted in Yalkos; a label left out because its exclusive group already has one on the issue is listed in the report.
  - Copied images are linked under their file name; images inside very large tables and in text that falls back to plain lines are kept; mentions no longer run into the next word; an empty-looking HTML description no longer hides the plain one.
  - The report counts the labels created and already imported and marks the projects a run created; cut names of users and projects imported before are not listed again; a changed issue deleted in Yalkos no longer hides another changed issue with the same key.
  - An attachment written by an import no longer loses its file to the server's attachment cleanup running at the same time; an import that finds its stored file gone stops and asks to run again.

## [0.1.0] - 2026-11-27

First release.

### Added

- Web app: My issues, project list and board with drag and drop, issue page with Markdown, filters and display options in the URL, `Cmd/Ctrl+K` command palette, keyboard shortcuts, light and dark themes.
- Projects with their own states, members and archiving; issues with sub-issues, priority, assignee, due date, type and labels; issue history; moving issues between projects.
- Milestones with target dates, progress and ordering; workspace-wide labels with groups; comments with mentions; file attachments and pasted screenshots.
- First-run setup, email and password sign-in, invite links, Owner/Admin/Member roles, personal API keys.
- Yalkos GraphQL API at `/api/graphql`.
- Linear-compatible GraphQL API at `/graphql` for existing scripts and tools; checked on every change with `@linear/sdk` 103.0.0.
- Webhooks in the Linear-compatible format with signatures, retries, a delivery log, test deliveries and secret rotation.
- MCP server at `/mcp` for AI agents such as Claude Code and OpenCode.
- `yalkos import plane`: import of a Plane workspace (projects, states, labels, modules as milestones, issues, comments, files).
- Docker image `ghcr.io/askuksov/yalkos` for amd64 and arm64, a compose file, `yalkos healthcheck`, `TRUSTED_PROXIES` for reverse proxies, and install documentation.

### Known limitations

- One workspace per instance; no email (invites and password resets are links and server commands); English interface only.
- No cycles, estimates, custom fields, saved views, notifications or private projects.
- Import from Plane: follow-ups are tracked in #55.
