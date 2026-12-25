# Notifications

Yalkos tells people about changes to the issues they follow: in an inbox inside the app, by email and in places of their own, called channels (Telegram, Discord, ntfy, Slack-compatible chats and signed webhooks). Everyone chooses for themselves what goes where. An administrator only has to set up email and, for Telegram, the instance's bot; see the [installation guide](install.md#configuration).

All dates and times in notifications are UTC.

## What you are told about

Only people who can see an issue are notified about it; see [Private projects](private-projects.md).

| Category | Events |
| :--- | :--- |
| Assignments | an issue is assigned to you, or taken from you |
| Mentions | someone mentions you (`@` in a description or comment) |
| Comments | a new comment on an issue you follow |
| State changes | the state of an issue you follow changes |
| Due dates | the due date of an issue assigned to you or that you follow is tomorrow, or has passed |

- Your own actions never notify you, also when you act through your API key or an AI agent over MCP.
- A due-date check runs hourly. An overdue notice is sent only within 7 days after the due date, so an old backlog does not flood anyone. Finished and canceled issues are skipped.
- Assignments and mentions reach you even when you do not follow the issue. Comments and state changes need a follow. Due-date reminders go to the assignee and the followers, so the assignee gets them also after unfollowing.
- When one change would give you several events on an issue, you get the most specific one: a mention beats an assignment, an assignment beats a comment, a comment beats a state change.
- A state change caused by moving an issue to another project or by deleting a workflow state sends no state notification, and imports from Plane send no notifications.

## Following issues

You follow an issue automatically when you create it, are assigned to it, are mentioned in it or comment on it. **Follow** at the top of an issue page switches it by hand (it shows as pressed, with a ringing bell, while you follow the issue), and **Unfollow issue** is in the menu of an inbox row. An issue you unfollowed stays unfollowed: nothing re-follows it for you, apart from an assignment or a mention, which still reach you.

Issues that existed before notifications were introduced have their creator, assignee and commenters as followers.

## Inbox

**Inbox** in the sidebar shows the issues with news for you, newest first, one row per issue: the latest event ("Bob via MCP changed state Todo → In Progress") and "+2 more" when there are older ones. The badge on the sidebar item counts issues with unread events and updates live, in every open tab.

- Opening a row opens the issue and marks the row read. The row menu has **Mark unread** and **Unfollow issue**; **Mark all read** clears the list.
- **Unread** and **All** switch the view. Read notifications are removed after 90 days; unread ones stay.
- Notifications of deleted issues are hidden.

The same data is available in the native Yalkos GraphQL API (`inbox`, `inboxUnreadCount`, `markInboxRead`, `markInboxUnread`, `markAllInboxRead`, `subscribeToIssue`, `unsubscribeFromIssue`, `notificationSettings`, `setNotificationPref` and `viewerSubscribed` on an issue). Notifications are not part of the Linear-compatible API or the MCP tools.

## Settings

**Settings → Notifications** (every member) has a table of the five categories against the places they can go: Inbox, Email and one column per channel. Tick what you want. Defaults:

| Category | Inbox | Email | A new channel |
| :--- | :--- | :--- | :--- |
| Assignments | on | on | on |
| Mentions | on | on | on |
| Comments | on | off | off |
| State changes | on | off | off |
| Due dates | on | on | on |

The Email column is disabled when the server has no email configured.

## Batching

Email and channel messages are batched per person, not per issue. A message goes out when nothing new has arrived for 2 minutes, and at the latest 10 minutes after the first change. Moving 50 issues therefore gives one email and one message per channel, listing up to 20 issues and then "and N more in your inbox". Each message names who did what ("Anna assigned you", "Bob via MCP changed state Todo → In Progress", a 200-character excerpt of a comment) and links to the issue.

Anything you read in the inbox before the message is built is left out of it. Notifications of the inbox itself are immediate.

## Channels

**Channels → Add channel** creates one; a person can have up to 10. Each channel has **Send test** (sends one test message and shows the result), **Rename**, **Remove**, and shows when it last sent and its last error. A failed message is tried up to 5 times with growing pauses, then dropped. Each channel gets its own column in the settings table.

Channels belong to the person who made them; nobody else, administrators included, can see or use them. Addresses and tokens are write-only: after saving, the page shows only a shortened form such as `discord.com/api/webhooks/…`. Managing channels needs a signed-in browser session; API keys cannot do it.

The address of a channel must be an `https` URL. By default, addresses on loopback and private networks are refused; the administrator can allow them with `NOTIFICATION_ALLOW_PRIVATE=true`, which also allows `http`. This is for a self-hosted ntfy, Mattermost or webhook receiver on the same network. Link-local and cloud metadata addresses are always refused. Redirects are not followed.

