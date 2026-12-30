// render.js — turns the read model into DOM. renderModel() is PURE (no DOM, no markdown):
// it computes ordered render items from turn.state alone — no array-index surgery, no
// runningTurn/queuedTurns guessing. A user turn is ONE {kind:"turn"} unit (its user bubble
// + grouped answer blocks + unread divider + state indicator render inside one <div class="turn"
// data-seq>); standalone transcript rows are their own items. paint() is the thin DOM layer. Markdown
// + capability image refs come from markdown.js.

import { mdSafe, esc, fmtTime, fmtDate } from "./markdown.js";
import { capture, leave, meet } from "./motion.js";

// blockCls is the ONE mapping from a row to its visual class, for grouped blocks and standalone
// rows alike. kind wins over role: an error row keeps the error class whatever role carries it.
// answerBlock says whether a block takes part in unread/read-advance: a cancelled note is the user's
// own action and may sit on a later turn than the one still running, so it never moves the watermark.
export function answerBlock(b){ return !b || b.kind !== "cancelled"; }
function blockCls(b){ return b.kind === "cancelled" ? "cancelled" : b.kind === "error" || b.role === "error" ? "error" : b.role === "tool" ? "tool" : b.role === "system" ? "system" : "assistant"; }
function contextText(used, window, model){
  if(!used) return "";
  let text = Math.floor(used / 1000) + "k";
  // Claude can report usage before the first turn's window is known.
  if(window) text = Math.floor(used * 100 / window) + "% · " + text + "/" + Math.floor(window / 1000) + "k";
  return model ? text + " · " + model : text;
}

// The unread axis is the DURABLE (turn_seq, block index) position, encoded as one comparable
// number so a read watermark stays a scalar (`readThrough`). A block index never approaches
// POS_MULT, so pos() is monotonic and collision-free; parse/decode bridge the "<turn>.<block>"
// wire form the server persists. Legacy markerless turns have a negative seq ⇒ their positions sort
// before any real watermark ⇒ always "read", exactly as the server's unreadAfter treats them.
// Block -1 is the turn's user message: unread unless the writer typed it in the web UI (`read`) and
// the viewer is that writer. A message waiting in the queue, or taken off it, does not count: it stands
// past the output the running turn is still to give.
export const POS_MULT = 1e6;
export function pos(turn, block){ return turn * POS_MULT + block; }
function userReadable(t, readOnly){ return (readOnly || !t.read) && t.state !== "enq" && (t.blocks || []).every(answerBlock); }
// readPositions is the ONE list of a row's unread-bearing positions, in order: the user message
// (when readable), then each answer block. Standalone rows have none.
export function readPositions(t, readOnly){
  if(!t || t.role !== "user" || t.turn_seq === undefined) return [];
  const out = userReadable(t, readOnly) ? [pos(t.turn_seq, -1)] : [];
  (t.blocks || []).forEach((b, i) => { if(answerBlock(b)) out.push(pos(t.turn_seq, i)); });
  return out;
}
export function parsePos(s){
  const i = String(s || "").indexOf(".");
  if(i < 0) return 0;
  return pos(parseInt(String(s).slice(0, i), 10) || 0, parseInt(String(s).slice(i + 1), 10) || 0);
}
export function decodePos(p){ p = p || 0; const turn = Math.floor((p + 1) / POS_MULT); return { turn, block: p - turn * POS_MULT }; }

