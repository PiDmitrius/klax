import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import vm from "node:vm";
import { setMenuOpen } from "./modal.js";
import * as still from "./still.mjs";

const source = readFileSync(new URL("./settings.js", import.meta.url), "utf8")
  .replace(/^import .*;\n/gm, "").replace(/^export /gm, "");

test("deletion requires confirmation for the session whose settings are open", async () => {
  const prompts = [], requests = [], notices = [];
  const context = vm.createContext({
    isReadOnly: () => false,
    uiConfirm(...args){ prompts.push(args); return context.confirmed; },
    post(path, body){ requests.push([path, { ...body }]); return {ok:false}; },
    apiError: () => "last session",
    onNotice: message => notices.push(message),
  });
  const run = code => vm.runInContext(code, context);
  run(source);
  run('deps = {notice:onNotice, allSessions:() => [{klax_id:"a", name:"A"}, {klax_id:"b", name:"B"}]}');
  await run("closeSession()");
  assert.equal(prompts.length, 0);
  await run('settingsFor = "b"; closeSession()');
  assert.deepEqual(prompts, [["Удалить сессию «B»?", "Удалить", true]]);
  assert.deepEqual(requests, []);
  context.confirmed = true;
  await run("closeSession()");
  assert.deepEqual(requests, [["/api/close", {klax_id:"b"}]]);
  assert.deepEqual(notices, ["last session"]);
  assert.equal(run("settingsFor"), "b");
});

function classes(){
  const names = new Set();
  return { contains: name => names.has(name), add: name => names.add(name), remove: name => names.delete(name), toggle:(name,on)=>on?names.add(name):names.delete(name) };
}

function modelRefreshHarness(){
  const requests = [], notices = [], picks = [];
  let root, thinkRoot;
  function makeRoot(id = "s-model"){
    const action = { attrs: {}, setAttribute(key, value){ this.attrs[key] = value; } };
    const menu = { classList: classes(), addEventListener(){}, scrollIntoView(){}, querySelectorAll(selector){
      assert.equal(selector, ".sselect-opt[data-value]", "refresh action must not enter the model selection handler");
      return [];
    } };
    return {
      isConnected: true, classList: classes(), dataset: {}, action, menu,
      querySelector(selector){
        if(selector === '[data-action="refresh"]') return action;
        if(selector === ".sselect-menu") return menu;
        if(selector === ".sselect-btn") return { addEventListener(){}, setAttribute(){} };
        throw new Error(selector);
      },
      set outerHTML(html){ this.isConnected = false; const next = makeRoot(id); next.html = html; if(id === "s-model") root = next; else thinkRoot = next; },
    };
  }
  root = makeRoot(); thinkRoot = makeRoot("s-think");
  const context = vm.createContext({
    ...still, setMenuOpen,
    document: { getElementById: id => id === "s-model" ? root : id === "s-think" ? thinkRoot : null, querySelectorAll: () => [] },
    esc: value => String(value),
    isReadOnly: () => false,
    async apiError(r, fallback){ try { const e = await r.json(); return e.error.message; } catch(_){ return fallback; } },
    post(path, body){
      let resolve;
      const promise = new Promise(done => { resolve = done; });
      requests.push({ path, body, resolve });
      return promise;
    },
  });
  vm.runInContext(source, context);
  context.onNotice = text => notices.push(text);
  context.onPick = value => picks.push(value);
  vm.runInContext("deps = { notice: onNotice };", context);
  function show(backend, selected, isDraft = false){
    root.isConnected = false; thinkRoot.isConnected = false;
    root = makeRoot(); thinkRoot = makeRoot("s-think"); root.classList.add("open");
    context.view = { backend, model_requested: selected, models: [{ value: "old", label: "Old" }] };
    context.isDraft = isDraft;
    vm.runInContext('draftView = isDraft ? view : null; draft = isDraft ? { name: "unsaved", model_requested: view.model_requested } : null; wireModelSelect(view, isDraft, onPick);', context);
  }
  return { context, requests, notices, picks, show, root: () => root, thinkRoot: () => thinkRoot,
    run: code => vm.runInContext(code, context) };
}

test("model refresh is an action, preserves selection and draft, and saves no session settings", async () => {
  const h = modelRefreshHarness();
  h.show("codex", "pinned", true);
  let stopped = false;
  const pending = h.root().action.onclick({ stopPropagation(){ stopped = true; } });
  assert.equal(stopped, true);
  assert.equal(h.root().action.disabled, true);
  await h.root().action.onclick({ stopPropagation(){} });
  assert.equal(h.requests.length, 1);
  assert.equal(h.root().action.title, "Обновление…");
  assert.equal(h.requests[0].path, "/api/models/refresh");
  assert.equal(h.requests[0].body.backend, "codex");
  h.requests[0].resolve({ ok: true, json: async () => ({ models: [{ value: "new", label: "New" }] }) });
  await pending;
  assert.equal(h.context.view.model_requested, "pinned");
  assert.equal(h.run("draft.name"), "unsaved");
  assert.equal(h.run("draftView.models[0].value"), "new");
  assert.match(h.root().html, /data-value="pinned"/);
  assert.match(h.root().html, /data-value="new"/);
  assert.match(h.root().html, /data-value=""><span>По умолчанию<\/span><button[^>]*data-action="refresh"/);
  assert.doesNotMatch(h.root().html, /ssep|\(обновить список\)/);
  assert.equal(h.root().action.disabled, false);
  assert.equal(h.root().action.attrs["aria-busy"], "false");
  assert.equal(h.root().classList.contains("open"), true);
  assert.deepEqual(h.picks, []);
  assert.equal(h.root().action.title, "Обновить список");
});

