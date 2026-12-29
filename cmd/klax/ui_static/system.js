import { api, apiError, copyText, flashCopied, tildePath } from "./base.js";
import { fmtDate, fmtTime } from "./markdown.js";
import { isReadOnly } from "./auth.js";
import { openDialog, closeDialog, setMenuOpen, uiConfirm } from "./modal.js";
import { presets } from "./layout.js";
import { dissolve } from "./motion.js";

const $ = id => document.getElementById(id);
let refreshTimer = 0;
let notify = () => {};
let lastData = null;
let seenCheckError = "";
let revealUpdates = false;

function codeValue(value){
  const el = document.createElement("button");
  el.className = "syscode"; el.textContent = value; el.title = "Копировать";
  el.onclick = () => copyText(value, () => flashCopied(el));
  return el;
}

function row(label, value, heading = false, hint = ""){
  const el = document.createElement("div");
  el.className = heading ? "sysline sysheading" : "sysline sysrow";
  const k = document.createElement(heading ? "strong" : "span");
  k.textContent = label;
  if(hint) k.title = hint;
  const v = document.createElement("span");
  v.append(value || "—");
  el.append(k, v);
  return el;
}

function elapsed(sec){
  if(sec === null || sec === undefined) return "—";
  const tenths = Math.round(Math.max(0, Number(sec) || 0) * 10);
  const d = Math.floor(tenths / 864000), h = Math.floor(tenths % 864000 / 36000), m = Math.floor(tenths % 36000 / 600), s = tenths % 600 / 10;
  return (d ? d + " д " : "") + (h ? h + " ч " : "") + (m ? m + " мин " : "") + s + " с";
}

function ram(bytes){
  if(bytes === null || bytes === undefined) return "—";
  const gib = bytes >= 1073741824;
  return (bytes / (gib ? 1073741824 : 1048576)).toFixed(1) + (gib ? " ГиБ" : " МиБ");
}

function render(data){
  lastData = data;
  const body = $("sysbody"), u = data.update || {};
  dissolve(body.parentElement);
  const version = codeValue("v" + data.version);
  if($("sysversion").textContent !== version.textContent) dissolve($("sysversion"), () => $("sysversion").replaceChildren(version));
  const check = document.createElement("button");
  check.id = "syscheck";
  check.disabled = isReadOnly() || !!u.checking || !!u.running;
  check.textContent = u.checking ? "Проверяется…" : "Проверить";
  check.onclick = checkUpdates;
  const updates = row("Обновления", check, true);
  body.replaceChildren(
    row("Служба", data.platform, true),
    row("Запуск", fmtDate(data.started_at) + " " + fmtTime(data.started_at)),
    row("Время работы", elapsed(data.uptime_sec)),
    row("Время CPU", elapsed(data.cpu_time_sec), false, "Суммарное процессорное время по всем потокам"),
    row("Память", ram(data.rss_bytes), false, "Резидентная память процесса"),
    row("Пик памяти", ram(data.rss_peak_bytes), false, "Пиковая резидентная память с момента запуска"),
    updates
  );
  if(u.source_dir) body.append(row("Исходники", codeValue(tildePath(u.source_dir))));
  if(u.running) body.append(row("Установка", "Выполняется…"));
  for(const release of u.releases || []){
    const item = document.createElement("div"); item.className = "sysrelease";
    const info = document.createElement("div");
    const age = document.createElement(release.url ? "a" : "span");
    age.className = "sysage"; age.textContent = release.age;
    if(release.url){ age.href = release.url; age.target = "_blank"; age.rel = "noopener noreferrer"; }
    info.append(codeValue(release.tag), age);
    const action = document.createElement("button");
    action.className = "sysaction" + (release.action === "update" ? " update" : "");
    action.dataset.tag = release.tag; action.dataset.action = release.action;
    action.dataset.source = release.source;
    action.disabled = isReadOnly() || !!u.running;
    action.textContent = actionLabel(release.action);
    action.onclick = installFound;
    item.append(info, action); body.appendChild(item);
  }
  if(!u.releases?.length && u.checked && !u.checking && !u.check_error){
    const empty = document.createElement("div");
    empty.className = "sysage"; empty.textContent = "Релизы не найдены"; body.appendChild(empty);
  }
  if(revealUpdates && !u.checking){
    revealUpdates = false;
    if(u.checked && !u.check_error && $("viewmenu").classList.contains("hidden")){
      updates.scrollIntoView({block:"start"});
    }
  }
  if(u.check_error && u.check_error !== seenCheckError){
    seenCheckError = u.check_error;
    notify("Ошибка проверки обновлений\n" + u.check_error, { error: true });
  }
  if(!u.check_error) seenCheckError = "";
  clearTimeout(refreshTimer);
  if(u.running || (!$("sysmodal").classList.contains("hidden") && u.checking)) refreshTimer = setTimeout(refresh, 1200);
}

