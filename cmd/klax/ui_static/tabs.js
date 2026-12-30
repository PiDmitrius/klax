// Session navigation and the page's session settings dialog.

import { api, apiError, copyText, flashCopied, tildePath } from "./base.js";
import { esc } from "./markdown.js";
import { isReadOnly } from "./auth.js";
import { openDialog, closeDialog, setMenuOpen, uiConfirm } from "./modal.js";
import { MOTION_MS, sight, places, slide, move, flow, turn, resize, dissolve, retext } from "./motion.js";
import { TOUCH_TAP_PX } from "./scroll.js";
import { titlePrefix, currentScope, sameScope, isRoot, knownGroups, showCount, SCOPE_GLYPH } from "./scope.js";

let deps = {}, settingsFor = "", settingsAutofocused = false;
// draft (non-null) = the "new session" dialog is open for a session that does NOT exist yet.
// The "+" opens this draft, and the session is born only on OK/Enter. Closing the dialog (✕ /
// backdrop / Escape) discards the draft and creates nothing.
// draftView caches the last server option-lists (models/think levels for the chosen backend).
let draft = null, draftView = null;
const refreshingModels = new Set();
let modelMenu = null;
// groupAdding = the inline "new group" input is open in the settings dialog. It survives the
// re-renders that follow every applied change, so typing a name is not interrupted by a refresh.
let groupAdding = false;
const DRAG_SETTLE_MS = 250;
const HOLD_MS = 400;
// The shell's <title> (product name, server-injected) — the base for the unread prefix.
const BASE_TITLE = (typeof document !== "undefined" && document.title) || "klax";
const sessionName = s => s.name || ("сессия " + s.klax_id);
const folderName = path => tildePath(path) || "Без каталога";
const groupName = name => name || "Без группы";
const compare = new Intl.Collator("ru", {numeric:true, sensitivity:"base"}).compare;
const PIN_GLYPH = '<svg width="11" height="11" viewBox="0 0 11 11" stroke="currentColor" aria-hidden="true">'
  + '<path d="M4.5 1.5a1 1 0 0 1 2 0V4a1 1 0 0 1-2 0z"/><path stroke="none" fill-opacity="1" d="M4.9 4.5h1.2l-.4 6.2h-.4z"/></svg>';

// What the search looks for in the texts on the screen: every word, each in any of them. A path from
// the server matches as it is shown. The longer words go first, so that highlight tints them whole.
function finder(query){
  return (query.match(/\S+/g) || []).sort((a, b) => b.length - a.length)
    .map(word => new RegExp(tildePath(word).replace(/[.*+?^${}()|[\]\\]/g, "\\$&"), "gi"));
}

// A directory may stand in several groups.
const sectionId = (parent, key) => JSON.stringify([parent, key]);

// Count each session once, before filtering and before it appears in several groups.
// `pins` holds the keys of the pinned items in order, by the section whose list they are in (null at the
// top level). They come first, and the rest follow by activity. `always` names a group to list even
// without sessions, `only` the group that the window is limited to: as that changes, the list is drawn
// before its sessions are known.
export function groupFolders(sessions, unread, query, filter, keepRead, sections = ["folder"], pins = new Map(), always, only){
  const words = finder(query), found = (...texts) => words.every(word => texts.some(text => text.search(word) >= 0));
  const rows = [];
  let total = 0, busy = 0, fresh = 0;
  for(const s of sessions){
    const n = unread(s.klax_id);
    total += n;
    if(s.busy) busy++;
    if(n) fresh++;
    if(filter === "busy" && !s.busy) continue;
    if(filter === "unread" && !n && s.klax_id !== keepRead) continue;
    rows.push({s, n});
  }
  // Compare decimal nanoseconds without rounding through Number.
  const recent = (a, b) => compare(b.s.last_activity || "0", a.s.last_activity || "0");
  function arrange(items, list, key, order){
    const pinned = pins.get(list) || [];
    const place = item => pinned.includes(key(item)) ? pinned.indexOf(key(item)) : pinned.length;
    return items.sort((a, b) => place(a) - place(b) || order(a, b));
  }
  function split(items, depth, parent, list){
    const byGroup = sections[depth] === "group";
    const groups = new Map();
    if(!depth && always !== undefined) groups.set(always, {rows:[], unread:0});
    for(const {s, n} of items){
      const path = folderName(s.cwd);
      const own = s.groups?.length ? s.groups : [""];
      const keys = !byGroup ? [s.cwd || ""] : only ? own.filter(name => name === only) : own;
      for(const key of keys){
        const seen = byGroup ? [sessionName(s), groupName(key)] : [sessionName(s)];
        if(!depth && !found(...seen, path)) continue;
        if(!groups.has(key)) groups.set(key, {rows:[], unread:0});
        const group = groups.get(key);
        // `path` is what a row adds to its name when the rest of the screen does not tell why it is found.
        group.rows.push({s, n, path: sections.includes("folder") || found(...seen) ? "" : path});
        group.unread += n;
      }
    }
    for(const [key, group] of groups){
      const id = sectionId(parent, key);
      if(sections[depth + 1]) group.groups = split(group.rows, depth + 1, key, id);
      group.latest = group.rows.sort(recent)[0];
      arrange(group.rows, id, ({s}) => s.klax_id, recent);
    }
    return new Map(arrange([...groups], list, ([key]) => key, ([a, first], [b, second]) =>
      byGroup && (!a || !b) ? Number(!a) - Number(!b) : recent(first.latest, second.latest)));
  }
  return {groups:split(rows, 0, null, null), busy, fresh, total};
}

// highlight tints the words behind the texts. As the query changes, a tint grows where the match goes on
// and dissolves where it does not. A text too long for its place moves to keep the first match in sight.
const tinted = new WeakMap(); // text → the words, the string and the width its tints lie for
function highlight(texts, words, inSight){
  const source = words.map(word => word.source).join("|"), find = source && new RegExp(source, "gi"), lines = [];
  for(const el of texts){
    if(el.closest(".leaving, .hidden, .ghost")) continue;
    const {data} = el.firstChild, hits = find ? Array.from(data.matchAll(find)) : [];
    const tints = new Map(Array.from(el.children).filter(tint => !tint.classList.contains("leaving")).map(tint => [Number(tint.dataset.at), tint]));
    if(!hits.length && !tints.size && !el.style.width) continue; // a new name may have replaced the tinted one
    const room = parseFloat(getComputedStyle(el).width), now = [source, data, room].join("\n");
    if(tinted.get(el) === now && tints.size === hits.length) continue;
    tinted.set(el, now);
    const scale = Math.round(1000 * el.getBoundingClientRect().width / room) / 1000 || 1; // a grabbed item is drawn larger
    lines.push({el, hits, tints, room, scale, seen: inSight(el.closest("section, .tab"))});
  }
  for(const {el} of lines) el.style.textOverflow = "clip"; // WebKit has no place for what an ellipsis hides
  const range = new Range();
  for(const line of lines){
    const text = line.el.firstChild, {room, scale} = line;
    range.selectNode(text);
    const all = range.getBoundingClientRect(), full = line.full = all.width / scale, over = full - room;
    line.places = line.hits.map(({index: at, 0: {length}}) => {
      range.setStart(text, at);
      range.setEnd(text, at + length);
      const {left, width} = range.getBoundingClientRect();
      return {at, left: (left - all.left) / scale, width: width / scale};
    });
    const [first] = line.places; // 16 px are for the ellipsis on the right and the fading edge on the left
    line.shift = first && over > 1 && first.left + first.width > room - 16 ? Math.max(0, Math.min(first.left - 16, Math.ceil(over))) : 0;
  }
  for(const {el, tints, places, full, shift, room, seen} of lines){
    el.style.textOverflow = "";
    el.style.textIndent = -shift + "px";
    el.style.width = places.length ? full + .1 + "px" : ""; // the indent must not narrow it, a tenth is for rounding
    el.classList.toggle("shifted", shift > 0);
    for(const {at, left, width} of places){
      const tint = tints.get(at) || el.appendChild(document.createElement("i"));
      if(!tints.delete(at) && seen) tint.animate({opacity: [0, 1]}, MOTION_MS);
      tint.dataset.at = at;
      Object.assign(tint.style, {left: left - shift + "px", width: width + "px"});
    }
    for(const tint of tints.values()){
      if(!seen){ tint.remove(); continue; }
      tint.classList.add("leaving");
      tint.animate({opacity: 0}, {duration: MOTION_MS, fill: "forwards"}).onfinish = () => tint.remove();
    }
    const path = el.closest(".tpath");
    if(path) path.previousElementSibling.style.marginRight = room + 8 + "px";
  }
}

