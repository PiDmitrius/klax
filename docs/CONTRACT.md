# klax contract

The invariants whose owner spans more than one file. They are the ones that get re-derived in a
second place and drift; an invariant that governs exactly one file lives at the top of that file,
not here.

How to read an entry: a fact, the single place that owns it, and what owning it forbids. Entries
are normative — code that deviates is a defect, not an exception. Each entry names the code that
expresses it, so an entry can be checked and can be proven stale.

## Turn lifecycle

1. **A turn's state is durable and klax-owned.** `queue.jsonl` records `enq | run | done | err`
   (+ a classified `reason` for `err`) through `sessfiles.Store` (`internal/sessfiles/queue.go`);
   `resolvedTurnState` (`cmd/klax/readmodel.go`) is the only place that turns those records into a
   displayed state. Terminality is that state, and `explainedByTranscript`
   (`cmd/klax/readmodel.go`) is the only place a transcript row is allowed to stand in for the
   turn's terminal block — for the reason `backend-failed` alone, and only when the row is the
   turn's last. A `run` that klax did not live to close is closed as `interrupted` by the next start
   (`replayDurableQueues`, `cmd/klax/queue.go`) and is not run again. Forbidden: inferring "this turn
   is over" from the content, role or position of a backend transcript row.

2. **The reason a turn failed is classified by klax; the detail text belongs to the backend.**
   `turnErrorReason` (`cmd/klax/error_reason.go`) maps a run failure onto the fixed set of reasons
   stored in the queue, and `turnErrText` there words them for the page and the messengers alike. A
   backend that exits with a failure or is killed has given no answer unless a successful `result` was
   its last word (`Run`, `internal/runner/runner.go`). The exact message lives only in the backend's
   own transcript and is parsed in one place per backend (`runner.ParseCodexTerminalError` for codex).
   Forbidden: persisting a copy of the message into the queue, and forbidden: a second formatter for
   it — the messenger and the reconstructed UI render the same parse.

## Delivery

3. **`...` means the turn is running, and nothing else.** It is appended in one place
   (`withProgressEllipsis`, `cmd/klax/helpers.go`) on the progress path. Every terminal outcome —
   answer, abort, failure — ends with its own explicit marker. Forbidden: a terminal message that
   carries the working marker, in any format.

4. **Progress, success and failure share one chunker.** `formatLogChunks` (`cmd/klax/helpers.go`)
   packs the log at item granularity for all three, so a terminal chain is never shorter than the
   progress chain it replaces and no chain message survives unedited. Forbidden: splitting a
   terminal message by a different rule than the progress message it overwrites.

## Web UI

5. **Live delivery and reload are one path.** `buildReadModel` (`cmd/klax/readmodel.go`) rebuilds
   rows by joining `queue.jsonl` with the backend transcript; the detector (`cmd/klax/uisync.go`)
   publishes them as turn groups and appends each change to a per-user event ring. Snapshots
   (`/api/state`), windows (`/api/transcript`) and the events after a cursor (`/api/changes`) are
   all cut from the same published groups, so applying the events after a snapshot in order equals
   a reload of session state. `at` covers this session stream; `system` in `/api/state` is sampled
   at request time by `systemView` (`cmd/klax/ui_system.go`), also used by `/api/system`. System
   uptime and resource measurements do not advance the cursor or emit events. A cursor from another
   process or behind the ring resyncs. The detector never waits for a session's first index: until
   `warmTranscripts` (`cmd/klax/queue.go`) has read that transcript, the session's tab has no unread
   count, and only its own `/api/transcript` waits. Nor does it wait for a large linked file: until
   `storeAside` (`cmd/klax/outbound.go`) has stored it, the turn is shown running, with nothing to
   stop (`storing` in its head), and ends before the text with that link. Forbidden: a separate
   reload path, per-client state on the server, or a turn row copying a session-level value.