// renderModel computes the ordered render items for one session. PURE and unit-testable.
// The unread divider stays turn-aware: a readable user bubble (see userReadable) carries its own
// data-pos and may open the divider; standalone non-durable rows are not counted and
// just flow to the right side of the divider by document order; unread answer blocks land inside
// the turn at the exact block boundary. `watermark` is the encoded read position (pos()); undefined ⇒ no divider.
export function renderModel(turns, watermark, ctxWindowHint, readOnly){
  const items = [];
  let queuePos = 0, divided = false;
  let lastUsage, lastCtxWindow = ctxWindowHint;
  const has = watermark !== undefined;
  const unread = p => has && p > watermark;
  for(const t of (turns || [])){
    if(t.role !== "user"){
      // System notices belong exclusively to the notification stack, never the timeline.
      if(t.role === "notice") continue;
      // A standalone carries no data-pos, so it never drives read-advance and is not counted as unread.
      items.push({ kind: "bubble", key: t.key, cls: blockCls(t), text: t.text || "", md: t.role !== "tool", time: t.time });
      continue;
    }
    const blocks_ = t.blocks || [];
    const groups = [];
    const userPos = userReadable(t, readOnly) ? pos(t.turn_seq, -1) : undefined;
    const dividerBefore = userPos !== undefined && !divided && unread(userPos);
    if(dividerBefore) divided = true;
    let i = 0;
    let lastGroupTime = t.time;
    while(i < blocks_.length){
      if(unread(pos(t.turn_seq, i)) && answerBlock(blocks_[i]) && !divided && has){
        groups.push({ divider: true, startPos: pos(t.turn_seq, i) });
        divided = true;
        continue;
      }
      const cls = blockCls(blocks_[i]), blocks = [];
      while(i < blocks_.length && blockCls(blocks_[i]) === cls){
        if(unread(pos(t.turn_seq, i)) && answerBlock(blocks_[i]) && !divided && has && blocks.length > 0) break;
        blocks.push(blocks_[i]); i++;
      }
      const last = blocks.length ? blocks[blocks.length - 1] : {};
      const startPos = pos(t.turn_seq, i - blocks.length);
      const group = {
        cls, blocks, tool: cls === "tool", time: last.time,
        startPos,
        maxPos: answerBlock(last) ? pos(t.turn_seq, i - 1) : 0, // the last block's position — drives read-advance (data-pos)
      };
      groups.push(group);
      if(group.time) lastGroupTime = group.time;
    }
    if(t.state === "enq") queuePos++;
    // Carry the token count and its model together until the running turn reports usage.
    // The window can arrive separately at completion.
    if(t.ctx_used) lastUsage = t;
    if(t.ctx_window) lastCtxWindow = t.ctx_window;
    const ctxLine = (t.state === "done" || t.state === "err") ? contextText(t.ctx_used, t.ctx_window, t.model_used)
      : t.state === "run" ? contextText(lastUsage?.ctx_used, lastCtxWindow, lastUsage?.model_used)
      : "";
    const note = t.state === "enq" ? "в очереди · " + queuePos
      : t.state === "unknown" ? "статус неизвестен" : undefined;
    items.push({ kind: "turn", seq: t.turn_seq, text: t.text || "", time: t.time, userPos, dividerBefore, groups, state: t.state, storing: t.storing, note, ctxLine, ctxTime: lastGroupTime });
  }
  return items;
}

// --- DOM layer (thin) ---
const DOTS = '<span class="dots"><span></span><span></span><span></span></span>';
const CONTEXT_ICON = '<svg width="14" height="18" viewBox="0 0 14 18" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" role="img" aria-label="Контекст">'
  + '<path d="M2 16v-5M7 16V2M12 16V7"/></svg>';

function divider(){
  const d = document.createElement("div");
  d.className = "readline";
  d.setAttribute("role", "separator");
  d.setAttribute("aria-label", "Непрочитанные сообщения");
  d.title = "Непрочитанные сообщения";
  d.innerHTML = '<svg width="16" height="16" aria-hidden="true"><use href="#unread-icon"/></svg>';
  return d;
}

function timeMeta(time){
  if(!time) return "";
  const u = typeof time === "number" ? time : Date.parse(time);
  return u ? esc(fmtDate(u))+' '+esc(fmtTime(u)) : "";
}
function metaHTML(time){
  const tm = timeMeta(time);
  return tm ? '<span class="meta">'+tm+'</span>' : "";
}
// bubble carries the PRIMARY text on the node (`_raw`): the whole-message copy button
// puts the model text on the clipboard, never the rendered HTML (chat.js delegate).
function bubble(cls, html, time, dataPos, raw){
  const d = document.createElement("div");
  updateBubble(d, cls, html, time, dataPos, raw);
  return d;
}

