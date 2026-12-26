# Private projects

A project is either visible to the **workspace** (everyone sees it and may join) or **private**. Owners and Admins choose when they create a project, or later under **Settings → General** of the project. Projects are workspace-visible unless someone makes them private; a lock marks the private ones in the app.

## Who sees what

A private project is seen by its members and by every Owner and Admin. For everyone else it, and everything in it (issues, comments, files, milestones, states, history, git links), behaves as if it did not exist. This holds in the app, both APIs and MCP, search and the command palette, file downloads, notifications, live updates and webhooks. A former identifier of an issue that was moved out of a private project does not resolve for them either.

User names and labels are shared by the whole workspace and stay visible to everyone.

In a private project an issue can only be assigned to someone who sees the project, a milestone can only be led by such a person, and mentioning someone who does not notifies nobody.

## Membership

| | Workspace project | Private project |
| :--- | :--- | :--- |
| Join by yourself | everyone | no |
| Add another user | Owners and Admins | any member, Owners and Admins |
| Remove another user | Owners and Admins | Owners and Admins |
| Leave | everyone | everyone |

Owners and Admins are not added to private projects automatically: they see them all anyway, and may join any of them. The last member may leave a private project; Owners and Admins still see it.

Other settings (states, archiving, visibility and so on) and webhooks remain for Owners and Admins only, members of the project included.

## Changing visibility

Only Owners and Admins change it. Before the change, the app asks for confirmation.

- **To private**: the members stay, and you are added if you are not one. The confirmation says how many people will lose access, how many issues will be unassigned and how many milestones will lose their lead.
- **To workspace**: everyone sees the project and its issues again. Membership does not change.

People also lose access when they are removed from a private project or leave it, and when an Owner or Admin who is not a member becomes a Member. In each case, and when a project is made private, the issues of that project assigned to someone who can no longer see it are unassigned, and its milestones led by such a person lose their lead, with an entry in each history.

## Moving issues

To move an issue into a private project you have to see that project. An assignee of the issue or of its sub-issues who does not see it is unassigned. The move dialog names them and says how many followers will lose access.

## Notifications and live updates

- Followers who lose access stay subscribed but are told nothing while they cannot see the issue.
- Their inbox hides the notifications about it. Hidden unread notifications stay and come back with access. Read notifications are removed 90 days after they were read, as usual, also while hidden.
- Notifications about it that are not yet sent out in a [batch](notifications.md#batching) are dropped. A message already handed over for email or channel delivery may still go out.
- Open pages receive live updates only for projects their user can see.

See also [Notifications](notifications.md).

## Webhooks

A webhook for all projects does not receive the events of private projects. To get them, create a webhook for that private project.

Which webhooks get an event is decided when it happens. A delivery queued while the project was still visible to the workspace, and still pending or retrying when it becomes private, is sent with its stored payload.

- An issue moved into a private project is reported only to that project's webhooks, not to webhooks for all projects or for the project it came from.
- An issue moved out of a private project is reported to webhooks for all projects without the private project's details: its previous project, number, state, completion and cancellation times, milestone, parent and an assignee who lost it in the move are left out.

## APIs and MCP

API keys act as their user, so the same rules apply to the Yalkos API, the Linear-compatible API and MCP. Reading or changing something in a private project you cannot see answers "not found". Actions reserved for Owners and Admins answer "forbidden" to Members in the same way for every project.

In the Yalkos API, `Project.visibility` is `WORKSPACE` or `PRIVATE`; `createProject` and `updateProject` take `visibility`, and `Project.accessImpact` says what a change would take away.

The Linear-compatible API reports projects as teams:

| Field of `Team` | Workspace project | Private project |
| :--- | :--- | :--- |
| `private` | `false` | `true` |
| `visibility` | `public` | `private` |

`viewerMembership` is set when you are a member. `viewerCanJoin` and `viewerCanLeave` follow the [membership rules](#membership): in a private project only Owners and Admins can join by themselves. Both are `false` for an archived team.

A [Plane import](../README.md#import-from-plane) creates secret Plane projects as private. An imported issue of a private project whose Plane assignee cannot see the project is left unassigned, and an imported milestone whose Plane lead cannot see it is left without a lead; both are listed in the report.

## History

Issue history may mention a private project, for example after an issue was moved out of it. People who cannot see that project read "Private project" instead of its key, and generic placeholders instead of the names of its states, milestones and parent issues. The key of a deleted project reads the same way for everyone except Owners and Admins.