6. **The unread axis is the durable `(turn_seq, block_seq)`,** carried on the wire and stored as
   `read_pos` `"<turn_seq>.<block_seq>"` and encoded in the client as `pos = turn * POS_MULT + block`
   (`cmd/klax/ui_static/render.js`). Forbidden: a second position scheme, and forbidden: re-zeroing
   an axis the server did not move. Management and viewing access select independent persistent
   positions on this same axis (`read_pos`, `read_pos_ro`); changing a credential does not change
   its role's position. Each visible chat observes both edges of an event in either order.
   A dwell at the second edge or a manual scroll past both edges counts the event. Only
   the contiguous prefix of the loaded events advances the marker. Opening a chat loads at
   most 25 older pages to reach the unread line; unread events above them count along with
   the first one read below. Manually reaching the bottom from above, using the
   down arrow or selecting the open session again also counts events rendered
   at the start of that gesture, including those above the viewport.
   Auto-follow, layout changes and arrivals during the gesture do not qualify
   for this shortcut. Never advance past a running turn's
   future output. A message in the queue stands past that output, so it is not unread
   while it waits. The visible chat briefly delays its first unread badge.
   The oldest remaining unread event sets the deadline. Leaving or covering the
   chat reveals the count immediately. Read progress, the divider and navigation
   use the actual unread positions throughout.

7. **Each chat serializes live animation.** Every live trigger goes through `Chat.commitLive`
   guarded by that chat's `liveBusy` (`cmd/klax/ui_static/chat.js`), which accumulates instead of stacking.
   Forbidden: rendering live outside it.

8. **Dropdowns belong to their dialog or panel** (`cmd/klax/ui_static/modal.js`, `settings.js`, `system.js`, `scope.js`).
   Background refreshes must preserve an open menu. Escape dismisses the menu first.

9. **A row's visual class is computed once.** `blockCls` (`cmd/klax/ui_static/render.js`) maps a
   row to its class for standalone rows and grouped blocks alike, and the same class is the
   grouping discriminator, so a group can never mix classes. Forbidden: a second class mapping at
   a call site.

10. **Compaction is an ordinary tool row.** `internal/history/history.go` emits it as
    `Role: "tool"` for both backends, on the live and the reload path alike. Forbidden: a dedicated
    compaction block type or a special case in the renderer.

11. **The context line is emitted whenever `ctx_used > 0`,** with or without a known window
    (`cmd/klax/readmodel.go`), and it is the turn's last element. Forbidden: gating it on the
    window being known. The model comes from the same assistant item as the token count
    (`message.model` for Claude, `turn_context.model` for Codex). Omit it when unknown.
    Until its first measurement, a running turn can display the latest measured count
    in this chat and use its model as a hint. Settled turns display only their own
    measurements. Session settings never relabel past turns.

## Session identity

12. **A session is `(sessKey, klax_id)`.** `klax_id` is an opaque id of `[A-Za-z0-9]`
    (`internal/ids`), unique across the store at creation and compared only for equality; its
    length is not part of any contract (`internal/session/session.go`). Every surface names it
    `klax_id`. Runners are keyed by it (`runnerKey`, `cmd/klax/daemon.go`) and a queued message
    binds to it at enqueue. Forbidden: resolving a running turn through the chat's *active*
    session, and forbidden: parsing an id or relying on its length.

13. **Backend and CWD freeze once a session has messages.** Chat commands and the page change a
    session through the same `changeSettings` (`cmd/klax/settings.go`), which refuses under the
    store lock; that is what keeps a turn's file-link keys stable. Everything else that affects a
    run is only busy-gated, while the session can accept no message.

## Files

14. **A link serves the snapshot taken when the answer was delivered,** never the live path. The
    index and its keys are defined once at the top of `internal/sessfiles/links.go`; that header is
    the owner of the rule, this entry only points at it.

## Transports

15. **Addressing form is decided by the transport's own predicate,** not re-derived at call sites:
    `ym.IsLogin` / `ym.IsGroup` (`internal/ym/ym.go`) decide private vs group from `chat.type`.

