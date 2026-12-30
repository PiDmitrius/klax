// One page-wide model and event stream. Every interface mounts one chat.
import { TurnModel, ordLess, applyMerge } from "./model.js";
import { renderSession, readPositions, beginShift, playShift, fadeOutDivider, dividerPos, DIVIDER_FADE_MS, parsePos, decodePos, textOf, textAt } from "./render.js";
import { changesLoop, cursorEpoch, cursorSeq, wakeChanges } from "./events.js";
import { api, apiError, hasCoarsePointer, copyText, flashCopied, bindButtonActivation, setHome, syncInterval } from "./base.js";
import { initAuth, isReadOnly } from "./auth.js";
import { selectionInLog, saveSelection, restoreSelection, savePoint, findPoint, initShortScroll, onTouchEnd } from "./scroll.js";
import { initCompose, dropDraft, recoverOutbox, outboxList } from "./compose.js";
import { TabStrip, initSettings, openDraft, maybeRefreshSettings } from "./tabs.js";
import { injectEmojiFont } from "./emoji.js";
import { showNotice } from "./notices.js";
import { initSystem, systemRestartNotice } from "./system.js";
import { initDialogs } from "./modal.js";
import { parseHash, setScope, currentScope, sameScope, inScope, filterScope, storageKey, writeHash, initGroups } from "./scope.js";
import { neighborIn } from "./selection.js";
import { MOTION_MS, crossfade, dissolve, places, slide } from "./motion.js";
import { initDebug } from "./debug.js";
import { classic, dragEdge, mountLayout, viewPreference } from "./layout.js";

const model = new TurnModel();
const SERVER_EPOCH_KEY = "klax_server_epoch";
let serverEpoch = null;
try { serverEpoch = sessionStorage.getItem(SERVER_EPOCH_KEY); } catch(_){}
const loaded = {};        // klaxId -> transcript loaded?
const transcriptLoads = {}; // klaxId -> shared initial-load promise
const readThrough = {};   // klaxId -> encoded (turn,block) read watermark (pos()); undefined until seeded
const readReportTimer = {}; // klaxId -> pending POST /api/read timer
const readSaved = {}, readSending = {}; // klaxId -> confirmed / in-flight read position
const readFailing = {};     // klaxId -> a retryable read report failure was already shown
// The live channel is the one judge of reachability: while it is down read reports wait, and a
// request that failed retries after its next successful response instead of on its own timer.
let liveDown = false;
const liveWaiters = new Map(); // key -> retry
function whenLive(key, retry){ liveWaiters.set(key, retry); }
const READ_DWELL_MS = 1600;
const BADGE_DELAY_MS = READ_DWELL_MS + 800;
// Live channel. `after` is the ring cursor every applied snapshot/changes response advances. While
// a window or page of a session is in flight its events inside the requested range wait in
// `buffered`; an applied load leaves a skip (its `at` and range) so events it already contains are
// not applied twice.
let after = "", pendingSelect = "";
let tabs = new Map(), tabOrder = []; // the strip as published: tab wire objects by klaxId, and their order
const winReq = {}, loading = {}, buffered = {}, skips = {};
const restoreAfterResync = new Set(); // sessions whose windows a resync still owes
const refreshing = {}; // klaxId -> a window is being replaced in place; the old DOM stays until it is done
const affectedNow = new Set();
const SCROLL_IDLE_MS = 160;
const BOTTOM_TOLERANCE = 2;
const COMMIT_MS = 250;
let sessionList = []; // last session strip — for hash-change validity + lookups
let pendingOutboxRecovery = null;
const moreFor = {}; // klaxId -> has-older-history flag (pagination)
const loadingOlder = {}; // klaxId -> a loadOlder() is in flight (guards the auto-load-on-scroll + the initial fill)
// Timeline window (anchored on the "непрочитанные сообщения" line = the read watermark). Measured in
// BUBBLES (a user turn = its message bubble + one per answer block/tool call; a standalone = 1) — the
// unit the user sees, so one big turn counts as many, not one. CAP is the loadOlder page in turn
// groups (server pagination unit).
//   - everything at/below the line (all unread) is ALWAYS kept;
//   - ≥ KEEP_ABOVE bubbles of read context are kept above the line (rounded up to a turn boundary);
//   - older rows evict from the top once total bubbles exceed WIN_MAX (never the viewport-to-bottom range);
//   - the line is loaded with it (ensureLineLoaded pulls older pages if it sits above the first page);
//   - older history auto-loads CAP turns at a time when the user scrolls to the top of what is loaded.
const KEEP_ABOVE = 60, CAP = 20, WIN_MAX = 120;

function documentVisible(){ return typeof document === "undefined" || document.visibilityState !== "hidden"; }
// Tab-hide flushes pending progress with keepalive before freezing.
// Confirmed positions and positions already in flight need no repeated report.
function clearReadReport(klaxId){
  clearTimeout(readReportTimer[klaxId]);
  delete readReportTimer[klaxId];
}
function confirmRead(klaxId, p){
  if(p > (readSaved[klaxId] || 0)) delete readFailing[klaxId];
  readSaved[klaxId] = Math.max(readSaved[klaxId] || 0, p);
  if(readThrough[klaxId] <= readSaved[klaxId]) clearReadReport(klaxId);
}
function reportRead(klaxId){
  if(!klaxId || readThrough[klaxId] === undefined) return;
  if(readReportTimer[klaxId]) return;
  readReportTimer[klaxId] = setTimeout(() => { delete readReportTimer[klaxId]; flushRead(klaxId); }, syncInterval());
}
function flushRead(klaxId){
  if(!klaxId || readThrough[klaxId] === undefined) return;
  clearReadReport(klaxId);
  const p = readThrough[klaxId];
  if(p <= Math.max(readSaved[klaxId] || 0, readSending[klaxId] || 0)) return;
  if(liveDown || liveWaiters.has("read:" + klaxId)) return whenLive("read:" + klaxId, () => flushRead(klaxId));
  readSending[klaxId] = p;
  let retry = false;
  const { turn, block } = decodePos(p);
  api("/api/read", { method: "POST", keepalive: true, headers: { "Content-Type": "application/json" }, body: JSON.stringify({ klax_id: klaxId, read_pos: turn + "." + block }) })
    .then(r => {
      if(readThrough[klaxId] === undefined) return;
      if(r.ok) confirmRead(klaxId, p);
      else {
        retry = r.status === 408 || r.status === 429 || r.status >= 500;
        if(!retry || !readFailing[klaxId]) return apiError(r, "Не удалось сохранить отметку прочитанного").then(showNotice);
      }
    }).catch(() => { retry = true; }).finally(() => {
      if(readSending[klaxId] === p) delete readSending[klaxId];
      if(retry && readThrough[klaxId] > Math.max(readSaved[klaxId] || 0, readSending[klaxId] || 0)){
        readFailing[klaxId] = true;
        whenLive("read:" + klaxId, () => flushRead(klaxId));
      }
    });
}
// Safari can reuse the previous edge colour until the fixed box changes size for a frame.
let tintFrame = 0;
function refreshSafariTint(){
  const tint = document.getElementById("safari-tint");
  if(!tint.getClientRects().length) return;
  cancelAnimationFrame(tintFrame);
  tint.classList.add("refresh");
  tintFrame = requestAnimationFrame(() => {
    tintFrame = requestAnimationFrame(() => {
      tint.classList.remove("refresh");
      tintFrame = 0;
    });
  });
}
function applyTheme(t){
  document.documentElement.dataset.theme = t;
  try { localStorage.setItem("klax_theme2", t); } catch(e){}
  const tc = document.getElementById("theme-color");
  if(tc) tc.content = getComputedStyle(document.documentElement).getPropertyValue("--panel").trim();
  refreshSafariTint();
  const b = modules.theme; if(b) b.textContent = t === "dark" ? "☀️" : "🌙";
}

// characterBox is where the character before a point in a text is drawn.
function characterBox(node, end){
  const range = new Range();
  range.setStart(node, end - 1);
  range.setEnd(node, end);
  return range.getBoundingClientRect();
}

// Selection, geometry and animation belong to a single timeline. Session data and
// the live channel are shared by the page.
class Chat {
  constructor(root, onSelect){
    this.viewport = root; // Unobstructed area, even when the log scrolls behind the header.
    this.log = root.querySelector("#log");
    this.col = root.querySelector("#logcol");
    this.status = root.querySelector("#transcriptstatus");
    this.down = root.querySelector("#tobottom");
    this.up = root.querySelector("#tounread");
    this.onSelect = onSelect;
    this.empty = root.querySelector("#scopeempty");
    this.active = "";
    this.shownSession = "";
    this.covered = false;
    this.bottomJumpFrame = 0;
    this.slide = null;
    this.lifting = null;
    this.hung = null;
    this.tapped = null;
    this.stick = true;
    this.gestureItems = null;
    this.readScrollTimer = 0;
    this.readTouching = false;
    this.readScrolling = false;
    this.readTop = 0;
    this.readItems = new Map();
    this.readTimer = 0;
    this.badgeTimer = 0;
    this.liveRenderRAF = 0;
    this.liveRenderSession = "";
    this.liveBusy = false;
    this.liveDirty = false;
    this.liveGateTimer = 0;
    this.scrollTopFor = {};
    this.leftFor = {};
    this.rest = null;
    this.restTimer = 0;
    this.room = 0;
    this.watchedImages = new WeakSet();
    this.unreadJump = {};
  }

