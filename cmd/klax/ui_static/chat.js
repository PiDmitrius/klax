// chat.js — the timeline of one session with its composer: scrolling, reading, live updates and the
// way along with the on-screen keyboard.

import { renderSession, readPositions, beginShift, playShift, fadeOutDivider, DIVIDER_FADE_MS, textOf, rowKey } from "./render.js";
import { post, hasCoarsePointer, copyText, flashCopied, bindButtonActivation } from "./base.js";
import { isReadOnly } from "./auth.js";
import { selectionInLog, saveSelection, restoreSelection, savePoint, findPoint, onTouchEnd } from "./scroll.js";
import { initCompose, dropDraft } from "./compose.js";
import { showNotice } from "./notices.js";
import { MOTION_MS, dissolve, places, slide } from "./motion.js";

const READ_DWELL_MS = 1600;
const BADGE_DELAY_MS = READ_DWELL_MS + 800;
const SCROLL_IDLE_MS = 160;
const BOTTOM_TOLERANCE = 2;
const COMMIT_MS = 250;
const HISTORY_AHEAD = 8; // screens of messages left when the next page is requested, more than a flick on a phone goes
const TURNS_AT_ONCE = 4; // of an older page in a frame: while the page is at work, iOS scrolls on to what is not painted yet

function documentVisible(){ return typeof document === "undefined" || document.visibilityState !== "hidden"; }

// characterBox is where the character before a point in a text is drawn.
function characterBox(node, end){
  const range = new Range();
  range.setStart(node, end - 1);
  range.setEnd(node, end);
  return range.getBoundingClientRect();
}

// Selection, geometry and animation belong to a single timeline. Session data and
// the live channel are shared by the page (sessions.js).
export class Chat {
  // `page` hears which session is selected and that the counts on the strip have changed.
  constructor(root, sessions, page){
    this.sessions = sessions;
    this.page = page;
    this.viewport = root; // Unobstructed area, even when the log scrolls behind the header.
    this.log = root.querySelector("#log");
    this.col = root.querySelector("#logcol");
    this.status = root.querySelector("#transcriptstatus");
    this.down = root.querySelector("#tobottom");
    this.up = root.querySelector("#tounread");
    this.empty = root.querySelector("#scopeempty");
    this.active = "";
    this.shownSession = "";
    this.covered = false;
    this.pendingRead = null;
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
    this.views = new Map(); // klaxId → `rest` at the line where the chat was left, and `jump` to its unread line
    this.rest = null;
    this.restTimer = 0;
    this.room = 0;
    this.addFrame = 0;
    this.watchedImages = new WeakSet();
  }

  view(klaxId){
    if(!this.views.has(klaxId)) this.views.set(klaxId, {});
    return this.views.get(klaxId);
  }

