# klax

`klax` is a messenger bridge for coding agents. It connects Telegram, MAX, VK, and Yandex Messenger chats to a local CLI backend and streams progress back into the chat.

Supported backends:

- `claude` via Claude Code CLI
- `codex` via OpenAI Codex CLI

The daemon keeps per-chat sessions, resumes them across restarts, runs the agent in the session working directory, and sends intermediate tool activity while the answer is being built.

## How It Works

```text
Messenger -> klax daemon -> agent CLI -> Messenger
```

At a high level:

1. `klax` polls enabled messengers, first for what was sent while it was not running.
2. It maps the incoming chat to a stored session.
3. It starts or resumes the selected backend in that session's working directory.
4. It streams tool activity and the final result back to the messenger.

The agent runs without permission prompts and without the CLI's own sandbox, so it
can do whatever the service's user account can. Where that is too much, isolate the
deployment: a separate account, container or machine.

Telegram, MAX, and VK use long polling: the server waits up to 29 seconds, and
the complete HTTP response has a 30-second deadline. Yandex Messenger uses short
polling with a 10-second deadline and a 2.5-second pause after a successful empty
response; a response with messages triggers the next poll without that pause.
Other outbound messenger API requests allow 10 seconds. Failed polls retry after
625 ms, 1.25 s, 2.5 s, then 5 s; success resets the sequence, and platform
`RetryAfter` takes priority.

## Features

- Telegram, MAX, VK, and Yandex Messenger transports
- Incoming Telegram Rich Messages: structured text as Markdown and embedded media as attachments
- `claude` and `codex` backends
- Persistent sessions with resume support
- Per-session backend, model, and thinking level
- Group mode with a dedicated working directory per group chat
- Optional web UI and session control API over HTTP
- systemd user service management
- Release update flow, plus local-source rebuilds via `source_dir`

## Requirements

- Linux (`amd64` or `arm64`)
- `systemd --user`
- At least one configured backend:

### Claude backend

Install and authenticate Claude Code CLI:

```bash
curl -fsSL https://claude.ai/install.sh | bash
```

### Codex backend

Install Codex CLI:

```bash
curl -fsSL https://chatgpt.com/codex/install.sh | sh
```

Codex must be authenticated before use (e.g. via `OPENAI_API_KEY` or `codex auth`).

## Install

```bash
curl -fsSL https://raw.githubusercontent.com/PiDmitrius/klax/main/install.sh | bash
```

The installer places the binary in `~/.local/bin/klax`, checks PATH wiring, and prepares the user environment for `systemd --user`.

## Quick Start

```bash
klax setup
klax install
klax start
```

`klax setup` creates or updates `~/.config/klax/config.json` interactively. Press `Enter` to keep the current value, or enter `-` to clear it.

## Configuration

Main config file:

- `~/.config/klax/config.json`

Minimal example:

```json
{
  "tg_token": "123456:AAH...",
  "tg_allowed_users": [123456789],
  "default_cwd": "/home/user/work",
  "default_backend": "claude",
  "source_dir": ""
}
```

Common fields:

| field | description |
|---|---|
| `tg_token` | Telegram bot token |
| `tg_allowed_users` | Telegram whitelist |
| `mx_token` | MAX bot token |
| `mx_allowed_users` | MAX whitelist |
| `vk_token` | VK group token |
| `vk_allowed_users` | VK whitelist |
| `ym_token` | Yandex Messenger bot token |
| `ym_allowed_users` | Yandex Messenger whitelist (logins, e.g. `vasya@example.org`) |
| `default_cwd` | working directory for new direct-message sessions |
| `default_backend` | default backend for new sessions: `claude` or `codex` |
| `source_dir` | local klax source tree used by `klax update` for local builds |
| `users` | optional cross-platform identity mapping for shared DM sessions |
| `ui_listen` | web UI and session API listen address, e.g. `127.0.0.1:8799`; empty disables them |
| `ui_title` | product name shown in the web UI, `klax` by default |
| `audit` | optional synchronous per-turn JSON audit hook |

Runtime backend settings such as backend selection, model, and thinking level are configured per session from chat via `/settings`.

