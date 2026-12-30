// sessions.js — what the page holds of its sessions: the list as published, the loaded windows of
// their histories and the places they are read up to. The live channel keeps it up to date, and the
// loads, reports and retries run here. What is on the screen belongs to the chat and to the strip.

import { TurnModel, ordLess, applyMerge } from "./model.js";
import { readPositions, parsePos, decodePos } from "./render.js";
import { cursorEpoch, cursorSeq } from "./events.js";
import { api, post, apiError, syncInterval } from "./base.js";
import { isReadOnly } from "./auth.js";
import { showNotice } from "./notices.js";

// Timeline window (anchored on the "непрочитанные сообщения" line = the read watermark). Measured in
// BUBBLES (a user turn = its message bubble + one per answer block/tool call; a standalone = 1) — the
// unit the user sees, so one big turn counts as many, not one. CAP is the page in turn groups (server
// pagination unit).
//   - everything at/below the line (all unread) is ALWAYS kept;
//   - ≥ KEEP_ABOVE bubbles of read context are kept above the line (rounded up to a turn boundary);
//   - older rows evict from the top once total bubbles exceed WIN_MAX (never the viewport-to-bottom range);
//   - the line is loaded with it (loadLine pulls older pages if it sits above the first page);
//   - older history auto-loads CAP turns at a time when the user scrolls to the top of what is loaded.
const KEEP_ABOVE = 60, CAP = 20, WIN_MAX = 120;

// Held is what the page has of one session. Whatever is under way keeps its Held: once a newer request
// has taken over, or the session is gone, it finds another `request` there and stops.
class Held {
  turns = null;      // TurnModel of the loaded window
  loaded = false;    // the window has come together with its unread line
  opening = null;    // shared promise of the first load
  request = 0;       // the latest window request
  refreshing = 0;    // the one that is to replace the window in place; the old one stays until it is done
  loads = [];        // ranges on their way: the events inside them wait in `buffered`
  buffered = [];
  skips = [];        // {at, from, to} of applied loads: the events they already contain
  more = false;      // there is older history
  older = null;      // a page of it on its way
  read = undefined;  // encoded (turn, block) read watermark (pos()), unknown until the history is loaded
  saved = 0;         // the position the server has confirmed
  sending = 0;       // the one on its way there
  failing = false;   // a report failure to be retried was already shown
  timer = 0;         // of the report to come

  // stop makes whatever is loading void.
  stop(){
    this.request++;
    this.refreshing = 0;
    this.loads = []; this.buffered = []; this.skips = [];
    this.opening = this.older = null;
  }
}
const NOTHING = Object.freeze(new Held());

const eventOrd = ev => (ev.group || ev.removed).ord;
// rowBubbles is a row's on-screen bubble count: a user turn renders as its message bubble PLUS one
// per answer block (assistant text / tool call); a standalone row is one bubble. The window is
// measured in these, so one turn with many tool calls counts as many.
const rowBubbles = t => 1 + (t.role === "user" && t.turn_seq !== undefined && t.blocks ? t.blocks.length : 0);
const bubbles = rows => rows.reduce((n, t) => n + rowBubbles(t), 0);

async function fetchJSON(url){
  const r = await api(url);
  if(!r.ok) throw new Error(url + " HTTP " + r.status);
  return await r.json();
}

export class Sessions {
  // `page` hears of a snapshot, a new list, changed counts, a notice and the health of the live channel.
  constructor(page){
    this.page = page;
    this.chat = null;
    this.list = [];             // the strip as published
    this.tabs = new Map();      // the same tab wire objects by klaxId
    this.order = [];
    this.held = new Map();      // klaxId → Held
    this.at = "";               // the ring cursor every applied snapshot/changes response advances
    this.down = false;
    this.waiting = new Map();   // key → retry
    this.owed = new Set();      // sessions whose windows a resync still owes
    this.changed = new Set();
  }

  find(klaxId){ return this.tabs.get(klaxId); }
  of(klaxId){ return this.held.get(klaxId) || NOTHING; }
  hold(klaxId){
    if(!this.held.has(klaxId)) this.held.set(klaxId, new Held());
    return this.held.get(klaxId);
  }
  rows(klaxId){ return this.of(klaxId).turns?.rows() || []; }