test("refresh response cannot replace another backend's menu", async () => {
  const h = modelRefreshHarness();
  h.show("codex", "pinned");
  const pending = h.root().action.onclick({ stopPropagation(){} });
  h.show("claude", "opus");
  h.requests[0].resolve({ ok: true, json: async () => ({ models: [{ value: "gpt-new", label: "New" }] }) });
  await pending;
  assert.equal(h.context.view.backend, "claude");
  assert.equal(h.context.view.models[0].value, "old");
  assert.equal(h.root().html, undefined);
});

test("refresh failures retain models and expose the reason", async () => {
  const h = modelRefreshHarness();
  h.show("claude", "opus");
  const pending = h.root().action.onclick({ stopPropagation(){} });
  h.requests[0].resolve({ ok: false, json: async () => ({ error: { code: "models-refresh-failed", message: "CLI unavailable" } }) });
  await pending;
  assert.equal(h.context.view.model_requested, "opus");
  assert.equal(h.context.view.models[0].value, "old");
  assert.deepEqual(h.notices, ["CLI unavailable"]);
  assert.equal(h.root().action.title, "Обновить список");
});

test("refresh uses the current selection after settings re-render", async () => {
  const h = modelRefreshHarness();
  h.show("codex", "first");
  const pending = h.root().action.onclick({ stopPropagation(){} });
  h.show("codex", "second");
  assert.equal(h.root().action.title, "Обновление…");
  h.requests[0].resolve({ ok: true, json: async () => ({ models: [{ value: "new", label: "New" }] }) });
  await pending;
  assert.equal(h.context.view.model_requested, "second");
  assert.match(h.root().html, /data-value="second"/);
  assert.equal(h.context.view.models[0].value, "new");
});

test("efforts follow model capabilities, including default and missing metadata", () => {
  const h = modelRefreshHarness();
  h.context.models = [
    { value: "a", default: true, think_levels: ["low", "high", "ultra"] },
    { value: "b", think_levels: ["high", "max"] },
    { value: "c" },
  ];
  for(const [model, expected] of [["", ["low", "high", "ultra"]], ["b", ["high", "max"]], ["c", []], ["unknown", []]]){
    h.context.selected = model;
    assert.equal(h.run('JSON.stringify(thinkLevels({models, model_requested: selected}).map(e => e.value))'), JSON.stringify(expected));
  }
  h.run('draft = { model_requested: "a", think: "ultra" }; draftView = {models}; renderDraft = () => {}; draftApply({ model_requested: "b" });');
  assert.equal(h.run('draft.think'), "");
  h.run('draft.think = "high"; draftApply({ model_requested: "a" });');
  assert.equal(h.run('draft.think'), "high");
});

test("catalog refresh updates effort options without changing selection", async () => {
  const h = modelRefreshHarness();
  h.show("codex", "pinned", true);
  h.context.view.think = "ultra";
  const pending = h.run('refreshModels("codex")');
  h.requests[0].resolve({ok: true, json: async () => ({models: [{value: "pinned", label: "pinned", think_levels: ["low", "high"]}]})});
  await pending;
  assert.equal(h.run('JSON.stringify(view.think_levels.map(e => e.value))'), '["low","high"]');
  assert.equal(h.context.view.think, "ultra");
  assert.equal(h.run('draftView.models[0].think_levels[0]'), "low");
  assert.equal(h.picks.length, 0);
});

test("either catalog button locks both and refreshes both menus, keeping effort menu open", async () => {
  const h = modelRefreshHarness();
  h.show("codex", "pinned");
  h.root().classList.remove("open");
  h.thinkRoot().classList.add("open");
  h.context.view.think = "high";
  const pending = h.thinkRoot().action.onclick({stopPropagation(){}});
  assert.equal(h.root().action.disabled, true);
  assert.equal(h.thinkRoot().action.disabled, true);
  h.root().action.onclick({stopPropagation(){}});
  assert.equal(h.requests.length, 1);
  h.requests[0].resolve({ok: true, json: async () => ({models: [{value: "pinned", label: "pinned", think_levels: ["high", "max"]}]})});
  await pending;
  assert.equal(h.root().action.disabled, false);
  assert.equal(h.thinkRoot().action.disabled, false);
  assert.equal(h.thinkRoot().classList.contains("open"), true);
  assert.equal(h.root().classList.contains("open"), false);
  assert.match(h.thinkRoot().html, /data-value="max"/);
  assert.match(h.thinkRoot().html, /data-value=""><span>По умолчанию<\/span><button[^>]*data-action="refresh"/);
  assert.equal(h.context.view.think, "high");
  assert.equal(h.picks.length, 0);
});