function createSection(key, byGroup, parentGroup, onToggle){
  const section = document.createElement("section");
  section.dataset[byGroup ? "group" : "path"] = key;
  const head = document.createElement("div");
  head.className = "folder-head";
  const label = document.createElement("button");
  label.title = byGroup ? groupName(key) : folderName(key);
  label.innerHTML = (byGroup ? SCOPE_GLYPH : '<i class="foldericon" aria-hidden="true"></i>')
    + '<span class="sought"></span><span class="scopecount hidden"></span>';
  label.querySelector("span").textContent = label.title;
  label.setAttribute("aria-expanded", "true");
  const body = document.createElement("div");
  body.className = "folder-rows";
  label.onclick = () => {
    if(!document.body.classList.contains("dragging-tab")) onToggle(); // else it is the tail of a drop
  };
  head.appendChild(label);
  if((byGroup || key) && !isReadOnly()){
    const add = document.createElement("button");
    add.className = "plus";
    const group = byGroup ? key : parentGroup;
    add.title = "Новая сессия";
    if(group) add.title += " в группе «" + group + "»";
    else if(byGroup) add.title += " без группы";
    if(!byGroup) add.title += " в " + label.title;
    add.setAttribute("aria-label", add.title);
    add.onclick = () => openDraft(byGroup ? "" : key, group);
    head.appendChild(add);
  }
  section.append(head, body);
  return section;
}

function fold(section, closed, still){
  if(section.classList.contains("collapsed") === closed) return;
  const [head, body] = section.children, label = head.firstElementChild;
  section.classList.toggle("collapsed", closed);
  body.inert = closed;
  label.setAttribute("aria-expanded", String(!closed));
  if(!still) turn(section, closed, [
    [section, {gridTemplateRows: "auto 0fr"}, {gridTemplateRows: "auto 1fr"}],
    [body, {opacity: 0, visibility: "hidden"}, {opacity: 1, visibility: "visible"}],
    [label, {transform: "rotate(-45deg)"}, {transform: "translateY(-2px) rotate(45deg)"}, "::before"],
  ]);
}

const itemKey = el => el.dataset.group ?? el.dataset.path ?? el.dataset.klax_id;

// reorder puts `shown`, pinned items in their new order, in the places they share with the pinned ones
// not listed now: hidden by the search, a filter or the window's group (see reorderLocked in session.go).
export function reorder(pinned, shown){
  const next = shown.filter(key => pinned.includes(key)).values();
  return pinned.map(key => shown.includes(key) ? next.next().value : key);
}

// Scroll speed while a dragged item is held near an edge of its list.
function edgeSpeed(at, start, end){
  const edge = 52, near = Math.max(start + edge - at, at - (end - edge));
  return near > 0 ? Math.sign(at - (start + end) / 2) * Math.min(14, Math.ceil(14 * near / edge)) : 0;
}

function updateTitle(totalUnread, busyCount){
  const mark = (totalUnread || "") + "*".repeat(busyCount);
  const title = (mark ? "(" + mark + ") " : "") + titlePrefix() + BASE_TITLE;
  if(document.title !== title) document.title = title;
}

export class TabStrip {
  constructor(wrap, deps){
    this.wrap = wrap;
    this.strip = wrap.querySelector("#tabs");
    this.deps = deps;
    this.sessions = [];
    this.known = false; // the list has arrived
    this.dragging = false;
    this.didDrag = false;
    this.grabbed = null;
    this.pins = new Map(); // as in groupFolders
    this.closed = new Set(); // folded sections
    this.closedBefore = null; // those before the search
    this.renderedActive = "";
    this.renderedScope = null;
    this.renderedShape = "";
    this.seeking = false;
    this.centerTarget = null;
  }

  mount(){
    const tabs = this.strip;
    tabs.addEventListener("scroll", () => {
      if(this.centerTarget !== null && Math.abs(tabs.scrollLeft - this.centerTarget) < 1) this.centerTarget = null;
      this.updateTabOverflow();
    }, { passive: true });
    this.wrap.addEventListener("scroll", () => this.updateTabOverflow(), { passive: true });
    const releaseCenter = () => { this.centerTarget = null; };
    tabs.addEventListener("pointerdown", releaseCenter, { passive: true });
    tabs.addEventListener("keydown", releaseCenter);
    // A normal mouse wheel has only deltaY. Over the tab strip it means "browse tabs"; precision
    // trackpads that already provide deltaX keep that axis. Do not steal vertical page scrolling
    // when every tab fits.
    tabs.addEventListener("wheel", e => {
      releaseCenter();
      if(this.folders || tabs.scrollWidth <= tabs.clientWidth + 1) return;
      const delta = Math.abs(e.deltaX) > Math.abs(e.deltaY) ? e.deltaX : e.deltaY;
      if(!delta) return;
      tabs.scrollLeft += delta;
      e.preventDefault();
    }, { passive: false });
    if(typeof ResizeObserver !== "undefined"){
      new ResizeObserver(() => this.updateTabOverflow()).observe(tabs);
      // The found text stays in sight as a name gives way to its count and its directory.
      this.names = new ResizeObserver(names => { if(this.folders) this.tint(names.map(({target}) => target)); });
    }
  }

  reconcileSessions(list, active){
    this.sessions = list;
    this.known = true;
    this.renderTabs(active);
  }

  setFolders(modules){
    this.folders = modules;
    this.renderedScope = null;
    this.centerTarget = null;
    this.strip.replaceChildren();
    this.wrap.classList.remove("overflow-top"); // it is back at the top, and no event tells so
    if(!modules) return;
    this.filter = "";
    this.keepRead = "";
    this.closedBefore = null;
    const search = modules.search.querySelector("input");
    const clear = modules.search.querySelector("button");
    const update = () => this.renderTabs(this.renderedActive);
    function reset(){
      dissolve(search, () => { search.value = ""; });
      update();
      search.focus({preventScroll:true});
    }
    search.value = "";
    search.oninput = update;
    search.onkeydown = e => {
      if(e.key === "Escape" && search.value && !e.isComposing){ e.preventDefault(); reset(); }
    };
    clear.onmousedown = e => e.preventDefault();
    clear.onclick = reset;
    for(const button of modules.filters.querySelectorAll("[data-filter]")){
      button.onclick = () => {
        this.filter = this.filter === button.dataset.filter ? "" : button.dataset.filter;
        this.renderTabs(this.renderedActive);
      };
    }
    modules.title.onclick = () => { if(this.renderedActive) openSettings(this.renderedActive); };
  }