16. **Credentials are redacted at the log sink.** `redactingWriter` (`cmd/klax/daemon.go`) is the
    single chokepoint every log line passes through. Forbidden: redacting at a call site.

## Public surfaces

17. **`docs/audit-v2.md` + `docs/audit-v2.schema.json` are the external contract** for the audit
    stream. A turn's terminal outcome is carried by `result.status` and `result.error`; blocks are
    a rendering helper, not forensic evidence. Forbidden: changing the meaning or required shape of
    an existing event inside v2. A field that describes a setting goes with the setting.

## Backend transcript

18. **A backend transcript only grows.** A Claude transcript or Codex rollout is append-only: a
    complete JSONL record, once written, never changes, moves or disappears; compaction is one more
    appended record. Durable turn bindings (physical event + record digest in `queue.jsonl`), audit
    coordinates and the incremental index (`internal/history/transcript.go`) rest on it. The index
    re-reads from zero only when the path now holds another file or a file shorter than what it
    consumed. Whole-file reads of different transcripts take turns, so none waits for another to
    end. Forbidden: re-reading or re-validating an already consumed prefix on an append, and
    forbidden: positions derived from timestamps.

19. **A published timeline block never changes.** A turn's blocks come only from appended
    transcript records (`internal/history`) and are final when they first appear: a later record
    only appends blocks, and by then each local file link is published or recorded as text
    (`MarkUnpublished`, `internal/sessfiles/links.go`). The turn's head — state, context line — is
    what changes; a terminal error block is appended. A build that could not record a link's
    outcome is not final and is rebuilt (`uiDegradedRetry`, `cmd/klax/ui.go`). klax's own blocks
    (error, cancel, hook warnings) stay last, so a backend record arriving after them shifts them,
    and a backend error replaces klax's generic one (`explainedByTranscript`,
    `cmd/klax/readmodel.go`). Forbidden: amending a published block from a later record, and
    forbidden: publishing a link recorded as text.

## Web UI layout

20. **A preset arranges modules.** `mountLayout` (`cmd/klax/ui_static/layout.js`) mounts the roots
    supplied by `index.html`. Each chat owns its selection, scroll position and animations
    (`chat.js`). The page owns the live stream and what it holds of the sessions (`sessions.js`).
    Drafts and pending sends belong to the session (`compose.js`). An attachment is read once,
    when it is added: a send carries what its chip shows. A change of focus must never redirect a
    send, cancellation or abort.
    Switching layouts keeps the chat and composer mounted on the same DOM nodes. A chat at its
    end stays there. Above it, the first visible line keeps its place, as far as the chat can
    scroll. So it is while a docked panel slides or its border is dragged, in a window of
    another size, when messages come in or go above it or a picture there takes its size, and
    when a session is opened again (`holdPlace` in `chat.js`).
    Grouping, filtering and sorting sessions do not change the open session or publish a tab
    order.
    The sidebar presets use activity order at every level. Activity is the latest time the
    queue accepted a turn or ended one (`enq`, `done`, `err` or a failed `audit.turn.start`) or
    the agent wrote a message in a durable turn. Tool calls do not count.
    The session snapshot and tab patches share this value (`last_activity`).
    A section ranks by its most recent matching session. Missing timestamps sort last.
    Ties preserve tab order. In the group view the section of ungrouped sessions comes last,
    unless it is pinned.
    A window limited to a group lists no other group of its sessions.
    Pinned items of a list, sections and sessions alike, come before the others and keep the
    order they were placed in. A new pin goes below them. Dragging moves a pinned item only
    among the pinned ones of its list, and a move in a partial list leaves the hidden ones in
    their places (`reorder` in `tabs.js`). Pins belong to the preset and are kept in the
    browser (`viewPreference` in `layout.js`), as are the folded sections and a hidden panel.
    The width of the docked panel is kept there too, one for all presets.
    A change applies to the stored pins, not to the window's copy, so that two windows keep
    the pins of one another (`changePins` in `tabs.js`).
    Search looks only at what the list can show: the session name, the group and the directory
    as it is displayed. Every word has to be found, each in any of them. Every match is tinted.
    A row adds its directory when a word is found nowhere else on the screen (`groupFolders`,
    `highlight` in `tabs.js`).
    A search opens every section. Clearing it restores the folded ones (`closedBefore`), and
    what was folded meanwhile is not kept.
    A session in several groups is active in every copy and counts once toward
    the window title and filter totals. Within each branch, the first
    collapsed section shows the sum of its matching rows' unread counts. Expanding it moves
    the counts to the visible children. Neither action changes read progress.

