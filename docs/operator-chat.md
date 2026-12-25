# Operator chat

Operator chat runs on the current server's existing authenticated `SliverRPC`
connection. It provides IRC-style channels and direct messages, with durable
membership and history. There is no separate listener, IRC wire protocol, or
server federation. The client and local server consoles provide a BitchX-style
terminal interface using the existing Bubble Tea, Bubbles, and Lip Gloss libraries.

## Terminal interface

Open chat directly from your shell:

```sh
sliver-client chat
sliver-client chat '#operations' --config ./operator.cfg
```

The CLI uses the existing config selector when `--config` is omitted and supports
the usual `--enable-wg` / `--disable-wg` connection flags. It opens chat without
the Sliver console prompt. `/quit` or Ctrl+C closes the connection and returns to
your shell. The optional channel and `--timeout` work the same as in the console.

Start chat from either the client or local server console:

```text
chat
chat '#operations'
```

`chat` restores your existing channel memberships and direct conversations.
On first use, it automatically creates a public `#default` channel if needed
and joins your operator identity. A newly created `#default` is owned by `server`;
operators join as ordinary members and can leave with `/part`. Enrollment is
recorded in the server database, so reconnecting, changing clients, or restarting
the server does not rejoin an operator who left, was kicked, or was banned.
Existing `#default` ownership, settings, invitations, bans, and member limits are
preserved. If its admission rules prevent the initial join, chat still opens
with a notice; joining later is an explicit `/join #default` action.

Chat selects `#default` on startup when you are a current member. An explicit
channel argument takes precedence for the selected window, while first-use
enrollment still occurs. This applies to `sliver-client chat` and both consoles.
The optional channel argument joins that channel, creating a public channel if
the name is available. Quote the channel in the Sliver console because its shell
parser treats an unquoted `#` as a comment. Inside chat, `/join #operations`
needs no quoting. The command works from the main console and while an
implant is selected; the selected implant is unrelated to operator chat.
The local server console appears as `server`. Remote clients retain their
certificate-backed operator names. Both can join a shared channel or exchange
direct messages, for example `/msg server hello` from a client.