function updateBubble(d, cls, html, time, dataPos, raw){
  const meta = metaHTML(time);
  const hasActions = !!(meta || raw), showActions = hasActions && d.classList.contains("show-actions");
  d.className = "msg " + cls + (hasActions ? " has-actions" : "") + (showActions ? " show-actions" : "");
  if(dataPos) d.dataset.pos = String(dataPos); // encoded (turn,block) position — drives read-advance
  else delete d.dataset.pos;
  const copy = raw ? '<button class="mcopy block-copy" title="Копировать сообщение">⧉</button>' : "";
  d.innerHTML = copy + '<div class="body">'+html+'</div>' + meta;
  if(raw) d._raw = raw;
  else delete d._raw;
  return d;
}
// indicator is the per-turn tail dots: null for a settled turn (done/err — err shows its
// error block); animated + ✕ for run (aborts the whole session); dim note + ✕ for enq (drops
// only this message); dim note for unknown. onStop(state, seq) resolves false when it failed,
// re-enabling the button. Without onStop there is nothing to stop, or no right to.
function indicator(state, seq, note, onStop){
  if(state === "done" || state === "err" || state === undefined) return null;
  const animated = state === "run";
  const stoppable = state === "run" || state === "enq";
  const d = document.createElement("div");
  d.className = "msg assistant typing" + (animated ? "" : " queued");
  const queueNote = note ? '<span class="qnote">'+esc(note)+'</span>' : "";
  const title = animated ? "Прервать" : "Убрать из очереди";
  d.innerHTML = DOTS + queueNote + (stoppable ? '<button class="stop" title="'+title+'" aria-label="'+title+'"><span class="cross" aria-hidden="true"></span></button>' : "");
  const b = stoppable && d.querySelector(".stop");
  if(b){
    b.disabled = !onStop;
    if(onStop) b.addEventListener("click", () => {
      b.disabled = true;
      Promise.resolve(onStop(state, seq)).then(ok => { if(ok === false) b.disabled = false; });
    });
  }
  return d;
}

// reuseImages swaps a freshly-built node's img.att elements with same-src already-loaded ones from a
// map of discarded nodes' images, so a rebuilt bubble that shows the same image doesn't reload it.
function reuseImages(root, bySrc){
  root.querySelectorAll("img.att[src]").forEach(img => {
    const src = img.getAttribute("src");
    const list = src && bySrc.get(src);
    const old = list && list.shift();
    if(old) img.replaceWith(old);
  });
}

function renderKey(it){ return it.kind === "turn" ? "turn:" + it.seq : "bubble:" + it.key; }

function renderSig(it){
  if(it.kind === "turn"){
    return JSON.stringify({
      text: it.text, time: it.time, userPos: it.userPos, dividerBefore: !!it.dividerBefore, state: it.state, storing: it.storing, note: it.note, ctxLine: it.ctxLine,
      groups: it.groups.map(g => ({
        divider: g.divider,
        cls: g.cls, tool: g.tool, time: g.time, startPos: g.startPos, maxPos: g.maxPos,
        blocks: (g.blocks || []).map(b => ({ role: b.role, text: b.text, kind: b.kind, time: b.time })),
      })),
    });
  }
  return JSON.stringify({ cls: it.cls, text: it.text, md: it.md, time: it.time });
}

function reusableNodes(col){
  const byKey = new Map();
  Array.from(col.children).forEach(node => { if(node.dataset && node.dataset.renderKey) byKey.set(node.dataset.renderKey, node); });
  return byKey;
}

function stamp(node, key, sig){
  if(key){
    node.dataset.renderKey = key;
    node.dataset.renderSig = sig;
  }
  return node;
}

// Each turn child carries a FLIP key (data-flip) AND a content signature (data-csig). The key is an
// independently animatable unit — answer groups are keyed by the durable position of their first
// block, so tool-label/text changes patch the same DOM node instead of creating an entering
// replacement. When reading merges bubbles a divider used to split, the
// merged bubble inherits the leading part's position key and node. The content signature gates
// formatting and DOM replacement.
function childSig(kind, extra){ return JSON.stringify([kind, extra]); }

// reconcileChildren makes parent's children exactly `desired` (in that order), IN PLACE — reused
// nodes are moved with insertBefore, NEVER detached through a document fragment. Keeping a node
// attached to the live document across a re-render is what stops an <img> attachment from blanking /
// flickering for a frame: a fragment detach (or re-parenting into a brand-new container) forces the
// browser to re-decode the image on re-attach, which is exactly the flicker. An unchanged node that
// keeps its position isn't touched at all.
function reconcileChildren(parent, desired){
  const want = new Set(desired);
  for(const ch of Array.from(parent.children)) if(!want.has(ch)) parent.removeChild(ch);
  let ref = parent.firstChild;
  for(const node of desired){
    if(node === ref){ ref = ref.nextSibling; continue; }
    parent.insertBefore(node, ref); // move an existing child (or insert a new one) before ref
  }
}

