import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import vm from "node:vm";
import { TurnModel } from "./model.js";
import { pos, decodePos, answerBlock, readPositions, textOf, rowKey } from "./render.js";
import { apiError, syncInterval } from "./base.js";
import { onTouchEnd } from "./scroll.js";
globalThis.document = { getElementById: () => ({ textContent: JSON.stringify({ sync_ms: 250, retry_min_ms: 625, retry_max_ms: 5000 }) }) };

function harness(){
  let now = 0, nextTimer = 0;
  const timers = new Map(), calls = [];
  const log = { scrollTop: 1350, clientHeight: 600, scrollHeight: 2000, style: { overflowY: "auto" } };
  log.getBoundingClientRect = () => ({ top: 0, bottom: log.clientHeight });
  log.scrollBy = (x, y) => { log.scrollTop += y; };
  const col = { offsetHeight: 2000, classList: { add(){}, toggle(){} }, querySelector: () => ({}), querySelectorAll: () => [], replaceChildren: () => calls.push("clear") };
  const logEvents = {}, documentEvents = {};
  log.addEventListener = (name, fn) => { const was = logEvents[name]; logEvents[name] = e => { was?.(e); fn(e); }; };
  const arm = (fn, delay) => { const id = ++nextTimer; timers.set(id, { fn, at: now + delay }); return id; };
  const context = vm.createContext({
    performance: { now: () => now }, window: {innerHeight: 600}, TurnModel, calls, pos, decodePos, answerBlock, readPositions, textOf, rowKey, isReadOnly: () => false, post: (path, body, opts) => context.api(path, { ...opts, body: JSON.stringify(body) }), apiError, syncInterval, fadeOutDivider: () => false,
    document: { visibilityState: "visible", getElementById: id => id === "log" ? log : col, querySelector: () => null,
      addEventListener: (name, fn) => { documentEvents[name] = fn; } },
    onTouchEnd, setTimeout: arm, requestAnimationFrame: fn => arm(fn, 16),
    cancelAnimationFrame(id){ timers.delete(id); },
    clearTimeout(id){ timers.delete(id); },
  });
  const source = ["sessions.js", "chat.js", "app.js"].map(name => readFileSync(new URL(name, import.meta.url), "utf8")
    .replace(/^import .*;\n/gm, "").replace(/^export /gm, "")).join("\n").split("\nconst modules = mountLayout(")[0];
  vm.runInContext(source + `
    refreshStrip = () => {};
    const page = {onSelect: () => refreshStrip(), onCounts: () => refreshStrip(), onHealth(){}};
    const root = {
      get clientHeight(){ return document.getElementById("log").clientHeight; },
      querySelector: s => document.getElementById(s.slice(1)),
      getBoundingClientRect: () => document.getElementById("log").getBoundingClientRect()
    };
    const sessions = new Sessions(page), chat = sessions.chat = new Chat(root, sessions, page);
    let draft = 0; // the composer, which lies below the log
    chat.composer = {getBoundingClientRect: () => ({bottom: root.getBoundingClientRect().bottom + draft})};
    chat.editor = {input:null, saveDraft(){}, loadDraft(){}};
    chat.active = 1; sessions.hold(1).loaded = sessions.hold(2).loaded = true; sessions.of(1).read = 0;
    chat.shownSession = 1;
    globalThis.show = (...bounds) => {
      chat.col.querySelectorAll = () => bounds.map(([top,bottom], i) => ({
        dataset: {pos:String(pos(1,i))}, querySelector: () => null,
        getBoundingClientRect: () => ({top:top-chat.log.scrollTop, bottom:bottom-chat.log.scrollTop})
      }));
      chat.trackRead(true);
      chat.sampleRead();
    };
    globalThis.scroll = (y, manual = true) => {
      chat.log.scrollTop = y;
      chat.sampleRead(manual && chat.readItems);
      chat.scheduleReadProgress();
    };
    globalThis.reportReadActual = sessions.reportRead;
    globalThis.commitLiveActual = chat.commitLive;
    globalThis.rerenderStructuralActual = chat.rerenderStructural;
    sessions.cap = () => { calls.push("cap"); return 0; };
    sessions.reportRead = () => {};
    chat.rerenderStructural = () => calls.push("render");
    chat.commitLive = () => calls.push("animate");
    globalThis.startTurn = () => { sessions.of(1).turns = new TurnModel({ from: "0.-1", groups: [{ key: "t:1:1", ord: "1.0", head: { turn_seq: 1, role: "user", state: "run", read:true } }] }); };
    globalThis.addBlock = text => { const n = sessions.rows(1)[0].blocks.length; sessions.of(1).turns.applyGroup({ key: "t:1:1", ord: "1.0", blocks: { start: n, append: [{ text }] } }); };
  `, context);
  vm.runInContext(source.match(/document.addEventListener\("visibilitychange", \(\) => \{[\s\S]*?\n  \}\);/)[0], context);
  function tick(ms){
    const end = now + ms;
    while(true){
      const due = [...timers.entries()].filter(([, t]) => t.at <= end).sort((a, b) => a[1].at - b[1].at)[0];
      if(!due) break;
      now = due[1].at; timers.delete(due[0]); due[1].fn(now);
    }
    now = end;
  }
  return { log, col, calls, tick, logEvents, documentEvents, run: code => vm.runInContext(code, context) };
}

function touchPane(){
  const h = harness();
  const pane = h.log, classes = new Set(), page = new Set();
  h.run("document").body = { classList: { contains: s => page.has(s) } };
  pane.id = "log";
  pane.isConnected = true;
  pane.scrollHeight = pane.clientHeight;
  pane.closest = selector => selector.includes("#log") ? pane : null;
  pane.removeEventListener = name => { delete h.logEvents[name]; };
  pane.classList = { add: s => classes.add(s), remove: s => classes.delete(s), contains: s => classes.has(s) };
  pane.style = { setProperty(k,v){ this[k] = v; }, removeProperty(k){ delete this[k]; } };
  h.run(readFileSync(new URL("./scroll.js", import.meta.url), "utf8").replace(/^export /gm, "") + "\ninitShortScroll();");
  const point = clientY => ({ clientX: 40, clientY });
  return {
    pane, page, tick: h.tick,
    start(){ h.documentEvents.touchstart({ target:pane, timeStamp:0, touches:[point(100)] }); },
    move(y){ h.logEvents.touchmove({ touches:[point(y)], timeStamp:16, cancelable:false }); },
    end(y){ h.documentEvents.touchend({ type:"touchend", changedTouches:[point(y)], timeStamp:32 }); },
  };
}

test("a flick with only a final coordinate moves a short pane and returns to rest", () => {
  const h = touchPane();
  h.start(); h.end(260);
  assert.match(h.pane.style["--pull"], /^0 [1-9]/);
  h.tick(32);
  assert.equal(h.pane.classList.contains("pulling"), true);
  h.tick(600);
  assert.equal(h.pane.style["--pull"], undefined);
  assert.equal(h.pane.classList.contains("pulling"), false);
});

test("a noncancelable move still gives feedback, while taps and scrollable lists stay native", () => {
  const h = touchPane();
  h.start(); h.move(24);
  assert.match(h.pane.style["--pull"], /^0 -/);
  h.end(24);
  h.start(); h.end(105);
  assert.equal(h.pane.style["--pull"], undefined);
  h.pane.scrollHeight++;
  h.start(); h.end(260);
  assert.equal(h.pane.style["--pull"], undefined);
});

test("a short pane stays still while one of its sections is dragged and dropped", () => {
  const h = touchPane();
  h.page.add("dragging-tab");
  h.start(); h.move(180);
  assert.equal(h.pane.style["--pull"], undefined);
  h.page.delete("dragging-tab");
  h.end(260);
  assert.equal(h.pane.style["--pull"], undefined);
  h.page.add("dragging-tab");
  h.start(); h.end(260);
  assert.equal(h.pane.style["--pull"], undefined);
});

test("near-bottom reading is not bottom-following; fractional bottom and short logs are", () => {
  const h = harness();
  assert.equal(h.run("chat.atBottom()"), false);
  h.log.scrollTop = 1398.5;
  assert.equal(h.run("chat.atBottom()"), true);
  h.col.offsetHeight = 400; h.log.scrollTop = 0;
  assert.equal(h.run("chat.atBottom()"), true);
});

test("a failed read-marker save displays the server error, while success is quiet", async () => {
  const h = harness();
  h.run(`
    sessions.hold(1).read = pos(2, 3);
    showNotice = text => calls.push(text);
    api = async () => ({ ok: false, json: async () => ({ error: { code: "read-save-failed", message: "Не удалось сохранить отметку прочитанного" } }) });
    sessions.flushRead(1);
  `);
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(h.calls, ["Не удалось сохранить отметку прочитанного"]);
  h.calls.length = 0;
  h.run("api = async () => ({ ok: true }); sessions.flushRead(1)");
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(h.calls, []);
});

test("read reports skip positions in flight and confirmed by the server", async () => {
  const h = harness();
  h.run(`
    sessions.hold(1).read = pos(2, 3);
    globalThis.readResponses = [];
    api = (url, opts) => { calls.push(opts); return new Promise(resolve => readResponses.push(resolve)); };
    sessions.flushRead(1); sessions.flushRead(1);
  `);
  assert.equal(h.calls.length, 1);
  assert.equal(h.calls[0].keepalive, true);
  h.run("readResponses[0]({ ok: true })");
  await new Promise(resolve => setImmediate(resolve));
  h.run("sessions.flushRead(1); sessions.flushRead(1)");
  assert.equal(h.calls.length, 1);
});