When a channel fails, the page shows a short fixed reason: `address not allowed`, `host not found`, `connection refused`, `TLS error`, `timed out`, `connection failed`, or `HTTP <code> <text>` when the receiver answered with an error. What the receiver says is not shown or logged, because it may contain secrets.

### Telegram

Available when the administrator has set up the instance's bot ([Telegram bot](install.md#telegram-bot)); otherwise the button is hidden.

1. **Connect Telegram** opens the bot in Telegram (`t.me/<bot>?start=<code>`).
2. Press **Start** in the chat. The bot answers "Connected to Yalkos as <your name>", and the channel appears in your settings. The link works once and expires after 15 minutes; the bot says so when you use an old one, and **Connect Telegram** makes a new one.
3. To disconnect, send `/stop` to the bot or remove the channel in settings.

Only private chats work; messages in groups are ignored. If you block the bot, the channel shows an error until you remove it.

### Discord

1. In Discord: channel settings → Integrations → Webhooks → New Webhook → **Copy Webhook URL**. Messages contain issue titles, so pick a channel that only the right people can read.
2. Add a channel of type **Discord** and paste the URL.

@-mentions in titles and comments are neutralized, so a message never pings anyone.

### ntfy

Add a channel of type **ntfy** with a topic (1 to 64 letters, digits, `-` or `_`). The server is `https://ntfy.sh` unless you enter your own; an access token is optional and is sent as `Authorization: Bearer`. On a public server anyone who knows the topic can read it, so choose a hard-to-guess name. The notification title is the first line, and tapping it opens the issue (or the inbox when there are several).

### Slack-compatible

Add a channel of type **Slack-compatible** and paste an incoming webhook URL from Slack, Mattermost or Rocket.Chat. The message is sent as `{"text": …}` in Slack `mrkdwn`. `@` signs are neutralized, so `@channel` and `@here` in a title ping nobody.

### Webhook

A generic, signed JSON `POST` to your own receiver, for automation. Creating the channel shows its signing secret once; copy it then. It cannot be shown again, so remove the channel and create a new one if it is lost.

```json
{
  "type": "notifications",
  "recipient": { "id": "…", "email": "ann@example.com", "name": "Ann" },
  "issues": [
    {
      "identifier": "YLK-12",
      "title": "Fix the login page",
      "url": "https://yalkos.example.com/issue/YLK-12",
      "events": [
        { "kind": "assigned", "actor": "Bob", "via": "web", "at": "2026-12-23T10:14:00Z", "data": {} },
        { "kind": "state", "actor": "Bob", "via": "mcp", "at": "2026-12-23T10:15:00Z",
          "data": { "from": "Todo", "to": "In Progress" } }
      ]
    }
  ],
  "more": 0,
  "sentAt": "2026-12-23T10:17:00Z"
}
```

- `kind` is `assigned`, `unassigned`, `mentioned`, `comment`, `state`, `due_soon`, `overdue` or `test` (**Send test**: one event, in an issue with an empty identifier).
- `actor` is the name of the person who acted, and `via` tells where the change came from (`web`, `mcp`, `api` or `cli`); both are missing for due dates.
- `data` holds `from` and `to` (state names), `excerpt` (comment text, up to 200 characters) or `due` (the due date) when they apply, and is `{}` otherwise.
- `issues` has up to 20 entries; `more` counts the issues left out.
- The request has `Content-Type: application/json`, and the header `Yalkos-Signature` holds the lower-case hexadecimal HMAC-SHA256 of the exact request body, keyed with the secret. Compare it in constant time:

```js
import { createHmac, timingSafeEqual } from "node:crypto";

function verify(secret, rawBody, signature) {
  const expected = createHmac("sha256", secret).update(rawBody).digest("hex");
  return (
    signature.length === expected.length &&
    timingSafeEqual(Buffer.from(signature), Buffer.from(expected))
  );
}
```

Answer with any `2xx` status within 10 seconds. A `4xx` answer (other than 408 and 429) is not retried.

## Administrator notes

- Email notifications are sent through the same outbox as invites, so they need `SMTP_HOST` ([Email](install.md#email)).
- `NOTIFICATION_ALLOW_PRIVATE` (default `false`) decides whether channels may point at private networks; it does not affect the workspace's own [webhooks](../README.md#webhooks), which have `WEBHOOK_ALLOW_PRIVATE`.
- Telegram needs `TELEGRAM_BOT_TOKEN` and outgoing access to `api.telegram.org`; see [Telegram bot](install.md#telegram-bot).
- Old read notifications are removed daily after 90 days.