// buildTurn renders a user turn, REUSING unchanged child nodes from `old` verbatim so a streaming
// delta or a run→done flip only touches the block that changed — the finished blocks above never
// re-parse or flicker. `old` is the previous turn node, REUSED AS THE CONTAINER and reconciled in
// place (children are never re-parented into a fresh div), or null for a fresh build.
function buildTurn(it, onStop, old){
  const turn = old || document.createElement("div");
  turn.className = "turn"; turn.dataset.seq = it.seq;
  const reuse = new Map();
  Array.from(turn.children).forEach(ch => {
    if(ch.dataset && ch.dataset.flip && ch.dataset.csig !== undefined) reuse.set(ch.dataset.flip, ch);
  });
  const desired = []; // ordered child nodes; reconciled into `turn` in place at the end
  // put queues a child, reusing the old node verbatim when its signature is unchanged. When a
  // bubble's content changed but its FLIP key is the same, patch the existing .msg in place instead
  // of replacing it: wrapped monospace tool text otherwise visibly blinks during tail re-syncs.
  const put = (key, sig, make) => {
    const o = reuse.get(key);
    if(o && o.dataset.csig === sig){ reuse.delete(key); desired.push(o); return o; }
    const el = make(o);
    reuse.delete(key);
    el.dataset.flip = key; el.dataset.csig = sig; desired.push(el);
    return el;
  };
  const putBubble = (key, sig, cls, time, dataPos, content) => put(key, sig, old => {
    const { html, raw } = content();
    return old && old.classList.contains("msg")
      ? updateBubble(old, cls, html, time, dataPos, raw)
      : bubble(cls, html, time, dataPos, raw);
  });
  const putDivider = p => put("divider:" + p, "", divider);
  if(it.dividerBefore) putDivider(it.userPos);
  putBubble("u", childSig("u", [it.text, it.time, it.userPos]), "user", it.time, it.userPos,
    () => ({ html: mdSafe(it.text), raw: it.text }));
  for(const g of it.groups){
    if(g.divider){ putDivider(g.startPos); continue; }
    const fk = "g:" + g.startPos;
    const sig = childSig("g", { cls: g.cls, tool: g.tool, time: g.time, maxPos: g.maxPos,
      blocks: (g.blocks || []).map(b => ({ role: b.role, text: b.text, kind: b.kind, time: b.time })) });
    // Merged bubbles keep a measurable element per event, including newly appended lines.
    const separate = g.maxPos && g.blocks.length > 1;
    putBubble(fk, sig, g.cls, g.time, separate ? undefined : g.maxPos, () => ({
      html: g.blocks.map((b, i) => {
        const html = g.tool ? esc(b.text || "") : mdSafe(b.text || "");
        return separate ? '<div data-pos="'+(g.startPos + i)+'">'+html+'</div>' : html;
      }).join(g.tool && !separate ? "<br>" : ""),
      raw: g.blocks.map(b => b.text || "").join(g.tool ? "\n" : "\n\n"),
    }));
  }
  if(it.state === "run" || it.state === "enq" || it.state === "unknown"){
    put("dots", childSig("dots", [it.state, it.storing, it.note]), () => indicator(it.state, it.seq, it.note, it.storing ? null : onStop));
  }
  // The context "cut line" is the turn's final element — below the dots while running, and the last
  // line once the dots are gone (it slides up to close the gap).
  if(it.ctxLine){
    putBubble("g:ctx:" + it.seq, childSig("ctx", [it.ctxLine, it.ctxTime]), "tool context", it.ctxTime, undefined, () => ({
      html: CONTEXT_ICON + '<span>'+esc(it.ctxLine)+'</span>', raw: it.ctxLine,
    }));
  }
  reconcileChildren(turn, desired); // apply the child order IN PLACE — reused nodes stay attached
  return turn;
}