test("new read progress is sent while an older report is in flight", async () => {
  for(const order of [[0, 1], [1, 0]]){
    const h = harness();
    h.run(`
      globalThis.readResponses = [];
      api = (url, opts) => { calls.push(JSON.parse(opts.body).read_pos); return new Promise(resolve => readResponses.push(resolve)); };
      sessions.hold(1).read = pos(2, 3); sessions.flushRead(1);
      sessions.hold(1).read = pos(2, 4); sessions.flushRead(1);
    `);
    assert.deepEqual(h.calls, ["2.3", "2.4"]);
    for(const i of order){
      h.run(`readResponses[${i}]({ ok: true })`);
      await new Promise(resolve => setImmediate(resolve));
      h.run("sessions.flushRead(1)");
      assert.equal(h.calls.length, 2);
    }
  }
});

test("read reports wait for the live channel and send the latest position on its recovery", async () => {
  const h = harness();
  h.run(`
    sessions.reportRead = reportReadActual;
    sessions.hold(1).read = pos(2, 3);
    globalThis.failRead = true;
    api = (url, opts) => {
      calls.push(JSON.parse(opts.body).read_pos);
      return failRead ? Promise.reject(new Error("offline")) : Promise.resolve({ ok: true });
    };
    sessions.flushRead(1);
  `);
  await new Promise(resolve => setImmediate(resolve));
  h.run("sessions.onHealth(false); sessions.hold(1).read = pos(2, 4); sessions.reportRead(1)");
  h.tick(60000);
  assert.deepEqual(h.calls, ["2.3"]);
  h.run("failRead = false; sessions.onHealth(true)");
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(h.calls, ["2.3", "2.4"]);
  h.run("sessions.onHealth(true)");
  h.tick(60000);
  assert.equal(h.calls.length, 2);
});

test("a failed read holds later progress until the next live response", async () => {
  const h = harness();
  h.run(`
    sessions.reportRead = reportReadActual;
    showNotice = () => {};
    sessions.hold(1).read = pos(2, 3);
    api = async (url, opts) => { calls.push(JSON.parse(opts.body).read_pos); return { ok: false, status: 503 }; };
    sessions.flushRead(1);
  `);
  await new Promise(resolve => setImmediate(resolve));
  h.run("sessions.hold(1).read = pos(2, 4); sessions.reportRead(1)");
  h.tick(60000);
  assert.deepEqual(h.calls, ["2.3"]);
  h.run("sessions.onHealth(true)");
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(h.calls, ["2.3", "2.4"]);
});

for(const [status, retries] of [[408, true], [429, true], [503, true], [400, false], [401, false], [404, false]]){
  test(`read reports ${retries ? "retry" : "stop after"} HTTP ${status}`, async () => {
    const h = harness();
    h.run(`
      sessions.reportRead = reportReadActual;
      showNotice = () => {};
      sessions.hold(1).read = pos(2, 3);
      api = async () => { calls.push("read"); return { ok: false, status: ${status} }; };
      sessions.flushRead(1);
    `);
    await new Promise(resolve => setImmediate(resolve));
    h.tick(60000);
    assert.equal(h.calls.length, 1);
    h.run("sessions.onHealth(true)");
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(h.calls.length, retries ? 2 : 1);
  });
}

test("forgetting a session stops pending and in-flight read retries", async () => {
  for(const pending of [true, false]){
    const h = harness();
    h.run(`
      sessions.reportRead = reportReadActual;
      sessions.hold(1).read = pos(2, 3);
      api = () => { calls.push("read"); return new Promise((_, reject) => { globalThis.rejectRead = reject; }); };
      sessions.flushRead(1);
    `);
    if(pending){
      h.run('rejectRead(new Error("offline"))');
      await new Promise(resolve => setImmediate(resolve));
    }
    h.run("sessions.forget(1)");
    if(!pending){
      h.run('rejectRead(new Error("offline"))');
      await new Promise(resolve => setImmediate(resolve));
    }
    h.run("sessions.onHealth(true)");
    await new Promise(resolve => setImmediate(resolve));
    assert.deepEqual(h.calls, ["read"]);
  }
});

test("hiding the browser tab flushes every session's pending read progress", async () => {
  const h = harness();
  h.run(`
    sessions.reportRead = reportReadActual;
    sessions.hold(1).read = pos(2, 3); sessions.reportRead(1);
    sessions.hold(2).read = pos(4, 0); sessions.reportRead(2);
    sessions.hold(3).read = sessions.hold(3).saved = pos(1, 0);
    sessions.hold(4).read = sessions.hold(4).sending = pos(1, 0);
    chat.active = 2; chat.stick = false;
    api = async (url, opts) => { calls.push(opts); return { ok: true }; };
    document.visibilityState = "hidden";
  `);
  h.documentEvents.visibilitychange();
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(h.calls.map(opts => JSON.parse(opts.body).klax_id), [1, 2]);
  assert.ok(h.calls.every(opts => opts.keepalive));
  h.tick(60000);
  h.documentEvents.visibilitychange();
  assert.equal(h.calls.length, 2);
});

test("read reports collect the latest position for 250 ms and allow an immediate flush", async () => {
  const h = harness();
  h.run(`
    sessions.reportRead = reportReadActual;
    sessions.hold(1).read = pos(2, 3);
    api = async (url, opts) => { calls.push(JSON.parse(opts.body).read_pos); return { ok: true }; };
    sessions.reportRead(1);
  `);
  h.tick(200);
  h.run("sessions.hold(1).read = pos(2, 4); sessions.reportRead(1)");
  h.tick(49);
  assert.deepEqual(h.calls, []);
  h.tick(1);
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(h.calls, ["2.4"]);
  h.run("sessions.hold(1).read = pos(3, 0); sessions.reportRead(1)");
  h.tick(100);
  h.run("sessions.flushRead(1)");
  await new Promise(resolve => setImmediate(resolve));
  h.tick(250);
  h.run("sessions.flushRead(1)");
  assert.deepEqual(h.calls, ["2.4", "3.0"]);
});

test("bottom jump animates to settled geometry and has no persistent scroll lock", () => {
  const h = harness();
  h.run("chat.toggleToBottom = () => {}; chat.jumpToBottom()");
  assert.equal(h.log.scrollTop, 1350);
  h.tick(100);
  assert.ok(h.log.scrollTop > 1350 && h.log.scrollTop < 1400);
  h.col.offsetHeight = 2100;
  h.tick(200);
  assert.equal(h.log.scrollTop, 1500);
  assert.equal(h.run("chat.bottomJumpFrame"), 0);
  assert.equal(h.run("chat.stick"), true);
  assert.equal(h.log.style.overflowY, "auto");
});

test("new gesture cancels a bottom animation without pulling the reader back", () => {
  const h = harness();
  h.run("chat.toggleToBottom = () => {}; chat.jumpToBottom()");
  h.tick(80);
  h.run("chat.releaseBottomJump()");
  h.log.scrollTop = 1200;
  h.tick(300);
  assert.equal(h.log.scrollTop, 1200);
  assert.equal(h.run("chat.stick"), false);
  assert.equal(h.run("chat.bottomJumpFrame"), 0);
});

test("live updates wait for the jump and resume when it ends", () => {
  const h = harness();
  h.run("chat.toggleToBottom = () => {}; chat.jumpToBottom(); chat.scheduleLiveRerender(chat.active)");
  h.tick(100);
  assert.equal(h.calls.includes("animate"), false);
  h.tick(200);
  assert.ok(h.calls.includes("animate"));
});

test("system motion preferences do not disable smooth scrolling", () => {
  const h = harness();
  h.run("matchMedia = () => ({ matches: true }); chat.toggleToBottom = () => {}; chat.jumpToBottom()");
  h.tick(16);
  assert.equal(h.log.scrollTop, 1350);
  assert.notEqual(h.run("chat.bottomJumpFrame"), 0);
  h.tick(112);
  assert.ok(h.log.scrollTop > 1350 && h.log.scrollTop < 1400);
  h.tick(160);
  assert.equal(h.log.scrollTop, 1400);
  assert.equal(h.run("chat.bottomJumpFrame"), 0);
});

test("session reset cancels the pending bottom animation", () => {
  const h = harness();
  h.run("chat.toggleToBottom = () => {}; chat.jumpToBottom(); chat.resetReadScroll()");
  h.tick(300);
  assert.equal(h.log.scrollTop, 1350);
  assert.equal(h.run("chat.bottomJumpFrame"), 0);
});

test("content behind the floating header stays unread until its start is visible", () => {
  const h = harness();
  h.run(`
    chat.viewport.getBoundingClientRect = () => ({ top: 52, bottom: 600 });
    startTurn(); addBlock("answer"); show([1360,1460]);
  `);
  h.tick(2000);
  assert.equal(h.run("sessions.unread(1)"), 1);
  h.run("scroll(1300)");
  h.tick(1600);
  assert.equal(h.run("sessions.unread(1)"), 0);
});

test("a visible answer above the queue ages independently of later blocks", () => {
  const h = harness();
  h.run('startTurn(); addBlock("first"); show([1360,1400])');
  h.tick(1000);
  h.run('addBlock("second"); show([1360,1400],[1400,1460])');
  h.tick(599);
  assert.equal(h.run("sessions.hold(1).read"), 0);
  h.tick(1);
  assert.equal(h.run("sessions.hold(1).read"), pos(1,0));
  h.tick(1000);
  assert.equal(h.run("sessions.hold(1).read"), pos(1,1));
  assert.deepEqual(h.calls, ["animate","animate"]);
});