  renderFolders(active){
    const {search, filters, title} = this.folders;
    if(this.filter !== "unread" || active !== this.keepRead) this.keepRead = "";
    if(this.filter === "unread" && active && this.deps.unread(active)) this.keepRead = active;
    const query = search.querySelector("input").value;
    // A search opens every section and has its own folded ones. Clearing it brings the others back.
    if(query.trim()){
      if(!this.closedBefore) [this.closed, this.closedBefore] = [new Set(), this.closed];
    } else if(this.closedBefore) [this.closed, this.closedBefore] = [this.closedBefore, null];
    const scope = currentScope();
    const always = this.known && this.sections[0] === "group" && scope.kind !== "builtin" && !isReadOnly() && !this.filter && !query.trim()
      ? scope.name : undefined;
    const list = groupFolders(this.sessions, this.deps.unread, query, this.filter, this.keepRead, this.sections, this.pins, always,
      scope.kind === "group" ? scope.name : undefined);
    updateTitle(list.total, list.busy);
    const current = this.sessions.find(s => s.klax_id === active);
    title.disabled = !current;
    const strong = title.querySelector("strong"), span = title.querySelector("span");
    const name = current ? sessionName(current) : this.known ? "Нет сессий" : "", path = current ? tildePath(current.cwd) : "";
    const rename = () => { strong.textContent = name; span.textContent = path; };
    if(!strong.textContent) rename();
    else if(strong.textContent !== name || span.textContent !== path) dissolve(title, () => resize(title.parentElement, "width", rename));
    for(const button of filters.querySelectorAll("[data-filter]")){
      const count = button.dataset.filter === "busy" ? list.busy : list.fresh;
      button.setAttribute("aria-pressed", String(this.filter === button.dataset.filter));
      button.setAttribute("aria-label", button.title + " " + count);
      retext(button.querySelector("span"), String(count));
    }
    const root = this.strip, grabbed = this.grabbed?.item || null;
    const keys = level => level.groups ? Array.from(level.groups, ([key, group]) => [key, keys(group)]) : level.rows.map(({s}) => s.klax_id);
    const shape = JSON.stringify(keys(list)), first = !root.childElementCount;
    const hidden = new Set(Array.from(root.querySelectorAll(".collapsed > .folder-rows")).filter(body => getComputedStyle(body).visibility === "hidden"));
    const seen = first || shape === this.renderedShape ? []
      : places(Array.from(root.querySelectorAll("section, .tab")).filter(el => el !== grabbed && !hidden.has(el.closest(".collapsed > .folder-rows"))));
    this.inSight = sight(this.wrap, seen);
    this.renderedShape = shape;
    const entering = [], leaving = [];
    // `still` is out of sight and changes at once. What is `folding` up gets its new rows when it opens.
    const renderLevel = (parent, list, depth, parentGroup, listId, still, folding) => {
      const byGroup = this.sections[depth] === "group";
      const field = list.groups ? (byGroup ? "group" : "path") : "klax_id";
      const items = list.groups || new Map(list.rows.map(row => [row.s.klax_id, row]));
      const previous = new Map(Array.from(parent.children, el => [el.dataset[field], el]));
      for(const el of Array.from(parent.children)){
        if(items.has(el.dataset[field]) || el.inert) continue;
        if(still) el.remove(); else leaving.push(el);
      }
      const pinned = this.pins.get(listId) || [];
      let at = parent.firstElementChild;
      for(const [key, item] of items){
        while(at && !items.has(at.dataset[field])) at = at.nextElementSibling;
        let node = previous.get(key);
        const fresh = !node, id = sectionId(parentGroup, key);
        if(fresh){
          if(folding) continue;
          node = list.groups ? createSection(key, byGroup, parentGroup, () => {
            if(!this.closed.delete(id)) this.closed.add(id);
            if(!this.closedBefore) this.onFolded();
            this.renderTabs(this.renderedActive);
          }) : this.createTab();
          this.names?.observe(node.querySelector(".sought"));
          this.addPin(node, listId);
          if(!still) entering.push(node);
        } else if(node.inert) flow([node], false);
        // Before it moves, so that the new look goes along.
        this.markPin(node, pinned.includes(key), list.groups ? (byGroup ? groupName : folderName)(key) : sessionName(item.s));
        if(node.contains(grabbed)) while(at !== node){ // reinserting the grabbed item would release its pointer
          const next = at.nextElementSibling;
          node.after(at);
          at = next;
        }
        if(node === at) at = at.nextElementSibling;
        else if(fresh) parent.insertBefore(node, at);
        else move(node, parent, at);
        if(!list.groups){
          this.updateTab(node, item.s, item.n, key === active, item.path);
          continue;
        }
        showCount(node.querySelector(".scopecount"), item.unread, () => this.inSight(node));
        node.querySelector("[aria-expanded]").disabled = !item.rows.length;
        const body = node.lastElementChild, unseen = still || fresh || hidden.has(body), closed = this.closed.has(id);
        renderLevel(body, item, depth + 1, key, id, unseen, !unseen && (folding || closed));
        fold(node, closed, still || fresh);
      }
    };
    renderLevel(root, list, 0, null, null, first);
    if(first) for(const el of root.children) el.animate({opacity: [0, 1]}, MOTION_MS);
    this.tint(root.querySelectorAll(".sought"), this.inSight);
    root.classList.toggle("vacant", this.known && !list.groups.size);
    flow(leaving, true, el => el.remove());
    flow(entering, false); // measured without those leaving
    slide(seen, this.inSight);
    this.grabbed?.hold();
    if(this.renderedActive !== active || !this.renderedScope || !sameScope(this.renderedScope, currentScope())) this.seeking = this.known;
    this.renderedActive = active;
    this.renderedScope = currentScope();
    if(!this.seeking) return;
    if(entering.length) setTimeout(() => this.showActive("smooth"), MOTION_MS);
    else this.showActive(first ? "auto" : "smooth");
  }

  // tint shows in the texts of the list what the search has found.
  tint(texts, inSight = sight(this.wrap)){ highlight(texts, finder(this.folders.search.querySelector("input").value), inSight); }

  // The row of the open session comes into view as soon as it is in the list.
  showActive(behavior){
    if(!this.folders) return;
    const copies = Array.from(this.strip.querySelectorAll(".tab.active")).filter(el => !el.closest(".collapsed, .leaving"));
    if(!copies.length) return;
    this.seeking = false;
    const panel = this.wrap.getBoundingClientRect();
    const visible = copies.some(el => {
      const r = el.getBoundingClientRect();
      return r.top >= panel.top + 8 && r.bottom <= panel.bottom; // the line above the list covers its first 7 px
    });
    if(!visible) copies[0].scrollIntoView({block:"nearest", behavior});
  }

  // The change applies to the stored pins: another window may have changed them since.
  changePins(list, change){
    this.pins = this.loadPins();
    this.pins.set(list, change(this.pins.get(list) || []));
    this.savePins(this.pins);
    this.renderTabs(this.renderedActive);
  }

  // A new pin goes below the others.
  togglePin(item, list){
    const key = itemKey(item), held = item.classList.contains("pinned"), focused = document.activeElement;
    this.changePins(list, pinned => pinned.filter(other => other !== key).concat(held ? [] : key));
    focused.focus({preventScroll:true}); // an element loses it when it moves
  }

  // A section has its pin in the heading.
  addPin(item, list){
    const handle = item.classList.contains("tab") ? item : item.firstElementChild;
    const pin = document.createElement("button");
    pin.className = "pin";
    pin.innerHTML = PIN_GLYPH;
    pin.onclick = () => this.togglePin(item, list);
    handle.append(pin);
    handle.addEventListener("pointerdown", e => {
      if(e.button === 0 && !e.target.closest(".plus, .pin") && item.classList.contains("pinned")) this.startPinDrag(e, item, list);
    });
  }

  // Scrolling waits for a touchmove handler, so only pinned items have it. WebKit ignores preventDefault
  // in one added after the touch has begun.
  markPin(item, held, name){
    const pin = item.querySelector(".pin"), action = held ? "Открепить" : "Закрепить", label = action + " «" + name + "»";
    if(pin.getAttribute("aria-label") === label) return;
    item.classList.toggle("pinned", held);
    pin.title = action;
    pin.setAttribute("aria-label", label);
    pin.closest(".tab, .folder-head").ontouchmove = held ? e => { if(this.grabbed?.item === item && e.cancelable) e.preventDefault(); } : null;
  }

  // A mouse picks a pinned item up by moving it, a section by its heading. A finger holds it first, so
  // that a swipe still scrolls. The pinned items are reordered under the grabbed one, and its neighbours
  // slide in the same way as on new activity.
  startPinDrag(e, item, list){
    const {pointerId, clientX:startX, clientY:startY} = e;
    const touch = e.pointerType === "touch";
    const handle = e.currentTarget, box = item.parentNode, {wrap, pins} = this;
    const siblings = () => Array.from(box.children).filter(el => el.classList.contains("pinned") && !el.inert);
    const keys = () => siblings().map(itemKey);
    // The last section of a pile has no padding below.
    const height = el => el.firstElementChild.matches(".folder-head") ? el.firstElementChild.offsetHeight + el.lastElementChild.offsetHeight : el.offsetHeight;
    const initial = keys(), saved = pins.get(list);
    if(initial.length < 2) return;
    let y = startY, grip = 0, at = 0, frame = 0, timer = 0;

    const hold = () => { item.style.translate = "0 " + (at - item.offsetTop) + "px"; };
    const gone = () => !item.isConnected || item.closest("[inert]"); // closed, or gone with its section
    const follow = () => {
      if(gone()) return finish(false);
      const all = siblings(), last = all.at(-1), next = all[all.indexOf(item) + 1];
      const lowest = last.offsetTop + last.offsetHeight - item.offsetHeight;
      at = Math.max(all[0].offsetTop,
        Math.min(lowest, y - grip - box.getBoundingClientRect().top + box.offsetTop));
      // The item takes a neighbour's place once its leading edge passes the neighbour's centre.
      const step = next ? next.offsetTop - item.offsetTop : 0;
      const others = all.filter(el => el !== item);
      const index = others.filter(el => at > el.offsetTop + height(el) / 2 - (el.offsetTop > item.offsetTop ? step : 0)).length;
      if(all[index] === item) return hold();
      others.splice(index, 0, item);
      pins.set(list, reorder(pins.get(list), others.map(itemKey)));
      this.renderTabs(this.renderedActive);
    };
    const scroll = () => {
      frame = requestAnimationFrame(scroll);
      if(gone()) return finish(false);
      const {top, bottom} = wrap.getBoundingClientRect(), speed = edgeSpeed(y, top, bottom);
      const all = siblings(), last = all.at(-1), offset = box.getBoundingClientRect().top - box.offsetTop;
      // The list follows no further than the pinned ones go, the 8 px around them included.
      const rest = 8 + (speed < 0 ? top - offset - all[0].offsetTop : offset + last.offsetTop + last.offsetHeight - bottom);
      if(rest > 0) wrap.scrollTop += Math.max(-rest, Math.min(rest, speed));
      follow(); // sessions may also come and go above
    };
    const lift = () => {
      if(this.grabbed || gone()) return stop();
      handle.setPointerCapture(pointerId);
      this.grabbed = {item, hold};
      document.body.classList.add("dragging-tab");
      item.classList.add("lifted");
      at = item.offsetTop;
      grip = y - box.getBoundingClientRect().top + box.offsetTop - at;
      frame = requestAnimationFrame(scroll);
    };
    const move = ev => {
      if(!touch && !ev.buttons) return finish(false); // released over a browser menu
      y = ev.clientY;
      if(this.grabbed?.item === item) return follow();
      const distance = Math.hypot(ev.clientX - startX, y - startY);
      if(touch){ if(distance > TOUCH_TAP_PX) stop(); }
      else if(distance >= 5) lift();
    };
    const leave = () => { if(this.grabbed?.item !== item) stop(); }; // not captured yet, its release outside goes unseen
    const stop = () => {
      clearTimeout(timer);
      cancelAnimationFrame(frame);
      handle.removeEventListener("pointermove", move);
      handle.removeEventListener("pointerleave", leave);
      handle.removeEventListener("pointerup", drop);
      handle.removeEventListener("pointercancel", cancel);
    };
    const finish = commit => {
      stop();
      if(this.grabbed?.item !== item) return;
      const now = keys(), stayed = now.filter(key => initial.includes(key));
      const moved = commit && initial.filter(key => now.includes(key)).some((key, i) => key !== stayed[i]); // others may come and go
      if(!moved){
        pins.set(list, saved);
        this.renderTabs(this.renderedActive);
      }
      this.grabbed = null;
      void item.offsetHeight; // settle from where it is held
      item.classList.remove("lifted");
      item.style.translate = "";
      setTimeout(() => { if(!this.grabbed) document.body.classList.remove("dragging-tab"); }, DRAG_SETTLE_MS);
      if(moved) this.changePins(list, pinned => reorder(pinned, now));
    };
    const drop = () => finish(true), cancel = () => finish(false);
    handle.addEventListener("pointermove", move);
    handle.addEventListener("pointerleave", leave);
    handle.addEventListener("pointerup", drop);
    handle.addEventListener("pointercancel", cancel);
    if(touch) timer = setTimeout(lift, HOLD_MS);
  }