export function paint(col, items, onStop){
  const nodes = reusableNodes(col);
  const desired = []; // ordered final nodes, reconciled into `col` in place (no fragment detach)
  const fresh = [];   // freshly-built nodes that may hold NEW <img> elements to reconnect
  items.forEach(it => {
    const key = renderKey(it);
    const sig = renderSig(it);
    const old = key && nodes.get(key);
    if(old && old.dataset.renderSig === sig){
      nodes.delete(key); // a duplicate key later must build fresh, not steal this node
      desired.push(old); // reuse verbatim, in place
      return;
    }
    // A changed/new turn is reconciled INTO its old container (reusing unchanged children verbatim, no
    // re-parse); other kinds are built fresh. Consume the old key either way.
    let built, reusedContainer = false;
    if(it.kind === "turn"){
      const oc = old && old.classList && old.classList.contains("turn") ? old : null;
      built = buildTurn(it, onStop, oc);
      reusedContainer = !!oc; // its children (incl. images) were reused in place — no new imgs to swap
    } else built = bubble(it.cls, it.md ? mdSafe(it.text) : esc(it.text), it.time, undefined, it.text);
    if(old) nodes.delete(key);
    const stamped = stamp(built, key, sig);
    desired.push(stamped);
    if(!reusedContainer) fresh.push(stamped);
  });
  // Preserve already-loaded images: swap a NEW img.att in a freshly-built node with the same-src node
  // from a DISCARDED old node (the un-consumed `nodes` — about to be removed), never from a still-
  // present reused node. In-place node reuse already keeps most images attached; this covers a node
  // that was genuinely rebuilt (e.g. a bubble split/merge) but shows the same image.
  if(fresh.length && nodes.size){
    const bySrc = new Map();
    nodes.forEach(node => {
      if(!node.querySelectorAll) return;
      node.querySelectorAll("img.att[src]").forEach(img => {
        const src = img.getAttribute("src"); if(!src) return;
        let list = bySrc.get(src); if(!list){ list = []; bySrc.set(src, list); }
        list.push(img);
      });
    });
    if(bySrc.size) fresh.forEach(node => reuseImages(node, bySrc));
  }
  reconcileChildren(col, desired);
}

export function renderSession(col, turns, unreadAfter, onStop, ctxWindowHint, readOnly){
  paint(col, renderModel(turns, unreadAfter, ctxWindowHint, readOnly), onStop);
}
// textOf is where the text of an element with data-pos lies: it is a bubble or a line of a merged one.
export const textOf = el => el.querySelector(".body") || el;
export function textAt(root, p){
  const el = root.querySelector('[data-pos="' + p + '"]');
  return el && textOf(el);
}

// --- smooth live updates (FLIP) ---
// beginShift snapshots visual positions before a LIVE re-render; playShift then slides every
// surviving unit from its old position to the new one and gives genuinely new nodes a short entry
// animation. A FLIP *unit* is what actually moves: a standalone keyed bubble, or a CHILD of a .turn
// (user bubble / answer group / indicator, keyed turnKey|data-flip) — a surviving .turn container is
// never transformed itself, so parent and child shifts cannot compound, and an in-turn divider collapse
// animates block-level. Units move by `top`, which leaves the rest of the layout and all scroll maths
// exact and takes no unit to a layer of its own (--fade in app.css).
// A user message, indicator or context line that has left or whose text has changed fades out from its
// place, and a line new to its bubble appears.
// Dismissing the unread line is a SEPARATE first phase (fadeOutDivider): the line fades
// in place, THEN a follow-up render removes it and this FLIP collapses the gap. Two parts of a bubble it
// has split become one in the same render and close up on the screen (meet in motion.js).
export const DIVIDER_FADE_MS = 250; // .readline.leaving duration in app.css
const SHIFT_MS = 250, SHIFT_CAP = 800;

const viewHeight = () => typeof innerHeight === "number" ? innerHeight : 800;