function badgeHarness(){
  const h = harness();
  h.run(`
    startTurn();
    globalThis.counts = [];
    refreshStrip = () => counts.push(badgeCount(1));
    globalThis.arrive = () => {
      const start = sessions.rows(1)[0].blocks.length;
      sessions.applySessionEvents(1, [{group:{key:"t:1:1",ord:"1.0",blocks:{start,append:[{text:"answer"}]}}}]);
      refreshStrip();
    };
  `);
  return h;
}

test("short live replies never flash a badge, including a stream longer than the delay", () => {
  const h = badgeHarness();
  for(let i=0; i<7; i++){
    h.run('arrive(); show(...sessions.rows(1)[0].blocks.map(()=>[1400,1500]))');
    assert.ok(h.run("sessions.unread(1)") > 0);
    h.tick(600);
  }
  h.tick(3000);
  assert.equal(h.run("sessions.hold(1).read"), pos(1,6));
  assert.ok(h.run("counts.every(n => n === 0)"));
});

test("the oldest remaining unread sets the deadline even as more blocks arrive", () => {
  const h = badgeHarness();
  h.run('arrive(); show([1400,1450])');
  h.tick(1000);
  h.run('arrive(); show([1400,1450],[2100,2300])');
  h.tick(2100);
  assert.equal(h.run("sessions.hold(1).read"), pos(1,0));
  h.run('arrive(); show([1400,1450],[2100,2300],[2300,2400])');
  h.tick(299);
  assert.ok(h.run("counts.every(n => n === 0)"));
  h.tick(1);
  assert.equal(h.run("counts.at(-1)"), 2);
  assert.equal(h.run("sessions.unread(1)"), 2);
  h.run("arrive()");
  assert.equal(h.run("counts.at(-1)"), 3);
});

test("existing unread, background sessions and covered chats never lose a badge", () => {
  for(const setup of ['addBlock("existing")','chat.active = 2','chat.setCovered(true)','document.visibilityState = "hidden"']){
    const h = badgeHarness();
    h.run(setup + "; arrive()");
    assert.equal(h.run("counts.at(-1)"), h.run("sessions.unread(1)"));
  }
});

test("leaving the visible chat reveals unread immediately and cancels its timer", () => {
  for(const how of ["hide", "cover", "switch"]){
    const h = badgeHarness();
    h.run("arrive(); show([1400,1500])");
    h.tick(800);
    assert.equal(h.run("counts.at(-1)"), 0);
    if(how === "hide"){
      h.run('document.visibilityState = "hidden"');
      h.documentEvents.visibilitychange();
    } else if(how === "cover") h.run("chat.setCovered(true)");
    else h.run("chat.leaveActive(); refreshStrip()");
    assert.equal(h.run("counts.at(-1)"), 1);
    const updates = h.run("counts.length");
    h.tick(3000);
    assert.equal(h.run("counts.length"), updates);
    assert.equal(h.run("sessions.hold(1).read"), 0);
  }
});

test("navigation targets the first unread block when the line still marks the batch start", () => {
  const h = harness();
  h.run(`
    startTurn(); addBlock("first"); addBlock("next");
    chat.dividerAfter = sessions.hold(1).read;
    show([1360,1400],[1400,1460]);
  `);
  assert.equal(h.run('chat.unreadTarget("line")'), "line");
  h.run("sessions.hold(1).read = pos(1,0); show([1360,1400],[1400,1460])");
  assert.equal(h.run('chat.unreadTarget("line").getBoundingClientRect().top'), 50);
});

test("inertial scroll, held touch and live motion defer the divider change", () => {
  const h = harness();
  h.run('startTurn(); addBlock("answer"); show([1360,1400]); chat.readTouching = true');
  for(let i = 0; i < 40; i++){
    h.run("chat.scheduleReadProgress()"); h.tick(50);
    assert.deepEqual(h.calls, []);
  }
  h.tick(160);
  assert.equal(h.run("sessions.hold(1).read"), 0);
  h.run("chat.readTouching = false; chat.liveBusy = true; chat.scheduleReadProgress()"); h.tick(500);
  assert.deepEqual(h.calls, []);
  h.run("chat.liveBusy = false; chat.flushReadProgress()");
  assert.deepEqual(h.calls, ["animate"]);
});

test("a tall answer needs both edges in either order, never the middle", () => {
  for(const [from,to] of [[20,1360],[1360,20]]){
    const h = harness();
    h.log.scrollTop = from;
    h.run('startTurn(); addBlock("long"); show([30,1940])');
    h.tick(5000);
    assert.equal(h.run("sessions.hold(1).read"), 0);
    h.run("scroll("+to+")");
    h.tick(1599);
    assert.equal(h.run("sessions.hold(1).read"), 0);
    h.tick(1);
    assert.equal(h.run("sessions.hold(1).read"), pos(1,0));
  }
});

test("a fast wheel scroll counts an event crossed before the passive listener runs", () => {
  for(const delayed of [false,true]){
    const h = harness();
    h.log.onscrollend = null;
    h.log.scrollTop = 0;
    h.run('chat.bindNavigation(chat.log); startTurn(); addBlock("passed"); show([700,800])');
    h.log.scrollTop = 1100;
    h.logEvents.wheel();
    h.logEvents.scroll();
    if(delayed) h.tick(300);
    h.run("chat.sampleRead(chat.gestureItems); chat.scheduleReadProgress()");
    h.tick(200);
    assert.equal(h.run("sessions.hold(1).read"), 0);
    h.logEvents.scrollend();
    h.tick(200);
    assert.equal(h.run("sessions.hold(1).read"), pos(1,0));
  }
});

test("a fling counts only events crossed by the user after arrival", () => {
  for(const manual of [true,false]){
    const h = harness();
    h.log.scrollTop = 0;
    h.run('startTurn(); addBlock("skipped"); show([700,800]); scroll(1100,'+manual+')');
    h.tick(200);
    assert.equal(h.run("sessions.hold(1).read"), manual ? pos(1,0) : 0);
    h.run('addBlock("above"); show([700,800],[820,900]); scroll(1250)');
    h.tick(3000);
    assert.equal(h.run("sessions.unread(1)"), manual ? 1 : 2);
    h.run("scroll(400)");
    h.tick(1600);
    assert.equal(h.run("sessions.unread(1)"), 0);
  }
});

test("a manual arrival at the bottom dismisses earlier events but not a late insert", () => {
  const h = harness();
  h.run('chat.bindNavigation(chat.log); startTurn(); addBlock("above"); show([200,400])');
  h.logEvents.wheel();
  h.run('addBlock("arrived during scroll"); show([200,400],[410,500])');
  h.log.scrollTop = 1400;
  h.logEvents.wheel();
  h.run('chat.sampleRead(chat.gestureItems); chat.scheduleReadProgress()');
  h.tick(2000);
  assert.equal(h.run("sessions.hold(1).read"), pos(1,0));
  assert.equal(h.run("sessions.unread(1)"), 1);
  h.run("scroll(1390); scroll(1400)");
  h.tick(200);
  assert.equal(h.run("sessions.unread(1)"), 0);
});

test("a single passive wheel event can observe a scroll that already reached the bottom", () => {
  const h = harness();
  h.run('chat.bindNavigation(chat.log); startTurn(); addBlock("above"); show([200,400])');
  h.log.scrollTop = 1400;
  h.logEvents.wheel();
  h.run("chat.sampleRead(chat.gestureItems); chat.scheduleReadProgress()");
  h.tick(200);
  assert.equal(h.run("sessions.unread(1)"), 0);
  assert.equal(h.run("chat.gestureItems"), null);
});

test("only deliberate bottom navigation dismisses an unseen start", () => {
  for(const manual of [true,false]){
    const h = harness();
    h.run('startTurn(); addBlock("above"); show([200,400]); chat.toggleToBottom = () => {}');
    h.run(manual ? "chat.jumpToBottom()" : "scroll(1400,false)");
    h.tick(2400);
    assert.equal(h.run("sessions.unread(1)"), manual?0:1);
  }
});

test("touch release on another surface clears a multi-touch gesture", () => {
  const h = harness();
  h.run('chat.initReadTouch(document.getElementById("log"))');
  h.logEvents.touchstart({ target: { addEventListener(){} } });
  h.documentEvents.touchend({ type: "touchend", touches: [{}] });
  assert.equal(h.run("chat.readTouching"), true);
  h.documentEvents.touchend({ type: "touchend", touches: [] });
  assert.equal(h.run("chat.readTouching"), false);
  h.tick(200);
  assert.deepEqual(h.calls, []);
});

test("a touch ends for the reader even if its message was rendered anew under the finger", () => {
  const h = harness(), message = new EventTarget();
  h.run('chat.initReadTouch(document.getElementById("log"))');
  h.logEvents.touchstart({ target: message });
  message.dispatchEvent(Object.assign(new Event("touchend"), { touches: [] }));
  assert.equal(h.run("chat.readTouching"), false);
});

test("a new text in the place of a seen one starts its own reading", () => {
  const h = harness();
  h.run(`
    sessions.hold(1).read = 0;
    globalThis.fill = (text, top, bottom) => {
      const el = { dataset: { pos: String(pos(1,0)) }, textContent: text, querySelector: () => null, getBoundingClientRect: () => ({ top, bottom }) };
      chat.col.querySelectorAll = () => [el];
      chat.trackRead(true);
      chat.sampleRead();
    };
    fill("short", 100, 200);
  `);
  h.tick(1500);
  h.run('fill("short", 100, 200)'); // rendered anew, the text goes on being read
  h.tick(99);
  assert.equal(h.run("chat.readItems.get(pos(1,0)).done"), undefined);
  h.run('fill("long", 100, 900)');
  h.tick(5000);
  assert.equal(h.run("chat.readItems.get(pos(1,0)).done"), undefined);
});