  mount(composerRoot){
    this.composer = composerRoot;
    this.editor = initCompose(composerRoot, {
      getActive: () => this.active, readOnly: isReadOnly, offline: () => liveDown, notice: showNotice,
      onAfterSend: () => this.afterSend(),
    });
    // Delegated copy affordances: the copied object flashes, not the button.
    const log = this.log;
    if(log) log.addEventListener("click", e => {
      const target = e.target.closest && e.target.closest(".copy, .mcopy, .body code");
      if(target){
        let text, flash;
        if(target.classList.contains("mcopy")){
          const msg = target.closest(".msg");
          if(msg) text = msg._raw;
          flash = msg;
        } else if(target.classList.contains("copy")){
          const pre = target.closest("pre");
          const code = pre && pre.querySelector("code");
          if(code) text = code.textContent || "";
          flash = pre;
        } else {
          if(target.closest("pre")) return;
          const sel = window.getSelection && window.getSelection();
          if(sel && !sel.isCollapsed) return;
          text = target.textContent || "";
          flash = target;
        }
        if(text === undefined) return;
        copyText(text, () => flashCopied(flash));
        return;
      }
      const msg = e.target.closest && e.target.closest(".msg.has-actions");
      const sel = window.getSelection && window.getSelection();
      const interactive = e.target.closest && e.target.closest("a, button, input, textarea, select, label");
      if(!msg || interactive || (sel && !sel.isCollapsed)) return;
      this.showActions(msg);
    });
    document.addEventListener("click", e => {
      if(this.log.contains(e.target) && e.target.closest(".msg.has-actions")) return;
      this.showActions(null);
    });
    window.addEventListener("pageshow", () => this.resetMobileComposerFocus());
    this.bindNavigation(log);
    this.initReadTouch(log);
    ({clientWidth: this.width, clientHeight: this.height} = log);
    log.addEventListener("scroll", () => {
      // The observer below has not followed yet. A shorter log hides the end of the chat until then.
      if(log.clientWidth !== this.width || this.stick && !this.gestureItems && log.clientHeight < this.height) return;
      if(log.scrollTop !== this.rest?.top) this.seekRest();
      if(!loaded[this.active]) return;
      if(this.bottomJumpFrame) return;
      const {hung, stick} = this;
      if(!this.slide && !hung || this.gestureItems) this.stick = this.atBottom(); // on the way it can be there for a moment
      if(hung && this.gestureItems){
        // The reader has come to the end from the place of the text.
        if(this.stick && !stick && log.scrollTop > this.readTop) this.readTop = Math.min(this.readTop, hung.top);
        hung.top = Infinity; // the text stays where the finger leaves it
      }
      if(log.scrollTop < this.room + 300) this.dropRoom(); // before it comes in sight
      if(this.active) this.scrollTopFor[this.active] = this.place() - this.room;
      // Auto-load older history: only while the user is scrolled UP (not `stick`) and nearing the top of
      // what's loaded. The `!stick` guard is essential: when the whole window fits the viewport (short
      // window / small screen) the view is simultaneously "at the bottom" (stick → capWindow evicts) AND
      // "near the top" (scrollTop small) — without it, auto-load and capWindow ping-pong the same page
      // forever. loadOlder is guarded + preserves the scroll position, so this stays a smooth scroll up.
      if(this.active && !this.stick && log.scrollTop < 300 && moreFor[this.active] && !loadingOlder[this.active]) loadOlder(this.active);
      this.sampleRead(this.gestureItems);
      this.scheduleReadProgress();
      this.toggleToBottom();
    });
    this.status.querySelector("button").addEventListener("click", () => { if(this.active) this.selectLater(this.active); });
    bindButtonActivation(this.down, () => this.jumpToBottom());
    bindButtonActivation(this.up, () => {
      this.releaseBottomJump();
      this.drop();
      this.gestureItems = null;
      this.unreadTarget()?.scrollIntoView({ block: "start", behavior: "smooth" });
    });
    const resized = () => { this.sampleRead(); this.scheduleReadProgress(); };
    new ResizeObserver(() => { this.follow(); resized(); }).observe(log);
    window.visualViewport?.addEventListener("resize", resized);
    window.visualViewport?.addEventListener("scroll", resized);
  }

  bindNavigation(log){
    const allowReadOnScroll = () => {
      if(this.covered) return;
      this.releaseBottomJump();
      // A passive wheel listener may already see the new scrollTop. Keep the last sample.
      this.gestureItems ??= this.readItems;
      this.scheduleReadProgress();
    };
    if(log){
      log.addEventListener("wheel", allowReadOnScroll, { passive: true });
      log.addEventListener("pointerdown", allowReadOnScroll, { passive: true });
      if("onscrollend" in log){
        // Native momentum can outlast the pause between delivered scroll events.
        log.addEventListener("scroll", () => { if(this.gestureItems) this.readScrolling = true; });
        log.addEventListener("scrollend", () => {
          if(!this.readScrolling) return;
          this.readScrolling = false;
          this.scheduleReadProgress();
        });
      }
      log.addEventListener("scrollend", () => this.lifting?.descend?.());
    }
    document.addEventListener("keydown", e => {
      if(e.defaultPrevented || e.target.closest("input, textarea, select, [contenteditable]")) return;
      if(["ArrowUp", "ArrowDown", "PageUp", "PageDown", "Home", "End", " "].includes(e.key)) allowReadOnScroll();
    });
  }

  afterSend(){
    this.releaseBottomJump();
    this.stick = true;
    refreshStrip();
    this.stickToBottom();
  }

  jumpToUnread(klaxId){ this.unreadJump[klaxId] = true; }
  focusComposer(){
    const input = this.editor.input;
    // On a phone, programmatic focus is not equivalent to an open keyboard: depending on whether the
    // call still belongs to a user gesture, Safari may open it, keep a hidden focus, or scroll the
    // textarea under it. Only a real tap focuses the mobile composer. Desktop keeps its keyboard-first
    // workflow and explicit focus restoration.
    if(!input || !documentVisible()) return;
    if(hasCoarsePointer()){
      if(document.activeElement === input) input.blur();
    } else input.focus({ preventScroll: true });
  }
  resetMobileComposerFocus(){ if(hasCoarsePointer()) this.focusComposer(); }
  // settledDistance measures how far the view is from the SETTLED bottom of the timeline.
  // #logcol.offsetHeight is layout geometry: unlike log.scrollHeight it is NOT inflated by
  // the transient FLIP offsets (a unit mid-slide extends the scrollable overflow), so
  // stick/pin decisions taken during a live animation stay correct.
  settledDistance(log){
    const col = this.col;
    // The composer is a normal-flow sibling, so log.clientHeight already ends exactly at its top.
    const h = col ? col.offsetHeight : log.scrollHeight;
    return h - log.scrollTop - log.clientHeight;
  }
  atBottom(){ const log = this.log; return !log || this.settledDistance(log) <= BOTTOM_TOLERANCE; }
  stickToBottom(){
    const sc = this.log;
    const col = this.col;
    this.rest = null;
    // pin to the settled bottom, not the animation-inflated scrollHeight — pinning to the
    // inflated max overshoots, then snaps back when the slide finishes.
    if(sc && !this.hung){ // a hanging text comes there itself
      sc.scrollTop = Math.max(0, (col ? col.offsetHeight : sc.scrollHeight) - sc.clientHeight);
      this.readTop = sc.scrollTop;
    }
    this.toggleToBottom();
  }
  jumpToBottom(){
    this.releaseBottomJump();
    this.drop();
    const log = this.log;
    if(!log) return;
    const from = log.scrollTop;
    this.stick = false;
    const items = this.readItems;
    this.readTop = from;
    const overflow = log.style.overflowY;
    log.style.overflowY = "hidden";
    void log.offsetHeight;
    log.scrollTop = from;
    log.style.overflowY = overflow;
    const start = log.scrollTop;
    let started;
    const frame = now => {
      if(started === undefined) started = now;
      const progress = Math.min(1, (now - started) / COMMIT_MS);
      const target = Math.max(0, log.scrollTop + this.settledDistance(log));
      log.scrollTop = start + (target - start) * (1 - Math.pow(1 - progress, 3));
      this.sampleRead(items);
      if(progress < 1){ this.bottomJumpFrame = requestAnimationFrame(frame); return; }
      this.bottomJumpFrame = 0;
      this.stick = true;
      this.stickToBottom();
      this.scheduleReadProgress();
      if(this.liveDirty) this.scheduleLiveRerender(this.active);
    };
    this.bottomJumpFrame = requestAnimationFrame(frame);
  }
  releaseBottomJump(){
    if(!this.bottomJumpFrame) return;
    cancelAnimationFrame(this.bottomJumpFrame);
    this.bottomJumpFrame = 0;
    this.stick = this.atBottom();
    if(this.liveDirty) this.scheduleLiveRerender(this.active);
  }
  rememberScroll(klaxId){
    const log = this.log;
    this.drop();
    if(!klaxId || klaxId !== this.shownSession || !loaded[klaxId]) return;
    this.scrollTopFor[klaxId] = log.scrollTop - this.room;
    this.leftFor[klaxId] = {width: log.clientWidth, rest: this.stick ? null : {hold: this.holdPlace("top")}};
  }
  // restoreScroll takes a session drawn at its end to where it was left.
  restoreScroll(klaxId){
    const log = this.log, left = this.leftFor[klaxId];
    if(!klaxId || this.scrollTopFor[klaxId] === undefined) return;
    if(left && left.width !== log.clientWidth){
      ({width: this.width, rest: this.rest} = left);
      return this.follow();
    }
    log.scrollTop = Math.min(this.scrollTopFor[klaxId], Math.max(0, log.scrollHeight - log.clientHeight));
    this.stick = this.atBottom();
    this.toggleToBottom();
  }
  watchInlineImages(col){
    col.querySelectorAll("img.att").forEach(img => {
      if(this.watchedImages.has(img)) return;
      this.watchedImages.add(img);
      const settle = () => {
        if(!col.contains(img)) return;
        if(this.stick) this.stickToBottom();
        this.sampleRead();
      };
      if(!img.complete){
        img.addEventListener("load", settle, { once: true });
        img.addEventListener("error", settle, { once: true });
      }
    });
  }

  // rerender(klaxId, live): live=true marks event-driven updates — they run through the
  // FLIP snapshot (render.js beginShift/playShift) so new messages slide in and a vanished
  // unread divider collapses smoothly instead of jerking the screen. Structural renders
  // (tab switch, transcript load, pagination, foregrounding) stay instant — their scroll
  // repositioning must not be animated over.
  rerender(klaxId, live, force){
    if(klaxId !== this.active || !loaded[klaxId] || refreshing[klaxId]) return;
    if(!live && (this.liveBusy || this.lifting) && klaxId === this.active && !force){
      this.liveDirty = true;
      return;
    }
    if(!live){ // a structural render (tab switch, load, foreground) supersedes any queued live animation
      if(this.liveRenderRAF){ cancelAnimationFrame(this.liveRenderRAF); this.liveRenderRAF = 0; this.liveRenderSession = ""; }
      if(this.liveGateTimer){ clearTimeout(this.liveGateTimer); this.liveGateTimer = 0; }
      this.liveBusy = false; this.liveDirty = false;
    }
    if(this.col) this.still(() => this.draw(klaxId, live));
  }

  draw(klaxId, live){
    const {log, col} = this;
    this.drop();
    if(!live) this.dropRoom();
    const keyed = el => el?.dataset.renderKey, place = el => el.getBoundingClientRect().top - col.getBoundingClientRect().top;
    const rows = live ? Array.from(col.children).filter(keyed).map(el => [keyed(el), place(el)]) : [];
    const anchorLive = !!(live && log);
    const previousDivider = anchorLive && col.querySelector(".readline");
    // The line introduces a batch. Advancing its counter must not split and rejoin
    // the same bubble at every read timeout.
    const dismissing = previousDivider && rawUnreadCount(klaxId) === 0;
    const anchor = anchorLive && !this.stick && this.viewAnchor(dismissing && previousDivider);
    const snap = live ? beginShift(col) : null;
    if(!previousDivider || dismissing) this.dividerAfter = readThrough[klaxId];
    else previousDivider.classList.remove("leaving");
    const tab = sessionList.find(s => s.klax_id === this.active);
    if(this.shownSession !== this.active){
      col.replaceChildren(); // a turn of another session can have the same key
      this.seekRest();
    }
    this.shownSession = this.active;
    const selection = saveSelection(col);
    renderSession(col, model.turns(this.active), this.dividerAfter, isReadOnly() ? null : (state, seq) => this.stopTurn(klaxId, state, seq), tab && tab.ctx_window, isReadOnly());
    restoreSelection(col, selection);
    this.watchInlineImages(col);
    if(moreFor[this.active]){ // older history exists → a "load earlier" button at the top
      const m = document.createElement("button");
      m.id = "more"; m.textContent = "↑ Загрузить раньше";
      m.addEventListener("click", () => loadOlder(klaxId, true)); // showTop: reveal the loaded rows
      m.style.marginTop = this.room + "px";
      col.insertBefore(m, col.firstChild);
      // The messages taken off the top (capWindow) leave their room. Scrolling cannot make up for them exactly:
      // WebKit does it by whole pixels, and the chat would twitch.
      const first = m.nextElementSibling, was = rows.findIndex(([key]) => key === keyed(first));
      if(was > 0) m.style.marginTop = (this.room += rows[was][1] - place(first)) + "px";
    }
    const dv = col.querySelector(".readline");
    this.trackRead(dv);
    if(this.unreadJump[this.active]){
      if(dv){
        this.gestureItems = null;
        dv.scrollIntoView({ block: "start" });
        this.stick = this.atBottom();
      }
      delete this.unreadJump[this.active];
    } else if(this.stick){
      // Follow output only while its beginning fits. An insert above a queue stays above it.
      const target = this.unreadTarget(dv);
      const offset = target && target.getBoundingClientRect().top - this.viewport.getBoundingClientRect().top;
      if(target && offset >= -1 && offset < this.settledDistance(log) - 1){
        log.scrollTop += offset;
        this.stick = false;
        if(this.slide) this.slide.hold = this.holdPlace("top"); // not the end of the chat any more
      } else this.stickToBottom();
    } else if(anchor) this.restoreAnchor(anchor);
    this.toggleToBottom();
    this.sampleRead();
    if(snap) playShift(col, snap); // after scroll decisions: deltas = exact visual shifts
  }