  renderTabs(active = this.asked){
    this.asked = active;
    if(this.folders) return this.renderFolders(active);
    const strip = this.strip;
    if(!strip) return;
    if(this.dragging) return; // a reorder drag owns the strip DOM and draws what has come meanwhile at its end
    let totalUnread = 0, busyCount = 0;
    // Sum the displayed counts so the title follows the same delay as the tabs.
    const counts = this.sessions.map(s => this.deps.unread ? this.deps.unread(s.klax_id) : 0);
    const tabs = Array.from(strip.querySelectorAll(".tab[data-klax_id]")).filter(t => !t.inert);
    const existing = new Map(tabs.map(t => [t.dataset.klax_id, t]));
    const activeKey = String(active || "");
    const activeChanged = activeKey !== this.renderedActive;
    const scopeChanged = !this.renderedScope || !sameScope(this.renderedScope, currentScope());
    const anchor = !activeChanged && !scopeChanged && existing.get(activeKey);
    const viewportLeft = strip.getBoundingClientRect().left + strip.clientLeft;
    const viewportRight = viewportLeft + strip.clientWidth;
    const before = anchor && anchor.getBoundingClientRect();
    const hold = before && before.left >= viewportLeft - 1 && before.left + before.width <= viewportRight + 1;
    const shown = sight(strip);
    // What decides the places and widths of the tabs. A count keeps its place until it has faded out.
    const fading = badge => !badge.classList.contains("gone") && badge.getAnimations().some(a => a.id === "fading");
    const digits = this.sessions.map((s, i) => {
      const badge = !counts[i] && existing.get(s.klax_id)?.querySelector(".badge");
      return badge && (!badge.classList.contains("hidden") || fading(badge)) && shown(badge)
        ? badge.textContent.length : String(counts[i] || "").length;
    });
    const shape = JSON.stringify(this.sessions.map((s, i) => [s.klax_id, sessionName(s), digits[i]]));
    const seen = shape === this.renderedShape ? [] : places(tabs);
    this.inSight = sight(strip, seen);
    this.renderedShape = shape;
    const keep = new Set(this.sessions.map(s => s.klax_id));
    // A closed tab leaves the row at once. Its node stays, so its colours change on.
    for(const t of tabs) t.inert = !keep.has(t.dataset.klax_id);
    let at = strip.firstElementChild;
    for(const [index, s] of this.sessions.entries()){
      const unread = counts[index];
      totalUnread += unread;
      if(s.busy) busyCount++;
      const key = s.klax_id;
      const t = existing.get(key) || this.createTab();
      this.updateTab(t, s, unread, key === active);
      const badge = t.querySelector(".badge");
      badge.classList.toggle("gone", !digits[index]);
      if(!unread && digits[index] && !fading(badge)) // it only tells the time: a transition would not outlive a move in the strip
        badge.animate([], {duration: MOTION_MS, id: "fading"}).onfinish = () => this.renderTabs();
      while(at?.inert) at = at.nextElementSibling;
      if(at === t) at = at.nextElementSibling; else strip.insertBefore(t, at);
      if(!existing.has(key)) t.animate({opacity: [0, 1]}, MOTION_MS);
    }
    if(this.centerTarget !== null && !activeChanged && !scopeChanged){
      this.centerActiveTab(true);
    } else if(hold && keep.has(activeKey)){
      const after = anchor.getBoundingClientRect();
      const left = Math.max(viewportLeft, Math.min(before.left, viewportRight - after.width));
      const delta = after.left - left;
      if(Math.abs(delta) > .01) strip.scrollLeft += delta;
    }
    for(const {el, x, width} of seen){
      if(!el.inert) continue;
      if(x >= strip.clientWidth || x + width <= 0){ el.remove(); continue; }
      el.style.left = x + strip.scrollLeft + "px";
      el.animate({opacity: 0}, MOTION_MS).onfinish = () => el.remove();
    }
    slide(seen, this.inSight);
    this.renderedActive = activeKey;
    this.renderedScope = currentScope();
    requestAnimationFrame(() => {
      if(activeChanged || scopeChanged) this.centerActiveTab(true);
      this.updateTabOverflow();
    });
    updateTitle(totalUnread, busyCount);
  }

  updateTab(t, s, unread, active, path){
    const badge = t.querySelector(".badge"), dot = t.querySelector(".dot"), worked = t.classList.contains("busy") && !s.busy;
    const read = !unread && !!this.folders && this.filter === "unread", count = unread ? String(unread) : read ? "Прочитано" : "";
    const pulse = worked && this.inSight(t) && getComputedStyle(dot).opacity;
    const set = () => {
      t.classList.toggle("active", active);
      t.classList.toggle("busy", !!s.busy);
      t.classList.toggle("unread", unread > 0);
      badge.classList.toggle("hidden", !count);
      if(!count) return; // it keeps the number while it fades out
      badge.textContent = count;
      badge.classList.toggle("read", read);
    };
    t.dataset.klax_id = s.klax_id;
    // In the strip the tabs slide to their new widths. In the list the frame follows its parts.
    const widen = (el, change) => { if(this.folders && el.textContent) resize(el, "width", change); else change(); };
    if(count && !badge.classList.contains("hidden") && (count !== badge.textContent || s.busy !== t.classList.contains("busy")) && this.inSight(t))
      widen(badge, () => dissolve(badge, set));
    else set();
    if(pulse) dot.animate({opacity: [pulse, 1]}, MOTION_MS);
    const name = t.querySelector(".tname"), where = t.querySelector(".tpath"), text = sessionName(s);
    if(name.textContent !== text){
      if(name.textContent && this.inSight(t)) widen(name, () => retext(name, text)); else name.textContent = text;
    }
    where.classList.toggle("hidden", !path); // it keeps the directory while it fades out
    if(path){ where.title = path; retext(where.firstElementChild, path); }
    else { t.querySelector(".frame").style.marginRight = ""; tinted.delete(where.firstElementChild); }
  }

  updateTabOverflow(){
    const {strip, wrap} = this;
    if(!strip || !wrap) return;
    if(this.folders){ wrap.classList.toggle("overflow-top", wrap.scrollTop > 1); return; }
    const max = Math.max(0, strip.scrollWidth - strip.clientWidth);
    wrap.classList.toggle("overflow-left", strip.scrollLeft > 1);
    wrap.classList.toggle("overflow-right", strip.scrollLeft < max - 1);
  }

  centerActiveTab(smooth){
    if(this.dragging || this.folders) return;
    const strip = this.strip;
    const tab = strip && strip.querySelector(".tab.active");
    if(!tab) return;
    const target = tab.offsetLeft + (tab.offsetWidth - strip.clientWidth) / 2; // where a sliding tab will rest
    const max = Math.max(0, strip.scrollWidth - strip.clientWidth);
    const left = Math.max(0, Math.min(max, target));
    if(this.centerTarget === left) return;
    this.centerTarget = smooth ? left : null;
    strip.scrollTo({ left, behavior: smooth ? "smooth" : "auto" });
    if(Math.abs(strip.scrollLeft - left) < 1) this.centerTarget = null;
  }