test("reading finished while its history was refreshed is reported afterwards", () => {
  const h = harness();
  h.run(`
    startTurn(); addBlock("a"); sessions.rows(1)[0].state = "done"; sessions.hold(1).read = pos(1,-1);
    sessions.of(1).refreshing = 1;
    chat.readItems = new Map([[pos(1,0), { done: true, el: { getBoundingClientRect: () => ({ top: 10, bottom: 20 }) } }]]);
    chat.flushReadProgress();
  `);
  assert.equal(h.run("sessions.hold(1).read"), pos(1,-1));
  h.run("sessions.of(1).refreshing = 0; chat.up = { classList: { toggle(){} } }; chat.resumeRead()");
  h.tick(200);
  assert.equal(h.run("sessions.hold(1).read"), pos(1,0));
});

test("hiding a page or covering a chat interrupts dwell without marking the tail", () => {
  for(const hide of [true,false]){
    const h = harness();
    h.log.scrollTop = 1400;
    h.run('startTurn(); addBlock("answer"); show([1500,1700])');
    h.tick(1000);
    if(hide){
      h.run('document.visibilityState = "hidden"');
      h.documentEvents.visibilitychange();
    } else h.run("chat.setCovered(true)");
    h.tick(2000);
    assert.equal(h.run("sessions.hold(1).read"), 0);
    h.run('document.visibilityState = "visible"; chat.setCovered(false); chat.sampleRead()');
    h.tick(1599);
    assert.equal(h.run("sessions.hold(1).read"), 0);
    h.tick(1);
    assert.equal(h.run("sessions.hold(1).read"), pos(1,0));
  }
});

test("on a shifted page the reading goes by its part in sight", () => {
  const shift = 334;
  for(const origin of [shift, 0]){ // WebKit measures from the visible part, other engines from the page
    const seen = shift - origin, h = harness();
    h.log.scrollTop = 0;
    h.log.getBoundingClientRect = () => ({top:50 - origin, bottom:790 - origin});
    h.run(`
      window.visualViewport = {pageTop:${shift}, height:460};
      document.documentElement = {getBoundingClientRect:() => ({top:${-origin}})};
      startTurn(); addBlock("above the screen"); show([${seen - 200},${seen - 100}]);
    `);
    h.tick(3000);
    assert.equal(h.run("sessions.hold(1).read"), 0);
    h.run(`show([${seen + 60},${seen + 400}])`);
    h.tick(3000);
    assert.equal(h.run("sessions.hold(1).read"), pos(1,0));
  }
});

test("while the composer has the focus, the app takes the part of the page above the on-screen keyboard", () => {
  const h = harness();
  h.run(`
    const on = {}, listen = name => ({addEventListener: (type, fn) => { on[name + " " + type] = fn; }});
    const input = {...listen("input"), focus: options => calls.push(options)};
    window.visualViewport = {...listen("view"), pageTop:0, height:852, scale:1};
    document.body = {clientHeight:852, clientWidth:393};
    document.addEventListener = listen("page").addEventListener;
    chat.editor.input = input;
    const stored = {};
    globalThis.localStorage = {getItem: key => stored[key] ?? null, setItem(key, value){ stored[key] = value; }};
    let last = [];
    chat.lift = (app, margins, start, lead) => { last = [margins, start === undefined ? "the next frame" : start - performance.now(), ...lead ? [lead] : []]; };
    globalThis.fire = (event, view = {}, focused = true) => {
      Object.assign(window.visualViewport, view);
      document.activeElement = focused ? input : null;
      last = [];
      on[event]?.({timeStamp:performance.now()});
      return last;
    };
    globalThis.seen = () => last;
    initKeyboard({});
  `);
  const room = (above, below) => `${above}px max(0px, ${below}px - env(safe-area-inset-bottom, 0px))`, late = -35;
  const play = (steps, plain = value => JSON.parse(JSON.stringify(value))) => {
    for(const [event, view, focused, want] of steps)
      assert.deepEqual(plain(h.run(`fire(${JSON.stringify(event)}, ${JSON.stringify(view)}, ${focused})`)), want, event);
  };
  h.tick(1000);
  play([
    ["input focus", {}, true, []],                                 // it has not been seen yet
    ["view resize", {height:482}, true, [room(0, 370), late]],
    ["view scroll", {pageTop:40}, true, [room(40, 330), late]],    // the browser has shifted the page after all
    ["view scroll", {pageTop:-20}, true, [room(0, 370), late]],
    ["view resize", {pageTop:0, scale:2}, true, ["", late]],       // zoomed in, the page is left to the browser
    ["view resize", {scale:1}, true, [room(0, 370), late]],
    ["input blur", {}, false, ["", "the next frame"]],             // its own button has closed it
    ["view resize", {height:852}, false, []],
    ["input focus", {}, true, [room(0, 370), 12]],                 // the same as the last time
    ["view resize", {height:482}, true, []],
    ["view resize", {height:444}, true, [room(0, 408), late]],     // a taller one after all
    ["page pointerup", {}, true, []],
    ["input blur", {}, false, ["", "the next frame", 49]],         // a tap on the page is about to close it
    ["view resize", {height:400}, false, []],                      // it serves another field
  ]);
  h.tick(1000);
  play([
    ["input focus", {height:444}, true, [room(0, 408), 12]],
    ["page pointerdown", {}, true, []],
    ["input blur", {}, false, ["", "the next frame", 49]],         // the message is being sent before the finger leaves
  ]);
  assert.deepEqual(h.run("JSON.parse(localStorage.getItem('klax_keyboard'))[393]"), 408);
  h.run("document.body.clientWidth = 852");
  play([["input focus", {height:852}, true, []], ["input blur", {}, false, []]]); // on its side the phone has another one
  h.run("document.body.clientWidth = 393; input.readOnly = true");
  play([["input focus", {}, true, []], ["input blur", {}, false, []]]); // locked while its message is being sent
  h.run("input.readOnly = false");
  play([["input focus", {}, true, [room(0, 408), 12]]]);
  h.tick(1000);
  assert.equal(h.run("seen()[0]"), ""); // a keyboard of its own covers nothing
  play([["input blur", {}, false, []], ["input focus", {}, true, []]]);
  // Both ends of a tap ask not to scroll to the field.
  h.run(`fire("input mousedown"); fire("input click"); fire("input mousedown", {scale:2})`);
  h.run(`input.readOnly = true; fire("input click", {scale:1})`);
  assert.deepEqual(JSON.parse(JSON.stringify(h.calls)), [{preventScroll:true}, {preventScroll:true}]);
});

// The content is `content` px high, the log 600, over the keyboard 264. What is animated is seen where its way ends.
function lifting(from, content = 2000){
  const h = harness();
  h.run(`
    globalThis.Range = class {};
    chat.col.children = [];
    chat.col.offsetHeight = ${content};
    let scrolled = ${from}, room = 0, aim; // of a smooth scroll, which a write ends
    Object.defineProperty(chat.log, "scrollTop", {
      get: () => scrolled,
      set(y){ aim = undefined; scrolled = Math.max(0, Math.min(y, chat.col.offsetHeight + room - chat.log.clientHeight)); }, // a browser keeps it within the range
    });
    chat.log.scrollTo = ({top}) => { aim = top; };
    chat.col.style = {set marginBottom(value){ room = value ? 800 : 0; chat.log.scrollTop = scrolled; }};
    const last = value => Number(/-?[\\d.]+/.exec(value)), box = root.getBoundingClientRect, ways = new Set();
    const animate = el => (frames, {duration}) => {
      const steps = frames.map(({transform, offset}) => [Math.round(offset * duration), last(transform)]), way = {el, from:steps[0][1], to:steps.at(-1)[1], steps, startTime:null,
        play(){ ways.add(way); }, cancel(){ ways.delete(way); way.startTime = null; }, get playState(){ return ways.has(way) ? "running" : "idle"; }};
      way.play();
      return way;
    };
    const at = el => [...ways].filter(way => way.el === el).reduce((sum, way) => sum + way.to, 0);
    root.getBoundingClientRect = () => { const {top, bottom} = box(), y = at(root); return {top:top + y, bottom:bottom + y}; };
    const composer = {offsetHeight:60, getBoundingClientRect:() => ({bottom:box().bottom + draft + at(composer)})};
    chat.col.getBoundingClientRect = () => { const top = at(root) + at(chat.log) + at(chat.col) - scrolled; return {top, bottom:top + chat.col.offsetHeight}; };
    chat.down = {classList:{toggle(name, on){ chat.down.hidden = on; }}};
    chat.up = {classList:{toggle(){}, add(){}}};
    const names = new Map([[root, "chat"], [chat.log, "log"], [chat.col, "text"], [composer, "composer"], [chat.down, "down"], [chat.up, "up"]]);
    for(const el of names.keys()) el.animate = animate(el);
    chat.editor.input = {clientHeight:46, scrollTop:0};
    initCompose = () => chat.editor;
    window.addEventListener = showNotice = () => {};
    bindButtonActivation = (button, press) => { button.press = press; };
    chat.status = {querySelector:() => ({addEventListener(){}})};
    ResizeObserver = class { constructor(fn){ this.fn = fn; } observe(el){ if(el === chat.log) globalThis.follow ??= () => this.fn([{target: el}]); } disconnect(){} };
    chat.mount(composer);
    const app = {querySelector:() => null, classList:{add(){}, remove(){}}, style:{set marginBlock(value){
      chat.log.clientHeight = value ? 264 : 600;
      chat.log.scrollTop = scrolled;
    }}};
    chat.stick = chat.atBottom();
    chat.toggleToBottom();
    globalThis.lift = (on, lead) => { chat.lift(app, on ? "room" : "", on ? 0 : undefined, lead); return [...ways].map(({el, from, to}) => [names.get(el), from, to]); };
    globalThis.finish = () => { [...ways].find(way => way.onfinish).onfinish(); };
    globalThis.state = () => [chat.log.scrollTop, chat.log.clientHeight, ways.size, chat.lifting];
  `);
  const plain = code => JSON.parse(JSON.stringify(h.run(code)));
  // The browser scrolls to its aim, or a part of the way.
  const glide = (part = 1) => {
    h.run(`scrolled += ((aim ?? scrolled) - scrolled) * ${part}`);
    h.logEvents.scroll();
    if(part === 1) h.logEvents.scrollend();
  };
  const land = () => { h.run("finish()"); if(h.run("aim") !== undefined) glide(); return plain("state()"); };
  return Object.assign(h, {lift: (on, lead) => plain(`lift(${on}, ${lead})`), glide, land,
    touch: () => h.logEvents.touchstart({target:{addEventListener(){}}}),
    release: () => h.documentEvents.touchend({type:"touchend", touches:[]}),
    pull(y){ h.log.scrollTop += y; h.logEvents.scroll(); }});
}
const alone = [["composer", -336, 0], ["down", -336, 0], ["up", -336, 0]]; // the buttons keep to the composer