  // adopt takes a new list. Another browser tab or the messenger may have read further, so a read
  // watermark AHEAD of ours is taken over. It is monotonic: our own reading, maybe not yet reported,
  // never goes back. Returns the shown sessions whose watermark has moved.
  adopt(list){
    this.list = list;
    this.tabs = new Map(list.map(s => [s.klax_id, s]));
    this.order = list.map(s => s.klax_id);
    for(const klaxId of [...this.held.keys()]) if(!this.find(klaxId)) this.forget(klaxId);
    const moved = new Set();
    for(const s of list){
      const held = this.hold(s.klax_id), p = parsePos(s.read_pos);
      this.confirmRead(held, p);
      if(held.read === undefined || p <= held.read) continue;
      held.read = p;
      if(held.loaded) moved.add(s.klax_id);
    }
    return moved;
  }

  // forget drops a session that is gone, and whatever is under way for it stops.
  forget(klaxId){
    const held = this.hold(klaxId);
    held.stop();
    this.clearReport(held);
    this.held.delete(klaxId);
    this.chat.forget(klaxId);
  }

  // The live channel is the one judge of reachability: while it is down read reports wait, and a
  // request that failed retries after its next successful response instead of on its own timer.
  whenLive(key, retry){ this.waiting.set(key, retry); }
  onHealth(ok){
    this.down = !ok;
    this.page.onHealth(ok);
    if(!ok || !this.waiting.size) return;
    const retries = [...this.waiting.values()];
    this.waiting.clear();
    for(const retry of retries) retry();
  }

  // --- reading ---

  clearReport(held){
    clearTimeout(held.timer);
    held.timer = 0;
  }
  confirmRead(held, p){
    if(p > held.saved) held.failing = false;
    held.saved = Math.max(held.saved, p);
    if(held.read <= held.saved) this.clearReport(held);
  }
  // advance moves the read watermark on and reports it a little later.
  advance(klaxId, p){
    this.hold(klaxId).read = p;
    this.reportRead(klaxId);
  }
  reportRead(klaxId){
    const held = this.of(klaxId);
    if(held.read !== undefined) held.timer ||= setTimeout(() => this.flushRead(klaxId), syncInterval());
  }
  // Confirmed positions and positions already in flight need no repeated report.
  flushRead(klaxId){
    const held = this.of(klaxId), p = held.read;
    if(p === undefined) return;
    this.clearReport(held);
    if(p <= Math.max(held.saved, held.sending)) return;
    const key = "read:" + klaxId, again = () => this.flushRead(klaxId);
    if(this.down || this.waiting.has(key)) return this.whenLive(key, again);
    held.sending = p;
    let retry = false;
    const { turn, block } = decodePos(p), gone = () => this.held.get(klaxId) !== held;
    post("/api/read", { klax_id: klaxId, read_pos: turn + "." + block }, { keepalive: true })
      .then(r => {
        if(gone()) return;
        if(r.ok) return this.confirmRead(held, p);
        retry = r.status === 408 || r.status === 429 || r.status >= 500;
        if(!retry || !held.failing) return apiError(r, "Не удалось сохранить отметку прочитанного").then(showNotice);
      }).catch(() => { retry = true; }).finally(() => {
        if(held.sending === p) held.sending = 0;
        if(gone() || !retry || held.read <= Math.max(held.saved, held.sending)) return;
        held.failing = true;
        this.whenLive(key, again);
      });
  }
  // Tab-hide flushes pending progress with keepalive before freezing.
  flushReads(){ for(const klaxId of this.held.keys()) this.flushRead(klaxId); }