  rerenderStructural(klaxId, force){ this.rerender(klaxId, false, force); }

  // dropRoom takes the room of the trimmed messages away from above the others.
  dropRoom(){
    if(!this.room) return;
    this.log.scrollTop -= this.room;
    this.readTop -= this.room; // the reader has passed nothing
    if(this.hung) this.hung.top -= this.room;
    this.room = 0;
    this.col.querySelector("#more").style.marginTop = "";
  }

  // scheduleLiveRerender funnels every live content update through the serialization gate.
  // Gate OPEN → commit on the next frame (same-frame events still coalesce via the rAF). Gate
  // CLOSED (an entrance is playing) → just mark dirty; commitLive's timer flushes the
  // accumulated changes as ONE further animation the moment the gate reopens. The model was
  // already patched before we got here, so nothing waits on the DOM — only the animation does.
  scheduleLiveRerender(klaxId){
    if(klaxId !== this.active) return;
    if(this.liveBusy || this.bottomJumpFrame || this.lifting){ this.liveDirty = true; return; } // an animation is in flight — accumulate, don't stack
    this.liveRenderSession = klaxId;
    if(this.liveRenderRAF) return;
    this.liveRenderRAF = requestAnimationFrame(() => {
      const c = this.liveRenderSession;
      this.liveRenderRAF = 0;
      this.liveRenderSession = "";
      if(c === this.active) this.commitLive(c);
    });
  }

  // commitLive paints one animated frame and closes the gate for COMMIT_MS. Whatever arrives
  // during that window sets liveDirty and is flushed as a single further animation when the
  // gate reopens — so a burst of streamed blocks queues into clean, non-overlapping grows.
  commitLive(klaxId){
    if(this.liveBusy || this.bottomJumpFrame || this.lifting){ this.liveDirty = true; return; } // an animation is in flight — accumulate; openGate flushes it as one further animation
    this.liveBusy = true;
    this.liveDirty = false;
    if(this.liveGateTimer) clearTimeout(this.liveGateTimer);
    const openGate = () => {
      this.liveGateTimer = 0;
      const dirty = this.liveDirty;
      this.liveBusy = false;
      this.flushReadProgress();
      if(dirty && this.active) this.scheduleLiveRerender(this.active);
    };
    const paint = () => {
      this.rerender(klaxId, true);
      this.liveGateTimer = setTimeout(openGate, COMMIT_MS);
    };
    const collapse = () => {
      if(!this.moving()) return paint();
      this.liveDirty = true; // the gap closes once the view is at rest
      openGate();
    };
    // ONLY when the read line is being dismissed (nothing left unread but the line is still in the DOM):
    // the real in-flow .readline first fades out in place where it sits (scrolls with the messages, no
    // ghost). The collapse waits DIVIDER_FADE_MS so the messages never slide through a visible line.
    const col = this.col;
    const allRead = rawUnreadCount(klaxId) === 0;
    if(allRead) this.clearBadgeDelay();
    if(col && allRead && fadeOutDivider(col)) this.liveGateTimer = setTimeout(collapse, DIVIDER_FADE_MS);
    else paint();
  }