21. **Only the top overlay is interactive.** System, session and confirmation dialogs share
    the frame and scrollable body in `cmd/klax/ui_static/app.css`. Loading versions leaves the
    system frame fixed. `modal.js` keeps focus and gestures inside the top dialog. An overlay
    drawer covers the conversation even after a dialog above it closes. A docked panel leaves
    it accessible. Hiding the panel and opening the drawer are separate states, so a change
    of width does not turn one into the other. A newly selected session appears as soon as its
    history is available, even while the drawer closes. A covered chat goes on with its live
    updates. Automatic read progress waits (`Chat.setCovered` in `chat.js`).
    Selecting the open session in the drawer explicitly marks it read (§6).

22. **The innermost scrolling pane owns the gesture.** The browser scrolls overflowing content
    vertically in the folder panel (`#tabswrap`) and horizontally in the tab strip (`#tabs`).
    When the content fits, `initShortScroll` in `cmd/klax/ui_static/scroll.js` uses the last
    touch position even if a flick delivers no intermediate moves. The content returns to rest
    without changing the scroll position or selecting a tab. A section held by its heading
    takes the gesture from the pane until it is dropped.

23. **Controls with the same purpose share their appearance and behavior across presets.**
    Session deletion is available only in session settings and requires confirmation
    naming the session. Keep focus outlines fully visible. Use the same `.cross` in
    `app.css` for closing dialogs, clearing, removing items and cancelling, and `.plus`
    for adding sessions and groups.
    Hit area and color can reflect the control and its state.

24. **A change of state flows from what is on the screen.** Its steps are 250 and 450 ms,
    whatever the system's reduced motion setting. The previous content stays until it turns
    into the next one. A repeated action turns the change back from where it has got to.
    Colors and whatever hides by `.hidden` change by CSS transitions in `app.css`. Lists,
    replaced content and the whole page (theme and preset) change through `motion.js`.
    The log slides its messages itself (`playShift` in `render.js`). When the unread line leaves,
    what it has introduced stays in place, as far as the chat can scroll, and the messages above
    close in, in one movement. Messages at rest are drawn the same throughout. Forbidden:
    animating the `transform` or `opacity` of a message in a live update. That puts it, and what
    lies over it, on layers where text looks different (`--fade` in `app.css`). Trimming the
    history of a chat on the screen or adding to it moves nothing. While a finger or its momentum
    scrolls the chat, the page does not (`setRoom` in `chat.js`).
    Another session waits for its history for up to 250 ms before the previous one goes
    (`selectSession` in `chat.js`). What is out of sight changes at once (`sight` in `motion.js`),
    except rows that enter or leave a list: their places open and close together.

25. **The app leaves the on-screen keyboard its part of the page.** While the composer has the
    focus, `#app` takes what is left above it (`initKeyboard` in `app.js`). The header stays
    where it is. The chat and the composer go up along with the keyboard as pictures, and the
    page takes its new layout once they are in place (`Chat.lift`): neither layout nor scrolling
    can keep up with the keyboard evenly. When the keyboard leaves, only the composer follows it.
    The eyes are on the text, so that stays where it is until the keyboard has gone, and then the
    browser scrolls it down. While a docked panel slides, the text goes along with the composer.
    When a phone is turned with its keyboard open, the page takes the new layout at once.
    The composer takes the focus without scrolling, or iOS shifts the whole page.