  // Reading, navigation and the divider always use the full count.
  unread(klaxId){
    const {read} = this.of(klaxId);
    if(read === undefined) return 0;
    let n = 0;
    for(const t of this.rows(klaxId)) for(const p of readPositions(t, isReadOnly())) if(p > read) n++;
    return n;
  }
  // count is what the strip shows: the server counts a session whose history is not here.
  count(klaxId){ return this.of(klaxId).loaded ? this.unread(klaxId) : this.find(klaxId)?.unread || 0; }
  // firstUnreadRow is the index of the "непрочитанные сообщения" line: the first row carrying a position
  // after the read watermark. Returns the number of rows when everything is read (line at the very bottom).
  firstUnreadRow(klaxId){
    const {read} = this.of(klaxId), rows = this.rows(klaxId);
    const at = read === undefined ? -1 : rows.findIndex(t => readPositions(t, isReadOnly()).some(p => p > read));
    return at < 0 ? rows.length : at;
  }

  // --- loading ---

  // beginLoad/endLoad bracket a window or page request: events of the session inside the requested
  // range are buffered meanwhile; an applied load `w` leaves its skip, and once no load is left the
  // buffered events are applied in order. A window request supersedes every earlier load of the
  // session, so a stale one neither holds the buffer nor touches it when it finishes.
  beginLoad(held, before){
    const load = { before };
    if(before === null){ held.loads = [load]; held.older = null; }
    else held.loads.push(load);
    return load;
  }
  endLoad(klaxId, held, load, w){
    const i = held.loads.indexOf(load);
    if(i < 0) return;
    held.loads.splice(i, 1);
    if(w) held.skips.push({ at: cursorSeq(w.at), from: w.from, to: w.to });
    if(held.loads.length) return;
    this.applySessionEvents(klaxId, held.buffered.splice(0));
    this.flushChanged();
  }

  // fetchRange requests a window or a page before `before`; null when a resync or a server restart
  // made it stale, or the session is gone.
  async fetchRange(klaxId, before){
    const w = await fetchJSON("/api/transcript?klax_id=" + encodeURIComponent(klaxId) + (before ? "&to=" + encodeURIComponent(before) : "") + "&limit=" + CAP);
    if(cursorEpoch(w.at) !== cursorEpoch(this.at) || !this.find(klaxId)) return null;
    w.from = w.from ?? null; // absent: the window starts at the history start
    w.to = before || null;
    return w;
  }

  // load brings the first window of a session. Those who ask meanwhile share it.
  load(klaxId){
    const held = this.hold(klaxId);
    if(!held.opening){
      const opening = held.opening = this.open(klaxId, held).finally(() => { if(held.opening === opening) held.opening = null; });
    }
    return held.opening;
  }
  async open(klaxId, held){
    const req = ++held.request, load = this.beginLoad(held, null);
    let w = null;
    try {
      w = await this.fetchRange(klaxId, null);
      if(req !== held.request) w = null;
      if(w){
        held.turns = new TurnModel(w);
        held.more = !!w.more;
      }
    } catch(err){
      if(req === held.request) this.chat.fail(klaxId);
      return;
    } finally { this.endLoad(klaxId, held, load, w); }
    if(!w) return;
    try {
      // Seed the durable read watermark from the server (NOT "all read"): the unread divider then
      // survives reload/restart. Establish it once; later live reads advance it.
      held.read ??= parsePos(this.find(klaxId)?.read_pos);
      await this.loadLine(klaxId, held); // guarantee the unread line + KEEP_ABOVE context are in the window
      if(req !== held.request) return;
      held.loaded = true;
      this.chat.arrive(klaxId);
      // (No explicit cap here: positioning fires a scroll event that re-caps once the DOM is real;
      // the fits-the-viewport guard needs that real geometry to avoid dropping visible rows on a
      // fresh/short load.)
    } catch(err){ this.chat.fail(klaxId); }
  }

  // reload replaces a session with a fresh window after a delta for a group it lost track of.
  reload(klaxId){
    const held = this.hold(klaxId);
    if(held.loaded) return this.refresh(klaxId);
    held.opening = null;
    return this.load(klaxId);
  }