  // stopTurn is the turn ✕: a running turn aborts the whole session (run + queue), a queued one
  // drops only itself. Resolves false when the button should become usable again.
  stopTurn(klaxId, state, seq){
    if(isReadOnly() || this.active !== klaxId) return false;
    const post = (path, body) => api(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
    if(state !== "enq"){ post("/api/abort", { klax_id: klaxId }).catch(()=>{}); return true; }
    return post("/api/cancel", { klax_id: klaxId, turn_seq: seq }).then(r => {
      if(r.ok) return true;
      return r.json().then(b => b.error.message).catch(() => "Не удалось отменить сообщение")
        .then(m => { showNotice(m, "warning"); return false; });
    }, () => { showNotice("Не удалось отменить сообщение", "error"); return false; });
  }

  showTranscriptStatus(message = "", retry = false){
    const box = this.status;
    if(message){ // the last one stays while the box fades out
      dissolve(box);
      box.querySelector("span").textContent = message;
      box.querySelector("button").classList.toggle("hidden", !retry);
    }
    box.classList.toggle("hidden", !message);
    const log = this.log;
    log.style.visibility = message ? "hidden" : "";
    log.setAttribute("aria-busy", String(!!message && !retry));
    this.toggleToBottom();
  }

  // viewAnchor records the first visible message and its offset from the unobstructed top;
  // restoreAnchor scrolls so that message is back at the same offset. When the unread line leaves, what it
  // has introduced is being read and stays. The messages above close in.
  viewAnchor(line){
    const log = this.log, col = this.col;
    if(!log || !col) return null;
    this.drop(); // a hanging text is not in its place
    const {top, bottom} = this.viewport.getBoundingClientRect();
    if(line && line.getBoundingClientRect().top < bottom){
      const pos = dividerPos(line);
      return { pos, offset: textAt(col, pos).getBoundingClientRect().top - top };
    }
    for(const el of col.children){
      if(el.dataset && /^turn:/.test(el.dataset.renderKey || "") && el.getBoundingClientRect().bottom > top) return { key: el.dataset.renderKey, offset: el.getBoundingClientRect().top - top };
    }
    return null;
  }
  restoreAnchor(a){
    const log = this.log, col = this.col;
    if(!log || !col) return;
    const el = a.pos ? textAt(col, a.pos) : Array.from(col.children).find(el => el.dataset && el.dataset.renderKey === a.key);
    if(!el) return;
    const delta = el.getBoundingClientRect().top - this.viewport.getBoundingClientRect().top - a.offset;
    if(Math.abs(delta) >= 1) log.scrollTop += delta;
  }

  // Under the drawer or a dialog the chat goes on with its updates, but nothing in it is being read.
  setCovered(covered){
    if(this.covered === covered) return;
    this.covered = covered;
    if(covered){ this.pauseRead(); this.resetReadScroll(); }
    else this.resumeRead();
  }

  // resumeRead goes on with the reading once what held it back is over.
  resumeRead(){
    this.sampleRead();
    this.scheduleReadProgress();
  }

  // firstLine returns the first visible character of the messages, by the point after it. The point stays good
  // when the text wraps anew, the chat moves in the page or draws the message again.
  firstLine(){
    const {top} = this.viewport.getBoundingClientRect(), range = new Range();
    for(const el of this.col.children){
      if(!el.dataset.renderKey || el.getBoundingClientRect().bottom <= top) continue;
      const texts = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
      while(texts.nextNode()){
        const {currentNode: node} = texts;
        range.selectNodeContents(node);
        if(!node.parentElement.closest(".body") || range.getBoundingClientRect().bottom <= top) continue;
        let from = 1, to = node.length;
        while(from < to){
          const middle = from + to >> 1;
          if(characterBox(node, middle).bottom > top) to = middle; else from = middle + 1;
        }
        while(from > 1 && !characterBox(node, from).height) from--; // a collapsed space has no box
        return savePoint(this.col, node, from);
      }
    }
  }

  // lineTop is where the line of a point comes to stand: messages enter and shift by `top`.
  lineTop(point){
    const [node, end] = findPoint(this.col, point) || [];
    if(!end) return; // the message is gone
    let {top} = characterBox(node, end);
    for(let el = node.parentElement; el !== this.col; el = el.parentElement) top -= parseFloat(getComputedStyle(el).top) || 0;
    return top;
  }

  // holdPlace returns what puts the chat back to its present place of reading, whatever becomes of its size and of
  // the messages above: to its end, or to where the first line in sight is as far as now from the top of the chat or
  // from the bottom of the composer, whose height may change. A session that comes in meanwhile keeps the place
  // it opens at.
  holdPlace(edge){
    const shown = this.shownSession, line = !this.stick && this.firstLine();
    const place = () => (line ? this.lineTop(line) : this.col.getBoundingClientRect().top)
      - (edge === "top" ? this.viewport : this.composer).getBoundingClientRect()[edge];
    const was = place();
    return () => this.settle(shown, () => place() - was);
  }

  // settle moves the chat by `way` once its size has changed.
  settle(shown, way){
    if(this.stick) this.stickToBottom();
    else if(this.shownSession !== shown) this.stick = this.atBottom();
    else {
      const y = Math.round(way()); // WebKit scrolls by whole pixels
      if(y) this.log.scrollTop += y; // a write of the same place would end a smooth scroll
    }
    this.toggleToBottom();
  }

  // seekRest notes the place of reading as soon as the chat has come to rest. It holds until the chat scrolls away.
  seekRest(){
    this.rest = null;
    clearTimeout(this.restTimer);
    this.restTimer = setTimeout(() => {
      if(this.slide || this.lifting) this.seekRest(); // still on the way
      else if(!this.stick) this.rest = {hold: this.holdPlace("top"), top: this.log.scrollTop};
    }, SCROLL_IDLE_MS);
  }

  // follow keeps the chat at its end or at its line when the log has got another size. In another width the text has
  // already wrapped anew, and only `rest` knows the line. If the end is in sight now, the chat stays there, and `rest`
  // still leads back from it.
  follow(){
    const {log, rest} = this, rewrapped = log.clientWidth !== this.width;
    ({clientWidth: this.width, clientHeight: this.height} = log);
    if(this.slide || this.shownSession !== this.active) return;
    if(rewrapped && rest){
      this.stick = false;
      this.still(rest.hold);
      rest.top = log.scrollTop;
      this.stick = this.atBottom();
    } else if(this.stick) this.stickToBottom();
    else this.toggleToBottom();
  }

  // heldPlace is what the slide under way holds, unless it has to yield, or else the present place.
  heldPlace(edge){
    this.slide?.step();
    return this.slide?.hold || this.holdPlace(edge);
  }

  // preserveReadingPosition makes a `change` to the size of the chat. `way` then finds what goes on changing it until
  // `finished`: the slide of a docked panel and a drag of its border rewrap messages all along.
  preserveReadingPosition(change, way){
    if(this.hung) this.lifting.ride();
    const selection = saveSelection(this.col);
    let hold;
    this.still(() => {
      hold = this.heldPlace(way ? "bottom" : "top");
      this.resetReadScroll();
      change();
      hold();
    });
    restoreSelection(this.col, selection);
    this.seekRest();
    const sliding = way?.();
    if(sliding) this.whileSliding(sliding, hold);
  }

  // place is where the chat is scrolled to, or will be once a hanging text has come down.
  place(){
    const {log, hung} = this, {scrollTop} = log;
    if(!hung) return scrollTop;
    return this.stick ? Math.max(0, scrollTop + this.settledDistance(log)) : Math.min(scrollTop, hung.top);
  }

  // drop takes a hanging text to its place at once.
  drop(){
    if(!this.hung) return;
    const {log} = this, top = this.place();
    this.hung = null;
    if(Math.abs(log.scrollTop - top) > 1) log.scrollTop = this.readTop = top; // a write would stop a coasting text
    this.col.style.marginBottom = "";
  }

  // lift gives the app its `margins` for the on-screen keyboard, which sets off at the time `start`.
  // The chat and the composer go along with it as pictures, the last line in sight at the composer. On the way the chat
  // has its full height, and the header covers what goes out at the top. The layout with the margins is tried at the
  // start, to know the way, and taken once in place. Without a `start` the way begins with the next frame, and the
  // composer waits for `lead` ms.
  // When the keyboard leaves, the eyes are on the text, and they would lose it on the way. So it hangs where it is, with
  // room below, until the keyboard has gone, and then comes down.
  // The keyboard of a phone that has been `turned` is in place already, and so is all the rest at once.
  lift(app, margins, start, lead = 0, turned){
    const {viewport, composer, col, log, shownSession: shown, editor: {input}} = this;
    const filters = app.querySelector('[data-module="filters"]'); // in a docked panel they are over the keyboard as well
    const seen = () => [col.getBoundingClientRect().top, composer.getBoundingClientRect().bottom, filters?.getBoundingClientRect().bottom];
    const lay = (value, place) => {
      const {clientHeight, scrollTop} = input;
      app.style.marginBlock = value;
      place();
      const lost = clientHeight - input.clientHeight;
      input.scrollTop = scrollTop + lost; // a field that gives way keeps its lower lines
      return lost;
    };
    const stop = () => {
      for(const a of this.lifting?.moves || []) a.cancel();
      this.drop();
      app.classList.remove("lowering");
      this.lifting = null;
    };
    const arrive = place => {
      if(lay(margins, place) > 0) this.showCaret();
      this.resumeRead();
      if(this.liveDirty) this.scheduleLiveRerender(this.active);
      if(this.tapped) this.showActions(...this.tapped);
    };
    this.resetReadScroll();
    const from = seen();
    stop();
    if(turned) return arrive(() => this.follow());
    const hold = this.heldPlace("bottom");
    lay(margins, hold);
    const to = seen(), scrolled = log.scrollTop;
    lay("", hold);
    const more = scrolled - log.scrollTop;
    const [text, box, row] = seen().map((y, i) => [from[i] - y, to[i] - y]);
    const land = () => {
      if(this.lifting?.moves !== moves) return; // WebKit reports the end twice when `still` comes in between
      stop();
      arrive(() => this.settle(shown, () => more));
    };
    // The browser scrolls the text down itself: at the full rate of the screen and by its whole pixels. A finger and a
    // coasting text go first. If the news of the end does not come, the text goes to its place at once.
    let late;
    const descend = () => {
      if(this.lifting !== lifting) return;
      lifting.descend = descend;
      clearTimeout(late);
      late = setTimeout(() => this.readTouching ? descend() : land(), 1000);
      if(this.readTouching || this.readScrolling) return;
      const top = this.place();
      if(Math.abs(log.scrollTop - top) < 2) return land();
      this.gestureItems = null; // this is not the reader's scroll
      log.scrollTo({top, behavior: "smooth"});
    };
    // As the keyboard of iOS moves. A leaving one is gone 90 ms after the composer. That wait is a step of the way:
    // WebKit can lose the end of an `endDelay`.
    const steps = margins ? [0, 300] : [...new Set([0, lead]), lead + 300, lead + 390];
    const duration = steps.at(-1), easing = "cubic-bezier(.22, .16, .15, 1)";
    const moves = [], move = (el, [from, to] = box) => {
      const a = el.animate(steps.map(ms => ({transform: `translateY(${ms > lead ? to : from}px)`, offset: ms / duration, easing})), {duration, fill: "both"});
      const begun = start ?? moves[0]?.startTime ?? null; // what joins later goes along with the rest
      if(begun !== null) a.startTime = begun;
      if(el === composer) a.onfinish = margins ? land : descend;
      moves.push(a);
    };
    const ride = el => {
      move(el);
      if(box.some((y, i) => Math.abs(y - text[i]) > .1)) move(col, text.map((y, i) => y - box[i])); // a short chat goes less
    };
    const lifting = this.lifting = {moves, move};
    move(composer);
    if(filters) move(filters, row);
    if(margins) return ride(viewport);
    app.classList.add("lowering");
    for(const jump of [this.down, this.up]) move(jump);
    this.hung = {top: log.scrollTop};
    col.style.marginBottom = "100dvh"; // room to hang in
    log.scrollTop = this.readTop = log.scrollTop - text[0];
    lifting.ride = () => { this.drop(); ride(log); }; // a docked panel on its way does not leave the text in place
    if(this.slide) lifting.ride();
  }

  // showActions shows the copy button and the time of `msg`, or hides those in sight. While the chat goes along with
  // the keyboard this waits, so that nothing in it changes on the way.
  showActions(msg){
    if(this.lifting){ this.tapped = [msg]; return; }
    this.tapped = null;
    const show = msg && !msg.classList.contains("show-actions");
    this.log.querySelectorAll(".msg.show-actions").forEach(el => el.classList.remove("show-actions"));
    if(show) msg.classList.add("show-actions");
  }

  // showCaret scrolls the field back to the line with the caret. The sizer has the same lines.
  showCaret(){
    const {input} = this.editor, text = this.composer.querySelector("#inputSizer").firstChild;
    const caret = input.selectionDirection === "backward" ? input.selectionStart : input.selectionEnd;
    input.scrollTop = Math.min(input.scrollTop, characterBox(text, caret + 1).top - characterBox(text, 1).top);
  }

  // still runs `act` with the chat off its way along with the keyboard. WebKit tells the place of a moving element
  // by the clock, so no two measurements on the way would agree.
  still(act){
    const {lifting} = this, moves = (lifting?.moves || []).filter(a => a.playState !== "idle").map(a => [a, a.startTime]);
    for(const [a] of moves) a.cancel();
    act();
    if(this.lifting === lifting) for(const [a, start] of moves){ a.play(); if(start !== null) a.startTime = start; }
  }

  // whileSliding calls `hold` with every size the log takes on the way, the last one included. It yields to
  // manual scrolling, to another session and to the next slide.
  whileSliding(way, hold){
    this.slide?.stop();
    const active = this.active;
    const slide = this.slide = {
      hold,
      step: () => { if(this.active === active && !this.gestureItems) this.still(slide.hold); else slide.stop(); },
      stop: () => {
        observer.disconnect();
        if(this.slide === slide) this.slide = null;
      },
    };
    const observer = new ResizeObserver(slide.step);
    observer.observe(this.log);
    way.finished.then(() => { if(this.slide === slide) slide.step(); slide.stop(); }, slide.stop);
  }

  resetReadScroll(){
    this.releaseBottomJump();
    clearTimeout(this.readScrollTimer);
    this.readScrollTimer = 0;
    this.gestureItems = null;
    this.readTouching = false;
    this.readScrolling = false;
  }

  initReadTouch(log){
    const release = e => {
      if(!this.readTouching || e.type === "touchend" && e.touches.length) return;
      this.readTouching = false;
      this.scheduleReadProgress();
      this.lifting?.descend?.();
    };
    log.addEventListener("touchstart", e => {
      this.resetReadScroll();
      this.gestureItems = this.readItems;
      this.readTop = log.scrollTop;
      this.readTouching = true;
      onTouchEnd(e.target, release, { passive: true });
    }, { passive: true });
    onTouchEnd(document, release, { passive: true }); // another finger can be the last one
  }

  pauseRead(){
    if(this.badgeTimer){
      this.clearBadgeDelay();
      if(this.covered || !documentVisible()) refreshStrip();
    }
    clearTimeout(this.readTimer);
    for(const item of this.readItems.values()) item.since = undefined;
  }

  clearBadgeDelay(){
    clearTimeout(this.badgeTimer);
    this.badgeTimer = 0;
  }

  // Hold the first badge while the reader keeps up. Each block keeps its own
  // deadline, so later arrivals cannot postpone a missed block.
  delayBadge(){
    const reveal = () => {
      let due = Infinity;
      for(const [p, item] of this.readItems){
        if(p > readThrough[this.active]) due = Math.min(due, item.badgeAt);
      }
      const left = due - performance.now();
      if(due < Infinity && left > 0){
        this.badgeTimer = setTimeout(reveal, Math.ceil(left));
        return;
      }
      this.badgeTimer = 0;
      if(rawUnreadCount(this.active)) refreshStrip();
    };
    this.badgeTimer = setTimeout(reveal, BADGE_DELAY_MS);
  }

  // Geometry belongs to this view. Only the contiguous prefix is reported to the session.
  trackRead(divider){
    const items = new Map(), base = readThrough[this.active];
    if(divider){
      const badgeAt = performance.now() + BADGE_DELAY_MS;
      for(const el of this.col.querySelectorAll("[data-pos]")){
        const p = Number(el.dataset.pos);
        if(p <= base) continue;
        const body = textOf(el), text = body.textContent, seen = this.readItems.get(p);
        const item = seen && seen.text === text ? seen : { badgeAt, text }; // an error can give its place to another block
        item.el = body;
        items.set(p, item);
      }
    }
    this.readItems = items;
    if(!items.size) this.up.classList.add("hidden");
  }

  unreadTarget(divider = this.col.querySelector(".readline")){
    if(this.dividerAfter === readThrough[this.active]) return divider;
    return this.readItems.values().next().value?.el;
  }

  sampleRead(gesture){
    clearTimeout(this.readTimer);
    const log = this.log;
    const dy = gesture ? log.scrollTop - this.readTop : 0;
    this.readTop = log.scrollTop;
    if(this.covered || !documentVisible() || this.shownSession !== this.active) return;
    if(!this.readItems.size) return;
    const rect = this.viewport.getBoundingClientRect(), view = window.visualViewport;
    // Where the visible part of the page begins. WebKit measures from there, other engines from the page.
    const edge = view ? view.pageTop + document.documentElement.getBoundingClientRect().top : 0;
    const top = Math.max(rect.top, edge);
    const bottom = Math.min(rect.bottom, edge + (view ? view.height : window.innerHeight));
    const now = performance.now();
    const crossed = y => dy > 0 ? y < top && y + dy >= top : dy < 0 && y > bottom && y + dy <= bottom;
    // A user reaching the end dismisses only events already on the page at gesture start.
    const remaining = this.settledDistance(log);
    const reachedEnd = remaining <= BOTTOM_TOLERANCE && remaining + dy > BOTTOM_TOLERANCE;
    let wait = Infinity, first = true;
    for(const [p, item] of this.readItems){
      if(reachedEnd && gesture.get(p) === item) item.done = true;
      const r = item.el.getBoundingClientRect();
      const start = r.top >= top - 1 && r.top < bottom;
      const end = r.bottom > top && r.bottom <= bottom + 1;
      if(first && !this.lifting){ // on the way with the keyboard nothing appears
        this.up.classList.toggle("hidden", item.done || r.top >= top - 1 || (item.start && r.bottom > top));
        first = false;
      }
      if(item.done) continue;
      // A fling can cross both edges between two frames. Reflow and auto-follow cannot.
      item.start ||= start || crossed(r.top);
      item.end ||= end || crossed(r.bottom);
      if(!item.start || !item.end) continue;
      if(crossed(dy > 0 ? r.bottom : r.top)){
        item.done = true;
        continue;
      }
      if(!start && !end) item.since = undefined;
      else {
        item.since ??= now;
        const left = item.since + READ_DWELL_MS - now;
        if(left <= 0) item.done = true;
        else wait = Math.min(wait, left);
      }
    }
    if(wait < Infinity) this.readTimer = setTimeout(() => {
      this.sampleRead();
      this.flushReadProgress();
    }, Math.ceil(wait));
  }

  // moving reports a view that is under the finger, coasting or on its way to the end or with the keyboard.
  moving(){ return !!(this.bottomJumpFrame || this.lifting || this.readScrollTimer || this.readTouching || this.readScrolling); }

  // Scroll and touch may collect edges, but must not move the divider under the finger.
  scheduleReadProgress(){
    if(this.covered) return;
    clearTimeout(this.readScrollTimer);
    const klaxId = this.active;
    this.readScrollTimer = setTimeout(() => {
      this.readScrollTimer = 0;
      if(this.readScrolling) return;
      if(!this.readTouching) this.gestureItems = null;
      if(klaxId === this.active) this.flushReadProgress();
    }, SCROLL_IDLE_MS);
  }

  flushReadProgress(){
    const id = this.active;
    if(!id || id !== this.shownSession || this.covered || !documentVisible() || !loaded[id] || refreshing[id] ||
       this.liveBusy || this.moving()) return;
    const base = readThrough[id];
    let next = base;
    if(this.readItems.size){
      turns: for(const t of model.turns(id)){
        for(const p of readPositions(t, isReadOnly())){
          if(p <= base) continue;
          if(!this.readItems.get(p)?.done) break turns;
          next = p;
        }
        if(t.state === "run") break; // more of its blocks may come before a later turn
      }
    }
    if(next > base){
      readThrough[id] = next;
      reportRead(id);
      refreshStrip();
    }
    const capped = this.atBottom() && capWindow(id) > 0;
    if(next > base || capped) this.commitLive(id);
  }

  // The session on the screen dissolves over the next one. Only its visible part is copied: laying
  // out the whole history once more would hold up the switch.
  dissolveView(ready){
    const {log, col} = this, view = log.getBoundingClientRect();
    let first;
    const copy = (from, to) => {
      for(const el of from.children){
        const {top, bottom} = el.getBoundingClientRect();
        if(bottom <= view.top || top >= view.bottom) continue;
        const turn = el.classList.contains("turn"), part = el.cloneNode(!turn);
        to.append(part);
        if(turn) copy(el, part);
        else first ??= {part, top};
      }
      return to;
    };
    const look = dissolve(log, null, {ready, copy: () => {
      const look = log.cloneNode(false);
      look.append(copy(col, col.cloneNode(false)));
      return look;
    }});
    if(first) look.firstChild.style.translate = "0 " + (first.top - first.part.getBoundingClientRect().top) + "px";
  }

  async selectSession(klaxId){
    const switching = this.active !== klaxId;
    let drawn;
    const ready = new Promise(done => { drawn = done; });
    this.focusComposer(); // the keyboard of a phone gives its part of the page back before the chat is pictured
    if(switching && this.shownSession && !this.log.style.visibility) this.still(() => this.dissolveView(ready));
    if(this.active && switching){ this.rememberScroll(this.active); this.editor.saveDraft(this.active); }
    if(switching){
      this.resetReadScroll();
      this.pauseRead();
      this.readItems.clear();
      this.slide?.stop(); // it holds the place in the previous session
    }
    this.active = klaxId;
    if(switching && selectionInLog(this.col)) window.getSelection().removeAllRanges();
    if(switching){ // the composer travels with the tab
      this.still(() => {
        const jumps = places([this.down, this.up]);
        this.editor.loadDraft(klaxId);
        slide(jumps);
      });
      const look = this.lifting && this.composer.nextElementSibling;
      if(look?.classList.contains("ghost")) this.lifting.move(look); // the former draft dissolves in the moving field
    }
    this.onSelect(klaxId);
    if(!loaded[klaxId]){
      this.stick = false;
      this.showTranscriptStatus("Загрузка истории…");
      // Not yet loaded: load first (loadTranscript seeds readThrough from the server and then
      // positions the view — jump to the divider if unread, else the bottom).
      const load = loadTranscript(klaxId);
      setTimeout(drawn, MOTION_MS); // the previous session stays for a quick load
      await load;
      drawn();
    } else {
      // While its window is refreshed in place the log still shows another session: keep it hidden.
      this.showTranscriptStatus(refreshing[klaxId] && this.shownSession !== klaxId ? "Загрузка истории…" : "");
      // Already loaded: returning to unread jumps to the "новые сообщения" divider, else the bottom.
      const hadUnread = rawUnreadCount(klaxId) > 0;
      if(hadUnread) this.jumpToUnread(klaxId);
      this.stick = !hadUnread;
      refreshStrip();
      this.rerenderStructural(klaxId, true);
      if(!hadUnread && this.shownSession === klaxId) this.restoreScroll(klaxId);
      drawn();
    }
  }

  // selectLater starts a selection without making the caller wait for the transcript. The selection
  // itself (which tab is active, its draft, the address bar) happens synchronously inside; only the
  // fetch is left running, and its own render path is guarded on the session still being active.
  selectLater(klaxId){
    // Transcript and API failures are already absorbed inside loadTranscript, so anything surfacing
    // here is a programming or DOM error — swallowing it silently would hide a real bug.
    this.selectSession(klaxId).catch(e => console.error("klax: select session", klaxId, e));
  }

  // leaveActive / dropActive are the TWO ways this window stops showing the active session, and the
  // difference between them is what survives. A session that merely left the current scope still
  // exists — another window may be typing in it — so its scroll position and, above all, the text
  // sitting in the composer are banked first; `selectSession` cannot do it for us, since it only saves
  // while `active` is still set. A session that is genuinely gone is torn down instead.
  leaveActive(){
    if(!this.active) return;
    this.clearBadgeDelay();
    this.rememberScroll(this.active); this.editor.saveDraft(this.active);
    this.active = "";
  }
  dropActive(){
    if(!this.active) return;
    this.clearBadgeDelay();
    dropDraft(this.active);
    this.active = "";
  }

  // toggleToBottom shows the down-arrow affordance only when the user has scrolled up.
  toggleToBottom(){ const b = this.down; if(b && !this.hung) b.classList.toggle("hidden", !loaded[this.active] || this.atBottom()); }
}

function loadTranscript(klaxId){
  if(!transcriptLoads[klaxId]){
    const p = fetchTranscript(klaxId).finally(() => { if(transcriptLoads[klaxId] === p) delete transcriptLoads[klaxId]; });
    transcriptLoads[klaxId] = p;
  }
  return transcriptLoads[klaxId];
}

// beginLoad/endLoad bracket a window or page request: events of the session inside the requested
// range are buffered meanwhile; an applied load (data) leaves its skip, and once no load is left the
// buffered events are applied in order. A window request supersedes every earlier load of the
// session, so a stale one neither holds the buffer nor touches it when it finishes.
function beginLoad(klaxId, before){
  const e = { before };
  if(before === null){ loading[klaxId] = [e]; delete loadingOlder[klaxId]; }
  else (loading[klaxId] = loading[klaxId] || []).push(e);
  return e;
}
function endLoad(klaxId, e, data){
  const list = loading[klaxId] || [];
  const i = list.indexOf(e);
  if(i < 0) return;
  list.splice(i, 1);
  if(data) (skips[klaxId] = skips[klaxId] || []).push({ at: cursorSeq(data.at), from: data.from, to: data.to });
  if(list.length) return;
  delete loading[klaxId];
  const buf = buffered[klaxId] || [];
  delete buffered[klaxId];
  applySessionEvents(klaxId, buf);
  flushAffected();
}
async function fetchJSON(url){
  const r = await api(url);
  if(!r.ok) throw new Error(url + " HTTP " + r.status);
  return await r.json();
}

// fetchRange requests a window or a page before `before`; null when a resync or a server restart
// made it stale, or the session is gone.
async function fetchRange(klaxId, limit, before){
  const data = await fetchJSON("/api/transcript?klax_id=" + encodeURIComponent(klaxId) + (before ? "&to=" + encodeURIComponent(before) : "") + "&limit=" + limit);
  if(cursorEpoch(data.at) !== cursorEpoch(after) || !sessionList.some(s => s.klax_id === klaxId)) return null;
  data.from = data.from ?? null; // absent: the window starts at the history start
  data.to = before || null;
  return data;
}

async function fetchTranscript(klaxId){
  // A newer window request supersedes this one. A session CLOSED while this was in flight was
  // already torn down — repopulating it would leave a dead session with a live model and a `loaded`
  // flag nothing would ever clear. Leaving a group is different — the session still exists, so its
  // state is deliberately kept.
  const req = winReq[klaxId] = (winReq[klaxId] || 0) + 1;
  const e = beginLoad(klaxId, null);
  let data = null;
  try {
    data = await fetchRange(klaxId, CAP, null);
    if(req !== winReq[klaxId]) data = null;
    if(data){
      model.loadWindow(klaxId, data);
      moreFor[klaxId] = !!data.more;
    }
  } catch(err){
    if(klaxId === chat.active && req === winReq[klaxId]) chat.showTranscriptStatus("Не удалось загрузить историю", true);
    return;
  } finally { endLoad(klaxId, e, data); }
  if(!data) return;
  try {
    // Seed the durable read watermark from the server (NOT "all read"): the unread divider then
    // survives reload/restart. Establish it once; later live reads advance it. With content and
    // watermark now known, position the active view — jump to the divider if there is unread.
    if(readThrough[klaxId] === undefined){
      const s = sessionList.find(x => x.klax_id === klaxId);
      readThrough[klaxId] = parsePos(s && s.read_pos);
    }
    await ensureLineLoaded(klaxId); // guarantee the unread line + KEEP_ABOVE context are in the window
    if(!sessionList.some(s => s.klax_id === klaxId) || req !== winReq[klaxId]) return;
    loaded[klaxId] = true;
    if(klaxId === chat.active){
      chat.showTranscriptStatus();
      if(rawUnreadCount(klaxId) > 0){ chat.stick = false; chat.jumpToUnread(klaxId); }
      else chat.stick = true;
      refreshStrip();
    }
    chat.rerenderStructural(klaxId, true);
    // (No explicit capWindow here: positioning above fires a scroll event that re-caps once the DOM
    // is real; capWindow's fits-the-viewport guard needs that real geometry to avoid dropping visible
    // rows on a fresh/short load.)
  } catch(err){
    if(klaxId === chat.active) chat.showTranscriptStatus("Не удалось загрузить историю", true);
  }
}

// reloadWindow replaces a session with a fresh window after a delta for a group it lost track of,
// or after a resync.
function reloadWindow(klaxId){
  if(loaded[klaxId] && model.has(klaxId)){ refreshWindow(klaxId); return; }
  delete transcriptLoads[klaxId];
  loadTranscript(klaxId);
}

// refreshWindow replaces a held session's window in place: the new window and the history the
// session held before are loaded aside while its events wait in the buffer, then swapped in and
// rendered once with the visible message kept where it was. A failed load keeps the old view and
// retries after the next successful live response.
async function refreshWindow(klaxId, attempt = 0){
  const req = winReq[klaxId] = (winReq[klaxId] || 0) + 1;
  const held = model.has(klaxId), cover = model.rangeStart(klaxId);
  refreshing[klaxId] = req;
  const e = beginLoad(klaxId, null);
  const aside = new TurnModel(), loads = [];
  let more = false;
  try {
    const w = await fetchRange(klaxId, CAP, null);
    if(!w) throw new Error("stale window");
    aside.loadWindow(klaxId, w);
    loads.push(w);
    more = !!w.more;
    while(held && more && ordLess(cover, aside.rangeStart(klaxId))){
      const page = await fetchRange(klaxId, CAP, aside.rangeStart(klaxId));
      if(!page) throw new Error("stale page");
      aside.loadPage(klaxId, page);
      loads.push(page);
      more = !!page.more;
    }
  } catch(err){
    if(req !== winReq[klaxId]) return;
    if(attempt === 0) showNotice("Не удалось обновить историю сессии — повторяю", "warning");
    whenLive("window:" + klaxId, () => { if(winReq[klaxId] === req && refreshing[klaxId] === req) refreshWindow(klaxId, attempt + 1); });
    return;
  }
  if(req !== winReq[klaxId]) return;
  model.bySession[klaxId] = aside.bySession[klaxId];
  moreFor[klaxId] = more;
  for(const l of loads.slice(1)) (skips[klaxId] = skips[klaxId] || []).push({ at: cursorSeq(l.at), from: l.from, to: l.to });
  endLoad(klaxId, e, loads[0]);
  try { await ensureLineLoaded(klaxId); } catch(err){}
  if(refreshing[klaxId] !== req) return;
  delete refreshing[klaxId];
  const active = klaxId === chat.active, shown = active && chat.shownSession === klaxId;
  const anchor = shown && !chat.stick && chat.viewAnchor();
  if(active) chat.showTranscriptStatus();
  chat.rerenderStructural(klaxId, true);
  if(anchor) chat.restoreAnchor(anchor);
  else if(active && !shown && !rawUnreadCount(klaxId)) chat.restoreScroll(klaxId); // selected while on its way
  if(active) chat.resumeRead();
  refreshStrip(); // the events already in the window do not repaint the counts
}

// loadOlder pages in the previous CAP-group page and merges it. `showTop` (the manual "load earlier"
// button) reveals the just-loaded rows at the top of the viewport; otherwise (scroll-driven auto-load)
// the first visible turn stays in its place. Guarded against overlap.
async function loadOlder(klaxId, showTop){
  // Nothing older, a page already in flight, or a window on its way that will replace the range.
  if(!moreFor[klaxId] || loadingOlder[klaxId] || !model.has(klaxId) || (loading[klaxId] || []).some(l => l.before === null)) return;
  const token = loadingOlder[klaxId] = {};
  const req = winReq[klaxId], before = model.rangeStart(klaxId);
  const e = beginLoad(klaxId, before);
  let data = null;
  try {
    data = await fetchRange(klaxId, CAP, before);
    if(req !== winReq[klaxId] || !model.has(klaxId) || model.rangeStart(klaxId) !== before) data = null;
    if(!data) return;
    model.loadPage(klaxId, data);
    moreFor[klaxId] = !!data.more;
    if(klaxId === chat.active && loaded[klaxId] && !refreshing[klaxId]){
      const prev = chat.stick, anchor = !showTop && chat.viewAnchor();
      chat.stick = false; // never snap to the bottom after loading old history
      chat.rerenderStructural(klaxId, true);
      chat.stick = prev;
      if(showTop) chat.log.scrollTop = 0;         // button: show the older rows just loaded (not off-screen above)
      else if(anchor) chat.restoreAnchor(anchor); // scroll-driven: keep the current view stable
    }
  } catch(err){
    if(!loaded[klaxId]) throw err;
  } finally {
    endLoad(klaxId, e, data);
    if(loadingOlder[klaxId] === token) delete loadingOlder[klaxId];
  }
}

// Reading, navigation and the divider always use the full count.
function rawUnreadCount(klaxId){
  const base = readThrough[klaxId];
  if(base === undefined) return 0;
  let n = 0;
  for(const t of model.turns(klaxId)) for(const p of readPositions(t, isReadOnly())) if(p > base) n++;
  return n;
}
// firstUnreadRow is the index of the "непрочитанные сообщения" line: the first row carrying a position
// after the read watermark. Returns arr.length when everything is read (line at the very bottom).
function firstUnreadRow(klaxId){
  const base = readThrough[klaxId];
  const arr = model.turns(klaxId);
  if(base === undefined) return arr.length;
  for(let i = 0; i < arr.length; i++) if(readPositions(arr[i], isReadOnly()).some(p => p > base)) return i;
  return arr.length;
}
// rowBubbles is a row's on-screen bubble count: a user turn renders as its message bubble PLUS one
// per answer block (assistant text / tool call); a standalone row is one bubble. The window is
// measured in these, so one turn with many tool calls counts as many.
function rowBubbles(t){
  if(t && t.role === "user" && t.turn_seq !== undefined) return 1 + (t.blocks ? t.blocks.length : 0);
  return 1;
}
// bubblesAbove counts bubbles in rows [0, upto).
function bubblesAbove(klaxId, upto){
  const arr = model.turns(klaxId);
  let n = 0;
  for(let i = 0; i < upto && i < arr.length; i++) n += rowBubbles(arr[i]);
  return n;
}
// capWindow trims a session's history from the TOP. It KEEPS everything at/below the unread line (all
// unread) plus a read-context buffer above it, and evicts only older READ rows. For the ACTIVE tab the
// cut is bounded by BOTH: (a) the bubble budget — keep ≥ KEEP_ABOVE bubbles above the line — AND (b)
// the VIEWPORT — a row may be dropped only if its rendered element is ENTIRELY off-screen above the
// viewport (plus a one-screen scrollback buffer). (b) is essential: a tall/zoomed-out viewport can
// show far more than KEEP_ABOVE bubbles, so the bubble budget alone would drop VISIBLE rows and undo a
// manual "load earlier" (contract B4). A background tab has no viewport, so it is bounded by the
// bubble budget once large. Unread/line/divider/badge are never disturbed (evicted rows are read →
// rawUnreadCount unchanged); whole turn groups are evicted and the held range starts after them. On
// the screen nothing moves: their room stays above the others (Chat.room).
// Callers run this only with a CURRENT DOM (post-render / scroll), never on the pre-render model.
function capWindow(klaxId){
  if(!klaxId || readThrough[klaxId] === undefined || refreshing[klaxId]) return 0; // no watermark yet — cannot prove a row is read
  const arr = model.turns(klaxId);
  if(bubblesAbove(klaxId, arr.length) <= WIN_MAX) return 0; // WHEN: hold up to WIN_MAX bubbles before trimming at all
  const fu = firstUnreadRow(klaxId); // NEVER evict at/after the unread line
  let held = 0, cut = fu; // bubble budget: how many top read rows "keep ≥ KEEP_ABOVE bubbles" allows dropping
  while(cut > 0 && held < KEEP_ABOVE){ cut--; held += rowBubbles(arr[cut]); }
  if(klaxId === chat.active){
    // WHERE (active tab only): additionally bound the cut to rows whose element is ENTIRELY off-screen
    // above the viewport (+1-screen buffer), so a tall/zoomed-out viewport showing > KEEP_ABOVE bubbles
    // never loses VISIBLE rows. The viewport rule narrows WHERE we may cut; it does not change WHEN.
    const log = chat.log, col = chat.col;
    if(!log || !col) return 0;
    const cutoff = log.getBoundingClientRect().top - log.clientHeight; // a row whose bottom is above this is off-screen
    let vp = 0, ri = 0; // DOM message elements are model rows in order; skip the #more button + the divider
    for(let i = 0; i < col.children.length && ri < cut; i++){
      const el = col.children[i];
      if(el.id === "more" || (el.classList && el.classList.contains("readline"))) continue;
      if(el.getBoundingClientRect().bottom <= cutoff){ ri++; vp = ri; } else break; // first on/near-screen row → stop
    }
    cut = vp; // intersect the bubble budget with the off-screen prefix
  }
  if(cut <= 0) return 0;
  const removed = model.evictTop(klaxId, cut);
  if(removed > 0) moreFor[klaxId] = true;
  return removed;
}
// ensureLineLoaded brings the unread line (plus ≥ KEEP_ABOVE bubbles of read context above it) into the
// window after an initial fetch: if the first page landed entirely below the line (lots of unread, so
// the line sits older than the page), pull older pages until the line + its context are loaded. Bounded
// by a guard so a never-read session cannot loop the whole transcript in: what is unread above that
// window counts as skipped once a later event is read.
async function ensureLineLoaded(klaxId){
  let guard = 0;
  while(sessionList.some(s => s.klax_id === klaxId) && moreFor[klaxId] && bubblesAbove(klaxId, firstUnreadRow(klaxId)) < KEEP_ABOVE && guard++ < 25){
    await loadOlder(klaxId);
  }
}
// Tabs, groups, folders and the page title share the same displayed count.
function badgeCount(klaxId){
  if(klaxId === chat.active && chat.badgeTimer) return 0;
  if(loaded[klaxId]) return rawUnreadCount(klaxId);
  const s = sessionList.find(x => x.klax_id === klaxId);
  return (s && s.unread) || 0;
}


// onSessionsList is the SINGLE reconcile path for both the snapshot and the live `sessions` event:
// it redraws the strip and, if the active session left this window (closed anywhere, or dropped out
// of the current group), picks a replacement so the tab is never stuck on a session it cannot show.
// It NEVER awaits: `selectSession` assigns the active session synchronously and only awaits the
// transcript fetch, which nothing here depends on. That keeps the whole reconcile one uninterrupted
// transaction — a generation counter would not have been enough, because the loop below mutates the
// shared read watermark BEFORE any await, so a stale invocation bailing out afterwards would leave
// that advance applied but never animated (the next invocation sees the watermark already raised and
// no longer treats it as a change).
async function onSessionsList(list){
  list = list || [];
  const oldList = sessionList;
  sessionList = list;
  // Restore any submitted-but-unconfirmed messages (durable outbox) BEFORE the first tab is selected,
  // so the active tab's recovered text loads straight into the composer via selectSession→loadDraft.
  // Runs once, as soon as we know the session list.
  if(!isReadOnly() && pendingOutboxRecovery !== null && list.length){
    recoverOutbox({ isLive: c => list.some(s => s.klax_id === c), notice: showNotice }, pendingOutboxRecovery);
    pendingOutboxRecovery = null;
  }
  const affected = new Set();
  let activeReadAdvanced = false;
  for(const c of Object.keys(loaded).concat(Object.keys(loading))){
    if(!list.some(s => s.klax_id === c)) forgetSession(c);
  }
  for(const s of list){
    // Cross-tab / cross-device read sync: adopt the server's durable read watermark when it is
    // AHEAD of ours — another browser tab (or the messenger) read further. Monotonic (never
    // regresses our own, maybe-not-yet-reported, reading), so the divider + badge here catch up.
    // A watermark kept across a resync is raised too, before its window reloads.
    const p = parsePos(s.read_pos);
    confirmRead(s.klax_id, p);
    if(readThrough[s.klax_id] !== undefined){
      if(p > readThrough[s.klax_id]){
        readThrough[s.klax_id] = p;
        if(loaded[s.klax_id]){
          affected.add(s.klax_id);
          if(s.klax_id === chat.active) activeReadAdvanced = true;
        }
      }
    }
  }
  const visible = filterScope(list);
  if(chat.active && !visible.some(s => s.klax_id === chat.active)){
    // The viewed session left THIS window's scope. Two different events land here and they are not
    // the same loss: a session closed anywhere is gone for good (tear its state down), while one
    // that merely lost the group still exists and another window may be working in it — so keep its
    // model and, above all, its composer draft. Either way focus its neighbour in the OLD visible
    // order: the same rule as closing a tab here, now shared by every way a tab can leave.
    const gone = !list.some(s => s.klax_id === chat.active);
    const next = neighborIn(filterScope(oldList), chat.active, visible);
    if(gone) chat.dropActive();
    else chat.leaveActive(); // still exists elsewhere: bank what is in the composer before letting go
    if(next) chat.selectLater(next); // not awaited: `active` is set synchronously, the transcript follows
  }
  if(pendingSelect && list.some(s => s.klax_id === pendingSelect)){
    const c = pendingSelect;
    pendingSelect = "";
    if(c !== chat.active) chat.selectLater(c);
  }
  if(!chat.active && visible.length){
    // Restore priority: explicit URL hash → this scope's last-viewed tab (localStorage) →
    // the server's active flag (writers only; a viewer starts from the top) → first tab. Both
    // remembered ids fall through if that session was since closed (find returns undefined), so a
    // stale value can never strand the UI.
    // This runs BEFORE the strip is drawn: selection assigns `active` synchronously and only the
    // transcript is fetched afterwards, so drawing first would paint a strip with no active tab and
    // leave it that way until the fetch returned — or forever, if it never did.
    let stored = "";
    try { stored = localStorage.getItem(storageKey()) || ""; } catch(e){}
    const want = parseHash().klax_id || stored;
    const a = visible.find(s => s.klax_id === want) || (!isReadOnly() && visible.find(s => s.active)) || visible[0];
    if(a) chat.selectLater(a.klax_id);
  }
  strip.reconcileSessions(visible, chat.active);
  maybeRefreshSettings();
  renderChip(list, badgeCount);
  // A cross-tab read advance is a DISCRETE change: start the live animation immediately so the
  // marker never lags the badge. commitLive owns the full divider-collapse sequence, including the
  // post-fade merge when the unread line used to split one bubble.
  if(activeReadAdvanced && loaded[chat.active]) chat.commitLive(chat.active);
  else if(affected.has(chat.active) && loaded[chat.active]) chat.scheduleLiveRerender(chat.active);
  setEmptyScope(!visible.length);
}

// forgetSession drops a gone session's model, loads and pending events; a load or retry still in
// flight sees its request superseded and stops.
function forgetSession(c){
  if(c === chat.active) chat.clearBadgeDelay();
  winReq[c] = (winReq[c] || 0) + 1;
  model.drop(c);
  clearReadReport(c);
  delete readThrough[c]; delete readSaved[c]; delete readSending[c]; delete readFailing[c]; delete chat.unreadJump[c];
  delete loaded[c]; delete loading[c]; delete refreshing[c]; delete buffered[c]; delete skips[c];
}

// setEmptyScope: an empty group view stays put instead of teleporting to root, which would be
// surprising; an unknown group in the URL is just an empty view, not an error. It only
// TOGGLES visibility — the log DOM is left intact so returning to a populated scope re-renders from
// the model instead of rebuilding from scratch.
function setEmptyScope(on){
  if(document.body.classList.contains("emptyscope") !== on){ chat.dissolveView(); dissolve(modules.composer); }
  document.body.classList.toggle("emptyscope", on);
  const box = chat.empty;
  if(!box || !on) return; // the text stays while it fades out
  const {kind, name} = currentScope();
  box.textContent = kind === "root" ? "Нет сессий" :
    kind === "builtin" ? "Вид «" + name + "» ещё не реализован." : "В группе «" + name + "» нет сессий.";
}

// bootState loads the session snapshot and samples system status.
async function bootState(){
  const data = await fetchJSON("/api/state");
  const epoch = cursorEpoch(data.at);
  const system = data.system;
  if(serverEpoch !== null && epoch !== serverEpoch && system.uptime_sec < 300) showNotice(systemRestartNotice(system.startup, system.version));
  serverEpoch = epoch;
  try { sessionStorage.setItem(SERVER_EPOCH_KEY, epoch); } catch(_){}
  setHome(system.home);
  after = data.at;
  tabs = new Map((data.sessions || []).map(t => [t.klax_id, t]));
  tabOrder = (data.sessions || []).map(t => t.klax_id);
  await onSessionsList(data.sessions || []);
}

// resync reloads the strip from a snapshot, refreshes held sessions in place (keeping the view) and
// loads the ones that were loading. Startup is a resync with nothing held.
async function resync(){
  for(const c of Object.keys(loaded).filter(k => loaded[k]).concat(Object.keys(loading))) restoreAfterResync.add(c);
  if(chat.active) restoreAfterResync.add(chat.active);
  for(const c of restoreAfterResync) winReq[c] = (winReq[c] || 0) + 1;
  for(const m of [loading, buffered, skips, transcriptLoads, loadingOlder, refreshing]) for(const k of Object.keys(m)) delete m[k];
  after = "";
  await bootState();
  const keep = [...restoreAfterResync];
  restoreAfterResync.clear();
  for(const c of keep){
    if(!sessionList.some(s => s.klax_id === c)) continue;
    if(loaded[c] && model.has(c)) refreshWindow(c);
    else if(c === chat.active) chat.selectLater(c);
    else loadTranscript(c);
  }
}

// applyEvents applies one changes response in ring order and advances the cursor. Tab patches and
// orders rebuild the strip, which is reconciled once per response.
function applyEvents(events, at){
  let strip = false;
  for(const ev of events){
    if(ev.notice !== undefined) onNoticeEvent(ev.notice);
    else if(ev.tab){ tabs.set(ev.klax_id, applyMerge(tabs.get(ev.klax_id) || { klax_id: ev.klax_id }, ev.tab)); strip = true; }
    else if(ev.tabs){ tabOrder = ev.tabs; strip = true; }
    else if(ev.klax_id) routeSessionEvent(ev);
  }
  if(strip){
    for(const c of [...tabs.keys()]) if(!tabOrder.includes(c)) tabs.delete(c);
    onSessionsList(tabOrder.map(c => tabs.get(c)).filter(Boolean)).catch(e => console.error("klax sessions", e));
  }
  after = at;
  const seq = cursorSeq(at);
  for(const c of Object.keys(skips)){
    if(loading[c]) continue; // buffered events still need the skips
    skips[c] = skips[c].filter(s => s.at > seq);
    if(!skips[c].length) delete skips[c];
  }
  flushAffected();
}

function eventOrd(ev){ return ev.group ? ev.group.ord : ev.removed ? ev.removed.ord : null; }

function routeSessionEvent(ev){
  const c = ev.klax_id;
  if(loading[c] && loading[c].some(l => !l.before || ordLess(eventOrd(ev), l.before))){
    (buffered[c] = buffered[c] || []).push(ev);
    return;
  }
  applySessionEvents(c, [ev]);
}

function applySessionEvents(klaxId, evs){
  // An event batch can update the tab strip before the next timeline paint.
  const canDelay = evs.length && klaxId === chat.active && klaxId === chat.shownSession &&
    loaded[klaxId] && !refreshing[klaxId] && !chat.covered && documentVisible() &&
    !chat.badgeTimer && !rawUnreadCount(klaxId);
  for(const ev of evs){
    if(!model.has(klaxId)) continue;
    const o = eventOrd(ev);
    if((skips[klaxId] || []).some(s => ev.seq <= s.at && !ordLess(o, s.from) && (!s.to || ordLess(o, s.to)))) continue;
    if(ev.removed) model.applyRemoved(klaxId, ev.removed.key);
    else if(!model.applyGroup(klaxId, ev.group)){ reloadWindow(klaxId); return; }
    affectedNow.add(klaxId);
  }
  if(canDelay && rawUnreadCount(klaxId)) chat.delayBadge();
}

function flushAffected(){
  if(!affectedNow.size) return;
  const set = new Set(affectedNow);
  affectedNow.clear();
  host.onAffected(set);
}

// noticeText turns a command-output notice (Telegram HTML) into plain text with line breaks.
function noticeText(s){ return (s || "").replace(/<br\s*\/?>/gi, "\n").replace(/<[^>]+>/g, "").trim(); }

// System messages have one UI surface: the transient bottom-up notification stack.
// They never enter the session model/timeline (which made them appear and then vanish on reload).
function onNoticeEvent(text){
  const t = noticeText(text);
  showNotice(t);
}

// setDegraded turns the logo and the send button amber while the live channel is down (the poll loop is
// failing and backing off) and restores them on the next good poll — an explicit "нет соединения" state
// so a silently frozen UI is never mistaken for idle.
function setDegraded(on){
  document.body.classList.toggle("degraded", on);
  const button = modules.system;
  button.title = "klax — " + (on ? "нет соединения с сервером" : "интерфейс и состояние системы");
  button.setAttribute("aria-label", button.title);
  chat.editor.updateComposerAccess(isReadOnly());
}

// the poll host events.js drives
const host = {
  after: () => after,
  apply: applyEvents,
  resync,
  onAffected: set => {
    for(const c of set){
      if(!loaded[c]) continue;
      if(c === chat.active) chat.scheduleLiveRerender(c);
      else {
        capWindow(c); // background loaded tab: no viewport → bound its model (read rows only) so switching to it is cheap
      }
    }
    refreshStrip();
  },
  onHealth: ok => {
    liveDown = !ok;
    setDegraded(!ok);
    if(!ok || !liveWaiters.size) return;
    const retries = [...liveWaiters.values()];
    liveWaiters.clear();
    for(const retry of retries) retry();
  },
};

// refreshStrip repaints BOTH surfaces that display unread counts — the tab badges and the scope
// chip (its outside-this-group counter and the menu's per-group numbers) — from the same
// client-side count, in one call. Repainting only the strip made the two disagree until the next
// server broadcast: badges dropped the moment you read, the chip kept the stale number.
function refreshStrip(){ chat.editor.updateComposerAccess(isReadOnly()); strip.renderTabs(chat.active); renderChip(sessionList, badgeCount); }

// A new session is selected once the strip carries it.
async function onNewSession(klaxId){
  closeDrawer();
  if(sessionList.some(s => s.klax_id === klaxId)) await chat.selectSession(klaxId);
  else pendingSelect = klaxId;
}
// The neighbour rule itself lives in selection.js so it can be tested without the UI; here it is
// only ever applied to the CURRENT scope's order.
function neighborKlaxId(closed){ return neighborIn(filterScope(sessionList), closed); }
async function afterClose(klaxId){
  // Closing the ACTIVE tab focuses its neighbor (left, else right) — not a jump to the first tab.
  // Closing a background tab never moves focus. Compute the neighbor while `closed` is still in the
  // strip order, and select it before the strip update so onSessionsList keeps it.
  const wasActive = klaxId === chat.active;
  const next = wasActive ? neighborKlaxId(klaxId) : "";
  forgetSession(klaxId); dropDraft(klaxId, true);
  if(wasActive){
    chat.active = "";
    if(next) await chat.selectSession(next);
  }
}

// The on-screen keyboard covers a part of the page. While the composer has the focus, the app takes the rest
// and stays in sight as a whole. iOS would shift the page up to the field, and the header off the screen,
// unless it is told not to: of the focus calls of one tap Safari 26 obeys the first, Safari 27 the last.
// A zoomed page is left to the browser.
function initKeyboard(app){
  const input = chat.editor.input, view = window.visualViewport, {body} = document;
  if(!view) return;
  const zoomed = () => view.scale > 1.01;
  // The page hears of the keyboard when that is half-way up. So the height comes from the last time, by the width of the page.
  let heights = {}, margins = "", width = body.clientWidth, coming = 0, touched = 0;
  try { heights = JSON.parse(localStorage.getItem("klax_keyboard")) || {}; } catch(e){}
  const know = height => {
    if((heights[body.clientWidth] || 0) === height) return;
    heights[body.clientWidth] = height;
    try { localStorage.setItem("klax_keyboard", JSON.stringify(heights)); } catch(e){}
  };
  const covered = () => document.activeElement === input && !zoomed() ? body.clientHeight - view.height : 0;
  const fit = (start, lead) => {
    let keys = covered();
    if(keys > 1){ know(keys); expect(false); }
    else if(coming) keys = heights[body.clientWidth];
    const shift = Math.max(0, view.pageTop), turned = body.clientWidth !== width;
    const next = keys > 1 ? `${shift}px max(0px, ${keys - shift}px - env(safe-area-inset-bottom, 0px))` : "";
    width = body.clientWidth;
    if(next === margins) return;
    margins = next;
    chat.lift(app, margins, start, lead, turned);
  };
  const expect = on => {
    clearTimeout(coming);
    coming = on && setTimeout(() => {
      coming = 0;
      know(0); // the device has a keyboard of its own
      fit(performance.now());
    }, 1000);
  };
  for(const type of ["mousedown", "click"]) input.addEventListener(type, () => {
    if(!zoomed() && !input.readOnly) input.focus({preventScroll:true});
  });
  // The keyboard of iOS sets off so many ms after the event, or before it when the news comes from the system: its own ✓
  // or a new size. When it leaves, the page lets it go first and follows from its place, without a jump: after a tap on
  // the page it sets off 49 ms later than by ✓.
  input.addEventListener("focus", e => { expect(!input.readOnly && !zoomed()); fit(e.timeStamp + 12); });
  input.addEventListener("blur", e => { expect(false); fit(undefined, e.timeStamp - touched < 400 ? 49 : 0); });
  for(const type of ["pointerdown", "pointerup"]) document.addEventListener(type, e => { touched = e.timeStamp; }, true);
  for(const type of ["resize", "scroll"]) view.addEventListener(type, e => fit(e.timeStamp - 35));
}

function start(user){
  pendingOutboxRecovery = outboxList();
  modules.new.classList.toggle("hidden", isReadOnly());
  setScope(parseHash().scope); // the address bar decides the scope before the first strip render
  document.getElementById("gate").classList.add("hidden");
  const app = document.getElementById("app");
  const preference = viewPreference(user, isReadOnly());
  initDialogs(syncCover);
  initShortScroll();
  window.addEventListener("resize", () => {
    // The panel slides for its buttons only. When a phone is turned, it is in place at once, or not there at all.
    for(const a of modules.sessions.parentElement.getAnimations()) a.finish();
    syncCover();
  });
  let current = classic;
  initSystem(modules.system, { notice: showNotice, current: () => current, onView });
  strip.loadPins = () => preference.pins(current);
  strip.savePins = pins => {
    try { preference.savePins(current, pins); }
    catch(_){ showNotice("Не удалось сохранить закрепление в браузере.", "warning"); }
  };
  strip.onFolded = () => preference.saveClosed(current, strip.closed);
  function setView(preset){
    if(current === preset) return;
    closeChipMenu();
    mountLayout(app, document.getElementById("modules"), preset, modules);
    current = preset;
    strip.sections = preset.sections;
    strip.pins = preference.pins(preset);
    strip.closed = preference.closed(preset);
    strip.setFolders(preset.sections ? modules : null);
    if(preset.sections){
      const panel = modules.sessions.parentElement, width = preference.width();
      if(width) panel.style.setProperty("--panel-width", width + "px");
      dragEdge(modules.edge, finished => chat.preserveReadingPosition(() => {}, () => ({finished})), preference.saveWidth);
      modules.filters.appendChild(modules.theme);
      modules.toggle.onclick = () => {
        const focused = document.activeElement === modules.toggle;
        chat.preserveReadingPosition(() => {
          if(modules.dismiss.getClientRects().length) app.classList.toggle("panel-open");
          else preference.saveHidden(preset, app.classList.toggle("panel-hidden"));
          syncCover();
        }, () => panel.getAnimations().find(a => a.transitionProperty === "margin-left"));
        if(focused && modules.toggle.closest("[inert]")) modules.system.focus({preventScroll:true});
      };
      modules.dismiss.onclick = closeDrawer;
      modules.dismiss.ontransitionend = syncCover;
    }
    app.classList.remove("panel-open");
    app.classList.toggle("panel-hidden", preference.hidden(preset));
    syncCover();
    strip.renderTabs(chat.active);
    renderChip(sessionList, badgeCount);
  }
  function onView(preset){
    if(preset !== current) crossfade(() => chat.preserveReadingPosition(() => setView(preset)));
    try { preference.save(preset); }
    catch(_){ showNotice("Не удалось сохранить выбор интерфейса в браузере.", "warning"); }
  }
  setView(preference.preset);
  app.classList.add("active");
  window.addEventListener("pageshow", refreshSafariTint);
  syncCover();
  if(preference.invalid) showNotice("Неизвестный интерфейс. Открыта Классика.", "warning");
  document.addEventListener("keydown", e => {
    if(e.key !== "Escape" || e.isComposing || e.defaultPrevented || document.querySelector(".modal:not(.hidden), .scopemenu:not(.hidden)")) return;
    closeDrawer();
  });
  initDebug({ notice: showNotice });
  chat.mount(modules.composer);
  initKeyboard(app);
  initSettings({ onNew: onNewSession, afterClose, notice: showNotice,
                 focus: () => chat.focusComposer(), allSessions: () => sessionList });
  strip.mount();
  modules.new.addEventListener("click", () => openDraft());
  const th = modules.theme;
  if(th) th.addEventListener("click", () => {
    const from = document.documentElement.dataset.theme;
    crossfade(() => applyTheme(from === "dark" ? "light" : "dark"), th, () => applyTheme(from));
  });
  // The hash is the window's address: a changed SCOPE is real navigation (re-filter the strip and
  // re-pick a tab), a changed tab within the same scope is just a selection.
  window.addEventListener("hashchange", async () => {
    const p = parseHash();
    if(!sameScope(p.scope, currentScope())){
      closeChipMenu();
      setScope(p.scope);
      // An explicit tab in the address outranks everything: `#work/<klax_id>` means THAT tab, even
      // when the session we are already on also belongs to the new scope. Otherwise keep the current
      // session if the new scope holds it (root always does), so moving between a group and root
      // does not lose your place; failing both, the reconcile picks this scope's remembered tab.
      const explicit = !!p.klax_id && sessionList.some(s => s.klax_id === p.klax_id && inScope(s));
      const keep = !explicit && !!chat.active && sessionList.some(s => s.klax_id === chat.active && inScope(s));
      if(!keep) chat.leaveActive();
      await onSessionsList(sessionList);
      if(keep) writeHash(chat.active);
      return;
    }
    // Same scope, no tab named: the menu's root link is a bare `#`, so landing here from root means
    // the address stopped identifying the viewed tab. Put it back rather than leave a URL that no
    // longer points at what is on screen.
    if(!p.klax_id){ writeHash(chat.active); return; }
    if(p.klax_id !== chat.active && sessionList.some(s => s.klax_id === p.klax_id && inScope(s))) chat.selectSession(p.klax_id);
  });
  window.addEventListener("online", wakeChanges);
  document.addEventListener("visibilitychange", () => {
    if(document.visibilityState === "hidden"){
      chat.pauseRead();
      chat.resetReadScroll();
      for(const klaxId of Object.keys(readThrough)) flushRead(klaxId);
    } else {
      wakeChanges();
      if(chat.active){
        if(rawUnreadCount(chat.active) > 0){
          chat.stick = false;
          chat.jumpToUnread(chat.active);
        }
        chat.rerenderStructural(chat.active);
        chat.resumeRead();
      }
    }
  });
  resync().catch(() => {}).finally(() => changesLoop(host)); // snapshot, then the live channel (POST /api/changes)
}

const modules = mountLayout(document.getElementById("app"), document.getElementById("modules"), classic);
const chat = new Chat(modules.chat, klaxId => {
  writeHash(klaxId);
  try { localStorage.setItem(storageKey(), klaxId); } catch(e){}
  refreshStrip();
});
// Only the mobile layout allocates a backdrop. Keep the chat covered through its fade-out.
function syncCover(){
  const main = modules.chat.parentElement;
  const mask = modules.dismiss;
  const mobile = !!mask?.getClientRects().length;
  const open = !!mask?.closest(".panel-open");
  if(mask?.isConnected) modules.sessions.parentElement.inert = mobile && !open;
  const covered = main.inert;
  main.inert = mobile && (open || getComputedStyle(mask).visibility === "visible");
  if(covered && !main.inert && document.activeElement === document.body) chat.focusComposer();
  chat.setCovered(!!main.closest("[inert]"));
}
function closeDrawer(){
  document.getElementById("app").classList.remove("panel-open");
  syncCover();
}
const strip = new TabStrip(modules.sessions, {
  select: c => { closeDrawer(); chat.selectSession(c); }, unread: badgeCount
});
const { renderChip, closeChipMenu } = initGroups(modules.groups);
applyTheme((() => { try { return localStorage.getItem("klax_theme2"); } catch(e){ return null; } })() || "light");
injectEmojiFont();
initAuth(start);