  createTab(){
    const t = document.createElement("div");
    let pointerSelected = false, pointerSelectTimer = 0, touchPointer = 0, touchX = 0, touchY = 0;
    t.className = "tab";
    t.innerHTML = '<span class="frame"><span class="dot"></span><span class="tname sought" role="button" tabindex="0"></span><span class="badge hidden"></span></span><span class="tpath hidden"><span class="sought"></span></span>';
    t.querySelector(".tname").addEventListener("keydown", e => {
      if(e.key !== "Enter" && e.key !== " ") return;
      e.preventDefault();
      if(!this.folders && t.classList.contains("active")) openSettings(t.dataset.klax_id);
      else t.click();
    });
    t.addEventListener("click", e => {
      if(this.didDrag){ this.didDrag = false; return; } // this click is the tail of a drop — don't also select
      if(pointerSelected){ pointerSelected = false; clearTimeout(pointerSelectTimer); return; }
      if(e.target.closest(".pin") || this.folders && document.body.classList.contains("dragging-tab")) return;
      const klaxId = t.dataset.klax_id;
      if(klaxId && this.deps.select) this.deps.select(klaxId);
    });
    t.addEventListener("dblclick", e => {
      e.preventDefault();
      if(e.target.closest(".pin")) return;
      const klaxId = t.dataset.klax_id;
      if(klaxId && !settingsFor) openSettings(klaxId);
    }); // settings via double-click (no per-tab gear)
    t.addEventListener("pointerdown", e => {
      if(e.button !== 0 || e.target.closest(".pin")) return;
      // Safari may swallow the later click when dismissing the keyboard moves the strip. Remember the
      // touch here, but select only on pointerup with tap-sized movement so horizontal swipes remain
      // native tab-strip scrolling gestures.
      if(e.pointerType === "touch"){
        touchPointer = e.pointerId; touchX = e.clientX; touchY = e.clientY;
        return;
      }
      if(!this.folders) this.startDrag(e, t);
    });
    t.addEventListener("pointerup", e => {
      if(e.pointerType !== "touch" || e.pointerId !== touchPointer) return;
      touchPointer = 0;
      const previous = this.lastTap;
      this.lastTap = null;
      if(t.closest(".pulling") || this.grabbed || Math.hypot(e.clientX - touchX, e.clientY - touchY) > TOUCH_TAP_PX) return;
      const klaxId = t.dataset.klax_id;
      pointerSelected = true;
      clearTimeout(pointerSelectTimer);
      pointerSelectTimer = setTimeout(() => { pointerSelected = false; }, 1200);
      // Mobile WebKit can deliver two separate taps without a dblclick.
      if(!this.folders && previous?.id === klaxId && e.timeStamp - previous.time < 350){
        openSettings(klaxId);
        return;
      }
      if(!this.folders) this.lastTap = {id:klaxId, time:e.timeStamp};
      if(klaxId && this.deps.select) this.deps.select(klaxId);
    });
    t.addEventListener("pointercancel", e => {
      if(e.pointerId === touchPointer){ touchPointer = 0; this.lastTap = null; }
    });
    return t;
  }

  // startDrag runs an animated, live sortable reorder. Past a small threshold the grabbed tab LIFTS
  // (scales up + shadow) and glues to the cursor while the OTHER tabs slide apart in real time to open
  // its landing slot — so the final arrangement is always visible under the cursor, with no separate
  // marker. On release the lifted tab settles into that slot (FLIP), the order is POSTed to
  // /api/reorder, and the server broadcast reconciles the canonical order (one source of truth).
  // Below the threshold nothing happens and it stays a plain click (select) / dblclick (settings).
  startDrag(e, tab){
    if(isReadOnly()) return;
    const strip = this.strip;
    const present = () => Array.from(strip.querySelectorAll(".tab:not([inert])")); // without the closed ones
    if(!strip || present().length < 2) return; // nothing to reorder
    this.didDrag = false; // fresh gesture — clear any stale flag so it can't swallow this click
    const startY = e.clientY;
    let startX = e.clientX, active = false, gap = 0, foot = 0, halfW = 0, fromIdx = 0, origCenter = 0, startScroll = 0,
      minPointerDX = 0, maxPointerDX = 0, otherEls = [], otherCenters = [], otherOrigIdx = [], toK = 0,
      lastClientX = e.clientX, autoRAF = 0;

    const begin = () => {
      const held = tab.getBoundingClientRect().left;
      this.dropped?.(); // the tab before it has not settled yet
      const full = present();
      fromIdx = full.indexOf(tab);
      if(fromIdx < 0) return finish(false); // it has gone meanwhile
      active = true; this.dragging = true;
      try { tab.setPointerCapture(e.pointerId); } catch(_){}
      document.body.classList.add("dragging-tab");
      places(full); // a slide of the strip ends here
      const gcs = getComputedStyle(strip);
      gap = parseFloat(gcs.columnGap || gcs.gap) || 0;
      const rect = tab.getBoundingClientRect();
      const viewport = strip.getBoundingClientRect();
      startX += rect.left - held; // it stays under the pointer
      startScroll = strip.scrollLeft;
      // Keep the lifted tab fully inside the strip's clip box. Once the pointer reaches either edge,
      // only scrollLeft advances; the transform itself cannot extend scrollWidth and create a runaway
      // feedback loop (scroll → larger transformed overflow → more scroll forever).
      // The lifted tab is scale(1.05) around its centre, so its PAINTED bounds extend by 2.5% on
      // either side beyond `rect`. Its 4px blur shadow extends farther still. Reserve both expansions
      // inside the overflow clip box: at the edge the tab meets the soft fade, never a guillotined
      // shadow. One extra pixel covers rasterization at fractional device scales.
      const SHADOW_GUARD = 7;
      const inset = Math.ceil(rect.width * 0.025) + SHADOW_GUARD;
      minPointerDX = viewport.left + inset - rect.left;
      maxPointerDX = viewport.right - inset - rect.right;
      if(minPointerDX > maxPointerDX){ minPointerDX = maxPointerDX = 0; } // pathological: tab wider than viewport
      foot = rect.width + gap;                 // the footprint the dragged tab inserts/removes
      halfW = rect.width / 2;                    // its half-width — the 50%-overlap trigger distance
      origCenter = rect.left + rect.width / 2 + startScroll; // ORIGINAL center in scroll-content coordinates
      otherEls = []; otherCenters = []; otherOrigIdx = [];
      full.forEach((el, i) => {
        if(el === tab) return;
        const r = el.getBoundingClientRect();
        otherEls.push(el); otherCenters.push(r.left + r.width / 2 + startScroll); otherOrigIdx.push(i);
        el.style.transition = "transform " + DRAG_SETTLE_MS + "ms ease";
      });
      tab.classList.add("tabdrag"); // lift: z-index + shadow (scale comes from the inline transform)
      autoRAF = requestAnimationFrame(autoScroll);
    };

    // While dragging near an edge, move the viewport continuously. `layout` works in scroll-content
    // coordinates, so adding the scroll delta to pointer dx keeps the lifted tab glued to the cursor
    // and lets it cross tabs that were initially off-screen.
    const autoScroll = () => {
      if(!active) return;
      const r = strip.getBoundingClientRect(), speed = edgeSpeed(lastClientX, r.left, r.right);
      if(speed){
        const before = strip.scrollLeft;
        strip.scrollLeft += speed;
        if(strip.scrollLeft !== before) layout(dragDX(lastClientX));
      }
      autoRAF = requestAnimationFrame(autoScroll);
    };

    const dragDX = clientX => {
      const pointerDX = Math.max(minPointerDX, Math.min(maxPointerDX, clientX - startX));
      return pointerDX + strip.scrollLeft - startScroll;
    };

    // layout(dx) positions the lifted tab under the cursor and shifts the other tabs to open the slot it
    // hovers. The swap trigger is 50% OVERLAP, not "cursor past the neighbor's center": a neighbor slides
    // aside once the dragged tab's LEADING EDGE passes that neighbor's center — the same visual overlap
    // for every neighbor regardless of its width. The ±halfW bias shifts each neighbor's threshold to
    // its near half; thresholds stay monotone (the original slot is wider than the dragged tab), so this
    // is a stable pure function of dx — no oscillation. Only the dragged footprint moves, so each sibling
    // shifts by 0 or ±foot.
    const layout = dx => {
      const center = origCenter + dx;
      let k = 0;
      for(let j = 0; j < otherCenters.length; j++){
        const trigger = otherCenters[j] + (j < fromIdx ? halfW : -halfW);
        if(center > trigger) k++; else break;
      }
      toK = k;
      // Keep the exact (possibly fractional) scroll compensation. Rounding it while scrollLeft is
      // fractional creates a one-pixel oscillation at either terminal edge.
      tab.style.transform = "translateX(" + dx + "px) scale(1.05)";
      for(let j = 0; j < otherEls.length; j++){
        const finalIdx = j < k ? j : j + 1;      // where sibling j ends up once the tab lands at k
        const diff = finalIdx - otherOrigIdx[j];  // ∈ {-1,0,1} — it only ever crosses the dragged slot
        otherEls[j].style.transform = diff ? "translateX(" + (diff * foot) + "px)" : "";
      }
    };

    const onMove = ev => {
      if(!ev.buttons) return finish(false); // released over a browser menu
      lastClientX = ev.clientX;
      if(!active){
        if(Math.abs(ev.clientX - startX) < 5 && Math.abs(ev.clientY - startY) < 5) return;
        begin();
        if(!active) return;
      }
      layout(dragDX(ev.clientX));
      ev.preventDefault();
    };

    // finish(commit): pointerUP commits the reorder; pointerCANCEL (OS/scroll interruption, lost capture)
    // ABORTS it — restore the original layout, no DOM reorder, no POST. Only a real drop reorders.
    const finish = commit => {
      if(autoRAF){ cancelAnimationFrame(autoRAF); autoRAF = 0; }
      tab.removeEventListener("pointermove", onMove);
      tab.removeEventListener("pointerleave", onLeave);
      tab.removeEventListener("pointerup", onUp);
      tab.removeEventListener("pointercancel", onCancel);
      if(!active) return; // never crossed the threshold — leave it as a click
      this.didDrag = true;     // swallow the trailing click so the gesture doesn't also select the tab
      setTimeout(() => { this.didDrag = false; }); // there may be none
      if(!commit){
        // Cancelled: the DOM was never reordered during the drag (only transforms), so a plain cleanup
        // returns everything to its original place.
        otherEls.forEach(el => { el.style.transition = ""; el.style.transform = ""; });
        tab.classList.remove("tabdrag", "tabsettle");
        tab.style.transition = ""; tab.style.transform = "";
        document.body.classList.remove("dragging-tab");
        this.dragging = false;
        this.renderTabs();
        return;
      }
      // Final order = the other tabs with the dragged one inserted at its hovered slot (toK).
      const ordered = otherEls.slice(0, toK).concat(tab, otherEls.slice(toK));
      // FLIP settle: measure the lifted tab where it sits, commit the real DOM order + clear all
      // transforms (siblings already visually occupy their final slots, so clearing is jump-free),
      // then animate the tab from its lifted spot into the freshly-opened slot.
      const first = tab.getBoundingClientRect();
      otherEls.forEach(el => { el.style.transition = ""; el.style.transform = ""; });
      tab.style.transition = ""; tab.style.transform = "";
      ordered.forEach(el => strip.appendChild(el)); // reorder DOM to the final sequence
      const last = tab.getBoundingClientRect();
      tab.style.transform = "translateX(" + Math.round(first.left - last.left) + "px) scale(1.05)";
      requestAnimationFrame(() => {
        if(settled) return; // the frame has come too late
        tab.classList.add("tabsettle"); // transitions transform + shadow back to rest
        requestAnimationFrame(() => { if(!settled) tab.style.transform = ""; });
      });
      let settled = false;
      const done = this.dropped = () => {
        if(settled) return; // fires from transitionend OR the fallback timeout, whichever first
        settled = true;
        this.dropped = null;
        tab.classList.remove("tabdrag", "tabsettle");
        tab.style.transform = "";
        for(const a of tab.getAnimations()) a.cancel(); // else WebKit plays the settling on
        document.body.classList.remove("dragging-tab");
        this.dragging = false;
        this.renderTabs();
      };
      tab.addEventListener("transitionend", done, { once: true });
      setTimeout(done, DRAG_SETTLE_MS + 80); // fallback if transitionend doesn't fire (no visible change)
      // Only the dragged one moves, next to the one on its left. The strip may have changed under the drag, so the
      // others stand as they do by now.
      const known = new Map(this.sessions.map(s => [s.klax_id, s])), key = tab.dataset.klax_id;
      if(toK === fromIdx || !known.has(key)) return;
      const left = otherEls.slice(0, toK).map(el => el.dataset.klax_id).findLast(id => known.has(id));
      const order = [...known.keys()].filter(id => id !== key);
      order.splice(order.indexOf(left) + 1, 0, key);
      this.sessions = order.map(id => known.get(id));
      // On failure the server's (unchanged) order reconciles back via the next broadcast; tell the user
      // why their reorder didn't stick, matching rename/close/settings error handling elsewhere.
      api("/api/reorder", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ tabs: order }) })
        .then(r => { if(!r.ok) notice("Не удалось сохранить порядок вкладок"); })
        .catch(() => notice("Не удалось сохранить порядок вкладок"));
    };
    const onLeave = () => { if(!active) finish(false); }; // not captured yet, its release outside goes unseen
    const onUp = () => finish(true);
    const onCancel = () => finish(false);
    tab.addEventListener("pointermove", onMove);
    tab.addEventListener("pointerleave", onLeave);
    tab.addEventListener("pointerup", onUp);
    tab.addEventListener("pointercancel", onCancel);
  }
}

