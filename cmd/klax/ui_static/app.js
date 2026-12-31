// The page: it puts the session data, the strip and the chat together and mounts them for the chosen interface.
import { changesLoop, cursorEpoch, wakeChanges } from "./events.js";
import { setHome } from "./base.js";
import { initAuth, isReadOnly } from "./auth.js";
import { initShortScroll } from "./scroll.js";
import { dropDraft, recoverOutbox, outboxList } from "./compose.js";
import { Sessions } from "./sessions.js";
import { Chat } from "./chat.js";
import { TabStrip } from "./tabs.js";
import { initSettings, openDraft, maybeRefreshSettings } from "./settings.js";
import { injectEmojiFont } from "./emoji.js";
import { showNotice } from "./notices.js";
import { initSystem, systemRestartNotice } from "./system.js";
import { initDialogs } from "./modal.js";
import { parseHash, setScope, currentScope, sameScope, inScope, filterScope, storageKey, writeHash, initGroups } from "./scope.js";
import { neighborIn } from "./selection.js";
import { crossfade, dissolve } from "./motion.js";
import { initDebug } from "./debug.js";
import { classic, dragEdge, mountLayout, viewPreference } from "./layout.js";

const SERVER_EPOCH_KEY = "klax_server_epoch";
let serverEpoch = null;
try { serverEpoch = sessionStorage.getItem(SERVER_EPOCH_KEY); } catch(_){}
let pendingSelect = "", pendingOutboxRecovery = null;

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

// Tabs, groups, folders and the page title share the same displayed count.
function badgeCount(klaxId){ return klaxId === chat.active && chat.badgeTimer ? 0 : sessions.count(klaxId); }

