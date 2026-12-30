// The settings dialog of a session, and the same dialog for one that does not exist yet.

import { api, post, apiError, copyText, flashCopied, tildePath } from "./base.js";
import { esc } from "./markdown.js";
import { isReadOnly } from "./auth.js";
import { openDialog, closeDialog, setMenuOpen, uiConfirm } from "./modal.js";
import { resize, dissolve } from "./motion.js";
import { currentScope, isRoot, knownGroups } from "./scope.js";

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
    Object.assign(own, { name: "", backend: d.backend, model_requested: d.model_requested || "", think: d.think || "", cwd: cwd || d.cwd || "", groups: seed });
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
    cwd: draft.cwd || "", groups: draft.groups || [],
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
      Object.assign(own, { backend: patch.backend, model_requested: "", think: "" });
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
  const body = { backend: own.backend, model_requested: own.model_requested || "", think: own.think || "" };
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
    r = await post("/api/new", body);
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
    const r = await post("/api/close", { klax_id: klaxId });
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
    const r = await post("/api/models/refresh", { backend });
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

export function openSettings(klaxId){
  if(settingsFor) return; // a double tap comes twice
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
  post("/api/settings", { ...patch, klax_id: klaxId })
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