export function initSettings(d){
  deps = d;
  const sok = document.querySelector(".smodal-ok");
  if(sok) sok.addEventListener("click", onModalOk);
  document.querySelector(".end-session").addEventListener("click", closeSession);
}

function notice(t){ if(deps.notice) deps.notice(t); }

// fetchDraft loads the "new session" option-lists + default values from the server. `backend`
// (optional) previews a specific backend's model/effort lists while the dialog is open.
function fetchDraft(backend){
  return api("/api/settings" + (backend ? "?backend=" + encodeURIComponent(backend) : ""))
    .then(r => r.ok ? r.json() : Promise.reject(r));
}
// holdDraft keeps the draft from being changed or created until the server answers.
function holdDraft(on){
  document.getElementById("sbody").inert = document.querySelector(".smodal-ok").disabled = on;
}
// openDraft opens the deferred-creation dialog. No session exists yet — settingsFor stays "" and
// `draft` holds the pending field values; nothing is created until onModalOk/createFromDraft.
export function openDraft(cwd, group){
  if(isReadOnly()) return;
  settingsFor = ""; settingsAutofocused = false; groupAdding = false;
  const own = draft = {};
  draftView = null;
  holdDraft(true);
  syncSettingsBusy();
  document.querySelector(".end-session").classList.add("hidden");
  const tt = document.querySelector(".smodal-title"); if(tt) tt.textContent = "Новая сессия";
  const ok = document.querySelector(".smodal-ok"); if(ok) ok.textContent = "Создать";
  document.getElementById("sbody").innerHTML = '<div class="shint">Загрузка…</div>';
  openDialog(document.getElementById("smodal"), closeSettings, { returnFocus: deps.focus });
  fetchDraft("").then(d => {
    if(draft !== own) return; // dismissed while loading, maybe for another one
    // Keep the new session visible both in this window's scope and in the selected group.
    const seed = isRoot() || currentScope().kind !== "group" ? [] : [currentScope().name];
    if(group && !seed.includes(group)) seed.push(group);
    Object.assign(own, { name: "", backend: d.backend, model_requested: d.model_requested || "", think: d.think || "", tty: !!d.tty, cwd: cwd || d.cwd || "", groups: seed });
    holdDraft(false);
    renderDraft(d);
  }).catch(() => { if(draft === own) document.getElementById("sbody").innerHTML = '<div class="shint">Не удалось загрузить настройки</div>'; });
}
function thinkLevels(d){
  const model = (d.models || []).find(m => d.model_requested ? m.value === d.model_requested : m.default);
  return (model?.think_levels || []).map(value => ({ value, label: value }));
}
// renderDraft paints the draft dialog by overlaying the pending `draft` values onto the cached
// server option-lists (draftView), then reusing the shared renderSettings in draft mode.
function renderDraft(view){
  if(view) draftView = view;
  if(!draftView || !draft) return;
  const d = Object.assign({}, draftView, {
    klax_id: "", busy: false, backend_locked: false, cwd_locked: false,
    name: draft.name || "", backend: draft.backend, model_requested: draft.model_requested || "", think: draft.think || "",
    tty: !!draft.tty, cwd: draft.cwd || "", groups: draft.groups || [],
    model_used: "", backend_id: "", messages: 0, ctx_window: 0, ctx_used: 0,
  });
  renderSettings(d, true);
}
// draftApply records a single field change into the pending draft and re-renders. A backend switch
// needs that backend's model/effort lists: the draft takes it along with them and resets the
// now-invalid model/think choices (mirrors the server's backend-switch reset for a real session).
function draftApply(patch){
  if(!draft) return;
  if("backend" in patch){
    const own = draft;
    holdDraft(true);
    fetchDraft(patch.backend).then(d => {
      if(draft !== own) return;
      holdDraft(false);
      Object.assign(own, { backend: patch.backend, model_requested: "", think: "", tty: own.tty && patch.backend === "claude" });
      renderDraft(d);
    }).catch(() => {
      if(draft !== own) return;
      holdDraft(false);
      notice("Не удалось загрузить настройки движка");
    });
    return;
  }
  Object.assign(draft, patch);
  if("model_requested" in patch && !thinkLevels({ models: draftView?.models, model_requested: draft.model_requested }).some(e => e.value === draft.think)) draft.think = "";
  renderDraft();
}
// onModalOk is the shared OK button: confirm-and-create for a draft, plain close for a real session.
function onModalOk(){ if(draft) createFromDraft(); else closeSettings(); }
// createFromDraft POSTs the pending draft to /api/new (creation happens HERE, not on "+"), then
// switches to the freshly created session. model/think are sent explicitly so "По умолчанию" is
// honoured; name/cwd only when non-empty (empty keeps the server-seeded default).
async function createFromDraft(){
  if(!draft) return;
  const own = draft, trim = v => (v || "").trim();
  const body = { backend: own.backend, model_requested: own.model_requested || "", think: own.think || "", tty: !!own.tty };
  if(trim(own.name)) body.name = trim(own.name);
  if(trim(own.cwd)) body.cwd = trim(own.cwd);
  if((own.groups || []).length) body.groups = own.groups;
  // Keep the draft intact until the server accepts: on a rejected draft (e.g. an inaccessible working
  // directory) the server creates nothing and returns the reason, so we surface THAT and leave the
  // dialog open with the user's values to fix — instead of a generic error and a lost draft.
  // A dialog closed meanwhile leaves the new session to the list.
  holdDraft(true);
  const failed = text => { if(draft === own) holdDraft(false); notice(text); };
  let r;
  try {
    r = await api("/api/new", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
  } catch(e){ return failed("Не удалось создать сессию"); }
  if(!r.ok) return failed(await apiError(r, "Не удалось создать сессию"));
  const j = await r.json();
  if(draft !== own) return;
  closeSettings();
  if(j.klax_id && deps.onNew) await deps.onNew(j.klax_id);
}

function settingsSession(){
  return deps.allSessions().find(s => s.klax_id === settingsFor);
}

async function closeSession(){
  const klaxId = settingsFor;
  if(!klaxId || isReadOnly()) return;
  const session = settingsSession();
  const question = "Удалить сессию «" + (session?.name || ("#" + klaxId)) + "»?"
    + (session?.busy ? " Текущий ответ будет прерван." : "");
  if(!(await uiConfirm(question, "Удалить", true))) return;
  try {
    const r = await api("/api/close", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ klax_id: klaxId }) });
    if(!r.ok){ notice(await apiError(r, "Не удалось удалить сессию")); return; }
    if(settingsFor === klaxId) closeSettings();
    if(deps.afterClose) deps.afterClose(klaxId);
  } catch(e){ notice("Не удалось удалить сессию"); }
}

