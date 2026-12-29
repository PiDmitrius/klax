// compose.js — the message composer: textarea (desktop Enter-to-send; mobile Enter-to-newline), staged
// attachments (paperclip / paste / drop, with chips), and send(). The composer never
// mutates the read model: the server is authoritative, and the sent message appears only
// when the live event / transcript reports it back. Composer state (text + staged files +
// retry nonce) is PER SESSION: app.js stashes it on tab switch and restores it on return,
// so a draft typed in one tab never shows up in another. One request may be in flight per session;
// the composer is read-only during it, and only HTTP 204 clears the submitted draft.
// An attachment is read once, when it is added: its chip and every request show that copy, whatever
// becomes of the original.

import { api, apiError, attachLimit, getToken, hasCoarsePointer, bindButtonActivation } from "./base.js";
import { MOTION_MS, flow, resize, dissolve } from "./motion.js";

// Phones have no practical Shift+Enter gesture, so their primary coarse pointer changes plain Enter
// into a newline and leaves sending to the visible button. Ctrl/Cmd+Enter remains an explicit send
// everywhere (including a physical keyboard attached to a phone/tablet).
export function composerEnterSends(e, coarse){
  if(!e || e.key !== "Enter" || e.isComposing) return false;
  if(e.ctrlKey || e.metaKey) return true;
  return !coarse && !e.shiftKey;
}

// A per-page-load tab id that seeds every nonce. It must be collision-resistant even without
// crypto.randomUUID — a constant would make two tabs mint the same nonce (same per-key + server
// idempotency key) and lose one message. Prefer crypto.getRandomValues (128-bit); with no crypto at
// all, combine a persisted per-origin boot counter + high-res time + Math.random so two tabs opened
// the same millisecond still differ. Best-effort, not a hard guarantee — but the durable send path
// refuses anything it cannot store, and per-nonce keys turn a same-key clash into an overwrite, not
// silent corruption.
let sendTabSecure = false; // did SENDTAB come from a cryptographic source (→ collision-safe nonces)?
function randTab(){
  try {
    if(typeof crypto !== "undefined" && crypto.randomUUID){ sendTabSecure = true; return crypto.randomUUID(); }
    if(typeof crypto !== "undefined" && crypto.getRandomValues){ sendTabSecure = true; const a = new Uint32Array(4); crypto.getRandomValues(a); return Array.from(a, x => x.toString(36)).join(""); }
  } catch(e){}
  // No crypto at all (essentially never — getRandomValues works even on plain http). This id is only
  // best-effort-unique, so sendTabSecure stays false and send() REFUSES to durably submit text: a
  // probabilistic tab-id collision could overwrite another tab's message, which the no-loss guarantee
  // forbids. We would rather block sending than risk losing text.
  let boot = 0;
  try { boot = (parseInt(localStorage.getItem("klax_boot") || "0", 10) || 0) + 1; localStorage.setItem("klax_boot", String(boot)); } catch(e){}
  const hi = (typeof performance !== "undefined" && performance.now) ? Math.floor(performance.now() * 1000) : 0;
  return "t" + boot.toString(36) + "-" + Date.now().toString(36) + hi.toString(36) + Math.floor(Math.random() * 1e9).toString(36);
}
const SENDTAB = randTab();
let nonceCtr = 0;
function newNonce(){ return SENDTAB + "-" + (++nonceCtr); }
const pendingSends = new Map();
const drafts = {};              // klaxId -> { text, files, nonce } — stashed composer state per tab
const recoveryQueues = {};      // klaxId -> remaining recovered drafts, each retaining its ORIGINAL nonce