Use the refresh icon beside **По умолчанию** in either the model or thinking menu, or `/m_update` / `/t_update` in chat, to refresh the selected backend’s shared catalog of models and supported effort levels. Catalogs are saved locally and shared by new-session settings, existing-session settings, and chat commands. Lists start with the default option; chat lists place the update command second. Refreshing preserves selected values, including values absent from the catalog; a failed refresh keeps the previous catalog.

Models use the exact IDs returned by the backend (`model` for Codex, `resolvedModel` for Claude). Selection commands use `/m_<id>` with each character outside `A-Za-z0-9` replaced by `_`; case is preserved and ambiguous commands are rejected. `/m_default` selects the backend default. `/model <id>` also accepts an ID outside the catalog for manual selection.

Thinking options use the selected model’s supported effort values. `/t_default` delegates the choice to the backend. Switching models resets an unsupported effort to default. Before the first catalog refresh, only default options are available; existing overrides remain visible.

### Web UI

The web UI starts when `ui_listen` is set and at least one `users` entry has a
`ui_token` or `ui_read_token`; it can be the only configured channel. Add the
fields to `~/.config/klax/config.json` and run `klax restart`:

```json
{
  "ui_listen": "127.0.0.1:8799",
  "users": [
    {"id": "alice", "tg_id": 123456789, "ui_token": "<random-token>"}
  ]
}
```