  // refresh replaces a held session's window in place: the new window and the history the session
  // held before are loaded aside while its events wait in the buffer, then swapped in and rendered
  // once with the visible message kept where it was. A failed load keeps the old view and retries
  // after the next successful live response.
  async refresh(klaxId, attempt = 0){
    const held = this.hold(klaxId), req = held.refreshing = ++held.request, cover = held.turns.from;
    const load = this.beginLoad(held, null), loads = [];
    let turns, more;
    try {
      do {
        const w = await this.fetchRange(klaxId, turns ? turns.from : null);
        if(!w) throw new Error("stale window");
        if(turns) turns.loadPage(w); else turns = new TurnModel(w);
        loads.push(w);
        more = !!w.more;
      } while(more && ordLess(cover, turns.from));
    } catch(err){
      if(req !== held.request) return;
      if(attempt === 0) showNotice("Не удалось обновить историю сессии — повторяю", "warning");
      this.whenLive("window:" + klaxId, () => { if(held.refreshing === req) this.refresh(klaxId, attempt + 1); });
      return;
    }
    if(req !== held.request) return;
    held.turns = turns;
    held.more = more;
    for(const w of loads.slice(1)) held.skips.push({ at: cursorSeq(w.at), from: w.from, to: w.to });
    this.endLoad(klaxId, held, load, loads[0]);
    try { await this.loadLine(klaxId, held); } catch(err){}
    if(held.refreshing !== req) return;
    held.refreshing = 0;
    this.chat.replace(klaxId);
    this.page.onCounts(); // the events already in the window do not repaint them
  }

  // loadOlder pages in the previous CAP-group page and merges it. `showTop` (the manual "load earlier"
  // button) reveals the just-loaded rows. Guarded against overlap.
  async loadOlder(klaxId, showTop){
    const held = this.of(klaxId), {turns} = held;
    // Nothing older, a page already in flight, or a window on its way that will replace the range.
    if(!turns || !held.more || held.older || held.loads.some(l => l.before === null)) return;
    const req = held.request, before = turns.from, load = held.older = this.beginLoad(held, before);
    let w = null;
    try {
      w = await this.fetchRange(klaxId, before);
      if(req !== held.request || held.turns !== turns || turns.from !== before) w = null;
      if(!w) return;
      turns.loadPage(w);
      held.more = !!w.more;
      if(held.loaded && !held.refreshing) this.chat.extend(klaxId, showTop);
    } catch(err){
      if(!held.loaded) throw err;
    } finally {
      this.endLoad(klaxId, held, load, w);
      if(held.older === load) held.older = null;
    }
  }

  // loadLine brings the unread line (plus ≥ KEEP_ABOVE bubbles of read context above it) into the
  // window after an initial fetch: if the first page landed entirely below the line (lots of unread, so
  // the line sits older than the page), pull older pages until the line + its context are loaded. Bounded
  // by a guard so a never-read session cannot loop the whole transcript in: what is unread above that
  // window counts as skipped once a later event is read.
  async loadLine(klaxId, held){
    for(let guard = 0; guard < 25 && this.held.get(klaxId) === held && held.more; guard++){
      if(bubbles(this.rows(klaxId).slice(0, this.firstUnreadRow(klaxId))) >= KEEP_ABOVE) return;
      await this.loadOlder(klaxId);
    }
  }

  // cap trims a session's history from the TOP. It KEEPS everything at/below the unread line (all
  // unread) plus a read-context buffer above it, and evicts only older READ rows. In the chat the cut
  // is bounded by the VIEWPORT as well (outOfSight): a tall/zoomed-out viewport can show far more than
  // KEEP_ABOVE bubbles, so the bubble budget alone would drop VISIBLE rows and undo a manual "load
  // earlier". A background session has no viewport. Unread/line/divider/badge are never disturbed
  // (evicted rows are read → the count unchanged); whole turn groups are evicted and the held range
  // starts after them. On the screen nothing moves: their room stays above the others (Chat.room).
  // Callers run this only with a CURRENT DOM (post-render / scroll), never on the pre-render model.
  cap(klaxId){
    const held = this.of(klaxId), rows = this.rows(klaxId);
    if(held.read === undefined || held.refreshing) return 0; // no watermark yet — cannot prove a row is read
    if(bubbles(rows) <= WIN_MAX) return 0; // WHEN: hold up to WIN_MAX bubbles before trimming at all
    let cut = this.firstUnreadRow(klaxId), kept = 0; // NEVER evict at/after the unread line
    while(cut > 0 && kept < KEEP_ABOVE) kept += rowBubbles(rows[--cut]);
    if(klaxId === this.chat.active) cut = this.chat.outOfSight(cut);
    const removed = held.turns.evictTop(cut);
    if(removed) held.more = true;
    return removed;
  }