// One durable outbox holds typed and submitted text, scoped by identity. Text is immutable per
// nonce: edits write a new entry before removing the previous one, so browser tabs cannot overwrite
// each other's edits. A request marks the entry sent and names its attachments, which remain in memory
// (localStorage stores no blobs); a message without text gets its entry only then. Retries keep the
// nonce. Only acceptance or an explicit edit/discard removes an entry. Storage failure preserves the
// prior one and blocks sending.
const OB_PREFIX = "klax_outbox.";
const LEGACY_OB_PREFIX = "klax_ob."; // entries addressing numeric sessions, which no longer exist
const OB_CAP = 500; // hard bound on retained unconfirmed entries per identity (never evicted — refused beyond)
// idTag: a cheap, stable per-identity tag (djb2 of the auth token) so outbox keys are scoped to the
// authenticated user and cannot leak across a token change on a shared browser.
function idTag(){ const t = getToken() || ""; let h1 = 5381, h2 = 52711; for(let i = 0; i < t.length; i++){ const c = t.charCodeAt(i); h1 = ((h1 << 5) + h1 + c) >>> 0; h2 = ((h2 << 5) + h2 + (c ^ 0x9e)) >>> 0; } return h1.toString(36) + h2.toString(36); }
function obKey(nonce){ return OB_PREFIX + idTag() + "." + nonce; }
function obScan(fn){ try { for(let i = 0; i < localStorage.length; i++){ const k = localStorage.key(i); if(k) fn(k); } } catch(e){} }
function outboxGet(nonce){ try { const v = localStorage.getItem(obKey(nonce)); return v ? JSON.parse(v) : null; } catch(e){ return null; } }
function outboxCount(){ const p = OB_PREFIX + idTag() + "."; let n = 0; obScan(k => { if(k.indexOf(p) === 0) n++; }); return n; }
// outboxPut writes one entry and returns TRUE only if it actually committed to localStorage; it never
// evicts to make room (refuses beyond the cap). Callers must treat FALSE as "not durably stored".
function outboxPut(entry){
  try {
    const key = obKey(entry.nonce);
    if(localStorage.getItem(key) === null && outboxCount() >= OB_CAP) return false; // full — never drop an unconfirmed message
    const value = JSON.stringify(entry);
    localStorage.setItem(key, value);
    return localStorage.getItem(key) === value; // confirm the write survived (quota errors throw or no-op)
  } catch(e){ return false; }
}
function outboxDrop(nonce){
  if(!nonce) return true;
  try { const key = obKey(nonce); localStorage.removeItem(key); return localStorage.getItem(key) === null; }
  catch(e){ return false; }
}
function discardUnsent(entry){ return entry.sent === false && outboxDrop(entry.nonce); }
export function outboxList(prefix = OB_PREFIX){ const p = prefix + idTag() + "."; const out = []; obScan(k => { if(k.indexOf(p) === 0){ try { const e = JSON.parse(localStorage.getItem(k)); if(e) out.push(e); } catch(_){} } }); return out; }

const quoted = names => names.map(name => "«" + name + "»").join(", ");

