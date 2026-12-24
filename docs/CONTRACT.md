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
   turn's last. Forbidden: inferring "this turn is over" from the content, role or position of a
   backend transcript row.

2. **The reason a turn failed is classified by klax; the detail text belongs to the backend.**
   `turnErrorReason` (`cmd/klax/error_reason.go`) maps a run failure onto the fixed set of reasons
   stored in the queue. The exact message lives only in the backend's own transcript and is parsed
   in one place per backend (`runner.ParseCodexTerminalError` for codex). Forbidden: persisting a
   copy of the message into the queue, and forbidden: a second formatter for it — the messenger and
   the reconstructed UI render the same parse.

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
   count, and only its own `/api/transcript` waits. Forbidden: a separate reload path, per-client state on the
   server, or a turn row copying a session-level value.

6. **The unread axis is the durable `(turn_seq, block_seq)`,** carried on the wire and stored as
   `read_pos` `"<turn_seq>.<block_seq>"` and encoded in the client as `pos = turn * POS_MULT + block`
   (`cmd/klax/ui_static/render.js`). Forbidden: a second position scheme, and forbidden: re-zeroing
   an axis the server did not move. Management and viewing access select independent persistent
   positions on this same axis (`read_pos`, `read_pos_ro`); changing a credential does not change
   its role's position.

7. **Live animation has one serialization point.** Every live trigger goes through `commitLive`
   guarded by `liveBusy` (`cmd/klax/ui_static/app.js`), which accumulates instead of stacking.
   Forbidden: rendering live outside it.

8. **Dropdowns are a custom component** (`cmd/klax/ui_static/tabs.js`). A native `<select>` hides
   its open state from JS, so a background refresh drops it.

9. **A row's visual class is computed once.** `blockCls` (`cmd/klax/ui_static/render.js`) maps a
   row to its class for standalone rows and grouped blocks alike, and the same class is the
   grouping discriminator, so a group can never mix classes. Forbidden: a second class mapping at
   a call site.

10. **Compaction is an ordinary tool row.** `internal/history/history.go` emits it as
    `Role: "tool"` for both backends, on the live and the reload path alike. Forbidden: a dedicated
    compaction block type or a special case in the renderer.

11. **The context line is emitted whenever `ctx_used > 0`,** with or without a known window
    (`cmd/klax/readmodel.go`), and it is the turn's last element. Forbidden: gating it on the
    window being known.

## Session identity

12. **A session is `(sessKey, klax_id)`.** `klax_id` is an opaque id of `[A-Za-z0-9]`
    (`internal/ids`), unique across the store at creation and compared only for equality; its
    length is not part of any contract (`internal/session/session.go`). Every surface names it
    `klax_id`. Runners are keyed by it (`runnerKey`, `cmd/klax/daemon.go`) and a queued message
    binds to it at enqueue. Forbidden: resolving a running turn through the chat's *active*
    session, and forbidden: parsing an id or relying on its length.

13. **Backend and CWD freeze once a session has messages.** Both surfaces refuse the change under
    the store lock (`cmd/klax/commands.go`, `cmd/klax/ui_settings.go`), which is what keeps a
    turn's file-link keys stable. Everything else that affects a run is only busy-gated.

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
    an existing event inside v2.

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
    only appends blocks, and a local file link is published or recorded as text at its first build
    (`MarkUnpublished`, `internal/sessfiles/links.go`). The turn's head — state, context line — is
    what changes; a terminal error block is appended. A build that could not record a link's
    outcome is not final and is rebuilt (`uiFileLinkRetry`, `cmd/klax/ui.go`). klax's own blocks
    (error, cancel, hook warnings) stay last, so a backend record arriving after them shifts them,
    and a backend error replaces klax's generic one (`explainedByTranscript`,
    `cmd/klax/readmodel.go`). Forbidden: amending a published block from a later record, and
    forbidden: publishing a link recorded as text.