The interface follows the classic BitchX layout: a full-width text transcript,
compact blue status bars, numbered conversation windows, and a single input
line. Channel and operator lists are requested with commands rather than kept in
side panels. It uses the
[default BitchX interface](https://bitchx.sourceforge.net/screenshots.html) as its
visual reference. The status window is window `0`; channels and private queries
have their own numbered windows with unread activity indicators.

| Input | Action |
| --- | --- |
| Enter | Send text to the current conversation or run a slash command |
| Tab / Shift+Tab | Complete/cycle commands, channels, operator names, or `@` mentions |
| Up / Down | Recall input history |
| Alt+1 through Alt+9 | Select a numbered conversation |
| Alt+0 | Select the status window |
| Ctrl+N / Ctrl+P, Alt+Right / Alt+Left | Next / previous conversation |
| Alt+Up / Alt+Down | Focus the previous / next split pane |
| Page Up / Page Down | Scroll the transcript; load earlier history at the top |
| Ctrl+Home / Ctrl+End | Scroll to the beginning / live end |
| F1 | Show command help |
| Ctrl+C or `/quit` | Return to the Sliver console |

Text without a leading slash is a message. Use `//` to send a literal leading
slash. Pasted input is edited in the input line and requires Enter to submit;
chat does not execute local console commands or shell commands.

| Commands | Purpose |
| --- | --- |
| `/join #channel`, `/create #channel private` | Join/create a public channel, or create an invite-only private channel; new channels restrict topic changes to moderators |
| `/part [#channel] [reason]` | Leave a channel |
| `/msg operator message`, `/query operator` | Send a direct message or open a private query window |
| `/notice target message`, `/me action` | Send a notice or action |
| `/topic [#channel] [text]` | Read/change the topic; `:` as text clears it |
| `/mode [#channel] [modes]` | Show/change channel modes |
| `/invite operator [#channel]`, `/kick [#channel] operator [reason]` | Invite or remove an operator |
| `/ban [#channel] operator [reason]`, `/unban [#channel] operator`, `/bans [#channel]` | Manage channel bans |
| `/op`, `/deop`, `/voice`, `/devoice`, `/owner` followed by `operator [#channel]` | Change roles or transfer ownership |
| `/away [message]` | Set away text; no message clears it |
| `/list`, `/names [#channel]`, `/who`, `/whois operator` | Discover channels, membership, and presence |
| `/window`, `/window next`, `/window prev`, `/window 2`, `/window #operations` | List windows or switch by order, number or name |
| `/hide [window]`, `/show [window]`, `/close` | Hide or restore a window. Closing hides channels and closes queries or feeds |
| `/split [window]`, `/unsplit` | Stack panes or keep only the focused pane on screen |
| `/activity`, `/mentions` | Read incoming messages or just mentions and direct messages across conversations |
| `/help window` | Show pane sizing, movement, numbering and routing commands |
| `/history`, `/clear` | Load earlier history or clear local scrollback |
| `/lastlog [text]`, `/search [filters] [text]`, `/search --more` | Search persisted messages and retrieve earlier matches |
| `/help`, `/quit`, `/exit` | Help and return to the console |

Channel modes are `+i` (invite only), `+p`/`+s` (private), `+m`
(moderated), `+t` (restricted topic), and `+l number` (member limit).
Use `-` to remove a mode. Role/ban mode forms are `+o`/`-o`, `+v`/`-v`,
`+b`/`-b`, and `+q` followed by an operator name; `+q` transfers ownership.
Boolean modes can be combined, such as `/mode +im-t`; member operations are
submitted one at a time. `/mode +b` without a name lists bans.
The authenticated operator name cannot be changed with `/nick`.

Leaving the interface with `/quit` preserves channel membership. Use `/part` to
leave a channel; an owner must transfer ownership first. `/clear` affects local
scrollback only. Server history is retained indefinitely, while the client keeps
a bounded in-memory transcript and retrieves earlier pages on demand. Incoming
events are reconciled with database history so missed or reordered notifications
do not advance the history cursor past unread messages.

### Windows and panes

Each window owns its transcript, scroll position and draft. A pane displays one
window with its own blue status line. In a split, `[*2:7]` means pane 2 has
input focus and displays window 7. The panes share one input line. Use
`/window` (or `/win`) to see numbers, pane positions, heights, hidden windows,
unread counts and output levels. Tab completes window commands and names.

| Command | Effect |
| --- | --- |
| `/window number 7` or `/window renumber 7` | Assign 7 to the focused window. If occupied, exchange the two numbers. Status keeps 0 |
| `/window hide [window]` or `/hide [window]` | Remove the named or focused window from the layout and skip it while cycling |
| `/window show [window]` or `/show [window]` | Add a pane or focus the existing one. With no argument, restore the lowest numbered hidden window |
| `/split` or `/split #operations` | Stack the next background window or a specific window. Channels must already be joined |
| `/window nextpane`, `/window prevpane` | Focus the next or previous pane, like Alt+Down or Alt+Up |
| `/window grow [rows]`, `/window shrink [rows]` | Resize the focused transcript by the given number of rows, defaulting to one |
| `/window size 8`, `/window balance` | Set the focused transcript to eight rows or restore equal heights |
| `/window move -1`, `/window move down` | Move the focused pane with its height. Negative offsets move up, positive offsets move down, wrapping at either end |
| `/window swap [window]` | Exchange the focused pane's contents with another pane or replace them with an off-screen window. Defaults to the next pane |

For example, run `/split mentions`, `/window size 5`, then `/window move up`
to place a five-row mentions pane above the conversation. Alt+Down returns
input focus to the conversation. Each pane needs at least three transcript
rows. Resizing the terminal scales the available space between panes. If they
no longer fit, only the focused pane appears until the terminal grows again.

Use `/close` in a channel to hide it and stay joined. Messages still arrive
and appear in the activity bar. Use `/window #operations` or its numbered
shortcut to reveal it in place, or `/show #operations` to restore it alongside
the current pane. Only `/part` asks to leave. Closing a query or feed discards
its local window. Other numbers stay fixed and new windows take the lowest
unused number. Cycling follows numeric order. Layouts, numbers, visibility
and output settings last for the current chat session.

### Output routing

`/activity` combines incoming messages across joined channels and queries.
`/mentions` shows messages mentioning you and all incoming private messages.
Both are read-only windows seeded from loaded scrollback. Open them directly,
in a split or by window number. Each line identifies its source. Reading a
copy leaves the source unread count and read position alone. Select the source
window to reply. Use `/query mentions` to reach a person named `mentions`.

Use `/window level` to inspect the focused window's subscriptions. Set a
comma-separated list to copy future output into that window or use
`/window route levels window` to set a different destination. Levels include
`public` (channel messages), `msgs` (direct messages), `mentions`, `notices`,
`actions` and `events` (channel changes). Matching multiple levels produces
one copy. Use `all` or `none` to enable or disable all levels.

```text
/window route mentions,msgs 0
/window route +notices 0
/window route -msgs 0
/window route none 0
```

These commands copy mentions and DMs to status, add notices, remove the DM
subscription and finally stop routing to status. Copies stay local. They
never forward messages to another conversation. Leaving a channel or losing
access removes its routed messages from every window.

### Mentions, unread messages and search

Type `@` followed by an operator-name prefix to see suggestions in the activity
line. Tab and Shift+Tab cycle candidates, with channel members first. Completion
inserts the exact certificate-backed name; matching the prefix is case
insensitive. Complete `@name` mentions highlight activity, as do traditional IRC
bare-nick highlights. Emails, escaped `\@name` text, and longer names that merely
share a prefix do not create mention highlights. Known `@name` tokens have a blue
background in messages, notices, actions, and search results; mentions of your
own name have a yellow background. Mentions remain ordinary text in storage and
when copied, and do not change transcript wrapping or the BitchX layout.

Unread counts and read positions persist in the server database per operator and
conversation. They count incoming messages, including notices/actions, and sync
across that operator's connections. They are private; senders receive no read
receipts. Only the focused pane at the live end of reconciled history advances
its read position. Scrolling, viewing search results, and background split panes
preserve unread activity. An unread divider marks the initial unread boundary
until you leave and return to that window. Terminals supporting focus reporting
also pause acknowledgments when the terminal loses focus. `/clear` only clears
local scrollback; it does not reset the server cursor.

Both `/lastlog` and `/search` search stored messages in the current conversation,
including history outside local scrollback. Searches do not advance read cursors.
Use `--all` for all currently accessible channels and your DMs, or `--in` for a
particular channel/operator. Other filters are `--from exact-name`, `--after`
(inclusive), `--before` (exclusive), and `--limit 1..200` (default 50). Dates accept
UTC `YYYY-MM-DD` or RFC3339 timestamps. Queries use literal substring matching;
`%` and `_` are not wildcards. Use quotes to preserve spaces and `--` before query
text starting with a dash. Search results retain their conversation, sender,
timestamp, and event ID. `/search --more` or `/lastlog --more` retrieves the next
older page for that window. Ctrl+End returns to live chat.

```text
/lastlog handoff
/search --all --from moloch --after 2026-12-01 "meeting notes"
/search --in #operations --limit 25 -- --literal-text
/search --more
```

The interface requires an interactive terminal and either an authenticated
operator connection or the server console's trusted in-process connection.
It uses the existing event subscription and binds directly to the
original terminal handles so the chat transcript is not copied into Sliver's console
session log. It does not maintain a separate local chat archive.
`chat --timeout 10` changes the per-RPC timeout in seconds.

## Identity and authorization

Remote senders use their exact, case-sensitive existing operator certificate
names. The server requires a verified mTLS certificate, an authenticated
bearer-token account with the same name, and current `PermissionAll` access.
Builder/crackstation-only accounts cannot use chat. Requests cannot choose a
sender name, timestamp, or event ID.

The exact name `server` is reserved for the local server console. Its identity
comes from trusted authentication on the server's in-memory RPC listener and
does not require an operator config or certificate. A remote operator named
`server` cannot use chat as that identity. The server participates under the same
channel membership, role, invitation, ban, history, and direct-message access
rules as other operators; the local identity does not grant chat moderation or
access to other conversations automatically.

Several token records can belong to one existing operator name, so chat uses
names rather than token-row IDs. Rotating credentials under the same name retains
membership, history, and away state. Reissuing a previously removed name likewise
restores that identity's chat access; use a new name for a different person.
Token-row existence and permissions are rechecked on each chat RPC and each chat
event delivery. Existing operator revocation also closes its event streams.

Channel roles are independent of general API permissions:

| Role | Permissions |
| --- | --- |
| Member | Read channel history; send unless moderated; change unrestricted topics |
| Voice | Member permissions plus speaking in moderated channels |
| Operator | Manage invitations, bans, kicks, channel modes, and subordinate roles |
| Owner | Operator permissions plus ownership transfer and management of channel operators |

The creator becomes owner. An owner must transfer ownership before leaving;
operators cannot remove or demote the owner. Ownership transfer demotes the
previous owner to operator. Roles and membership persist when clients disconnect.
Transfer ownership before revoking an owner account. If the owner is revoked,
its name retains ownership; reissuing that identity restores control. There is
no administrative ownership-recovery RPC in this version.

## Channels and messages

Channel names are canonical lowercase ASCII `#` names, up to 64 bytes including
the prefix, using letters, digits, `_`, and `-`. UUIDs identify channels in RPCs.
Channel settings include topic, private visibility, invite-only membership,
moderated speaking, restricted topic changes, and a member limit. Private hides
discovery; invite-only controls admission. Set both for a closed channel.

Only members can read history. Current members can read all prior channel
history, including material from before they joined. Public channel discovery
does not grant access to history or member lists. Invited operators can discover
the channel and join; an invitation does not grant history access. A successful
join consumes the invitation. Bans remove membership and invitations atomically
and prevent rejoining until removed. Ban entries use exact operator identities,
not IRC host masks.

Direct messages are accessible only to their sender and recipient, including
when the recipient is offline. Text messages, notices, and actions share the same
authorization and storage rules. Notice/action kinds are presentation hints;
there are no automatic replies or client-side command execution.

Messages allow up to 4,096 UTF-8 bytes; topics, moderation reasons, and away text
allow up to 512. Invalid UTF-8 and unsupported control characters are rejected.
Chat identity fields support operator names up to 128 bytes.
Channel membership is bounded at 1,000; a zero member limit uses this server cap.
History and discovery default to 50 records and accept at most 200 per page.
Away state is persistent; online state is derived from active `Events` streams.

## Persistence and events

```mermaid
flowchart LR
    A[Authenticated operator] --> B[Chat RPC and identity check]
    B --> C[Chat service and channel authorization]
    C --> D[(Server database transaction)]
    D --> E[Existing event broker]
    E --> F[Recipient and current-access filter]
    F --> G[Existing Events stream]
    A --> H[History and state RPCs]
    H --> C
```

Seven automatically migrated tables store channels, members, invitations, bans,
events, away state (including first-use enrollment), and private read positions.
Chat name columns preserve case-sensitive identity even
with MySQL's usual case-insensitive text collation. No separate database or new
dependency is required.

Channel/message mutations and their durable events commit in one transaction. Events have
server-wide, monotonically increasing `uint64` IDs and Unix-millisecond
timestamps. Channel state includes `LastEventID`. Mutations are serialized across
chat service instances within this server process so authorization checks,
ownership transfers, and publication have a consistent order. Multiple Sliver
server processes sharing one database are outside this design.

After commit, the existing broker receives an `operator-chat` event with the
typed `clientpb.Event.Chat` payload. It is not placed in the generic `Data`
field. Each event carries a server-only recipient snapshot. The event RPC checks
both that snapshot and current authorization before sending. A departed or
kicked member cannot receive queued channel messages; its own removal event can
still be delivered. Invites are delivered to the invited operator as well as
the channel's authorized audience.

The existing broker is best effort and drops events for slow consumers. The
database is authoritative, including if the server exits after committing but
before publishing. Clients should subscribe to `Events`, fetch state and history,
merge overlapping results by event ID, and periodically reconcile with the
history RPC. Use a separately maintained history cursor per channel or DM;
global ID gaps can belong to unrelated conversations. Do not advance a history
cursor solely from a live event: earlier events may have been dropped. A live
mode/role/membership event should also trigger a channel-state refresh.

Channel details for members, history pages, and DM summaries include private
`ChatReadState` snapshots. `ChatMarkRead` accepts only a cursor belonging to an
authorized conversation and advances it monotonically. Its committed cursor
update publishes an ephemeral `READ_STATE` event only to the actor's own clients;
this event has ID zero and is never inserted into history. Other clients of that
identity reconcile it with snapshots after dropped notifications. Neither read
state nor search grants access to channels after membership ends.

`ChatGetHistory` has mutually exclusive `AfterID` and `BeforeID` cursors. With
neither it returns the newest page; `AfterID` walks forward; `BeforeID` walks
backward. All pages are returned in chronological ID order. When `HasMore` is
true, continue with the last ID for forward traversal or the first ID for
backward traversal. IDs are exclusive cursors. The protobuf marks them as
`JS_STRING` for clients that cannot represent every 64-bit integer as a number.

History is retained indefinitely. There are no message edits, deletion,
attachments, nickname changes, IRC services, channel passwords, or cross-server
features in this version. A send retried after an ambiguous transport failure
can create a duplicate; the API does not claim exactly-once delivery.

## RPC surface

| RPCs | Purpose |
| --- | --- |
| `ChatCreateChannel`, `ChatListChannels`, `ChatGetChannel` | Creation, discovery, state |
| `ChatOpen` | Idempotent first-use enrollment in `#default`; returns its state only to current members |
| `ChatUpdateChannel` | Patch topic and modes; optional fields distinguish unset from false/empty |
| `ChatJoinChannel`, `ChatPartChannel` | Persistent membership |
| `ChatSetMemberRole` | Voice/operator changes and ownership transfer |
| `ChatInvite`, `ChatKick`, `ChatBan`, `ChatUnban`, `ChatListBans` | Moderation |
| `ChatSendMessage` | Channel or direct text, notice, or action |
| `ChatGetHistory`, `ChatListDMs` | Paginated replay and DM discovery |
| `ChatMarkRead` | Advance the authenticated operator's private conversation read position |
| `ChatSearch` | Filter authorized stored messages; ascending ID order within backward pages |
| `ChatSetAway`, `ChatGetPresence` | Away text and online state |

`ChatSendMessage` and `ChatGetHistory` require exactly one of `ChannelID` or
`OperatorName`; the latter identifies the DM peer. Discovery pagination uses
`AfterName` and response `NextName`. The complete contract is
[`chat.proto`](../protobuf/clientpb/chat.proto), with RPC declarations in
[`services.proto`](../protobuf/rpcpb/services.proto).

Chat content is excluded from unary audit request bodies, gRPC payload logging,
SQL statement logging, and external notification providers. Event-stream payload
logging is disabled because that stream can contain private chat. Server
administrators still control the database and can read stored history; this is
transport-encrypted operator communication, not end-to-end encryption between
operators. It uses the existing [gRPC authentication mechanisms](https://grpc.io/docs/guides/auth/).

## Validation

Regenerate protobuf code with `make pb`. Run unit tests only through
`./go-tests.sh`; the preferred Linux check is
`docker build --target test --build-arg GO_TESTS_FLAGS=--skip-generate .`.
Chat tests cover identity binding, channel and DM authorization, moderation,
history pagination, persistence, transaction rollback, and event privacy. The
transport integration test uses the production mTLS server over an in-memory
listener with separate operator certificates and tokens.
