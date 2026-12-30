// scope.js — the view scope: which subset of sessions this browser window shows.
//
// The scope lives in the URL fragment, so a scope is just a bookmarkable address and a second window
// is a plain browser tab — no new UI, no server routing. One namespace holds three things, told
// apart by shape (this parse rule is the whole contract):
//
//   #/lOGezVsS         a session in the root scope
//   #work              a user group
//   #is:unread         a computed view
//   #work/lOGezVsS     scope + the tab active inside it
//
// Everything scope-shaped is derived HERE and nowhere else: membership, the per-scope "last viewed
// tab" key, the hash writer, the window title prefix and the chip. Groups themselves are never stored
// by this module — they ride on the sessions.

import { esc } from "./markdown.js";
import { resize, dissolve, retext } from "./motion.js";

export const ROOT = { kind: "root", name: "" };

let scope = ROOT;

export function currentScope(){ return scope; }
export function isRoot(){ return scope.kind === "root"; }
export function sameScope(a, b){ return a.kind === b.kind && a.name === b.name; }

// A group name is percent-encoded, except the colon that marks a computed view: it is legal in a
// fragment and `#is:unread` must stay readable.
function encodeScope(name){ return encodeURIComponent(name).replace(/%3A/gi, ":"); }

// parseHash reads the address bar: `#<group>`, `#<group>/<klax_id>`, `#/<klax_id>` (all sessions),
// `#is:<view>[/<klax_id>]`. A bare `#<x>` is always a group. It never touches state, so callers can
// compare before/after.
export function parseHash(){
  const raw = (location.hash || "").replace(/^#/, "");
  const parts = raw.split("/");
  let first = "", second = "";
  try { first = decodeURIComponent(parts[0] || ""); } catch(e){ first = parts[0] || ""; }
  try { second = parts.length > 1 ? decodeURIComponent(parts[1]) : ""; } catch(e){ second = parts[1] || ""; }
  if(!first) return { scope: ROOT, klax_id: second };
  return { scope: { kind: first.startsWith("is:") ? "builtin" : "group", name: first }, klax_id: second };
}

export function setScope(s){ scope = s && s.kind ? s : ROOT; }

// inScope is the ONE membership test. Computed "is:*" views are deliberately empty for now: the URL
// parses and the empty state explains itself, rather than silently behaving like an unknown group.
export function inScope(sess){
  if(!sess) return false;
  if(scope.kind === "root") return true;
  if(scope.kind === "builtin") return false;
  return (sess.groups || []).indexOf(scope.name) !== -1;
}
export function filterScope(list){ return (list || []).filter(inScope); }

// Each scope remembers its own last-viewed tab, so a root window and a group window opened side by
// side do not fight over one key.
export function storageKey(){ return scope.kind === "root" ? "klax_active" : "klax_active:" + scope.kind + ":" + scope.name; }

// hashFor builds this scope's address for `klaxId`; all sessions is the empty scope: `#/<klax_id>`.
export function hashFor(klaxId){
  const tab = klaxId ? "/" + klaxId : "";
  if(scope.kind === "root") return tab;
  return encodeScope(scope.name) + tab;
}

// writeHash keeps the address bar in step with the viewed tab WITHOUT pushing history: switching
// tabs is not navigation, and a push would make Back walk every tab you ever looked at. Scope
// changes are real navigation and go through ordinary links, which do push.
export function writeHash(klaxId){
  const want = "#" + hashFor(klaxId);
  if(location.hash === want || (!location.hash && want === "#")) return;
  try { history.replaceState(null, "", location.pathname + location.search + want); }
  catch(e){ location.hash = hashFor(klaxId); }
}

// titlePrefix is the scope segment of the window title: "(3*) work — klax". The counter comes first
// because browsers truncate the tail, and `klax` is the droppable part.
export function titlePrefix(){ return scope.kind === "root" ? "" : scope.name + " — "; }

// knownGroups is the chat's group set, derived from the sessions — there is no registry, so a group
// exists exactly as long as a session carries it.
export function knownGroups(list){
  const seen = new Set();
  for(const s of list || []) for(const g of s.groups || []) seen.add(g);
  // This is the ONLY place the group set is derived — both the scope menu and the settings dialog's
  // suggestions read it, so they cannot show a different set or a different order.
  // Case-insensitive, with a case-sensitive tiebreaker so names differing only by case keep a
  // stable order.
  return Array.from(seen).sort((a, b) =>
    a.localeCompare(b, undefined, { sensitivity: "base" }) || (a < b ? -1 : a > b ? 1 : 0));
}

// SCOPE_GLYPH is our own ≡, drawn so it behaves like a LOWERCASE LETTER of the text beside it: its
// bottom edge lines up with "ш" and its top edge with "п". A font glyph could not do this — ≡ is
// drawn on the math axis, which every font places differently — and one drawn constant serves the
// chip, the menu bullets and the group headings, so they cannot drift apart.
export const SCOPE_GLYPH = '<i class="scopeicon" aria-hidden="true"><i></i><i></i><i></i></i>';

// showCount puts the number `n` into a count or hides it. On its way out it keeps the last number.
export function showCount(el, n, inSight = () => true){
  const text = String(n);
  if(n && el.textContent !== text){
    if(inSight()) resize(el, "width", () => retext(el, text));
    else el.textContent = text;
  }
  el.classList.toggle("hidden", !n);
}

export function initGroups(host){
  host.innerHTML = '<button type="button" class="scopebtn" title="Группы" aria-expanded="false"></button><div class="scopemenu hidden"></div>';
  const [btn, menu] = host.children;
  const isOpen = () => !menu.classList.contains("hidden");
  const setOpen = open => { menu.classList.toggle("hidden", !open); btn.setAttribute("aria-expanded", String(open)); };
  let shownName = null, shownItems = "";
  btn.addEventListener("click", e => { e.stopPropagation(); setOpen(!isOpen()); });
  // The entries are real links, so ctrl/middle-click opens a group in a NEW BROWSER TAB natively —
  // which is the entire point of addressing a scope by URL.
  menu.addEventListener("click", closeChipMenu);
  document.addEventListener("click", e => { if(!host.contains(e.target)) closeChipMenu(); });
  document.addEventListener("keydown", e => {
    if(e.key !== "Escape" || !isOpen()) return;
    e.preventDefault();
    if(menu.contains(document.activeElement)) btn.focus({preventScroll:true});
    closeChipMenu();
  });

  // renderChip paints the scope chip: indicator and group switcher in ONE element, shaped like a tab so
  // it adds no new visual vocabulary. A window on the whole list has none until the first group is made.
  // renderChip takes the session list plus the client's per-session unread count, and derives BOTH
  // numbers it shows from that one input: the chip's "unread outside this group" and each menu entry's
  // own unread. Nothing counts unread twice, in two ways, in two places.
  function renderChip(list, unreadOf){
    const of = typeof unreadOf === "function" ? unreadOf : () => 0;
    const groups = knownGroups(list);
    if(isRoot() && !groups.length){
      host.classList.add("hidden");
      closeChipMenu();
      return;
    }
    host.classList.remove("hidden");
    let outside = 0, total = 0;
    const perGroup = new Map();
    for(const s of list || []){
      const n = of(s.klax_id);
      total += n;
      if(!isRoot() && !inScope(s)) outside += n;
      for(const g of s.groups || []) perGroup.set(g, (perGroup.get(g) || 0) + n);
    }
    // Root is the most crowded scope, so its chip costs the least it can: no label at all, just the
    // glyph, sized like the bar's other glyphs. The name only appears where the strip is shorter.
    // ≡ names the root the same way in both places — as the chip's opener and as the menu's first
    // entry — so "the whole list" has one symbol rather than two competing ones.
    // Every menu row is bulleted with the same ≡: "the whole list" for root, "the list filtered by X"
    // for a group. Root's label is `*` — the name group validation already reserves for it, so the
    // name that exists in the code is the name the user sees, and no row is left without one.
    const items = [{ href: "#", label: "*", on: isRoot(), n: total }]
      .concat(groups.map(g => ({ href: "#" + encodeScope(g), label: g, on: scope.kind === "group" && scope.name === g, n: perGroup.get(g) || 0 })));
    if(scope.name === shownName) showCount(btn.querySelector(".scopecount"), outside);
    else dissolve(btn, () => resize(btn, "width", () => {
      shownName = scope.name;
      btn.innerHTML = '<span class="scopeglyph">' + SCOPE_GLYPH + "</span>"
        + (isRoot() ? "" : '<span class="scopename">' + esc(scope.name) + "</span>")
        + '<span class="scopecount' + (outside ? "" : " hidden") + '">' + (outside || "") + "</span>";
    }));
    const entries = items.map(i => '<a class="scopeopt' + (i.on ? " sel" : "") + '" href="' + esc(i.href) + '">'
      + '<span class="scopebullet">' + SCOPE_GLYPH + "</span>"
      + (i.label ? '<span class="scopeoptname">' + esc(i.label) + "</span>" : "")
      + (i.n ? '<span class="scopecount">' + i.n + "</span>" : "") + "</a>").join("");
    if(entries !== shownItems) menu.innerHTML = shownItems = entries;
  }

  function closeChipMenu(){ setOpen(false); }
  return { renderChip, closeChipMenu };
}
