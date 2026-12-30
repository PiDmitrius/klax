import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import vm from "node:vm";
import { TurnModel, ordLess } from "./model.js";
import { cursorEpoch, cursorSeq } from "./events.js";
import * as still from "./still.mjs";

function harness(){
  const requests = [], painted = [], statuses = [], focused = [];
  const context = vm.createContext({
    ...still, TurnModel, ordLess, cursorEpoch, cursorSeq, console, setTimeout, clearTimeout, AbortController,
    api: url => new Promise(resolve => requests.push({ url, resolve })), post: url => context.api(url),
    parsePos: () => 0,
    selectionInLog: () => false, saveSelection: () => null, restoreSelection(){},
    writeHash() {}, storageKey: () => "session", setHome() {},
    loadDraft() {}, saveDraft() {},
    document: { visibilityState: "visible", getElementById: () => null },
    painted, statuses, focused,
  });
  const source = ["sessions.js", "chat.js"].map(name => readFileSync(new URL(name, import.meta.url), "utf8")
    .replace(/^import .*;\n/gm, "").replace(/^export /gm, "")).join("\n");
  vm.runInContext(source + `
    const strip = () => painted.push(["tab", chat.active]);
    const sessions = new Sessions({onCounts: strip});
    const chat = sessions.chat = new Chat({querySelector: s => document.getElementById(s.slice(1))}, sessions, {onSelect: strip, onCounts: strip});
    chat.editor = {input:null, saveDraft(){}, loadDraft(){}};
    globalThis.setSessions = ids => sessions.adopt(ids.map(id => ({ klax_id: id })));
    setSessions(["1", "2", "3"]);
    sessions.at = "1.0";
    sessions.of("1").loaded = true;
    chat.rememberScroll = () => {};
    chat.restoreScroll = () => {};
    chat.focusComposer = () => focused.push(chat.active);
    chat.showTranscriptStatus = (message = "", retry = false) => statuses.push([chat.active, message, retry]);
    chat.rerenderStructural = klaxId => { if(klaxId === chat.active && sessions.of(klaxId).loaded) painted.push(["log", klaxId]); };
    globalThis.select = chat.selectSession.bind(chat);
    globalThis.ready = klaxId => sessions.of(klaxId).loaded;
    globalThis.read = klaxId => sessions.of(klaxId).read;
  `, context);
  const respond = (index, { ok = true, more = false } = {}) => {
    requests[index].resolve({ ok, status: ok ? 200 : 503,
      json: async () => ({ at: "1.1", from: null, to: null, more, groups: [] }) });
  };
  return { context, requests, painted, statuses, focused, respond };
}

test("cold selection responds immediately, shares its request, and finishes offscreen", async () => {
  const h = harness();
  const first = h.context.select("2");
  assert.equal(h.requests.length, 1);
  assert.deepEqual(Array.from(h.painted.at(-1)), ["tab", "2"]);
  assert.equal(h.statuses.at(-1)[1], "Загрузка истории…");
  const again = h.context.select("2");
  assert.equal(h.requests.length, 1);
  await h.context.select("1");
  const paints = h.painted.length, focus = h.focused.length, statuses = h.statuses.length;
  h.respond(0);
  await Promise.all([first, again]);
  assert.equal(h.context.ready("2"), true);
  assert.equal(h.painted.length, paints);
  assert.equal(h.focused.length, focus);
  assert.equal(h.statuses.length, statuses);
  await h.context.select("2");
  assert.equal(h.requests.length, 1);
  assert.deepEqual(Array.from(h.painted.at(-1)), ["log", "2"]);
});

test("failure offers retry and leaves the transcript unloaded", async () => {
  const h = harness();
  const first = h.context.select("2");
  h.respond(0, { ok: false });
  await first;
  assert.equal(h.context.ready("2"), false);
  assert.equal(h.statuses.at(-1)[2], true);
  const retry = h.context.select("2");
  assert.equal(h.requests.length, 2);
  h.respond(1);
  await retry;
  assert.equal(h.context.ready("2"), true);
  assert.equal(h.statuses.at(-1)[1], "");
});

test("returning to a loading tab waits for the same history and then displays it", async () => {
  const h = harness();
  const first = h.context.select("2");
  h.respond(0, { more: true });
  await new Promise(resolve => setImmediate(resolve));
  await h.context.select("1");
  const back = h.context.select("2");
  assert.equal(h.requests.length, 2);
  assert.equal(h.statuses.at(-1)[1], "Загрузка истории…");
  h.respond(1);
  await Promise.all([first, back]);
  assert.equal(h.context.ready("2"), true);
  assert.equal(h.statuses.at(-1)[1], "");
  assert.deepEqual(Array.from(h.painted.at(-1)), ["log", "2"]);
});

test("initial history pagination stays loading and surfaces a failed page", async () => {
  const h = harness();
  const first = h.context.select("2");
  h.respond(0, { more: true });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(h.requests.length, 2);
  assert.equal(h.context.ready("2"), false);
  await h.context.select("1");
  assert.equal(h.context.read("2"), 0);
  const statuses = h.statuses.length;
  h.respond(1, { ok: false });
  await first;
  assert.equal(h.context.ready("2"), false);
  assert.equal(h.statuses.length, statuses);
});

test("closing a session during initial pagination cannot restore it", async () => {
  const h = harness();
  const first = h.context.select("2");
  h.respond(0, { more: true });
  await new Promise(resolve => setImmediate(resolve));
  await h.context.select("1");
  h.context.setSessions(["1", "3"]);
  h.respond(1);
  await first;
  assert.equal(h.context.ready("2"), false);
});

test("separate timelines keep their scroll, draft and action target across a selection", async () => {
  const { context } = harness();
  const Chat = vm.runInContext("Chat", context);
  const calls = [];
  context.post = async (path, body) => {
    calls.push([path, { ...body }]);
    return {ok:true};
  };
  context.isReadOnly = () => false;
  const sessions = vm.runInContext("sessions.of('2').loaded = sessions.of('3').loaded = true; sessions", context);
  function open(){
    const log = {scrollTop:0, scrollHeight:900, clientHeight:400};
    const view = new Chat({querySelector: s => s==="#log" ? log : null}, sessions, {onSelect(){}, onCounts(){}});
    const drafts = new Map(), input = {value:""};
    view.editor = {
      input,
      saveDraft(id){ drafts.set(id, input.value); },
      loadDraft(id){ input.value = drafts.get(id) || ""; },
    };
    view.showTranscriptStatus = view.focusComposer = view.rerenderStructural = () => {};
    return view;
  }
  const left = open(), right = open();
  await left.selectSession("1");
  await right.selectSession("2");
  left.editor.input.value = "draft";
  left.log.scrollTop = 90;
  left.stick = false;
  right.editor.input.value = "other";
  right.log.scrollTop = 300;
  await left.selectSession("3");
  assert.equal(left.editor.input.value, "");
  assert.equal(right.active, "2");
  assert.equal(right.editor.input.value, "other");
  assert.equal(right.log.scrollTop, 300);
  assert.equal(left.stopTurn("1", "run", 9), false);
  await right.stopTurn("2", "enq", 7);
  assert.deepEqual(calls, [["/api/cancel", {klax_id:"2", turn_seq:7}]]);
  await left.selectSession("1");
  assert.equal(left.editor.input.value, "draft");
  assert.equal(left.log.scrollTop, 90);
});