export function beginShift(col){
  const units = new Map(), keys = new Set(), looks = new Map();
  col.querySelectorAll(".ghost").forEach(n => n.remove());
  const lines = new Set(Array.from(col.querySelectorAll("[data-pos]"), el => el.dataset.pos));
  Array.from(col.children).forEach(node => {
    const key = node.dataset && node.dataset.renderKey;
    if(!key) return;
    keys.add(key);
    if(node.classList.contains("turn")){
      Array.from(node.children).forEach(ch => {
        const fk = ch.dataset && ch.dataset.flip;
        // A divider retained during dismissal fades back in at the same boundary.
        if(!fk || ch.classList.contains("leaving")) return;
        const box = ch.getBoundingClientRect();
        units.set(key + "|" + fk, box.top);
        if(["user", "typing", "context"].some(c => ch.classList.contains(c)) && box.bottom > 0 && box.top < viewHeight()){
          const look = capture(ch);
          delete look.dataset.pos; // the reading tracker counts the message itself
          looks.set(key + "|" + fk, { look, box, text: textOf(ch).textContent });
        }
      });
    } else {
      units.set(key, node.getBoundingClientRect().top);
    }
  });
  col.querySelectorAll(".enter").forEach(n => n.classList.remove("enter"));
  // The leaving unread line may stand between two parts of a bubble.
  const line = col.querySelector(".readline.leaving"), upper = line?.previousElementSibling, lower = line?.nextElementSibling;
  const split = upper && lower && { upper, lower, p: dividerPos(line), gap: line.getBoundingClientRect(),
    height: upper.getBoundingClientRect().height, box: lower.getBoundingClientRect(), text: textOf(lower).getBoundingClientRect().top };
  return { units, keys, split, looks, lines, hadAny: col.children.length > 0 };
}

export function playShift(col, snap){
  const nodes = [], freshTurns = [];
  Array.from(col.children).forEach(node => {
    const key = node.dataset && node.dataset.renderKey;
    if(!key) return;
    if(node.classList.contains("turn")){
      if(!snap.keys.has(key)){ freshTurns.push(node); return; } // brand-new turn enters as one
      Array.from(node.children).forEach(ch => {
        const fk = ch.dataset && ch.dataset.flip;
        if(fk) nodes.push([ch, key + "|" + fk]);
      });
    } else if(!snap.keys.has(key)){
      freshTurns.push(node);
    } else {
      nodes.push([node, key]);
    }
  });
  for(const a of col.getAnimations({ subtree: true })) if(a.id === "shift") a.cancel();
  const vh = viewHeight();
  const inView = r => r.top < vh * 1.5 && r.bottom > -100;
  const shifts = [], fresh = [];
  const { split } = snap, joint = split && !split.lower.isConnected && textAt(split.upper, split.p);
  nodes.forEach(([el, uk]) => { // one layout pass: everything at its final position
    const r = el.getBoundingClientRect();
    if(!snap.units.has(uk)){
      if(snap.hadAny && inView(r)) fresh.push(el);
      return;
    }
    // A bubble that has become one above the screen moves with its lower part.
    const d = joint && el === split.upper && split.gap.bottom <= 0 ? split.text - joint.getBoundingClientRect().top : snap.units.get(uk) - r.top;
    if(Math.abs(d) >= 2 && Math.abs(d) <= SHIFT_CAP && r.bottom > -vh && r.top < vh * 2) shifts.push([el, d]);
  });
  if(snap.hadAny) freshTurns.forEach(el => { if(inView(el.getBoundingClientRect())) fresh.push(el); });
  if(joint && split.gap.bottom > 0 && split.gap.top < vh) meet(split.upper, split.height, split.lower, split.box, split.text, joint, col);
  shifts.forEach(([el, d]) => el.animate({ top: [d + "px", "0px"] }, { duration: SHIFT_MS, easing: "ease-out", id: "shift" }));
  const now = new Map(nodes.map(([el, uk]) => [uk, el]));
  for(const [uk, { look, box, text }] of snap.looks){
    const el = now.get(uk);
    if(!el) look.style.zIndex = "-1"; // the messages that take its place slide over it
    if(!el || textOf(el).textContent !== text) leave(look, box, el || col);
  }
  for(const [el, uk] of nodes) if(snap.units.has(uk)) el.querySelectorAll("[data-pos]").forEach(line => {
    if(!snap.lines.has(line.dataset.pos)) fresh.push(line);
  });
  fresh.forEach(el => {
    el.classList.add("enter");
    el.addEventListener("animationend", () => el.classList.remove("enter"), { once: true });
  });
}

// dividerPos is the position the unread line stands before.
export const dividerPos = line => line.dataset.flip.split(":")[1];

// fadeOutDivider dismisses the unread line as its FIRST phase: the real in-flow .readline node fades
// in place (opacity → 0) exactly where it sits, so it scrolls with the messages and needs no ghost or
// coordinates. commitLive waits DIVIDER_FADE_MS, then a normal render removes it and playShift
// collapses the gap. Returns false when there is no divider to fade.
export function fadeOutDivider(col){
  if(!col) return false;
  const dv = col.querySelector(".readline");
  if(!dv) return false;
  dv.classList.add("leaving");
  return true;
}