// --- settings modal ---
function fetchSettings(klaxId){ return api("/api/settings?klax_id=" + encodeURIComponent(klaxId)).then(r => r.ok ? r.json() : Promise.reject(r)); }

// Custom dropdown (no native <select>, which renders in the OS style and whose open state we cannot
// see): a styled button + an absolutely-positioned menu. "Open" is our own class, so a background
// refresh can honestly hold off while a menu is open instead of yanking it (see maybeRefreshSettings).
function selectHTML(id, list, cur, withDefault, disabled){
  const opts = (withDefault ? [{ value: "", label: "По умолчанию" }] : []).concat(list || []);
  if(withDefault && cur && !opts.some(o => o.value === cur)) opts.push({ value: cur, label: cur });
  const curOpt = opts.find(o => o.value === cur);
  const curLabel = curOpt ? curOpt.label : (cur || "—");
  const menu = opts.map(o => {
    const refresh = (id === "s-model" || id === "s-think") && o.value === "";
    return '<div class="sselect-opt'+(refresh ? " sselect-default" : "")+(o.value === cur ? " sel" : "")+'" data-value="'+esc(o.value)+'">'
      +'<span>'+esc(o.label)+'</span>'
      +(refresh ? '<button type="button" class="model-refresh" data-action="refresh" title="Обновить список" aria-label="Обновить список"'+(disabled ? " disabled" : "")+'><svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8M21 3v5h-5M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16M8 16H3v5"/></svg></button>' : "")+'</div>';
  }).join("");
  return '<div class="sselect'+(disabled ? " disabled" : "")+'" id="'+id+'" data-value="'+esc(cur)+'">'
    +'<button type="button" class="sselect-btn"'+(disabled ? " disabled" : "")+'><span class="sselect-cur">'+esc(curLabel)+'</span><span class="sselect-caret">▾</span></button>'
    +'<div class="sselect-menu hidden">'+menu+'</div></div>';
}
function wireSelect(id, onPick){
  const root = document.getElementById(id);
  if(!root || root.classList.contains("disabled")) return;
  const btn = root.querySelector(".sselect-btn"), menu = root.querySelector(".sselect-menu");
  btn.addEventListener("click", e => {
    e.stopPropagation();
    const willOpen = menu.classList.contains("hidden");
    const previous = document.querySelector("#smodal .sselect.open");
    if(previous && previous !== root) setMenuOpen(previous, false);
    setMenuOpen(root, willOpen);
  });
  menu.addEventListener("click", e => e.stopPropagation()); // a click on the menu chrome (padding/scrollbar) must not close it
  menu.querySelectorAll(".sselect-opt[data-value]").forEach(opt => opt.addEventListener("click", e => {
    e.stopPropagation();
    if(e.target.closest("button")) return;
    setMenuOpen(root, false);
    const v = opt.dataset.value;
    if(v !== root.dataset.value) onPick(v);
  }));
}

const catalogSelects = [["s-model", "model_requested", "models"], ["s-think", "think", "think_levels"]];

function wireModelSelect(d, isDraft, apply){
  modelMenu = { root: document.getElementById("s-model"), d, isDraft, apply };
  for(const [id, field] of catalogSelects){
    const root = document.getElementById(id);
    if(!root) continue;
    wireSelect(id, v => apply({ [field]: v }));
    const action = root.querySelector('[data-action="refresh"]');
    setModelRefreshState(root, d.backend);
    action.onclick = e => {
      e.stopPropagation();
      if(!action.disabled) return refreshModels(d.backend);
    };
  }
}

function setModelRefreshState(root, backend){
  const action = root.querySelector('[data-action="refresh"]');
  const updating = refreshingModels.has(backend);
  action.disabled = updating || root.classList.contains("disabled");
  action.title = updating ? "Обновление…" : "Обновить список";
  action.setAttribute("aria-label", action.title);
  action.setAttribute("aria-busy", String(updating));
}

async function refreshModels(backend){
  if(refreshingModels.has(backend)) return;
  refreshingModels.add(backend);
  for(const [id] of catalogSelects){
    const root = document.getElementById(id);
    if(root) setModelRefreshState(root, backend);
  }
  let models;
  try {
    const r = await api("/api/models/refresh", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ backend }) });
    if(!r.ok) throw new Error(await apiError(r, "Не удалось обновить список моделей"));
    models = (await r.json()).models;
  } catch(e){ notice(e.message || "Не удалось обновить список моделей"); }
  finally {
    refreshingModels.delete(backend);
    const view = modelMenu;
    if(view && view.d.backend === backend && view.root.isConnected){
      if(models){
        view.d.models = models;
        view.d.think_levels = thinkLevels(view.d);
        if(view.isDraft && draftView) draftView.models = models;
      }
      const open = new Set();
      dissolve(document.getElementById("sbody"));
      for(const [id, field, list] of catalogSelects){
        const root = document.getElementById(id);
        if(!root) continue;
        if(root.classList.contains("open")) open.add(id);
        root.outerHTML = selectHTML(id, view.d[list], view.d[field], true, !!(view.d.busy || isReadOnly()));
      }
      wireModelSelect(view.d, view.isDraft, view.apply);
      for(const id of open){
        const root = document.getElementById(id);
        setMenuOpen(root, true);
      }
    }
  }
}

function syncSettingsBusy(){
  document.getElementById("sbusy").setAttribute("aria-hidden", String(!settingsSession()?.busy));
}

function openSettings(klaxId){
  settingsFor = klaxId; settingsAutofocused = false; groupAdding = false;
  draft = null; draftView = null; holdDraft(false); // opening a real session's settings supersedes any stale draft state
  const tt = document.querySelector(".smodal-title"); if(tt) tt.textContent = "Настройки сессии";
  syncSettingsBusy();
  document.querySelector(".end-session").classList.toggle("hidden", isReadOnly());
  const ok = document.querySelector(".smodal-ok"); if(ok) ok.textContent = "OK";
  document.getElementById("sbody").innerHTML = '<div class="shint">Загрузка…</div>';
  openDialog(document.getElementById("smodal"), closeSettings, { returnFocus: deps.focus });
  fetchSettings(klaxId).then(d => { if(settingsFor === klaxId) renderSettings(d); })
    .catch(() => { if(settingsFor === klaxId) document.getElementById("sbody").innerHTML = '<div class="shint">Не удалось загрузить настройки</div>'; });
}
function closeSettings(){
  settingsFor = ""; settingsAutofocused = false; groupAdding = false;
  modelMenu = null;
  draft = null; draftView = null; holdDraft(false); // discard any pending "new session" draft — closing creates nothing
  closeDialog(document.getElementById("smodal"));
}