async function refresh(){
  try {
    const r = await api("/api/system");
    if(!r.ok) throw new Error(await apiError(r, ""));
    render(await r.json());
  } catch(e){
    revealUpdates = false;
    dissolve($("sysbody").parentElement);
    $("sysbody").textContent = "Не удалось получить состояние klax";
  }
}

function close(){
  clearTimeout(refreshTimer);
  setMenuOpen($("viewselect"), false);
  revealUpdates = false;
  closeDialog($("sysmodal"));
}

function actionLabel(action){ return ({ update: "Обновить", install: "Установить", reinstall: "Переустановить" }[action] || "Установить"); }

function confirmText(pending){
  if(pending.action === "update") return "Обновить klax " + pending.current + " до " + pending.tag + "?";
  if(pending.action === "reinstall") return "Переустановить klax " + pending.tag + "?";
  return "Установить klax " + pending.tag + " вместо " + pending.current + "?";
}

function errorNotice(title, error){
  const detail = String(error && error.message || "").trim();
  return detail ? title + "\n" + detail : title;
}

async function checkUpdates(){
  if(isReadOnly()) return;
  revealUpdates = true;
  const b = $("syscheck"); if(b){ b.disabled = true; b.textContent = "Проверяется…"; }
  try {
    const r = await api("/api/system/check", { method: "POST" });
    if(!r.ok) throw new Error(await apiError(r, ""));
    refresh();
  } catch(e){ revealUpdates = false; notify(errorNotice("Ошибка проверки обновлений", e), { error: true }); refresh(); }
}

async function installFound(event){
  if(isReadOnly()) return;
  const button = event.currentTarget;
  const chosen = { tag: button.dataset.tag, source: button.dataset.source, action: button.dataset.action, current: "v" + lastData.version };
  if(!(await uiConfirm(confirmText(chosen), actionLabel(chosen.action)))) return;
  close();
  beginInstall(chosen);
}

async function beginInstall(chosen){
  if(isReadOnly()) return;
  try {
    const r = await api("/api/system/update", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ tag: chosen.tag, source: chosen.source }) });
    const data = await r.json();
    if(!r.ok) throw new Error((data.error && data.error.message) || "Ошибка установки");
    notify(data.message, "info");
    refresh();
  } catch(e){ notify(errorNotice("Ошибка установки", e), { error: true }); refresh(); }
}

export function systemRestartNotice(kind, runningVersion){
  close();
  const tag = String(runningVersion || "").replace(/^v?/, "v");
  return (kind === "installed" ? "Установлен klax " : "Запущен klax ") + tag;
}

export function initSystem(button, { notice, current, onView }){
  notify = notice;
  const modal = $("sysmodal"), menu = $("viewmenu");
  for(const preset of presets){
    const option = document.createElement("button");
    option.className = "sselect-opt"; option.textContent = preset.label;
    option.dataset.value = preset.name;
    option.onclick = () => {
      close();
      onView(preset);
    };
    menu.appendChild(option);
  }
  button.onclick = () => {
    $("viewname").textContent = current().label;
    for(const option of menu.children){
      const selected = option.dataset.value === current().name;
      option.classList.toggle("sel", selected);
      option.setAttribute("aria-pressed", String(selected));
    }
    $("sysversion").textContent = "";
    $("sysbody").textContent = "Загрузка…";
    openDialog(modal, close, {returnFocus: button});
    refresh();
  };
  $("viewbtn").onclick = () => setMenuOpen($("viewselect"), menu.classList.contains("hidden"));
}