test("the last line in sight goes up along with the composer, and comes down once the keyboard has gone", () => {
  for(const [from, up] of [[900, 1236], [1300, 1636], [1390, 1726], [1400, 1736]]){ // the last one is the end
    const h = lifting(from);
    assert.deepEqual(h.lift(true), [["composer", 0, -336], ["chat", 0, -336]]);
    assert.deepEqual([h.log.scrollTop, h.log.clientHeight], [from, 600]); // on the way the chat has its full height
    assert.deepEqual(h.land(), [up, 264, 0, null]);
    assert.deepEqual(h.lift(false), alone);
    h.logEvents.scroll();
    assert.deepEqual([h.log.scrollTop, h.log.clientHeight], [up, 600]); // the text hangs where it was
    h.run("finish()");
    assert.deepEqual([h.log.scrollTop, h.run("aim"), h.run("chat.stick")], [up, from, from === 1400]);
    h.glide(.5);
    assert.deepEqual([h.log.scrollTop, h.run("chat.stick"), h.run("chat.place()"), h.run("chat.down.hidden")], [from + 168, from === 1400, from, from === 1400]);
    h.glide();
    assert.deepEqual([JSON.parse(JSON.stringify(h.run("state()"))), h.run("room")], [[from, 600, 0, null], 0]);
  }
});

test("the end of the way counts once even if the browser reports it twice", () => {
  const h = lifting(900);
  h.run("globalThis.twice = () => { const {onfinish} = [...ways].find(way => way.onfinish); onfinish(); onfinish(); }");
  h.lift(true); h.run("twice()");
  assert.equal(h.log.scrollTop, 1236);
  h.lift(false); h.run("twice()"); h.glide();
  assert.deepEqual([h.log.scrollTop, h.run("chat.lifting")], [900, null]);
});

test("after a tap on the page the composer waits for the keyboard, and the tapped message for the chat", () => {
  const h = lifting(900), steps = () => JSON.parse(JSON.stringify(h.run("[...ways].map(way => way.steps)")));
  h.lift(true);
  assert.deepEqual(steps(), Array(2).fill([[0, 0], [300, -336]]));
  h.land();
  h.run(`
    const has = new Set(), msg = {classList:{contains:name => has.has(name), add:name => has.add(name), remove:name => has.delete(name)}};
    chat.log.querySelectorAll = () => has.size ? [msg] : [];
    globalThis.tap = () => { chat.showActions(msg); return has.size; };
  `);
  h.lift(false);
  assert.deepEqual(steps(), Array(3).fill([[0, -336], [300, 0], [390, 0]])); // it is gone a little later
  h.land(); h.lift(true); h.land(); h.lift(false, 49);
  assert.deepEqual(steps(), Array(3).fill([[0, -336], [49, -336], [349, 0], [439, 0]]));
  assert.equal(h.run("tap()"), 0);
  h.run("for(const way of ways) way.startTime = 50; chat.lifting.move(chat.composer)");
  assert.deepEqual([...h.run("[...ways].map(way => way.startTime)")], Array(4).fill(50)); // the former draft of another session joins in
  h.run("finish()");
  assert.equal(h.run("has.size"), 0);
  h.glide();
  assert.deepEqual([h.log.scrollTop, h.run("has.size")], [900, 1]);
  assert.equal(h.run("tap()"), 0); // at rest it changes at once
});

test("a text that hangs or comes down gives way to the finger and to a cut", () => {
  const start = from => { const h = lifting(from); h.lift(true); h.land(); h.lift(false); return h; };
  // From the end of the chat or 500 px above it, the finger moves the text by so many px and lets it coast for so many
  // more. It stays there, but not past the end.
  for(const [from, way, coast, want] of [[900, 0, 0, 900], [900, -150, 0, 1086], [900, 100, 0, 1336], [900, 300, 0, 1400], [900, -100, -500, 636],
                                         [1400, 0, 0, 1400], [1400, -150, 0, 1400], [1400, -150, -400, 1186], [1400, 60, 0, 1400]])
    for(const early of [true, false]){ // before the keyboard has gone and after
      const h = start(from), coasting = on => h.run(`chat.readScrolling = ${on}`);
      if(!early) h.run("finish()");
      h.touch();
      if(!early) h.run("aim = undefined"); // stopped
      if(way) h.pull(way);
      if(early) h.run("finish()");
      assert.equal(h.run("aim"), undefined);
      if(coast) coasting(true);
      h.release();
      if(coast){ assert.equal(h.run("aim"), undefined); h.pull(coast); coasting(false); h.logEvents.scrollend(); }
      if(h.run("chat.lifting")) h.glide();
      assert.deepEqual([h.log.scrollTop, h.run("chat.lifting"), h.run("room")], [want, null, 0], [from, way, coast, early].join());
    }
  const touched = start(900); // the finger only rests, and what then goes out of sight below has not been passed by the reader
  touched.run("finish()"); touched.touch(); touched.release();
  touched.run("chat.readItems = new Map([[1, {el:{getBoundingClientRect:() => ({top:1700 - chat.log.scrollTop, bottom:1780 - chat.log.scrollTop})}}]]); chat.sampleRead()");
  touched.glide();
  assert.deepEqual([touched.log.scrollTop, touched.run("chat.readItems.get(1).done")], [900, undefined]);
  // The scroll is cut short and no news of it comes, or the news of its end does not.
  const cut = start(900);
  cut.run("finish()"); cut.glide(.5);
  cut.tick(999);
  assert.equal(cut.log.scrollTop, 1068);
  cut.tick(1);
  assert.deepEqual([cut.log.scrollTop, cut.run("chat.lifting")], [900, null]);
  // Not under the finger, even if a dialog or another session has taken the touch away from the reader.
  const held = start(900);
  held.run("finish()"); held.touch(); held.tick(5000);
  assert.equal(held.log.scrollTop, 1236);
  held.run("chat.resetReadScroll()"); held.release(); held.tick(1000);
  assert.deepEqual([held.log.scrollTop, held.run("chat.lifting")], [900, null]);
});

test("a jump to the end counts as read while the keyboard is on its way", () => {
  const h = harness();
  h.run(`
    chat.toggleToBottom = () => {};
    chat.lifting = {};
    chat.readItems = new Map([[1, {el:{getBoundingClientRect:() => ({top:-300, bottom:-200})}}]]);
    chat.jumpToBottom();
  `);
  h.tick(100);
  assert.equal(h.run("chat.readItems.get(1).done"), undefined);
  h.tick(3000);
  assert.equal(h.run("chat.readItems.get(1).done"), true);
});

test("a finger reads on while the keyboard is on its way", () => {
  // 500 px lead to the end, or 164 while the text hangs. What the keyboard has pushed out at the top does not count.
  for(const [on, way, done, from = 900] of [[true, 0, []], [true, 200, [2]], [true, 500, [1, 2, 3]], [false, 0, []], [false, 100, []], [false, 200, [1, 2, 3]],
                                            [false, 20, [1, 2, 3], 1200]]){ // here it hangs beyond the end already
    const h = lifting(from);
    if(!on){ h.lift(true); h.land(); }
    h.lift(on);
    h.run(`
      const item = (top, bottom) => ({el:{getBoundingClientRect:() => { const y = at(root) - chat.log.scrollTop; return {top:top + y, bottom:bottom + y}; }}});
      chat.readItems = new Map([[1, item(1000, 1080)], [2, item(1300, 1380)], [3, item(1880, 1960)]]);
      globalThis.read = () => [...chat.readItems].filter(([, item]) => item.done).map(([n]) => n);
    `);
    h.touch(); h.pull(way / 2); h.run("chat.sampleRead()"); h.pull(way / 2); h.release();
    h.touch(); h.pull(-40); h.release(); // once more, and back
    h.tick(200);
    assert.deepEqual([...h.run("read()")], done);
    h.land();
    h.tick(200);
    assert.deepEqual([...h.run("read()")], done);
  }
  // On the way back from beyond the end nothing has been reached, however the browser divides it.
  for(const moves of [[-200], [-20, -180]]){
    const h = lifting(1200);
    h.lift(true); h.land(); h.lift(false);
    h.run("chat.readItems = new Map([[1, {el:{getBoundingClientRect:() => ({top:1000 - chat.log.scrollTop, bottom:1080 - chat.log.scrollTop})}}]])");
    h.touch(); moves.forEach(h.pull); h.release();
    assert.deepEqual([h.log.scrollTop, h.run("chat.readItems.get(1).done")], [1336, undefined]);
  }
});