Open `http://127.0.0.1:8799/` and sign in with the token. A user's web UI and
messenger DMs share sessions. The bearer token travels in cleartext, so keep
`ui_listen` on loopback or serve it through a TLS proxy. Access roles are
described in [Access roles and read markers](#access-roles-and-read-markers).

Open **k → Интерфейс** to choose **Классика** (tabs), **Группы** (session
groups), **Каталоги** (working directories) or **Группы + Каталоги**
(directories nested within each group). In the sidebar layouts, **k** and
search are at the top of the list. The theme switch sits next to the filters
at the bottom. Drag the border of the sidebar to change its width. This browser
keeps one width for every sidebar layout. On a phone, tap the sidebar button to
open the list.

Once a session has a group, three bars appear beside **k** in every layout. They
limit the window to one group and bring all sessions back.

Where groups are listed, a session appears under each group assigned in session
settings. Use **+** beside a section to start a draft with that group,
directory or both. To start a session without a group, use **+** beside
**Без группы**. A collapsed section shows its total unread count. A window
limited to a group lists only that group.

Search by session name, directory or, where groups are listed, group name.
Every word must match, each in any of these places. Matches are highlighted.
In **Группы**, a session found by its directory shows it beside the name.
Collapsed sections open for the search and fold back once it is cleared. The
hourglass filters sessions in progress and the envelope filters sessions with
unread events. Each session counts once even when listed under several groups.

The sidebars put the most recently active sessions first. Every message, yours
or the agent's, and the end of a turn count as activity, tool calls do not. Each
group and directory ranks by its most recent matching session. Ties follow the tab
order in **Классика**. Searching and filtering keep the current conversation open.

To keep a group, directory or session at the top of its list, press the pin in the
heading or at the right of the session. Pinned items stay in place, and you can drag
them past one another, a group or directory by its heading. On a phone, hold the item
first. The others keep following activity. The pin of a session appears under the
pointer. On a phone, open the session to see it. This browser keeps the pins of each
sidebar layout.

To open settings, double-click the session in the sidebar or its tab in
**Классика**. On a phone, double-tap the open session. In sidebar layouts
you can also select the session name in the chat header.

To delete the session, choose **Удалить** and confirm. Deleting a session
stops any running turn. You cannot delete your last session.

Attach files with the paperclip, by pasting or by dropping them on the message
field. The page copies a file when you add it and sends that copy. The attachments
of a message take up to 63 MiB together. They do not survive a page reload.

The envelope marks the start of a batch of new messages. The green up arrow
takes you to the first unread message above the visible area. A reply
counts as read after its start and end have appeared on screen, in either
order, with a brief pause at the second edge. Scrolling past the whole reply
also counts. You can skip the middle of a long reply and leave queued messages
below it.

In the open, visible conversation, the first unread badge waits briefly for
you to read new messages. If you keep up, the tab and browser title stay
quiet. Switching away shows any remaining unread count immediately. So does
opening the list on a phone or a dialog. The conversation keeps updating
underneath while automatic reading pauses.

Select the open session again to scroll to the end and mark earlier messages
as read, including any you skipped. Scrolling down to the end or pressing
**↓** does the same. This applies only to events already displayed in
the conversation when you started the gesture. Automatic scrolling and
opening a session still follow the normal visibility rules.

While a reply starts, the context line can show the previous token count
and model from this session. The first usage report replaces that estimate.
Completed replies show only their own measurements.

The browser remembers the layout, its collapsed sections and a hidden sidebar
separately for each application path, user and access role. Open `?ui=classic`,
`?ui=groups`, `?ui=folders` or `?ui=groups-folders` before the URL fragment to
override that choice for one window. Selecting a layout in the dialog clears the
override and saves the selection.

### Turn audit hook

Configure a local executable as an argument array:

```json
{
  "audit": {
    "turn": {
      "start": {
        "command": ["/usr/local/bin/audit-turn-start"]
      },
      "finish": {
        "command": ["/usr/local/bin/audit-turn-finish"]
      }
    }
  }
}
```

Configure either hook or both. Klax runs each configured command directly,
passes one JSON document on stdin and waits for the command to exit.

- `turn.start` after the final prompt and launch options are known, immediately
  before the backend starts;
- `turn.finish` after the result and session state are complete, immediately
  before final delivery.

The stable protocol is defined by
[`docs/audit-v2.md`](docs/audit-v2.md) and its machine-readable companion
[`docs/audit-v2.schema.json`](docs/audit-v2.schema.json).
The same `turn.turn_id` (`<klax_id>.<turn_seq>`) correlates both calls.
Klax does not impose a timeout and does not cancel a running hook: a hook that
needs either behavior must implement it itself or configure a wrapper in
`command`. A stuck hook therefore blocks that turn by design.

The start hook is an execution gate: if it fails, klax records a durable
`audit-start-failed` system error and does not invoke the backend. The finish
hook reports an already completed computation: if it fails, klax records and
shows a durable system warning, logs the diagnostic, and still performs final
delivery.

The `turn.finish` boundary precedes the final rendered delivery, but it is not a
release gate: transport progress edits and the web transcript can already have
shown partial or complete content.

Audit documents are highly sensitive. They can contain raw messages, effective
prompts, answers, sender identities, working directories, and attachment
metadata. The configured executable also inherits the klax process
environment. On failure, its bounded stderr is included in the klax log, so a
hook must never echo its input there. Treat the command and its destination as
part of the trusted klax deployment.

Klax also prepares event snapshots with attachment hashes for the session
control API, even when no hooks are configured. Event consumers, including
storage and forwarding integrations, live outside this repository.

A process crash after `turn.start` can leave that event without a matching
`turn.finish`; klax does not replay a backend turn after its durable run fence.
Consumers should treat an old unmatched `turn.start` as an interrupted turn,
not as proof that it is still running.

## Session control API

Compatibility is best effort within 0.10; long-term API compatibility is not guaranteed.

The UI HTTP server also serves programmatic clients. A browser is not required.
Requests use the existing `Authorization: Bearer <api-token>` header and the
same user scope, sessions, execution queue, settings and results as the UI.

JSON requests contain exactly one object. Unknown fields, `null` values and
trailing data are rejected with `400 bad-request`. An empty body is allowed
for `/api/new` and `/api/system/check`. Multipart `/api/send` uses the same
scalar fields, each at most once, and the `files` attachment field.

`POST /api/settings` changes only supplied fields. Empty `model_requested`
and `think` select backend defaults, and `groups: []` clears group membership.
Successful settings, read-marker, rename, reorder and close responses follow
persistence; a failed save leaves the prior session state intact. Closing persists session removal before
stopping its work and deleting its files.

### Create a session

`POST /api/new` accepts the initial session settings: `name`, `cwd`, `backend`,
`model_requested`, `think` and `groups`. Settings are validated before the
session and its defaults are saved and published. A failed request creates no
session. An empty body creates a session with the scope defaults.

```json
{
  "name": "developer-01",
  "cwd": "/work"
}
```

The response is `200` with `{"klax_id":"lOGezVsS"}`. `klax_id` is the persistent
session identifier: an opaque string of `[A-Za-z0-9]` compared only for
equality; its length is not part of the contract. Every request and response
names it `klax_id`. Backend session identifiers are managed internally.

Each backend process receives `KLAX_ID` in its environment, containing
this persistent identifier. Launch wrappers and scripts invoked by the backend
can use it as the `klax_id` field in `/api/send`; the backend must preserve the
variable when launching tools. The API URL and the owning user's management
token are still required. Group-chat sessions are not addressable through this
HTTP API. A running turn sending a new message to its own session
must use `return_on: "queued"`: waiting for that message to start or finish would
block on the current turn's completion.

### List sessions

`GET /api/state` returns the user's sessions in tab order and a system snapshot:

```json
{
  "at": "dizTFvMd.11",
  "system": {
    "version": "<version>",
    "startup": "started",
    "started_at": "2026-01-01T00:00:00Z",
    "uptime_sec": 60,
    "home": "/home/<user>",
    "cpu_time_sec": 0.42,
    "rss_bytes": 20971520,
    "rss_peak_bytes": 31457280,
    "platform": "linux/amd64",
    "update": {"mode": "release", "running": false, "ok": false, "checked": false, "checking": false}
  },
  "sessions": [
    {"klax_id": "lOGezVsS", "name": "developer-01", "backend": "claude", "cwd": "/work", "busy": true, "queued": 1, "last_activity": "1767225630000000000"}
  ]
}
```

Each session carries `klax_id`, `name`, `backend`, `cwd` (absolute), `busy` and
`queued` (messages waiting behind the running one), plus the state of its UI tab.
Empty optional fields, including `model_requested` and `model_used`, are omitted.
`last_activity` is the latest time a message was accepted, the agent wrote one or
a turn finished (including errors), in Unix nanoseconds as a decimal string. It is
absent until the first such event. Reading a session and tool calls leave the
timestamp unchanged.
`at` is the cursor of the session live
channel; `system` is sampled at request time. Uptime and resource measurements do
not advance `at` or emit live events. A client that only lists sessions ignores
`at` and `system`. With management access, an empty account gets an initial session.

`/api/changes` events for one session (`group`, `removed`, `tab`) carry `klax_id`
beside `seq`. The `tab` payload is a JSON Merge Patch: it contains only changed
fields, and `null` removes a field:

```json
{"seq":42,"klax_id":"lOGezVsS","tab":{"busy":true}}
```

The `tabs` payload is the complete ordered list of session IDs.
An idle `/api/changes` request waits up to 29 seconds, or answers at once with
`"nowait":true`. While waiting it sends a newline every 5 seconds; the JSON
response follows them. The first available event
starts a fixed 250 ms collection window; further updates do not extend it.
The response includes changes detected at the end of that window.
Web UI requests use a 10-second inactivity deadline. It is renewed by every
received chunk of a poll response, including the heartbeat, and by progress of
uploads with attachments, so a connection that died without closing fails within
10 seconds. The Web UI sends `nowait` after a failed request, so recovery is shown
within one round trip. When its browser tab becomes visible or the network comes
back, it replaces a waiting request or the retry pause with an immediate request.
The Web UI collects read-progress reports over the same fixed window and flushes
pending progress for all sessions when the browser tab is hidden.
Live retries wait 625 ms, 1.25 s, 2.5 s, then 5 s; a successful response resets
this sequence. The live channel alone decides whether the server is reachable:
while it is down the klax mark and an enabled send button of the Web UI are amber,
read-progress reports are held, and failed history and read-progress requests
retry after its next successful response.

### System status

`GET /api/system` returns the same object as `system` in `/api/state`, without
loading sessions. Both endpoints sample current system status:

| Field | Meaning |
| --- | --- |
| `version` | Running daemon's version, without the `v` prefix. |
| `startup` | Reason for this process's startup: `installed` after installation, otherwise `started`. |
| `started_at` | Daemon start time in RFC 3339 format. |
| `uptime_sec` | Whole seconds since daemon start. |
| `home` | Server's home directory; the UI abbreviates paths under it to `~`. |
| `cpu_time_sec` | Cumulative user and system CPU time, in seconds, including fractions. |
| `rss_bytes` | Current resident memory (RSS), in bytes. |
| `rss_peak_bytes` | Peak resident memory since process start, in bytes. |
| `platform` | Operating system and architecture, such as `linux/amd64`. |
| `update` | Cached release checks and installation status. |

`update.source_dir`, when present, is an absolute source tree path. The UI uses
`home` to abbreviate it for display.

Resource metrics describe the klax process; backend child processes are excluded.
An unavailable resource metric is `null`. `update.installed`, when present, is
the installed artifact's version. It can differ from `version` while the running
daemon finishes its tasks before restarting.

The UI announces a changed server epoch only when it has a saved previous epoch
and `uptime_sec < 300`. The new epoch is saved even when the notice is suppressed.
A tab without a saved epoch shows no startup notice. `startup` selects the
installation or restart message; `version` names the running version.

### Access roles and read markers

Each configured user may have two independent credentials:

```json
{
  "id": "operator",
  "ui_token": "<management-token>",
  "ui_read_token": "<viewing-token>"
}
```

Both tokens authenticate through `Authorization: Bearer <token>` and address the
same user's sessions. Tokens must be unique across all users and roles.
`ui_token` grants ordinary management access. `ui_read_token` permits viewing
sessions, events, settings and files, plus updating its own read markers.
Creation, messages, attachments, abort, queue cancellation, deletion, settings changes, tab reordering
and service updates are rejected by the server with `403 read-only`.
Read access does not create an initial session in an empty account.

`GET /api/auth` returns `user` and `read_only`. The viewing UI hides the new-session button, keeps its
composer gray and disabled, and disables mutation controls. Messenger permissions
and backend filesystem permissions are independent of the UI access role.

Management and viewing access have separate persistent read positions for every
session, `read_pos` `"<turn_seq>.<block_seq>"`. Browsers sharing a role
synchronize their positions; reading through one role does not mark the other
role's messages as read. Positions survive a restart and token rotation. Both
roles use the same axis and unread-count calculation.

For automatic login, open `https://<host>/<mount>/#login=<viewing-token>` with a
URL-encoded token. The browser consumes and removes the fragment before making
API requests, and uses the supplied token in preference to any saved credential.
Anyone holding the link can read that user's sessions. An invalid saved token
returns the UI to the login form; clearing application data is unnecessary.

### Send a message

`POST /api/send` accepts JSON or multipart form data. Multipart retains the
`files` attachment field; scalar fields have the same names as in JSON.

```json
{
  "klax_id": "lOGezVsS",
  "text": "Perform the task",
  "nonce": "client-message-1",
  "return_on": "finish"
}
```

| `return_on` | Response boundary |
| --- | --- |
| `queued` (default) | Durable queue acceptance; `204 No Content`. |
| `start` | Preparation, durable run registration and the optional start hook complete; `200` with `turn.start`. |
| `finish` | Backend execution, result formation and the optional finish hook complete; `200` with `turn.finish`. |

Both event responses use [klax.audit/v2](docs/audit-v2.md). The API and configured
hook receive the same event snapshot. Waiting also works with no hooks.
`start` permits execution; it does not guarantee a successful backend launch.
A completed backend error or cancellation returns a finish event with
`turn.result.status` equal to `error` or `aborted`. The existing normalized
trace and raw-file range reference are retained; raw history is not embedded.

`read: true` records that the sender has already seen the message: it does not
count as unread for the management role. The web UI sets it for messages typed
there; other messages, including programmatic and messenger ones, are unread for
both roles until read. They do not count while they wait in the queue. Multipart
spells it `true` or `false`.

`nonce` is optional. Omission generates a unique nonce. An explicit value must
be a nonempty string. Repeating a nonce in the same session never starts another
execution: `queued` confirms the existing acceptance; `start` and `finish`
join or return that turn's result retained in this process. Each session retains
up to 64 completed turn results; pending turns and already attached waiters are
not evicted. If the requested
boundary is unavailable, the response is `409` with `result-unavailable`.
Requests without a supplied nonce are distinct messages and must not be
retried automatically.

### Waiting and failures

For `start` and `finish`, klax sends no headers or body until the selected
boundary or an error. The response contains exactly one JSON object; no
heartbeat or intermediate backend events are sent. Responses are not cached.
Klax sets no waiting timeout. Clients and any proxies must allow long periods
without response data, including waiting for the response headers. A connection
is not guaranteed to survive indefinitely.

Disconnecting stops only that client's wait. Accepted work continues, and a
slow or failed HTTP writer cannot block the executor or its queue. A connection
ending without a complete JSON response leaves the outcome unknown to the
client. Waiting is not restored across service restarts. Messages accepted
while draining are durable for replay; their waiting response is
`result-unavailable` because execution belongs to the next process.

Errors use their HTTP status, since headers are held until the response is
ready. Every `/api/*` error has this shape:

```json
{
  "error": {
    "code": "audit-start-failed",
    "message": "Стартовый гейт отклонил выполнение"
  }
}
```

| Code | HTTP status | Meaning |
| --- | --- | --- |
| `read-only` | 403 | The authenticated token permits viewing only. |
| `session-not-found`, `session-deleted` | 404 | Session unavailable in the authenticated scope. |
| `file-not-found`, `not-found` | 404 | The referenced file is gone, or no such API method. |
| `bad-range` | 416 | The requested byte range of a file is unavailable. |
| `unauthorized` | 401 | Missing or unknown token. |
| `forbidden` | 403 | File reference not valid for this session. |
| `bad-request`, `invalid-nonce`, `invalid-return-on`, `invalid-read`, `empty-message` | 400 | Invalid input; nothing enqueued or created. |
| `invalid-settings` | 400 | Settings rejected: invalid value or unknown option. |
| `session-busy` | 409 | Run settings cannot change while work is running or queued. |
| `update-running` | 409 | An installation is already running. |
| `update-not-checked` | 409 | The requested artifact is not available among the checked choices. |
| `backend-locked`, `cwd-locked` | 409 | Backend or working directory cannot change after the first message. |
| `last-session` | 409 | The last remaining session cannot be closed. |
| `method-not-allowed` | 405 | Wrong HTTP method. |
| `too-many-polls` | 429 | Too many concurrent live-channel polls. |
| `history-unavailable`, `models-unavailable`, `restarting` | 503 | Temporarily unavailable. |
| `result-unavailable` | 409 | Boundary cannot be recovered in this process. |
| `aborted` | 409 | Waiting message removed from the queue. |
| `cancelled` | 409 | This message was cancelled from the queue in the web UI. |
| `not-queued` | 409 | The turn has already started or settled; queue cancellation cannot apply. |
| `enqueue-failed` | 500 | Durable acceptance failed. |
| `attachments-missing`, `run-start-failed`, `audit-start-failed` | 500 | Preparation, registration or start gate failed. |
| `transcript-missing` | 500 | The agent no longer has this session, so it cannot go on. |
| `result-save-failed`, `settings-save-failed` | 500 | Result or settings persistence failed. |
| `read-save-failed`, `reorder-save-failed`, `close-save-failed`, `cancel-failed` | 500 | Read-marker, tab-order, closure or queue-cancellation persistence failed. |
| `models-refresh-failed` | 409, 502 | The model catalog refresh is already running or failed. |

All paths that stop a turn before the requested boundary
release its waiters with an error. Start-gate failure does not await or produce
a finish event. No new hook timeout is imposed: a blocked configured hook
continues to block its corresponding boundary.

A failed finish hook preserves the backend result and the existing UI warning.
The API returns the finish event with an additional top-level field:

```json
{
  "warnings": [
    {
      "code": "audit-finish-failed",
      "message": "Не удалось записать событие завершения хода в аудит"
    }
  ]
}
```

## Chat Commands

Primary commands available in messenger chats:

| command | effect |
|---|---|
| `/status` | show active session, runner status, queue length |
| `/sessions` | list sessions for the current chat/user |
| `/new [name]` | create a new session |
| `/settings` | choose backend, model, and thinking level |
| `/name <name>` | rename the active session |
| `/cleanup` | session cleanup UI |
| `/cwd [path]` | show or change the active session working directory |
| `/groups` | list or manage group mode |
| `/transports` | list or enable/disable transports |
| `/abort` | stop the current run and clear the queue |
| `/update` | trigger daemon update |
| `/help` | show built-in help |

Any other text goes to the active backend; an unknown command is refused. The web UI has no commands: there every message goes to the backend.

## CLI Commands

```text
klax setup       interactive first-time setup
klax install     install systemd user service
klax uninstall   remove systemd user service
klax start       start the service (--foreground to run directly)
klax stop        stop the service
klax restart     restart the service
klax update      update from GitHub release or rebuild from source_dir
klax reinstall   rebuild from source_dir without a version bump
klax fallback    list compatible releases or install one by tag
klax status      show service status
klax version     print version
```

## Storage

Data is stored in `~/.local/share/klax/`:

- `sessions.json`: sessions with their settings and read positions
- `sessions/<account>/<klax_id>/`: accepted messages (`queue.jsonl`), attachments and files of answers (`files/`), their links (`links.json`)
- `models.json`, `state.json`: refreshed model catalogs, last known backend limits and the position in MAX and VK updates

Answers are read from the transcripts the backends keep themselves. A backup needs both.

Config is stored in:

- `~/.config/klax/config.json`

Each session stores:

- backend session ID (`claude` session UUID or `codex` thread ID)
- session name
- working directory
- selected backend
- model and thinking overrides
- counters and context metadata

Direct-message sessions are keyed by user identity. With `users` mapping configured, one person can share the same DM sessions across transports.

## Update Flow

`klax update` behaves in one of two ways:

- If `source_dir` is empty, it downloads the latest GitHub release and installs it.
- If `source_dir` is set, it increments the patch version in `cmd/klax/main.go`,
  builds from that source tree and installs the binary.

`klax fallback <tag>` installs the specified release regardless of `source_dir`.

v0.10.123 is the last release that converts data written before v0.9.22. Later
ones refuse to install over it, so from such a version run `klax fallback v0.10.123`
first and `klax update` once it has restarted. In v0.4 `fallback` ignores the tag:
run the v0.10.123 file from the releases page with `install` instead.

The daemon watches for the restart marker, finishes the current task, notifies chats, exits, and relies on `systemd --user` to come back up.

## systemd Service

`klax install` writes a user service based on [klax.service](./klax.service):

- `ExecStart=%h/.local/bin/klax start --foreground`
- `Restart=always`
- `RestartSec=1`
- `KillMode=mixed`
- `OOMPolicy=continue`
- `StartLimitBurst=3`
- `StartLimitIntervalSec=60`

`klax stop` and `klax restart` wait for the running turns, for up to systemd's stop timeout.
Queued messages wait for the next start.
One klax at a time works on a data directory: another one refuses to start.

### Troubleshooting

If klax crashes 3 times within 60 seconds, systemd stops restarting it. To investigate and recover:

```bash
klax status                            # see the error
journalctl --user -u klax --no-pager   # full logs
systemctl --user reset-failed klax     # clear the failure counter
klax start                             # try again
```

Common causes: invalid bot token, network unreachable at startup, broken config. Check `~/.config/klax/config.json` and re-run `klax setup` if needed.

## Contract

The invariants that span more than one file — what owns a turn's state, where a failure's reason
comes from, how the live channel and the unread axis are defined — are listed in
[`docs/CONTRACT.md`](docs/CONTRACT.md). An invariant that governs a single file lives at the top of
that file instead.

## Project Structure

```text
cmd/klax/           daemon, CLI entrypoints, chat command handling
cmd/klax/ui_static/ web UI: ES modules and styles
e2e/                checks of the web UI in browsers
internal/config/    config load/save and normalization
internal/session/   session store and scope defaults
internal/sessfiles/ durable queue, attachments and file links of a session
internal/history/   index of backend transcripts and their normalized view
internal/runner/    backend adapters, streaming parser, tool formatting
internal/tg/        Telegram transport
internal/max/       MAX transport
internal/vk/        VK transport
internal/ym/        Yandex Messenger transport
```