// onSessionsList is the SINGLE reconcile path for both the snapshot and the live `sessions` event:
// it redraws the strip and, if the active session left this window (closed anywhere, or dropped out
// of the current group), picks a replacement so the tab is never stuck on a session it cannot show.
// It NEVER awaits: `selectSession` assigns the active session synchronously and only awaits the
// transcript fetch, which nothing here depends on. That keeps the whole reconcile one uninterrupted
// transaction: `adopt` raises the shared read watermark, and an invocation interrupted after it would
// leave that advance never animated.
async function onSessionsList(list){
  const oldList = sessions.list;
  // Restore any submitted-but-unconfirmed messages (durable outbox) BEFORE the first tab is selected,
  // so the active tab's recovered text loads straight into the composer via selectSession→loadDraft.
  // Runs once, as soon as we know the session list.
  if(!isReadOnly() && pendingOutboxRecovery !== null && list.length){
    recoverOutbox({ isLive: c => list.some(s => s.klax_id === c), notice: showNotice }, pendingOutboxRecovery);
    pendingOutboxRecovery = null;
  }
  const viewed = chat.active, moved = sessions.adopt(list);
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
  if(moved.has(chat.active)){
    if(chat.active === viewed) chat.commitLive(viewed); else chat.scheduleLiveRerender(chat.active);
  }
  setEmptyScope(!visible.length);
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

// onSnapshot tells of a restarted server and takes what it says of itself.
function onSnapshot({at, system}){
  const epoch = cursorEpoch(at);
  if(serverEpoch !== null && epoch !== serverEpoch && system.uptime_sec < 300) showNotice(systemRestartNotice(system.startup, system.version));
  serverEpoch = epoch;
  try { sessionStorage.setItem(SERVER_EPOCH_KEY, epoch); } catch(_){}
  setHome(system.home);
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

// refreshStrip repaints BOTH surfaces that display unread counts — the tab badges and the scope
// chip (its outside-this-group counter and the menu's per-group numbers) — from the same
// client-side count, in one call. Repainting only the strip made the two disagree until the next
// server broadcast: badges dropped the moment you read, the chip kept the stale number.
function refreshStrip(){ chat.editor.updateComposerAccess(isReadOnly()); strip.renderTabs(chat.active); renderChip(sessions.list, badgeCount); }

// A new session is selected once the strip carries it.
async function onNewSession(klaxId){
  closeDrawer();
  if(sessions.find(klaxId)) await chat.selectSession(klaxId);
  else pendingSelect = klaxId;
}
// The neighbour rule itself lives in selection.js so it can be tested without the UI; here it is
// only ever applied to the CURRENT scope's order.
function neighborKlaxId(closed){ return neighborIn(filterScope(sessions.list), closed); }
async function afterClose(klaxId){
  // Closing the ACTIVE tab focuses its neighbor (left, else right) — not a jump to the first tab.
  // Closing a background tab never moves focus. Compute the neighbor while `closed` is still in the
  // strip order, and select it before the strip update so onSessionsList keeps it.
  const wasActive = klaxId === chat.active;
  const next = wasActive ? neighborKlaxId(klaxId) : "";
  sessions.forget(klaxId); dropDraft(klaxId, true);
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
  const bar = new ResizeObserver(([{target}]) => {
    modules.chat.parentElement.style.setProperty("--bar-width", target.offsetWidth + "px");
    chat.follow();
  });
  function setView(preset){
    if(current === preset) return;
    closeChipMenu();
    bar.disconnect();
    mountLayout(app, document.getElementById("modules"), preset, modules);
    current = preset;
    strip.sections = preset.sections;
    strip.pins = preference.pins(preset);
    strip.closed = preference.closed(preset);
    strip.setFolders(preset.sections ? modules : null);
    if(preset.sections){
      bar.observe(modules.title.parentElement);
      const panel = modules.sessions.parentElement, width = preference.width();
      if(width) panel.style.setProperty("--panel-width", width + "px");
      dragEdge(modules.edge, () => chat.noteRest(), preference.saveWidth);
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
    renderChip(sessions.list, badgeCount);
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
                 focus: () => chat.focusComposer(), allSessions: () => sessions.list });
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
      const holds = klaxId => { const s = sessions.find(klaxId); return !!s && inScope(s); };
      const explicit = holds(p.klax_id), keep = !explicit && holds(chat.active);
      if(!keep) chat.leaveActive();
      await onSessionsList(sessions.list);
      if(keep) writeHash(chat.active);
      return;
    }
    // Same scope, no tab named: the menu's root link is a bare `#`, so landing here from root means
    // the address stopped identifying the viewed tab. Put it back rather than leave a URL that no
    // longer points at what is on screen.
    if(!p.klax_id){ writeHash(chat.active); return; }
    const s = sessions.find(p.klax_id);
    if(p.klax_id !== chat.active && s && inScope(s)) chat.selectSession(p.klax_id);
  });
  window.addEventListener("online", wakeChanges);
  document.addEventListener("visibilitychange", () => {
    if(document.visibilityState === "hidden"){
      chat.pauseRead();
      chat.resetReadScroll();
      sessions.flushReads();
    } else {
      wakeChanges();
      if(chat.active){
        if(sessions.unread(chat.active) > 0){
          chat.stick = false;
          chat.jumpToUnread(chat.active);
        }
        chat.rerenderStructural(chat.active);
        chat.resumeRead();
      }
    }
  });
  sessions.resync().catch(() => {}).finally(() => changesLoop(sessions)); // snapshot, then the live channel (POST /api/changes)
}

const modules = mountLayout(document.getElementById("app"), document.getElementById("modules"), classic);
const sessions = new Sessions({ onSnapshot, onList: onSessionsList, onCounts: refreshStrip, onNotice: onNoticeEvent, onHealth: ok => setDegraded(!ok) });
const chat = sessions.chat = new Chat(modules.chat, sessions, {
  onCounts: refreshStrip,
  onSelect(klaxId){
    writeHash(klaxId);
    try { localStorage.setItem(storageKey(), klaxId); } catch(e){}
    refreshStrip();
  },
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
  select(c){
    if(c !== chat.active || c !== chat.shownSession){
      closeDrawer();
      chat.selectLater(c);
      return;
    }
    chat.focusComposer();
    const read = chat.prepareReadToEnd();
    return () => { closeDrawer(); read(); };
  },
  unread: badgeCount, notice: showNotice
});
const { renderChip, closeChipMenu } = initGroups(modules.groups);
applyTheme((() => { try { return localStorage.getItem("klax_theme2"); } catch(e){ return null; } })() || "light");
injectEmojiFont();
initAuth(start);