function renderSettings(d, isDraft){
  d.think_levels = thinkLevels(d);
  if(isDraft){ if(!draft) return; } else if(settingsFor !== d.klax_id) return;
  // In draft mode every control edits the pending `draft` object (nothing exists to PATCH yet);
  // for a real session each change applies immediately via patchSettings.
  const apply = isDraft ? draftApply : patch => patchSettings(d.klax_id, patch);
  const lock = d.busy || isReadOnly();
  let h = '<div class="srow"><label>Имя</label><div class="sctl"><input class="sname" type="text" maxlength="80" value="'+esc(d.name)+'"></div></div>';
  h += '<div class="srow"><label>Движок</label><div class="sctl">'+selectHTML("s-backend", d.backends, d.backend, false, !!(d.backend_locked || lock))+'</div></div>';
  h += '<div class="srow"><label>Модель</label><div class="sctl">'+selectHTML("s-model", d.models, d.model_requested, true, !!lock)+'</div></div>';
  h += '<div class="srow"><label>Мышление</label><div class="sctl">'+selectHTML("s-think", d.think_levels, d.think, true, !!lock)+'</div></div>';
  // Groups are picked, not typed as prose: each one is a chip you can drop with ✕, and "+" offers
  // the groups this session is not in yet plus an explicit "new group" entry.
  // Suggestions come from the ONE client-side derivation the scope menu also uses (deps.allSessions
   // is the unfiltered list), so the settings dialog and the menu can never show a different set or a
   // different order.
  const curGroups = d.groups || [];
  const freeGroups = knownGroups(deps.allSessions ? deps.allSessions() : []).filter(g => curGroups.indexOf(g) === -1);
  h += '<div class="sfield"><label>Группы</label><div class="sgroups">'
    + curGroups.map(g => '<span class="sgroup">'+esc(g)+'<button type="button" class="sgroupx cross" data-group="'+esc(g)+'" title="Убрать" aria-label="Убрать группу '+esc(g)+'"></button></span>').join("")
    + (groupAdding
        ? '<input class="sgroupnew" type="text" maxlength="32" placeholder="…">'
        : '<div class="sselect sgroupadd" id="s-groupadd"><button type="button" class="sselect-btn plus" title="Добавить группу" aria-label="Добавить группу"></button>'
          + '<div class="sselect-menu hidden">'
          + freeGroups.map(g => '<div class="sselect-opt" data-value="'+esc(g)+'">'+esc(g)+'</div>').join("")
          + '<div class="sselect-opt sgroupnewopt" data-value="">…</div></div></div>')
    + '</div></div>';
  h += '<div class="sfield"><label>Рабочий каталог</label><input class="scwd" type="text"'+((d.cwd_locked||lock)?" disabled":"")+' value="'+esc(tildePath(d.cwd||""))+'"></div>';
  // Read-only facts — the model the backend actually answered with (may differ from the selected
  // default) and the backend session id. Only for a real session that has already answered (the
  // context gauge lives in the chat).
  if(!isDraft && (d.model_used || d.backend_id)){
    h += '<div class="ssep"></div>';
    if(d.model_used) h += '<div class="sfact"><span class="sfact-k">Модель</span><span class="sfact-v">'+esc(d.model_used)+'</span></div>';
    if(d.backend_id) h += '<div class="sfact"><span class="sfact-k">UUID</span><code class="suuid" title="Скопировать">'+esc(d.backend_id)+'</code></div>';
  }
  const b = document.getElementById("sbody");
  dissolve(b, () => resize(b, "height", () => { b.innerHTML = h; }));
  if(isReadOnly()){
    b.querySelectorAll("input, button").forEach(el => { el.disabled = true; });
    b.querySelectorAll(".sselect").forEach(el => el.classList.add("disabled"));
  }

  const nameInput = b.querySelector(".sname");
  const applyName = () => {
    const v = nameInput.value.trim();
    if(isDraft){ if(draft) draft.name = v; return; } // draft: hold locally, applied on create
    if(v && v !== d.name) patchSettings(d.klax_id, { name: v });
  };
  nameInput.addEventListener("keydown", e => {
    if(e.key !== "Enter") return;
    e.preventDefault();
    nameInput.blur(); // commits the name (applyName)
    if(isDraft) createFromDraft(); else closeSettings(); // Enter = confirm/create the draft
  });
  nameInput.addEventListener("blur", applyName);
  // Grab the name field on every open (create AND double-click) so it can be edited and
  // committed with Enter straight away; the guard fires it once per open, not on each refresh.
  if((isDraft || settingsFor === d.klax_id) && !settingsAutofocused){
    settingsAutofocused = true;
    nameInput.focus();
    nameInput.select();
  }
  wireSelect("s-backend", v => apply({ backend: v }));
  wireModelSelect(d, isDraft, apply);
  const cwd = b.querySelector(".scwd");
  if(cwd){
    const applyCwd = () => {
      const v = cwd.value.trim();
      if(isDraft){ if(draft) draft.cwd = v; return; }
      if(v && v !== tildePath(d.cwd)) patchSettings(d.klax_id, { cwd: v });
    };
    cwd.addEventListener("keydown", e => { if(e.key === "Enter"){ e.preventDefault(); cwd.blur(); } });
    cwd.addEventListener("blur", applyCwd);
  }
  // A group is a label, not a run parameter: applying it is free at any time, busy or not. A draft
  // holds the list locally (nothing exists to PATCH yet) and re-paints itself.
  const applyGroups = list => {
    groupAdding = false;
    if(isDraft){ draftApply({ groups: list }); return; }
    if(list.join("\u0000") !== (d.groups||[]).join("\u0000")) patchSettings(d.klax_id, { groups: list });
    else renderSettings(d, isDraft);
  };
  b.querySelectorAll(".sgroupx").forEach(x => x.addEventListener("click", () => {
    applyGroups(curGroups.filter(g => g !== x.dataset.group));
  }));
  wireSelect("s-groupadd", v => {
    if(!v){ groupAdding = true; renderSettings(d, isDraft); return; }
    applyGroups(curGroups.concat(v));
  });
  const groupNew = b.querySelector(".sgroupnew");
  if(groupNew){
    groupNew.focus();
    const commit = () => {
      const v = groupNew.value.trim();
      if(!v){ groupAdding = false; renderSettings(d, isDraft); return; }
      applyGroups(curGroups.indexOf(v) === -1 ? curGroups.concat(v) : curGroups);
    };
    groupNew.addEventListener("keydown", e => {
      if(e.key === "Enter"){ e.preventDefault(); commit(); return; }
      // Escape cancels only the input — the dialog's own Escape must not fire behind it.
      if(e.key === "Escape"){ e.preventDefault(); e.stopPropagation(); groupAdding = false; renderSettings(d, isDraft); }
    });
    groupNew.addEventListener("blur", commit);
  }
  const uuid = b.querySelector(".suuid");
  if(uuid) uuid.addEventListener("click", () => copyText(uuid.textContent || "", () => flashCopied(uuid)));
}

function patchSettings(klaxId, patch){
  if(isReadOnly()) return;
  patch.klax_id = klaxId;
  api("/api/settings", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(patch) })
    .then(r => { if(r.ok) return r.json(); apiError(r, "Не удалось применить").then(notice); return fetchSettings(klaxId); })
    .then(d => { if(d && settingsFor === klaxId) renderSettings(d); })
    .catch(() => notice("Не удалось применить"));
}

// maybeRefreshSettings re-syncs an open dialog when sessions change (busy lock/unlock, ctx update).
// It must NOT clobber a text field mid-edit — those hold unsaved keystrokes that a re-render would
// drop — so it skips while one has focus, or a dropdown is open, both before the request and at its
// answer. Selects apply immediately on change (nothing unsaved), so a busy/context
// refresh may proceed even while one is focused; we just restore focus to that same control afterward
// so it isn't yanked out. Otherwise the dialog would stay stale for as long as a select kept focus.
export function maybeRefreshSettings(){
  if(!settingsFor) return;
  syncSettingsBusy();
  const body = document.getElementById("sbody");
  const focused = () => { const el = document.activeElement; return body.contains(el) ? el : null; };
  const held = () => {
    const el = focused();
    return body.querySelector(".sselect.open") || el?.tagName === "INPUT" && el.type === "text";
  };
  if(held()) return;
  fetchSettings(settingsFor).then(d => {
    if(settingsFor !== d.klax_id || held()) return;
    const id = focused()?.id;
    renderSettings(d);
    const el = id && document.getElementById(id);
    if(el && !el.disabled) el.focus();
  }).catch(()=>{});
}