// Thumb blob URLs are cached on the staged entry and re-created lazily after a release,
// so tab switches and send/rollback cycles do not leak object URLs.
function thumbURL(f){
  if(!f.url && f.file && /^image\//.test(f.file.type)) f.url = URL.createObjectURL(f.file);
  return f.url || "";
}
function releaseThumb(f){
  const {url} = f;
  delete f.url;
  if(url) setTimeout(() => URL.revokeObjectURL(url), 2 * MOTION_MS); // its chip is still fading out
}

export function dropDraft(klaxId, confirmedDeletion = false){
  const d = drafts[klaxId];
  if(d){ delete drafts[klaxId]; d.files.forEach(releaseThumb); }
  delete recoveryQueues[klaxId];
  if(confirmedDeletion){ for(const entry of outboxList()){ if(entry.klax_id === klaxId) discardUnsent(entry); } }
}

export function initCompose(root, deps){
  const { getActive } = deps;
  let accessReadOnly = deps.readOnly();
  let files = [];                 // staged { name, size, read, file?, url? }: file is the copy once read, url its lazy thumb
  let attachmentsChanged = false;
  let retryNonce = "";            // outbox nonce this live composer currently corresponds to ("" = none)
  const ta = root.querySelector("#input");
  const fileInput = root.querySelector("#file");
  const bar = root.querySelector("#cbar");
  let storageFailed = false;
  if(ta){
    autoGrow(ta);
    ta.addEventListener("pointerdown", e => { if(ta.readOnly && hasCoarsePointer()) e.preventDefault(); });
    ta.addEventListener("focus", () => { if(ta.readOnly && hasCoarsePointer()) ta.blur(); });
    ta.addEventListener("beforeinput", e => { if(pendingSends.has(getActive()) || deps.readOnly()) e.preventDefault(); });
    ta.addEventListener("input", () => {
      autoGrow(ta);
      if(pendingSends.has(getActive()) || deps.readOnly()) return;
      const klaxId = getActive();
      const saved = persistDraft(klaxId, ta.value);
      if(!saved && !storageFailed && deps.notice) deps.notice("Не удалось сохранить черновик в браузере. Не закрывайте страницу; скопируйте текст.");
      storageFailed = !saved;
      if(saved && !ta.value && !files.length) showNextRecovered(klaxId);
    });
    ta.addEventListener("keydown", e => { if(composerEnterSends(e, hasCoarsePointer())){ e.preventDefault(); send(); } });
    ta.addEventListener("paste", e => {
      if(pendingSends.has(getActive()) || deps.readOnly()){ e.preventDefault(); return; }
      const picked = [];
      for(const it of (e.clipboardData && e.clipboardData.items) || []){
        if(it.kind === "file"){ const f = it.getAsFile(); if(f) picked.push(f); }
      }
      stage(picked);
    });
  }
  if(fileInput) fileInput.addEventListener("change", () => { if(pendingSends.has(getActive()) || deps.readOnly()) return; stage(fileInput.files); fileInput.value = ""; });
  if(bar){
    ["dragover","dragenter"].forEach(ev => bar.addEventListener(ev, e => { e.preventDefault(); if(pendingSends.has(getActive()) || deps.readOnly()) return; bar.classList.add("drag"); }));
    ["dragleave","drop"].forEach(ev => bar.addEventListener(ev, e => { e.preventDefault(); bar.classList.remove("drag"); }));
    bar.addEventListener("drop", e => { if(pendingSends.has(getActive()) || deps.readOnly()) return; stage((e.dataTransfer && e.dataTransfer.files) || []); });
  }
  const btn = root.querySelector("#sendbtn");
  if(btn) bindButtonActivation(btn, () => {
    if(deps.readOnly()) return;
    const sending = pendingSends.get(getActive());
    if(sending){ if(sending.cancelReady) sending.controller.abort("cancelled"); }
    else send();
  });
  const ab = root.querySelector("#attachbtn");
  if(ab && fileInput) ab.addEventListener("click", () => { if(!pendingSends.has(getActive()) && !deps.readOnly()) fileInput.click(); });
  updateComposerAccess(accessReadOnly);

  // persistDraft keeps the message of the composer in the outbox. The same message stays the same entry,
  // whatever a request has marked in it.
  function persistDraft(klaxId, text, sending = false){
    if(!klaxId) return false;
    const previous = retryNonce;
    const cur = previous ? outboxGet(previous) : null;
    if(!attachmentsChanged && cur && cur.text === text) return true;
    if(!text && !sending){
      if(cur && !outboxDrop(previous)) return false;
      retryNonce = "";
      attachmentsChanged = false;
      return true;
    }
    if(!sendTabSecure) return false;
    const nonce = sending && !attachmentsChanged && !cur && previous || newNonce();
    if(text && !outboxPut({ klax_id: klaxId, text, nonce, sent: false, at: (cur && cur.at) || Date.now() })){
      if(!cur && !sending) retryNonce = "";
      return false;
    }
    retryNonce = nonce;
    attachmentsChanged = false;
    if(previous && previous !== nonce) outboxDrop(previous);
    return true;
  }

  function updateComposerAccess(readOnly){
    accessReadOnly = readOnly;
    const sending = pendingSends.get(getActive());
    const locked = readOnly || !!sending;
    const canCancel = !!sending && sending.cancelReady;
    if(ta){
      // Mobile editing resumes through a fresh user tap, never through focus retained across a lock.
      if(locked && hasCoarsePointer() && document.activeElement === ta) ta.blur();
      if(ta.readOnly !== locked) ta.readOnly = locked;
    }
    if(bar){
      bar.classList.toggle("read-only", locked);
      bar.setAttribute("aria-busy", String(!!sending));
      bar.inert = readOnly;
      bar.querySelectorAll("input, textarea, button").forEach(el => {
        const disabled = readOnly || (!!sending && el.id !== "input" && !(el.id === "sendbtn" && canCancel));
        if(el.disabled !== disabled) el.disabled = disabled;
      });
    }
    if(btn){
      if(btn.classList.contains("cancel-send") !== canCancel) dissolve(btn, () => btn.classList.toggle("cancel-send", canCancel));
      btn.title = canCancel ? "Отменить ожидание отправки" : sending ? "Отправка…" : "Отправить" + (deps.offline() ? " — нет соединения с сервером" : "");
      btn.setAttribute("aria-label", btn.title);
    }
  }

  function autoGrow(ta){
    const sizer = root.querySelector("#inputSizer");
    if(sizer) sizer.textContent = (ta && ta.value ? ta.value : "") + "\u200b";
  }

  // saveDraft/loadDraft move the live composer state to/from the per-session stash on tab
  // switches; dropDraft forgets a closed session's draft. loadDraft releases the thumbs of
  // whatever was live: if that state was stashed, its thumbs are re-minted on restore.
  function saveDraft(klaxId){
    if(!klaxId) return;
    drafts[klaxId] = { text: ta ? ta.value : "", files, nonce: retryNonce, attachmentsChanged };
  }
  function loadDraft(klaxId){
    const d = klaxId ? drafts[klaxId] : null;
    const text = d ? d.text : "", next = d ? d.files : [];
    if(klaxId) delete drafts[klaxId];
    const show = () => {
      files.forEach(releaseThumb);
      if(ta){ ta.value = text; autoGrow(ta); }
      files = next;
      paintChips();
    };
    if((ta && ta.value !== text) || files.length || next.length) dissolve(root, show); else show();
    retryNonce = d ? d.nonce : "";
    attachmentsChanged = !!(d && d.attachmentsChanged);
  }

  // Picked files take their places at once and show when all are read; slow ones show by name before.
  function stage(picked){
    const home = files, added = [], refused = [];
    let room = attachLimit() - files.reduce((sum, f) => sum + f.size, 0);
    for(const file of picked){
      const f = { name: file.name || "pasted.png", size: file.size };
      if(f.size > room){ refused.push(f); continue; }
      room -= f.size;
      f.read = file.arrayBuffer().then(data => { f.file = new Blob([data], { type: file.type }); }, () => {});
      added.push(f);
    }
    const names = list => quoted(list.map(f => f.name));
    if(refused.length && deps.notice) deps.notice("Не удалось приложить " + names(refused) + ": все вложения вместе — не больше " + Math.floor(attachLimit() / 2 ** 20) + " МиБ.");
    if(!added.length) return;
    files.push(...added);
    attachmentsChanged = true;
    const show = () => { if(files === home) renderChips(); };
    const slow = setTimeout(show, MOTION_MS);
    Promise.all(added.map(f => f.read)).then(() => {
      clearTimeout(slow);
      const lost = added.filter(f => !f.file && home.includes(f));
      for(const f of lost) home.splice(home.indexOf(f), 1);
      if(lost.length && deps.notice) deps.notice("Не удалось прочитать " + names(lost) + ". Приложите заново.");
      show();
    });
  }

  // The row of files opens for the first one, closes after the last one and dissolves in between.
  function renderChips(){
    const chips = root.querySelector("#chips");
    const shown = !chips.classList.contains("hidden") && !chips.inert;
    if(!files.length){
      if(shown) flow([chips], true, paintChips);
      return;
    }
    if(shown){ dissolve(chips, paintChips); return; }
    const closing = chips.inert;
    paintChips();
    if(!closing) flow([chips], false);
  }
  function paintChips(){
    const chips = root.querySelector("#chips");
    if(!chips) return;
    if(files.length && chips.inert) flow([chips], false); // it opens back
    chips.classList.toggle("hidden", files.length === 0);
    chips.innerHTML = "";
    files.forEach(f => {
      const c = document.createElement("div");
      c.className = "chip";
      const thumb = thumbURL(f);
      c.innerHTML = (thumb ? '<img alt="">' : '<span class="ic">📎</span>') + '<span class="nm"></span><button type="button" class="rm cross" title="Убрать вложение" aria-label="Убрать вложение"></button>';
      c.querySelector(".nm").textContent = f.name;
      if(thumb) c.querySelector("img").src = thumb;
      const rm = c.querySelector(".rm");
      rm.disabled = pendingSends.has(getActive()) || accessReadOnly;
      rm.addEventListener("click", () => {
        const i = files.indexOf(f);
        if(i < 0 || pendingSends.has(getActive()) || accessReadOnly) return;
        releaseThumb(f);
        files.splice(i, 1); attachmentsChanged = true; renderChips();
      });
      chips.appendChild(c);
    });
  }

  async function send(){
    if(pendingSends.has(getActive()) || deps.readOnly()) return;
    const text = ta ? ta.value : "";
    const staged = files.slice();
    if(!text.trim() && !staged.length) return;
    const klaxId = getActive();
    if(!klaxId) return;

    const refuse = () => { if(deps.notice) deps.notice("Не удалось сохранить сообщение локально — отправка отменена. Черновик остаётся во вводе."); };
    if(!persistDraft(klaxId, text, true)) return refuse();
    const nonce = retryNonce;
    const controller = new AbortController();
    const sending = { controller, cancelReady: false };
    pendingSends.set(klaxId, sending);
    updateComposerAccess(accessReadOnly);
    const cancelTimer = setTimeout(() => {
      if(pendingSends.get(klaxId) !== sending) return;
      sending.cancelReady = true;
      updateComposerAccess(accessReadOnly);
    }, 3000);
    let accepted = false, posted = false;
    try {
      if(staged.some(f => !f.file)){
        await Promise.race([Promise.all(staged.map(f => f.read)), new Promise((_, stop) => controller.signal.addEventListener("abort", stop))]);
        if(staged.some(f => !f.file)) return; // stage names the unread one and takes it out
      }
      // From here on the server may take the message, whatever becomes of the answer.
      posted = outboxPut({ at: Date.now(), ...outboxGet(nonce), klax_id: klaxId, text, nonce, sent: true, files: staged.map(f => f.name) });
      if(!posted) return refuse();
      let r;
      if(staged.length){
        const fd = new FormData();
        fd.append("klax_id", klaxId); fd.append("text", text); fd.append("nonce", nonce); fd.append("read", "true");
        staged.forEach(f => fd.append("files", f.file, f.name));
        r = await api("/api/send", { method: "POST", body: fd, signal: controller.signal });
      } else {
        r = await api("/api/send", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ klax_id: klaxId, text, nonce, read: true }), signal: controller.signal });
      }
      if(controller.signal.aborted) return;
      accepted = r.status === 204;
      if(!accepted && deps.notice) deps.notice(await apiError(r, "Отправка не подтверждена — сообщение сохранено во вводе"));
    } catch(e){
      if(deps.notice) deps.notice(controller.signal.reason === "cancelled"
        ? posted ? "Ожидание отменено. Черновик сохранён; сообщение могло быть принято сервером." : "Отправка отменена. Черновик сохранён."
        : "Отправка не подтверждена — сообщение сохранено во вводе. Можно повторить отправку.");
    } finally {
      clearTimeout(cancelTimer);
      pendingSends.delete(klaxId);
      updateComposerAccess(accessReadOnly);
    }
    if(!accepted) return;
    outboxDrop(nonce);
    if(getActive() === klaxId){
      dissolve(bar, () => resize(root, "height", () => {
        if(ta){ ta.value = ""; autoGrow(ta); }
        files.forEach(releaseThumb); files = []; retryNonce = ""; paintChips();
      }));
      if(deps.onAfterSend) deps.onAfterSend();
    } else {
      const d = drafts[klaxId];
      if(d){ d.files.forEach(releaseThumb); delete drafts[klaxId]; }
    }
    showNextRecovered(klaxId);
  }

  // Each confirmed recovery reveals the next original message with its own retry nonce.
  function showNextRecovered(klaxId){
    const q = recoveryQueues[klaxId];
    if(!q || !q.length) return;
    const next = q[0];
    if(getActive() === klaxId){
      if(!ta || ta.value || files.length) return;
      q.shift(); ta.value = next.text; retryNonce = next.nonce; autoGrow(ta); renderChips();
    } else {
      const d = drafts[klaxId];
      if(d && (d.text || d.files.length)) return;
      q.shift(); drafts[klaxId] = next;
    }
    if(!q.length) delete recoveryQueues[klaxId];
  }

  return { input: ta, saveDraft, loadDraft, updateComposerAccess, send };
}