test("the end of the way leaves a smooth scroll alone", () => {
  const h = lifting(900);
  h.lift(true); h.land(); h.lift(false);
  h.run(`
    chat.drop(); // the way to the unread line begins at the place of the text
    const {get, set} = Object.getOwnPropertyDescriptor(chat.log, "scrollTop");
    Object.defineProperty(chat.log, "scrollTop", {get, set(y){ calls.push(y); set(y); }});
    const {set:lay} = Object.getOwnPropertyDescriptor(app.style, "marginBlock");
    Object.defineProperty(app.style, "marginBlock", {set(){ chat.log.clientHeight = 600; }});
  `);
  h.calls.length = 0;
  h.land();
  assert.deepEqual([...h.calls], []);
});

test("the text goes less than the composer where it has no more to go", () => {
  const short = lifting(0, 400); // 200 px of the log are free
  assert.deepEqual(short.lift(true), [["composer", 0, -336], ["chat", 0, -336], ["text", 0, 200]]);
  assert.deepEqual(short.land(), [136, 264, 0, null]);
  assert.deepEqual([short.lift(false), short.log.scrollTop], [alone, 136]);
  assert.deepEqual(short.land(), [0, 600, 0, null]);
  const first = lifting(900);
  first.lift(true); first.land();
  first.run("chat.log.scrollTop = 100; chat.stick = false"); // to the beginning of the chat, over the keyboard
  assert.deepEqual([first.lift(false), first.log.scrollTop], [alone, 100]);
  assert.deepEqual(first.land(), [0, 600, 0, null]);
});

test("whatever comes on the way of the keyboard, the chat stays where it is seen", () => {
  const down = (from, content) => { const h = lifting(from, content); h.lift(true); h.land(); h.lift(false); return h; };
  const turned = lifting(900); // the keyboard turns back
  turned.lift(true);
  assert.deepEqual([turned.lift(false), turned.log.scrollTop], [alone, 1236]);
  assert.deepEqual(turned.land(), [900, 600, 0, null]);
  for(const part of [0, .25]){ // while the text hangs and while it comes down
    const again = down(900);
    if(part){ again.run("finish()"); again.glide(part); }
    assert.deepEqual(again.lift(true), [["composer", 0, -336], ["chat", 0, -336], ["text", -336 * (1 - part), 0]]);
    assert.deepEqual([again.run("room"), ...again.land()], [0, 1236, 264, 0, null]);
  }
  const manual = lifting(900);
  manual.lift(true);
  manual.run("chat.log.scrollTop -= 50");
  assert.deepEqual(manual.land(), [1186, 264, 0, null]);
  const sent = down(900);
  sent.run("chat.afterSend()");
  assert.equal(sent.log.scrollTop, 1236); // no sooner than the keyboard has gone
  assert.deepEqual(sent.land(), [1400, 600, 0, null]);
  // Another session comes in at its own place, and at its end if that is where it was left.
  for(const [on, place, height, following] of [[true, 700, 264, false], [false, 700, 600, false], [false, 1400, 600, true]]){
    const switched = on ? lifting(900) : down(900);
    if(on) switched.lift(true);
    switched.run("chat.rememberScroll(1)");
    assert.equal(switched.log.scrollTop, 900);
    switched.run(`chat.active = chat.shownSession = 2; chat.log.scrollTop = ${place}; chat.stick = false`);
    assert.deepEqual([...switched.land(), switched.run("chat.stick")], [place, height, 0, null, following]);
  }
  const answered = lifting(1400);
  answered.lift(true);
  answered.run("chat.col.offsetHeight += 100; chat.stickToBottom()");
  assert.deepEqual(answered.land(), [1836, 264, 0, null]);
  // The buttons lead from the place of the text.
  for(const name of ["down", "up"]){
    const pressed = down(900);
    pressed.run(`chat.unreadTarget = () => null; chat.${name}.press()`);
    assert.deepEqual([pressed.log.scrollTop, pressed.run("room")], [900, 0], name);
  }
  // The room of the messages taken off the top goes.
  const trimmed = down(1000);
  trimmed.run("chat.room = 800; chat.dropRoom()");
  assert.equal(trimmed.log.scrollTop, 536);
  assert.equal(trimmed.land()[0], 200);
  const asked = down(1400);
  asked.run(`
    globalThis.saveSelection = restoreSelection = renderSession = () => {};
    chat.col.querySelector = () => null;
    chat.stick = false; chat.draw(1); chat.stick = true; // as loadOlder does, on request
    chat.log.scrollTop = 0;
  `);
  asked.logEvents.scroll();
  assert.deepEqual(asked.land(), [0, 600, 0, null]);
});

test("a docked panel takes the text along with the composer", () => {
  const plain = value => JSON.parse(JSON.stringify(value)), along = [...alone, ["log", -336, 0]];
  const slides = `chat.whileSliding({finished:new Promise(() => {})}, chat.holdPlace("bottom"));`;
  const pressed = lifting(900); // its button closes the keyboard and then moves the panel
  pressed.lift(true); pressed.land(); pressed.lift(false);
  pressed.run("saveSelection = restoreSelection = () => {}; chat.preserveReadingPosition(() => {})");
  assert.deepEqual(plain(pressed.run("[...ways].map(({el, from, to}) => [names.get(el), from, to])")), along);
  assert.deepEqual([pressed.log.scrollTop, pressed.run("room"), ...pressed.land()], [900, 0, 900, 600, 0, null]);
  const moving = lifting(900);
  moving.lift(true); moving.land(); moving.run(slides);
  assert.deepEqual([moving.lift(false), moving.log.scrollTop], [along, 900]);
  const line = lifting(900);
  line.run(slides);
  line.lift(true);
  line.run("draft = 40; chat.slide.step()"); // the draft takes two more lines
  assert.equal(line.log.scrollTop, 860);
  assert.equal(line.land()[0], 1196);
});

test("the place of reading holds for as long as the width of the chat changes", async () => {
  const h = lifting(900);
  h.run("saveSelection = restoreSelection = () => {}; let release");
  h.run("chat.preserveReadingPosition(() => {}, () => ({finished:new Promise(done => { release = done; })})); draft = 40; chat.slide.step()");
  assert.equal(h.log.scrollTop, 860);
  h.run("release()");
  await new Promise(done => setTimeout(done));
  assert.equal(h.run("chat.slide"), null);
  h.run("chat.preserveReadingPosition(() => {}, () => undefined)"); // nothing goes on
  assert.equal(h.run("chat.slide"), null);
});

test("two visible timelines advance independently without editor focus", () => {
  const h = harness();
  h.run(`
    startTurn(); addBlock("left"); show([1360,1400]);
    sessions.of(2).turns = new TurnModel({groups:[{key:"second",ord:"3",head:{role:"user",turn_seq:3,state:"done"}}]});
    sessions.hold(2).read = 0;
    const other = new Chat(root, sessions, page);
    other.active = other.shownSession = 2;
    other.commitLive = id => calls.push(id);
    other.col.querySelectorAll = () => [{
      dataset: {pos:String(pos(3,-1))}, querySelector: () => null,
      getBoundingClientRect: () => ({top:100, bottom:200})
    }];
    other.trackRead(true);
    other.sampleRead();
  `);
  h.tick(1600);
  assert.equal(h.run("sessions.hold(1).read"), pos(1,0));
  assert.equal(h.run("sessions.hold(2).read"), pos(3,-1));
});

test("messages in the queue do not keep the running turn unread and count once their turns begin", () => {
  const h = harness();
  h.run(`
    startTurn();
    const queued = (seq, head) => ({key:"queued" + seq,ord:String(seq),...head});
    for(const seq of [2,3]) sessions.of(1).turns.applyGroup(queued(seq, {create:{head:{role:"user",turn_seq:seq,state:"enq"}}}));
    addBlock("arrived above");
  `);
  assert.equal(h.run("sessions.unread(1)"), 1);
  h.run("chat.readItems.set(pos(1,0), {done:true}); chat.flushReadProgress()");
  assert.equal(h.run("sessions.hold(1).read"), pos(1,0));
  assert.equal(h.run("sessions.unread(1)"), 0);
  h.run(`
    sessions.of(1).turns.applyGroup(queued(3, {head:{state:"err"},blocks:{start:0,append:[{role:"system",kind:"cancelled",text:"Отменено"}]}}));
  `);
  assert.equal(h.run("sessions.unread(1)"), 0, "taken off the queue");
  h.run(`
    sessions.of(1).turns.applyGroup({key:"t:1:1",ord:"1.0",head:{state:"done"}});
    sessions.of(1).turns.applyGroup(queued(2, {head:{state:"run"}}));
  `);
  assert.equal(h.run("sessions.unread(1)"), 1);
  h.run("chat.readItems.set(pos(2,-1), {done:true}); chat.flushReadProgress()");
  assert.equal(h.run("sessions.hold(1).read"), pos(2,-1));
});

test("a queue dropped by an abort cannot acknowledge the last blocks of the running turn", () => {
  const h = harness();
  h.run(`
    startTurn();
    sessions.of(1).turns.applyGroup({key:"dropped",ord:"2",create:{head:{role:"user",turn_seq:2,state:"err"},blocks:[{role:"error",text:"Прервано"}]}});
    for(const block of [-1,0]) chat.readItems.set(pos(2,block), {done:true});
    chat.flushReadProgress();
  `);
  assert.equal(h.run("sessions.hold(1).read"), 0);
});