  mount(composerRoot){
    this.composer = composerRoot;
    this.editor = initCompose(composerRoot, {
      getActive: () => this.active, readOnly: isReadOnly, offline: () => this.sessions.down, notice: showNotice,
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
    this.width = this.col.clientWidth;
    this.height = this.viewport.clientHeight;
    log.addEventListener("scroll", () => {
      // The browser can scroll to fit the new size before the observer restores the line or the end.
      if(this.col.clientWidth !== this.width ||
         !this.gestureItems && (this.stick || this.rest) && this.viewport.clientHeight !== this.height) return;
      if(log.scrollTop !== this.rest?.top) this.seekRest();
      if(!this.sessions.of(this.active).loaded) return;
      if(this.bottomJumpFrame) return;
      const {hung, stick} = this;
      if(!this.slide && !hung || this.gestureItems) this.stick = this.atBottom(); // on the way it can be there for a moment
      if(hung && this.gestureItems){
        // The reader has come to the end from the place of the text.
        if(this.stick && !stick && log.scrollTop > this.readTop) this.readTop = Math.min(this.readTop, hung.top);
        hung.top = Infinity; // the text stays where the finger leaves it
      }
      // Before the empty room comes in sight, or the edge with messages beyond it. At the edge itself iOS is bringing the
      // chat back, so there they wait for it to come to rest.
      if(this.room > 0 ? log.scrollTop < this.room + log.clientHeight : log.scrollTop > 0 && log.scrollTop < log.clientHeight) this.dropRoom();
      // The trimmed space is empty. Loading at the bottom would immediately trim the page again.
      if(!this.stick && !this.addFrame && log.scrollTop < this.room + HISTORY_AHEAD * log.clientHeight) this.sessions.loadOlder(this.active);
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
    const observer = new ResizeObserver(entries => {
      if(this.col.clientWidth === this.width && !entries.some(e => e.target === log)) return;
      this.follow();
      resized();
    });
    observer.observe(log);
    observer.observe(this.col);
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
      log.addEventListener("wheel", () => { if(log.scrollTop <= 0) this.reach(); allowReadOnScroll(); }, { passive: true }); // it waits at the edge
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
    this.page.onCounts();
    this.stickToBottom();
  }

  jumpToUnread(klaxId){ this.view(klaxId).jump = true; }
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
  // Keep the events shown at the first press while a second one could still open settings.
  prepareReadToEnd(){
    this.resetReadScroll();
    const id = this.active, items = this.pendingRead = this.readItems;
    return () => {
      if(id !== this.active || items !== this.pendingRead) return;
      for(const item of items.values()) item.done = true;
      this.jumpToBottom(null); // the scroll itself must not read later arrivals
      // The reader may switch sessions before the drawer closes or a live update finishes.
      if(this.advanceRead()){
        this.dividerAfter = this.sessions.of(id).read;
        this.commitLive(id);
      }
    };
  }
  jumpToBottom(items = this.readItems){
    this.releaseBottomJump();
    this.drop();
    const log = this.log;
    if(!log) return;
    const from = log.scrollTop;
    this.stick = false;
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
    this.pendingRead = null;
    if(!this.bottomJumpFrame) return;
    cancelAnimationFrame(this.bottomJumpFrame);
    this.bottomJumpFrame = 0;
    this.stick = this.atBottom();
    if(this.liveDirty) this.scheduleLiveRerender(this.active);
  }
  rememberScroll(klaxId){
    this.drop();
    if(!klaxId || klaxId !== this.shownSession || !this.sessions.of(klaxId).loaded) return;
    this.view(klaxId).rest = this.stick ? null : {hold: this.holdPlace("top")};
  }
  // restoreScroll takes a session drawn at its end to where it was left.
  restoreScroll(klaxId){
    const {rest} = this.view(klaxId);
    if(rest) this.returnTo(rest);
  }
  watchInlineImages(col){
    col.querySelectorAll("img.att").forEach(img => {
      if(this.watchedImages.has(img)) return;
      this.watchedImages.add(img);
      const settle = () => {
        if(!col.contains(img)) return;
        if(this.stick) this.stickToBottom();
        else if(this.rest) this.returnTo(this.rest);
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
    const held = this.sessions.of(klaxId);
    if(klaxId !== this.active || !held.loaded || held.refreshing) return;
    if(!live && (this.liveBusy || this.lifting) && !force){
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

  // draw shows what is loaded of the session. For an older page (extend) it adds at most `above` turns over those there
  // are, the others come with the next frames, and all the rest stays as it is, the unread line as well.
  draw(klaxId, live, above){
    const {log, col} = this, {read, more} = this.sessions.of(klaxId);
    this.drop();
    const {room} = this, top = el => el.getBoundingClientRect().top - col.getBoundingClientRect().top;
    const drawn = this.shownSession === klaxId ? Array.from(col.children).filter(el => el.dataset.renderKey) : [];
    const tops = new Map(drawn.map(el => [el.dataset.renderKey, top(el)]));
    const rows = this.sessions.rows(klaxId), first = rows.findIndex(row => tops.has(rowKey(row)));
    const from = above ? Math.max(0, first - above) : 0;
    if(from) this.addFrame ||= requestAnimationFrame(() => { this.addFrame = 0; this.extend(klaxId); });
    const previousDivider = (live || above) && col.querySelector(".readline");
    // The line introduces a batch. Advancing its counter must not split and rejoin
    // the same bubble at every read timeout.
    const dismissing = live && previousDivider && this.sessions.unread(klaxId) === 0;
    const hold = live && !this.stick && this.holdPlace("top", dismissing && previousDivider);
    const snap = live ? beginShift(col) : null;
    if(!previousDivider || dismissing) this.dividerAfter = read;
    else if(live) previousDivider.classList.remove("leaving");
    if(this.shownSession !== klaxId){
      col.replaceChildren(); // a turn of another session can have the same key
      this.seekRest();
    }
    this.shownSession = klaxId;
    const selection = saveSelection(col);
    this.setRoom(0);
    renderSession(col, rows.slice(from), this.dividerAfter, isReadOnly() ? null : (state, seq) => this.stopTurn(klaxId, state, seq), this.sessions.find(klaxId)?.ctx_window, isReadOnly());
    restoreSelection(col, selection);
    this.watchInlineImages(col);
    if(more){ // older history exists → a "load earlier" button at the top
      const m = document.createElement("button");
      m.id = "more"; m.textContent = "↑ Загрузить раньше";
      m.addEventListener("click", () => this.sessions.loadOlder(klaxId, true)); // showTop: reveal the loaded rows
      col.insertBefore(m, col.firstChild);
    }
    const stays = Array.from(col.children).find(el => tops.has(el.dataset.renderKey));
    this.setRoom(stays ? room : 0);
    if(stays) this.setRoom(room + tops.get(stays.dataset.renderKey) - top(stays));
    const dv = col.querySelector(".readline");
    this.trackRead(dv);
    const view = this.view(klaxId);
    if(view.jump){
      if(dv){
        this.gestureItems = null;
        dv.scrollIntoView({ block: "start" });
        this.stick = this.atBottom();
      }
      view.jump = false;
    } else if(this.stick && !above){
      // Follow output only while its beginning fits. An insert above a queue stays above it.
      const target = this.unreadTarget(dv);
      const offset = target && target.getBoundingClientRect().top - this.viewport.getBoundingClientRect().top;
      if(target && offset >= -1 && offset < this.settledDistance(log) - 1){
        log.scrollTop += offset;
        this.stick = false;
        this.rest = null; // not the end of the chat any more
        this.noteRest();
        if(this.slide) this.slide.hold = this.rest.hold;
      } else this.stickToBottom();
    } else if(hold) hold();
    this.toggleToBottom();
    this.sampleRead();
    if(snap) playShift(col, snap); // after scroll decisions: deltas = exact visual shifts
  }

  rerenderStructural(klaxId, force){ this.rerender(klaxId, false, force); }

  // setRoom keeps the messages in place whatever comes or goes above them, without a scroll. Those taken off
  // (Sessions.cap) leave their room, and those that come take it up. What it does not hold lies beyond the edge, out of
  // reach, and the room is below zero. While a finger or its momentum carries the chat, the page must not scroll it: on
  // iOS it knows only where the chat was some frames ago, and the text would jump.
  setRoom(room){
    this.room = room;
    const {firstElementChild: first} = this.col;
    if(first) first.style.marginTop = room ? room + "px" : "";
  }

  // dropRoom scrolls by the room instead. It leaves a part of a pixel: WebKit scrolls by whole ones, and the chat would
  // twitch. Of all the ways to scroll only scrollBy counts from where iOS has got to meanwhile.
  dropRoom(){
    const by = Math.round(this.room), {log} = this;
    if(!by) return;
    if(by > 0) log.scrollBy(0, -by); // while the chat is long enough
    this.setRoom(this.room - by);
    if(by < 0) log.scrollBy(0, -by);
    this.readTop -= by; // the reader has passed nothing
    if(this.hung) this.hung.top -= by;
    if(this.rest) this.rest.top = log.scrollTop;
  }

  // reach brings what lies beyond the edge within reach.
  reach(){ if(this.room < 0) this.dropRoom(); }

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
    const allRead = this.sessions.unread(klaxId) === 0;
    if(allRead) this.clearBadgeDelay();
    if(col && allRead && fadeOutDivider(col)) this.liveGateTimer = setTimeout(collapse, DIVIDER_FADE_MS);
    else paint();
  }

  // stopTurn is the turn ✕: a running turn aborts the whole session (run + queue), a queued one
  // drops only itself. Resolves false when the button should become usable again.
  stopTurn(klaxId, state, seq){
    if(isReadOnly() || this.active !== klaxId) return false;
    const [path, body, failed] = state === "enq"
      ? ["/api/cancel", { klax_id: klaxId, turn_seq: seq }, "Не удалось отменить сообщение"]
      : ["/api/abort", { klax_id: klaxId }, "Остановка не подтверждена — агент может работать дальше"];
    return post(path, body).then(r => {
      if(r.ok) return true;
      return r.json().then(b => b.error.message).catch(() => failed)
        .then(m => { showNotice(m, "warning"); return false; });
    }, () => { showNotice(failed, "error"); return false; });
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

  // firstLine returns the first visible character of the messages, or a picture, by the point after it. The point
  // stays good when the text wraps anew, the chat moves in the page or draws the message again. Below the last message
  // of a turn it is the end of that: new ones come there. When the unread line `leaving` is in sight, what it has
  // introduced is being read and stays, while the messages above close in.
  firstLine(leaving){
    const sight = this.viewport.getBoundingClientRect(), line = leaving && leaving.getBoundingClientRect(), range = new Range();
    const top = line && line.top < sight.bottom ? Math.max(sight.top, line.bottom) : sight.top;
    for(const el of this.col.children){
      if(!el.dataset.renderKey || el.getBoundingClientRect().bottom <= top) continue;
      const bodies = Array.from(el.querySelectorAll(".msg:not(.context) > .body"));
      const body = bodies.find(body => body.getBoundingClientRect().bottom > top) || bodies.at(-1);
      if(!body) continue;
      const parts = document.createTreeWalker(body, NodeFilter.SHOW_TEXT | NodeFilter.SHOW_ELEMENT);
      let part;
      while(parts.nextNode()){
        const {currentNode: node} = parts;
        if(node.nodeName !== "IMG" && !node.data?.trim()) continue;
        range.selectNode(part = node);
        if(range.getBoundingClientRect().bottom > top) break;
      }
      if(!part) continue;
      if(part.nodeName === "IMG") return savePoint(this.col, range.endContainer, range.endOffset);
      let from = 1, to = part.length;
      while(from < to){
        const middle = from + to >> 1;
        if(characterBox(part, middle).bottom > top) to = middle; else from = middle + 1;
      }
      while(from > 1 && !characterBox(part, from).height) from--; // a collapsed space has no box
      return savePoint(this.col, part, from);
    }
  }

  // lineTop is where the line of a point comes to stand: messages enter and shift by `top`.
  lineTop(point){
    const [node, end] = findPoint(this.col, point) || [];
    if(!end) return; // the message is gone
    let {top} = characterBox(node, end);
    for(let el = node.data ? node.parentElement : node; el !== this.col; el = el.parentElement) top -= parseFloat(getComputedStyle(el).top) || 0;
    return top;
  }

  // holdPlace returns what puts the chat back to its present place of reading, whatever becomes of its size and of
  // the messages above: to its end, or to where the first line in sight is as far as now from the top of the chat or
  // from the bottom of the composer, whose height may change. Browsers scroll by whole pixels, so the line keeps the
  // one it is drawn at. A session that comes in meanwhile keeps the place it opens at. `key` is the message with the line.
  holdPlace(edge, leaving){
    this.drop(); // a hanging text is not in its place
    const shown = this.shownSession, line = !this.stick && this.firstLine(leaving);
    const place = () => Math.round(line ? this.lineTop(line) : this.col.getBoundingClientRect().bottom)
      - Math.round((edge === "top" ? this.viewport : this.composer).getBoundingClientRect()[edge]);
    const was = place();
    return Object.assign(() => this.settle(shown, () => place() - was), {key: line && line.key});
  }

  // settle moves the chat by `way` once its size has changed.
  settle(shown, way){
    if(this.stick) this.stickToBottom();
    else if(this.shownSession !== shown) this.stick = this.atBottom();
    else {
      const y = way();
      if(y) this.log.scrollBy(0, y); // even by nothing it would end a smooth scroll
    }
    this.toggleToBottom();
  }

  // seekRest notes the place of reading as soon as the chat has come to rest. It holds until the chat scrolls away.
  seekRest(){
    this.rest = null;
    clearTimeout(this.restTimer);
    this.restTimer = setTimeout(() => {
      if(this.slide || this.lifting) this.seekRest(); // still on the way
      else this.noteRest();
    }, SCROLL_IDLE_MS);
  }

  // noteRest notes the place of reading at once, if it is not known yet: the chat is about to get another size.
  noteRest(){
    clearTimeout(this.restTimer);
    if(!this.stick) this.rest ||= {hold: this.holdPlace("top"), top: this.log.scrollTop};
  }

  // returnTo takes the chat to a noted line. If the end is in sight then, the chat stays there, and `rest` still leads
  // back from it.
  returnTo(rest){
    this.stick = false;
    this.still(rest.hold);
    this.stick = this.atBottom();
    this.rest = Object.assign(rest, {top: this.log.scrollTop});
  }

  // The text can wrap at another width or the end come into sight on a taller screen. Only `rest` knows the line.
  follow(){
    const {rest} = this, width = this.col.clientWidth, height = this.viewport.clientHeight;
    const changed = width !== this.width || height !== this.height;
    this.width = width;
    this.height = height;
    if(this.slide || this.shownSession !== this.active) return;
    if(changed && rest) this.returnTo(rest);
    else if(this.stick && (!rest || !this.atBottom())) this.stickToBottom();
    else this.toggleToBottom();
  }

  // heldPlace is what the slide under way holds, unless it has to yield, or else the present place.
  heldPlace(edge){
    this.slide?.step();
    return this.slide?.hold || this.holdPlace(edge);
  }

  // preserveReadingPosition makes a `change` to the size of the chat. `way` then finds the animation that goes on
  // changing it: the slide of a docked panel rewraps messages all along.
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
    this.seekRest(); // the text goes with the composer and settles at another line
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
      this.reach(); // the finger has stopped the chat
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
      if(this.covered || !documentVisible()) this.page.onCounts();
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
        if(p > this.sessions.of(this.active).read) due = Math.min(due, item.badgeAt);
      }
      const left = due - performance.now();
      if(due < Infinity && left > 0){
        this.badgeTimer = setTimeout(reveal, Math.ceil(left));
        return;
      }
      this.badgeTimer = 0;
      if(this.sessions.unread(this.active)) this.page.onCounts();
    };
    this.badgeTimer = setTimeout(reveal, BADGE_DELAY_MS);
  }

  // Geometry belongs to this view. Only the contiguous prefix is reported to the session.
  trackRead(divider){
    const items = new Map(), base = this.sessions.of(this.active).read;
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
    if(this.dividerAfter === this.sessions.of(this.active).read) return divider;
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
      if(!this.readTouching){ this.gestureItems = null; this.reach(); }
      if(klaxId === this.active) this.flushReadProgress();
    }, SCROLL_IDLE_MS);
  }

  flushReadProgress(){
    const id = this.active, {loaded, refreshing} = this.sessions.of(id);
    if(id !== this.shownSession || this.covered || !documentVisible() || !loaded || refreshing ||
       this.liveBusy || this.moving()) return;
    const advanced = this.advanceRead();
    const capped = this.atBottom() && this.sessions.cap(id) > 0;
    if(advanced || capped) this.commitLive(id);
  }

  advanceRead(){
    const id = this.active, base = this.sessions.of(id).read;
    let next = base;
    if(this.readItems.size){
      turns: for(const t of this.sessions.rows(id)){
        for(const p of readPositions(t, isReadOnly())){
          if(p <= base) continue;
          if(!this.readItems.get(p)?.done) break turns;
          next = p;
        }
        if(t.state === "run") break; // more of its blocks may come before a later turn
      }
    }
    if(next === base) return false;
    this.sessions.advance(id, next);
    this.page.onCounts();
    return true;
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
    this.rememberScroll(this.active);
    if(this.active && switching) this.editor.saveDraft(this.active);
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
    this.page.onSelect(klaxId);
    const held = this.sessions.of(klaxId);
    if(!held.loaded){
      this.stick = false;
      this.showTranscriptStatus("Загрузка истории…");
      // Not yet loaded: load first. `arrive` then positions the view.
      const load = this.sessions.load(klaxId);
      setTimeout(drawn, MOTION_MS); // the previous session stays for a quick load
      await load;
      drawn();
    } else {
      // While its window is refreshed in place the log still shows another session: keep it hidden.
      this.showTranscriptStatus(held.refreshing && this.shownSession !== klaxId ? "Загрузка истории…" : "");
      // Already loaded: returning to unread jumps to the "новые сообщения" divider, else the bottom.
      const hadUnread = this.sessions.unread(klaxId) > 0;
      if(hadUnread) this.jumpToUnread(klaxId);
      this.stick = !hadUnread;
      this.page.onCounts();
      this.rerenderStructural(klaxId, true);
      if(!hadUnread && this.shownSession === klaxId) this.restoreScroll(klaxId);
      drawn();
    }
  }

  // selectLater starts a selection without making the caller wait for the transcript. The selection
  // itself (which tab is active, its draft, the address bar) happens synchronously inside; only the
  // fetch is left running, and its own render path is guarded on the session still being active.
  selectLater(klaxId){
    // Transcript and API failures are already absorbed inside Sessions.load, so anything surfacing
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
  toggleToBottom(){ const b = this.down; if(b && !this.hung) b.classList.toggle("hidden", !this.sessions.of(this.active).loaded || this.atBottom()); }

  // --- what the sessions tell the chat ---

  // arrive shows the history of the selected session once it is here, from its unread line or its end.
  arrive(klaxId){
    if(klaxId !== this.active) return;
    this.showTranscriptStatus();
    this.stick = !this.sessions.unread(klaxId);
    if(!this.stick) this.jumpToUnread(klaxId);
    this.page.onCounts();
    this.rerenderStructural(klaxId, true);
  }
  fail(klaxId){ if(klaxId === this.active) this.showTranscriptStatus("Не удалось загрузить историю", true); }

  // replace shows a refreshed window with the line in sight where it was.
  replace(klaxId){
    if(klaxId !== this.active) return;
    const shown = this.shownSession === klaxId, hold = shown && !this.stick && this.holdPlace("top");
    this.showTranscriptStatus();
    this.rerenderStructural(klaxId, true);
    if(hold) this.returnTo({hold});
    else if(!shown && !this.sessions.unread(klaxId)) this.restoreScroll(klaxId); // selected while on its way
    this.resumeRead();
  }

  // extend adds an older page: from its top for the button, else with all in sight in its place.
  extend(klaxId, showTop){
    const {loaded, refreshing} = this.sessions.of(klaxId);
    if(klaxId !== this.active || !loaded || refreshing) return;
    this.still(() => this.draw(klaxId, false, showTop ? Infinity : TURNS_AT_ONCE));
    if(showTop){ this.dropRoom(); this.log.scrollTop = 0; this.seekRest(); }
    else this.scheduleReadProgress(); // within reach once the chat is at rest
  }

  // Keep one screen beyond the loading threshold to avoid refetching on every short scroll.
  // In the background keep the row at which the reader left.
  outOfSight(klaxId, all, n){
    if(klaxId !== this.active){
      const key = this.views.get(klaxId)?.rest?.hold.key, at = key ? all.findIndex(row => rowKey(row) === key) : -1;
      return at < 0 ? n : Math.min(n, at);
    }
    const cutoff = this.log.getBoundingClientRect().top - (HISTORY_AHEAD + 1) * this.log.clientHeight;
    let rows = 0; // DOM message elements are model rows in order; skip the #more button + the divider
    for(const el of this.col.children){
      if(el.id === "more" || el.classList.contains("readline")) continue;
      if(rows === n || el.getBoundingClientRect().bottom > cutoff) break;
      rows++;
    }
    return rows;
  }

  // keepsUp tells that the session is being read to its end, so that a new message need not count as
  // unread at once (delayBadge).
  keepsUp(klaxId){
    const {loaded, refreshing} = this.sessions.of(klaxId);
    return klaxId === this.active && klaxId === this.shownSession && loaded && !refreshing && !this.covered
      && documentVisible() && !this.badgeTimer && !this.sessions.unread(klaxId);
  }

  // forget drops what the chat keeps of a session that is gone.
  forget(klaxId){
    if(klaxId === this.active) this.clearBadgeDelay();
    this.views.delete(klaxId);
  }
}