// recoverOutbox restores typed and submitted text before the first session is selected;
// loadDraft then moves it into the live composer. Returns the recovered count. deps:
// { isLive(klaxId), notice(text) }.
//
// Every live-session entry keeps its ORIGINAL nonce and remains a separate message. The first is
// shown in the composer; the rest surface after acceptance or explicit discard of the current text.
// This is the only exactly-once-safe recovery: the server can dedupe a request whose 204 was lost.
// Confirmed deletion discards never-transmitted drafts. Startup cleanup only considers entries
// observed before the session-list request; newer entries cannot be judged by that snapshot.
// Submitted or legacy entries remain
// recoverable in storage; re-homing them could duplicate already accepted work.
export function recoverOutbox(deps, observedBeforeRequest = []){
  const discardable = new Set(observedBeforeRequest.map(e => e.nonce));
  const list = outboxList().sort((a, b) => (a.at || 0) - (b.at || 0));
  const isLive = deps && deps.isLive;
  const groups = new Map(); // target klaxId -> separate original drafts, in submission order
  const lost = []; // attachments of submitted messages: they lived in the page
  let orphaned = outboxList(LEGACY_OB_PREFIX).filter(e => e.text).length;
  for(const e of list){
    const live = !isLive || isLive(e.klax_id);
    if(live) lost.push(...e.files || []);
    if(!e.text){ outboxDrop(e.nonce); continue; } // nothing recoverable (no text)
    if(!live){
      if(!discardable.has(e.nonce) || !discardUnsent(e)) orphaned++;
      continue;
    }
    if(!groups.has(e.klax_id)) groups.set(e.klax_id, []);
    groups.get(e.klax_id).push({ text: e.text, files: [], nonce: e.nonce });
  }
  let recovered = 0;
  for(const [target, entries] of groups){
    const d = drafts[target];
    if(d && (d.text || d.files.length)) continue; // a newer draft already occupies this composer — don't clobber
    drafts[target] = entries.shift();
    if(entries.length) recoveryQueues[target] = entries;
    recovered += 1 + entries.length;
  }
  if(deps && deps.notice){
    if(recovered) deps.notice("Восстановлено черновиков: " + recovered);
    if(lost.length) deps.notice("Вложения не восстановлены: " + quoted(lost) + ". Проверьте, дошло ли сообщение, и приложите их заново.", "warning");
    if(orphaned) deps.notice("Сохранено сообщений без доступной сессии: " + orphaned);
  }
  return recovered;
}