test("a pending read cannot mutate a different session or a hidden page", () => {
  const h = harness();
  h.run("chat.scheduleReadProgress(); chat.active = 2"); h.tick(200);
  assert.deepEqual(h.calls, []);
  h.run('chat.scheduleReadProgress(); document.visibilityState = "hidden"'); h.tick(200);
  assert.deepEqual(h.calls, []);
});

test("fully visible unread content settles without a scroll event or stick intent", () => {
  const h = harness();
  h.col.offsetHeight = 400; h.log.scrollTop = 0;
  h.run('chat.stick = false; startTurn(); addBlock("answer"); show([100,300])');
  h.tick(1600);
  assert.deepEqual(h.calls, ["cap", "animate"]);
  assert.equal(h.run("sessions.hold(1).read"), pos(1,0));
});

test("large histories are capped after reaching bottom, not in the approach zone", () => {
  const h = harness();
  h.run('sessions.cap = () => { calls.push("cap"); return 10; }');
  h.run("chat.scheduleReadProgress()"); h.tick(200);
  assert.deepEqual(h.calls, []);
  h.calls.length = 0; h.log.scrollTop = 1400;
  h.run("chat.scheduleReadProgress()"); h.tick(200);
  assert.deepEqual(h.calls, ["cap", "animate"]);
});

test("window trimming at the bottom preserves the divider fade before collapse", () => {
  const h = harness();
  h.log.scrollTop = 1400;
  h.run(`
    chat.commitLive = commitLiveActual;
    sessions.cap = () => { calls.push("cap"); return calls.length === 1 ? 10 : 0; };
    fadeOutDivider = () => { calls.push("fade"); return true; };
    DIVIDER_FADE_MS = 250;
    chat.rerender = () => { calls.push("collapse"); };
    chat.scheduleReadProgress();
  `);
  h.tick(160);
  assert.deepEqual(h.calls, ["cap", "fade"]);
  h.tick(249);
  assert.equal(h.calls.includes("collapse"), false);
  h.tick(1);
  assert.deepEqual(h.calls, ["cap", "fade", "collapse"]);
  h.tick(1000);
  assert.equal(h.run("chat.liveBusy"), false);
});

test("the gap of a faded line closes once the finger has left", () => {
  const h = harness();
  h.run(`
    chat.commitLive = commitLiveActual;
    fadeOutDivider = () => true;
    DIVIDER_FADE_MS = 250;
    chat.rerender = () => { calls.push("collapse"); };
    chat.commitLive(1);
  `);
  h.tick(100);
  h.run("chat.readTouching = true");
  h.tick(2000);
  assert.deepEqual(h.calls, []);
  h.run("chat.readTouching = false; chat.scheduleReadProgress()");
  h.tick(600);
  assert.equal(h.calls.filter(c => c === "collapse").length, 1);
  assert.equal(h.run("chat.liveBusy"), false);
});

// Draws for real: a render adds 100 px to the end of the chat.
function drawing(){
  const h = harness();
  h.run(`
    globalThis.saveSelection = globalThis.beginShift = () => null;
    globalThis.restoreSelection = () => {};
    globalThis.renderSession = () => { calls.push(chat.active); chat.col.offsetHeight += 100; };
    chat.col.querySelector = () => null;
    chat.col.children = [];
    chat.commitLive = commitLiveActual;
    chat.rerenderStructural = rerenderStructuralActual;
  `);
  return h;
}

test("the closing drawer shows the selected session immediately", () => {
  const h = drawing();
  h.run(`
    chat.setCovered(true);
    chat.active = 2;
    chat.rerenderStructural(2, true);
  `);
  assert.deepEqual(h.calls, ["clear", 2]); // nothing of the other session stays, its buttons included
  assert.equal(h.log.scrollTop, h.col.offsetHeight - h.log.clientHeight);
});

test("the chat stays at its end in a log of another height", () => {
  const h = lifting(1400), size = height => { h.log.clientHeight = height; };
  size(596); h.logEvents.scroll(); // of the frame before
  h.run("follow()");
  assert.deepEqual([h.log.scrollTop, h.run("chat.stick")], [1404, true]);
  h.pull(-104);
  assert.equal(h.run("chat.stick"), false);
  size(600); h.log.scrollTop = 1400; h.logEvents.scroll(); // a higher one brings the end into sight
  assert.equal(h.run("chat.stick"), true);
  size(500); h.run("chat.active = 2; follow()"); // the other session has not been drawn yet
  assert.equal(h.log.scrollTop, 1400);
});

test("the chat goes back to the line at which the reader has stopped when its text wraps anew", () => {
  const h = lifting(900), state = () => [h.log.scrollTop, h.run("chat.stick")];
  h.run(`
    let line = 880, noted = 0; // where it is in the chat
    chat.firstLine = () => { noted++; return {}; };
    chat.lineTop = () => line - chat.log.scrollTop;
    globalThis.wrap = (width, height, place, content) => {
      chat.col.clientWidth = width; chat.log.clientHeight = height; line = place; chat.col.offsetHeight = content;
      chat.log.scrollTop = scrolled; // not beyond the end
    };
  `);
  const wrap = (...to) => { h.run(`wrap(${to})`); h.logEvents.scroll(); h.run("follow()"); h.logEvents.scroll(); return state(); };
  h.logEvents.scroll(); h.tick(159);
  assert.equal(h.run("noted"), 0);
  h.tick(1);
  assert.deepEqual(wrap(300, 200, 2000, 5000), [2020, false]);
  assert.deepEqual(wrap(500, 900, 600, 1200), [300, true]); // here that is the end
  h.run("follow()"); // the header and the log both report the turn
  h.tick(1000);
  assert.deepEqual([wrap(400, 600, 880, 2000), h.run("noted")], [[900, false], 1]); // still the same line
  h.run("chat.whileSliding({finished:new Promise(() => {})}, () => {})"); // a panel on its way holds the place itself
  assert.deepEqual(wrap(300, 200, 2000, 5000), [900, false]);
  h.run("chat.slide.stop()");
  h.pull(1125); h.tick(160); // the reader stops 5 px further
  assert.deepEqual([wrap(400, 600, 880, 2000), h.run("noted")], [[905, false], 2]);
  h.lift(true); h.land(); h.logEvents.scroll(); h.tick(160);
  h.run("wrap(300, 200, 2000, 5000); chat.lift(app, 'room', 0, 0, true)"); // the keyboard has turned with the phone
  assert.deepEqual([...state(), h.run("ways.size")], [2025 + 336, false, 0]);
});

test("a noted line belongs to its session, and only until the chat is taken to its end", () => {
  const drawn = (from, content) => {
    const h = lifting(from, content);
    h.run(`
      globalThis.saveSelection = restoreSelection = () => null;
      globalThis.renderSession = () => {};
      chat.col.querySelector = () => null;
      chat.firstLine = () => ({});
      chat.lineTop = () => 80 - chat.log.scrollTop;
      globalThis.wrap = (width, height, content) => { chat.col.clientWidth = width; chat.log.clientHeight = height; chat.col.offsetHeight = content; chat.log.scrollTop = scrolled; follow(); };
    `);
    h.logEvents.scroll(); h.tick(160);
    return h;
  };
  const other = drawn(900); // the next session is at its end and has a higher draft, so its scroll event counts for nothing
  other.run("chat.active = 2; chat.stick = true; chat.log.clientHeight = 560; chat.draw(2)");
  other.logEvents.scroll(); other.run("follow(); wrap(300, 560, 3000)");
  assert.deepEqual([other.log.scrollTop, other.run("chat.stick")], [2440, true]);
  const fits = drawn(100, 1000); // as a whole for a while, and an answer comes in then
  fits.run("wrap(500, 1200, 500)");
  assert.deepEqual([fits.log.scrollTop, fits.run("chat.stick")], [0, true]);
  fits.run("chat.draw(1); wrap(300, 600, 1400)");
  assert.deepEqual([fits.log.scrollTop, fits.run("chat.stick")], [800, true]);
});

test("a session drawn anew stands at the line where it was left, or at its end", () => {
  for(const [from, place, content, want] of [
    [900, 880, 2000, [900, false]],
    [900, 2000, 5000, [2020, false]], // its text wraps in another way
    [1400, 1380, 3000, [2400, true]], // left at its end
  ]){
    const h = lifting(from);
    h.run(`
      let line = ${from - 20};
      chat.firstLine = () => ({});
      chat.lineTop = () => line - chat.log.scrollTop;
      chat.rememberScroll(1);
      line = ${place}; chat.col.offsetHeight = ${content};
      chat.stick = true; chat.stickToBottom(); // as it is drawn
      chat.restoreScroll(1);
    `);
    assert.deepEqual([h.log.scrollTop, h.run("chat.stick")], want);
  }
});

test("a picture that takes its size above the line in sight does not move it", () => {
  const h = lifting(900);
  h.run(`
    let line = 920;
    chat.firstLine = () => ({});
    chat.lineTop = () => line - chat.log.scrollTop;
    chat.showTranscriptStatus = () => {};
    chat.rerenderStructural = chat.draw = globalThis.grow = () => { line += 300; chat.col.offsetHeight += 300; };
  `);
  const load = () => {
    const img = {addEventListener(name, fn){ this[name] = fn; }};
    h.run("chat").watchInlineImages({querySelectorAll: () => [img], contains: () => true});
    h.run("grow()"); img.load();
    return h.log.scrollTop;
  };
  h.logEvents.scroll(); h.tick(160);
  assert.equal(load(), 1200);
  h.run("chat.replace(1)"); h.logEvents.scroll(); // it comes with other messages, and at once
  assert.equal(load(), 1800);
  h.log.scrollTop = 0; h.logEvents.scroll(); h.tick(160);
  h.run("chat.extend(1, true)"); // the button opens the page from its top, and the chat does not scroll
  assert.equal(load(), 0);
});