  // --- the live channel: the host of changesLoop (events.js) ---

  after(){ return this.at; }

  // boot loads the session snapshot.
  async boot(){
    const data = await fetchJSON("/api/state");
    this.at = data.at;
    this.page.onSnapshot(data);
    await this.page.onList(data.sessions || []);
  }

  // resync reloads the strip from a snapshot, refreshes held sessions in place (keeping the view) and
  // loads the ones that were loading. Startup is a resync with nothing held.
  async resync(){
    for(const [klaxId, held] of this.held){
      if(held.loaded || held.loads.length) this.owed.add(klaxId);
      held.stop();
    }
    if(this.chat.active) this.owed.add(this.chat.active);
    this.at = "";
    await this.boot();
    const owed = [...this.owed];
    this.owed.clear();
    for(const klaxId of owed){
      if(!this.find(klaxId)) continue;
      if(this.of(klaxId).loaded) this.refresh(klaxId);
      else if(klaxId === this.chat.active) this.chat.selectLater(klaxId);
      else this.load(klaxId);
    }
  }

  // apply applies one changes response in ring order and advances the cursor. Tab patches and orders
  // rebuild the strip, which is reconciled once per response. While a window or page of a session is in
  // flight its events inside the requested range wait; an applied load leaves a skip, so that events it
  // already contains are not applied twice.
  apply(events, at){
    let strip = false;
    for(const ev of events){
      if(ev.notice !== undefined) this.page.onNotice(ev.notice);
      else if(ev.tab){ this.tabs.set(ev.klax_id, applyMerge(this.find(ev.klax_id) || { klax_id: ev.klax_id }, ev.tab)); strip = true; }
      else if(ev.tabs){ this.order = ev.tabs; strip = true; }
      else if(ev.klax_id) this.route(ev);
    }
    if(strip) this.page.onList(this.order.map(klaxId => this.find(klaxId)).filter(Boolean)).catch(e => console.error("klax sessions", e));
    this.at = at;
    const seq = cursorSeq(at);
    for(const held of this.held.values()) if(held.skips.length && !held.loads.length) held.skips = held.skips.filter(s => s.at > seq); // else buffered events still need them
    this.flushChanged();
  }
  route(ev){
    const held = this.of(ev.klax_id);
    if(held.loads.some(l => !l.before || ordLess(eventOrd(ev), l.before))) held.buffered.push(ev);
    else this.applySessionEvents(ev.klax_id, [ev]);
  }
  applySessionEvents(klaxId, events){
    const held = this.of(klaxId);
    const quiet = events.length && this.chat.keepsUp(klaxId); // an event batch can update the strip before the next paint
    for(const ev of events){
      if(!held.turns) continue;
      const o = eventOrd(ev);
      if(held.skips.some(s => ev.seq <= s.at && !ordLess(o, s.from) && (!s.to || ordLess(o, s.to)))) continue;
      if(ev.removed) held.turns.applyRemoved(ev.removed.key);
      else if(!held.turns.applyGroup(ev.group)){ this.reload(klaxId); return; }
      this.changed.add(klaxId);
    }
    if(quiet && this.unread(klaxId)) this.chat.delayBadge();
  }
  flushChanged(){
    if(!this.changed.size) return;
    const changed = [...this.changed];
    this.changed.clear();
    for(const klaxId of changed){
      if(!this.of(klaxId).loaded) continue;
      if(klaxId === this.chat.active) this.chat.scheduleLiveRerender(klaxId);
      else this.cap(klaxId); // no viewport → bound its model (read rows only) so switching to it is cheap
    }
    this.page.onCounts();
  }
}