test("the line in sight stays in its place when messages come in above it", () => {
  const h = lifting(900);
  h.run(`
    let line = 920;
    chat.firstLine = () => ({});
    chat.lineTop = () => line - chat.log.scrollTop;
    chat.showTranscriptStatus = () => {};
    chat.rerenderStructural = () => { line += 700; chat.col.offsetHeight += 700; };
    chat.replace(1);
  `);
  assert.equal(h.log.scrollTop, 1600);
});

test("a chat at its end stops at the beginning of a long answer", () => {
  // where the answer begins in a chat that was 2000 high and grows by 1000 → [scrollTop, still following]
  for(const [start, want] of [
    [1900, [1900, false]],
    [2500, [2400, true]], // the rest fits
    [1300, [2400, true]], // above a queue that fills the screen
  ]){
    const h = drawing();
    h.log.scrollTop = 1400;
    h.run(`
      let line = ${start};
      chat.firstLine = () => ({});
      chat.lineTop = () => line - chat.log.scrollTop;
      renderSession = () => { chat.col.offsetHeight += 1000; };
      chat.unreadTarget = () => ({getBoundingClientRect:() => ({top:line - chat.log.scrollTop})});
      chat.rerenderStructural(1, true);
    `);
    assert.deepEqual([h.log.scrollTop, h.run("chat.stick")], want);
    h.run("line += 100; chat.col.offsetHeight += 300; chat.col.clientWidth = 200; chat.follow()"); // another width at once
    assert.equal(h.log.scrollTop, want[0] + (want[1] ? 300 : 100));
  }
});

test("while the keyboard leaves, new answers wait as well", () => {
  const h = lifting(1400);
  h.lift(true); h.land(); h.lift(false);
  h.run("chat.commitLive = commitLiveActual; chat.draw = () => calls.push('drawn'); chat.scheduleLiveRerender(1); chat.commitLive(1)");
  h.tick(1000);
  assert.deepEqual([...h.calls], []);
  h.land();
  h.tick(16);
  assert.deepEqual([...h.calls], ["drawn"]);
});

test("while the keyboard rises, new answers wait, and a long one then stands at its beginning", () => {
  const h = lifting(1400);
  h.run(`
    globalThis.saveSelection = globalThis.beginShift = () => null;
    globalThis.restoreSelection = () => {};
    globalThis.renderSession = () => { chat.col.offsetHeight += 1000; };
    chat.col.querySelector = () => null;
    chat.commitLive = commitLiveActual;
    chat.unreadTarget = () => ({getBoundingClientRect:() => ({top:1900 - chat.log.scrollTop})});
  `);
  h.lift(true);
  h.run("chat.scheduleLiveRerender(1); chat.commitLive(1); rerenderStructuralActual.call(chat, 1)");
  h.tick(1000);
  assert.deepEqual([h.log.scrollTop, h.col.offsetHeight], [1400, 2000]);
  h.land();
  h.tick(16);
  assert.deepEqual([h.log.scrollTop, h.log.clientHeight, h.run("chat.stick")], [1900, 264, false]);
});

test("the chat is drawn off its way along with the keyboard and goes on from the same time", () => {
  const h = lifting(900);
  h.lift(true);
  h.run(`
    renderSession = () => { calls.push(at(root)); chat.still(() => calls.push(at(root))); };
    for(const f of ["saveSelection", "restoreSelection"]) globalThis[f] = () => null;
    chat.col.querySelector = () => null;
    chat.rerenderStructural = rerenderStructuralActual;
    const starts = () => new Set([...ways].map(way => way.startTime));
    for(const start of [5, null]){ // null is not on its way yet
      for(const way of ways) way.startTime = start;
      chat.rerenderStructural(1, true);
      calls.push(at(root), ...starts());
    }
  `);
  assert.deepEqual([...h.calls], [0, 0, -336, 5, 0, 0, -336, null]);
});

test("under the drawer or a dialog the chat shows new answers and follows them, but leaves them unread", () => {
  const h = drawing();
  h.run(`
    startTurn(); addBlock("first"); sessions.hold(1).read = pos(1,0);
    chat.setCovered(true);
    for(const text of ["new", "next"]){ addBlock(text); sessions.changed.add(1); sessions.flushChanged(); }
  `);
  h.tick(100);
  assert.deepEqual(h.calls, [1]);
  assert.equal(h.log.scrollTop, 1500);
  h.run('addBlock("last"); sessions.changed.add(1); sessions.flushChanged(); chat.scheduleReadProgress()');
  h.tick(3000);
  assert.deepEqual(h.calls, [1, 1]);
  assert.equal(h.log.scrollTop, 1600);
  assert.equal(h.run("sessions.unread(1)"), 3);
  assert.equal(h.run("sessions.hold(1).read"), pos(1,0));
});

test("messages taken off the top leave their room, those that come take it up, and the others stay where they are", () => {
  const h = drawing();
  h.run(`
    const col = chat.col, rows = [["turn:1", 400.5], ["turn:2", 1300], ["turn:3", 500]].map(([renderKey, height]) => ({dataset:{renderKey}, style:{}, height}));
    const place = el => {
      let top = -chat.log.scrollTop;
      for(const other of col.children){
        top += parseFloat(other.style.marginTop) || 0;
        if(other === el) return {top, bottom: top + el.height};
        top += other.height;
      }
    };
    const lay = el => { el.getBoundingClientRect = () => place(el); };
    rows.forEach(lay);
    col.getBoundingClientRect = () => ({top: -chat.log.scrollTop});
    col.insertBefore = el => { lay(el); col.children = [el, ...col.children]; };
    Object.defineProperty(col, "firstElementChild", {get: () => col.children[0]});
    document.createElement = () => ({dataset:{}, style:{}, height:30, addEventListener(){}});
    sessions.rows = () => [1, 2, 3].slice(held).map(turn_seq => ({role:"user", turn_seq, blocks:[]}));
    globalThis.renderSession = (col, shown) => { col.children = rows.slice(-shown.length); };
    globalThis.top = chat.lineTop = () => place(rows[1]).top;
    chat.firstLine = () => ({});
    globalThis.held = 0; sessions.of(1).more = true; chat.stick = false; chat.log.scrollTop = 900.25;
    chat.rerenderStructural(1, true);
  `);
  const at = h.run("top()");
  h.run("held = 1; chat.commitLive(1)");
  assert.deepEqual([h.run("top()"), h.log.scrollTop, h.run("chat.room")], [at, 900.25, 400.5]);
  h.tick(300);
  h.run("chat.commitLive(1)"); // the room stays while nothing else goes
  assert.deepEqual([h.run("top()"), h.run("chat.room")], [at, 400.5]);
  h.run("held = 0; chat.extend(1)");
  assert.deepEqual([h.run("top()"), h.log.scrollTop, h.run("chat.room")], [at, 900.25, 0]);
  h.tick(300);
  const passed = h.run("chat.log.scrollTop - chat.readTop");
  h.run("held = 1; chat.commitLive(1); chat.dropRoom()"); // by whole pixels
  assert.deepEqual([h.run("top()"), h.log.scrollTop, h.run("chat.room"), h.run("chat.log.scrollTop - chat.readTop")], [at, 499.25, -.5, passed]);
  h.tick(300);
  h.run("held = 0; chat.readTouching = true; chat.extend(1)"); // no room for the others: they wait beyond the edge
  h.tick(300);
  assert.deepEqual([h.run("top()"), h.log.scrollTop, h.run("chat.room")], [at, 499.25, -401]);
  h.run("chat.readTouching = false; chat.scheduleReadProgress()");
  h.tick(300);
  assert.deepEqual([h.run("top()"), h.log.scrollTop, h.run("chat.room")], [at, 900.25, 0]);
});

test("a jump does not mark unrendered arrivals read", () => {
  const h = harness();
  h.run(`chat.toggleToBottom = () => {};
    startTurn();
    addBlock("first"); chat.jumpToBottom();`);
  h.tick(100);
  h.run('addBlock("next"); sessions.changed.add(1); sessions.flushChanged()');
  h.tick(3000);
  assert.equal(h.run("sessions.unread(1)"), 2);
});

test("send interrupts the jump without a later frame scrolling back up", () => {
  const h = harness();
  h.run("chat.toggleToBottom = () => {}; chat.jumpToBottom()");
  h.tick(64);
  h.run("chat.afterSend()");
  assert.equal(h.log.scrollTop, 1400);
  h.tick(32);
  assert.equal(h.log.scrollTop, 1400);
  assert.equal(h.run("chat.bottomJumpFrame"), 0);
});

test("typing a space does not cancel the jump but wheel navigation does", () => {
  const h = harness();
  h.run("chat.bindNavigation(chat.log)");
  h.run("chat.toggleToBottom = () => {}; chat.jumpToBottom()");
  h.tick(64);
  const event = { key: " ", target: { closest: () => ({}) } };
  h.documentEvents.keydown(event);
  assert.notEqual(h.run("chat.bottomJumpFrame"), 0);
  h.logEvents.wheel();
  assert.equal(h.run("chat.bottomJumpFrame"), 0);
});
