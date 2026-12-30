import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import vm from "node:vm";
import { playShift, renderModel, pos, decodePos } from "./render.js";

test("shift animates the visible tail of a tall bubble and skips fully distant bubbles", () => {
  for(const [top, bottom, moves] of [[100, 400, true], [-3000, 400, true], [-3000, -2000, false], [2000, 2300, false]]){
    const played = [];
    const el = {
      dataset: { renderKey: "tool" },
      classList: { contains: () => false },
      querySelectorAll: () => [],
      getBoundingClientRect: () => ({ top, bottom }),
      animate: frames => { played.push(frames); },
    };
    const snap = { units: new Map([["tool", top + 30]]), keys: new Set(["tool"]), looks: new Map(), lines: new Set(), hadAny: true };
    playShift({ children: [el], getAnimations: () => [] }, snap);
    assert.deepEqual(played, moves ? [{ top: ["30px", "0px"] }] : []); // no transform: that would lift it to a layer of its own
  }
});

test("a unit that left or whose text changed fades out, a new line of a bubble appears", () => {
  const box = { left: 10, top: 100, bottom: 140, width: 80, height: 40 };
  const node = (dataset = {}, lines = [], textContent = "") => ({
    dataset, lines, textContent, played: [], left: [], entering: false,
    classList: { contains: name => name === "turn" && !!dataset.renderKey, add(name) { node.last = name; } },
    style: {}, setAttribute() {}, addEventListener(type) { this.entering = type === "animationend" && node.last === "enter"; },
    querySelector: () => null,
    querySelectorAll() { return this.lines; },
    getBoundingClientRect: () => box, getAnimations: () => [],
    append(look) { this.left.push(look); },
    animate(frames) { this.played.push(frames); return {}; },
  });
  const seen = node({ pos: "5" }), added = node({ pos: "6" });
  const bubble = node({ flip: "g:5" }, [seen, added]);
  const context = node({ flip: "g:ctx:1" }, [], "12% · 30k"), user = node({ flip: "u" }, [], "Привет");
  const turn = Object.assign(node({ renderKey: "turn:1" }), { children: [user, bubble, context] });
  const col = Object.assign(node(), { children: [turn], offsetHeight: 400 });
  const [dots, oldContext, sameUser] = [node(), node(), node()];
  playShift(col, {
    units: new Map(["u", "g:5", "dots", "g:ctx:1"].map(k => ["turn:1|" + k, 100])), keys: new Set(["turn:1"]), hadAny: true,
    looks: new Map([["dots", dots, ""], ["g:ctx:1", oldContext, "11% · 28k"], ["u", sameUser, "Привет"]].map(([k, look, text]) => ["turn:1|" + k, { look, box, text }])),
    lines: new Set(["5"]),
  });
  assert.deepEqual([col.left, context.left, user.left], [[dots], [oldContext], []]);
  assert.deepEqual([dots, oldContext, sameUser].map(n => n.played), [[{ "--fade": 0 }], [{ "--fade": 0 }], []]);
  assert.deepEqual([seen.entering, added.entering], [false, true]);
});

class Picture {
  constructor(src, bubble) { this.src = src; this.bubble = bubble; }
  getAttribute() { return this.src; }
  closest() { return this.bubble.images.includes(this) ? this.bubble : null; }
  replaceWith(other) {
    if(other.closest()) other.bubble.images.splice(other.bubble.images.indexOf(other), 1);
    this.bubble.images.splice(this.bubble.images.indexOf(this), 1, other);
    other.bubble = this.bubble;
  }
}

class Element {
  children = [];
  images = [];
  dataset = {};
  className = "";
  writes = 0;
  classList = {
    contains: name => this.className.split(" ").includes(name),
    toggle: (name, on) => {
      const names = new Set(this.className.split(" ").filter(Boolean));
      if(on) names.add(name); else names.delete(name);
      this.className = [...names].join(" ");
    },
  };
  setAttribute(name, value) { this[name] = value; }
  set innerHTML(value) {
    this.html = value; this.writes++;
    this.images = Array.from(value.matchAll(/<img src="(.*?)">/g), ([, src]) => new Picture(src, this));
  }
  get firstChild() { return this.children[0] || null; }
  get nextSibling() { return this.parent.children[this.parent.children.indexOf(this) + 1] || null; }
  insertBefore(node, ref) {
    if(node.parent) node.parent.removeChild(node);
    this.children.splice(ref ? this.children.indexOf(ref) : this.children.length, 0, node);
    node.parent = this;
  }
  removeChild(node) { this.children.splice(this.children.indexOf(node), 1); node.parent = null; }
  querySelectorAll(sel) { return sel === "img.att[src]" ? [this, ...this.children].flatMap(node => node.images) : []; }
  querySelector(sel) {
    if(sel !== ".stop" || !this.html.includes('class="stop"')) return null;
    return this.stop ||= { disabled: false, addEventListener(type, fn) { this.click = fn; } };
  }
}

function harness(){
  const calls = { markdown: 0, escape: 0 };
  const context = vm.createContext({
    document: { createElement: () => new Element() },
    mdSafe: text => { calls.markdown++; return text; },
    esc: text => { calls.escape++; return text; },
    fmtDate: () => "", fmtTime: () => "",
  });
  const source = readFileSync(new URL("./render.js", import.meta.url), "utf8")
    .replace(/^import .*;\n/gm, "").replace(/^export /gm, "");
  vm.runInContext(source, context);
  return { calls, render: context.renderSession, pos: context.pos, col: new Element() };
}

test("unknown outcome shows its note without a stop button", () => {
  const h = harness();
  const turn = { turn_seq: 1, role: "user", text: "request", state: "unknown", blocks: [] };
  h.render(h.col, [turn]);
  const tail = h.col.children[0].children.at(-1);
  assert.ok(tail.html.includes("статус неизвестен"));
  assert.equal(tail.querySelector(".stop"), null);
  h.render(h.col, [{ ...turn, state: "done" }]);
  assert.equal(h.col.children[0].children.length, 1);
});

test("a turn that waits only for its file has nothing to stop", () => {
  const h = harness();
  const turn = { turn_seq: 1, role: "user", text: "request", state: "run", blocks: [] };
  const stop = () => h.col.children[0].children.at(-1).querySelector(".stop");
  h.render(h.col, [turn], undefined, () => true);
  assert.equal(stop().disabled, false);
  h.render(h.col, [{ ...turn, storing: true }], undefined, () => true);
  assert.equal(stop().disabled, true);
});

test("one unread batch keeps the same divider as its answer grows", () => {
  const h = harness();
  const turn = {turn_seq: 1, role: "user", read: true, state: "run", blocks: [{role:"assistant", text:"first"}]};
  h.render(h.col, [turn], h.pos(1,-1));
  const line = h.col.children[0].children[1];
  assert.equal(line.className, "readline");
  assert.equal(line.role, "separator");
  assert.equal(line["aria-label"], "Непрочитанные сообщения");
  turn.blocks.push({role:"assistant", text:"next"});
  h.render(h.col, [turn], h.pos(1,-1));
  assert.equal(h.col.children[0].children[1], line);
  h.render(h.col, [turn], h.pos(1,0));
  const next = h.col.children[0].children[2];
  assert.equal(next.className, "readline");
  assert.notEqual(next.dataset.flip, line.dataset.flip);
});

test("a bubble split by the divider is whole again in the render that removes it", () => {
  const h = harness();
  const blocks = Array.from({ length: 301 }, (_, i) => ({ id: String(i), role: "tool", text: "tool " + i }));
  const turn = { turn_seq: 1, role: "user", text: "request", state: "done", blocks };
  h.render(h.col, [turn], h.pos(1, 299));
  const container = h.col.children[0];
  const [user, tools, divider, tail] = container.children;
  assert.equal(divider.className, "readline");
  assert.equal(tail._raw, "tool 300");

  h.render(h.col, [turn], h.pos(1, 300));
  assert.deepEqual(container.children, [user, tools]);
  assert.equal(tools.writes, 2);
  assert.equal(tools._raw, blocks.map(b => b.text).join("\n"));
  assert.equal(tools.dataset.pos, undefined);
  assert.deepEqual([...tools.html.matchAll(/data-pos="(\d+)"/g)].map(m => Number(m[1])), blocks.map((_, i) => h.pos(1, i)));
  assert.equal(user.writes, 1);
  assert.equal(h.calls.markdown, 1);
});

test("a loaded picture stays while its bubble grows, is split and becomes whole", () => {
  const h = harness(), known = [];
  const [a, b, c, again] = ["a", "b", "c", "a"].map(src => ({ role: "assistant", text: `<img src="${src}">` }));
  for(const [read, ...blocks] of [
    [0, a, b], // the unread line is between them
    [1, a, b],
    [2, a, b, c],
    [0, a, b, c],
    [0, a, b, c, again],
    [3, a, b, c, again],
  ]){
    h.render(h.col, [{ turn_seq: 1, role: "user", text: "request", state: "run", blocks }], h.pos(1, read));
    const shown = h.col.children[0].children.flatMap(node => node.images);
    known.push(...shown.slice(known.length)); // what has just come
    assert.equal(shown.length, blocks.length);
    shown.forEach((img, i) => assert.equal(img, known[i], `picture ${i} with ${read} of ${blocks.length} blocks read`));
  }
});

test("a content update patches only its own bubble", () => {
  const h = harness();
  const turn = { turn_seq: 1, role: "user", text: "request", state: "done", blocks: [
    { id: "a", role: "assistant", text: "one" },
    { id: "b", role: "assistant", text: "two" },
  ] };
  h.render(h.col, [turn], h.pos(1, 0));
  const [user, first, divider, second] = h.col.children[0].children;
  turn.blocks[1].text = "updated";
  h.render(h.col, [turn], h.pos(1, 0));
  assert.deepEqual(h.col.children[0].children, [user, first, divider, second]);
  assert.equal(second._raw, "updated");
  assert.equal(second.writes, 2);
  assert.equal(first.writes, 1);
});

test("queued ✕ stops only its own turn and re-enables after a failed cancel", async () => {
  const h = harness();
  const calls = [];
  let result = false;
  const onStop = (state, seq) => { calls.push([state, seq]); return Promise.resolve(result); };
  h.render(h.col, [
    { turn_seq: 1, role: "user", text: "running", state: "run", blocks: [] },
    { turn_seq: 2, role: "user", text: "queued", state: "enq", blocks: [] },
  ], undefined, onStop);
  const [runDots, queuedDots] = h.col.children.map(turn => turn.children.find(c => c.dataset.flip === "dots"));
  assert.match(runDots.html, /title="Прервать"/);
  assert.match(queuedDots.html, /title="Убрать из очереди"/);

  queuedDots.stop.click();
  assert.equal(queuedDots.stop.disabled, true);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(queuedDots.stop.disabled, false);

  result = true;
  queuedDots.stop.click();
  runDots.stop.click();
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(calls, [["enq", 2], ["enq", 2], ["run", 1]]);
  assert.equal(queuedDots.stop.disabled, true);
});

test("a cancelled note neither drives read-advance nor opens the unread divider", () => {
  const h = harness();
  h.render(h.col, [
    { turn_seq: 1, role: "user", text: "running", read: true, state: "run", blocks: [{ id: "a", role: "assistant", text: "one" }] },
    { turn_seq: 2, role: "user", text: "dropped", read: true, state: "err", blocks: [{ id: "c", role: "system", kind: "cancelled", text: "Отменено" }] },
  ], h.pos(1, 0));
  const [, note] = h.col.children[1].children;
  assert.equal(note.className.split(" ").includes("cancelled"), true);
  assert.equal(note.dataset.pos, undefined);
  assert.equal(h.col.children.flatMap(t => t.children).some(c => c.className === "readline"), false);
});

test("a message from elsewhere opens the unread divider once its turn begins, not in the queue", () => {
  const running = {turn_seq:1, role:"user", read:true, state:"run", blocks:[{role:"assistant", text:"one"}]};
  const opens = head => renderModel([running, {turn_seq:2, role:"user", text:"notice", ...head}], 1e6).at(-1).dividerBefore;
  assert.equal(opens({state:"enq"}), false);
  assert.equal(opens({state:"err", blocks:[{role:"system", kind:"cancelled", text:"Отменено"}]}), false);
  assert.equal(opens({state:"run"}), true);
  assert.equal(opens({state:"run", read:true}), false);
});

test("a running turn measures its tokens against the last window a turn ran with", () => {
  const items = renderModel([
    { turn_seq: 1, role: "user", state: "done", ctx_used: 100000, ctx_window: 1000000, blocks: [{ id: "a", role: "assistant" }] },
    { turn_seq: 2, role: "user", state: "done", ctx_used: 150000, blocks: [{ id: "b", role: "assistant" }] },
    { turn_seq: 3, role: "user", state: "run", ctx_used: 200000, blocks: [{ id: "c", role: "tool" }] },
  ], undefined);
  const lines = items.filter(i => i.kind === "turn").map(i => i.ctxLine);
  assert.deepEqual(lines, ["10% · 100k/1000k", "150k", "20% · 200k/1000k"]);
});

test("a running turn without a known window uses the tab's window", () => {
  const items = renderModel([{ turn_seq: 1, role: "user", state: "run", ctx_used: 200000, blocks: [{ id: "c", role: "tool" }] }], undefined, 1000000);
  assert.equal(items.find(i => i.kind === "turn").ctxLine, "20% · 200k/1000k");
});

test("the running context carries the last measured model until its own usage arrives", () => {
  const h = harness();
  const first = {turn_seq:1, role:"user", state:"done", ctx_used:28700, ctx_window:258400, model_used:"alpha"};
  const next = {turn_seq:2, role:"user", state:"run"};
  const line = i => h.col.children[i].children.at(-1);
  h.render(h.col, [first, next]);
  assert.equal(line(0)._raw, "11% · 28k/258k · alpha");
  assert.equal(line(1)._raw, "11% · 28k/258k · alpha");
  h.render(h.col, [first, {...next, model_used:"beta", ctx_used:28700}]);
  assert.equal(line(1)._raw, "11% · 28k/258k · beta");
  assert.equal(line(0)._raw, "11% · 28k/258k · alpha");
  h.render(h.col, [first, {...next, state:"done", ctx_used:32000, model_used:"beta"}]);
  assert.equal(line(1)._raw, "32k · beta");
});

test("a model hint stays with its token count and never fills in a settled turn", () => {
  const first = {turn_seq:1, role:"user", state:"done", ctx_used:12000, model_used:"alpha"};
  const next = {turn_seq:2, role:"user", state:"run"};
  const lines = turns => renderModel(turns).map(t => t.ctxLine);
  assert.deepEqual(lines([next]), [""]);
  assert.deepEqual(lines([first, next]), ["12k · alpha", "12k · alpha"]);
  assert.deepEqual(lines([first, {...next, ctx_used:15000}]), ["12k · alpha", "15k"]);
  for(const state of ["done", "err", "enq"]){
    assert.deepEqual(lines([first, {...next, state}]), ["12k · alpha", ""]);
  }
  const unknown = {...next, state:"done", ctx_used:15000};
  assert.deepEqual(lines([first, unknown, {...next, turn_seq:3}]), ["12k · alpha", "15k", "15k"]);
});

test("user messages are unread unless the writer typed them in the web UI", () => {
  const h = harness();
  const turns = [
    { turn_seq: 1, role: "user", text: "typed", read: true, state: "done", blocks: [{ id: "a", role: "assistant", text: "a" }] },
    { turn_seq: 2, role: "user", text: "injected", state: "done", blocks: [{ id: "b", role: "assistant", text: "b" }] },
  ];
  const kinds = node => node.children.map(c => c.className.split(" ")[0]);
  h.render(h.col, turns, h.pos(1, 0), null, 0, false);
  assert.equal(h.col.children[0].children[0].dataset.pos, undefined);
  assert.equal(h.col.children[1].children[1].dataset.pos, String(h.pos(2, -1)));
  assert.deepEqual(kinds(h.col.children[1]), ["readline", "msg", "msg"]);
  h.render(h.col, turns, h.pos(0, 0), null, 0, true);
  assert.equal(h.col.children[0].children[1].dataset.pos, String(h.pos(1, -1)));
  assert.deepEqual(kinds(h.col.children[0]), ["readline", "msg", "msg"]);
});

test("decodePos round-trips a user-message position", () => {
  for(const [turn, block] of [[0, 0], [5, -1], [5, 0], [5, 7]]) assert.deepEqual(decodePos(pos(turn, block)), { turn, block });
});

test("a tool group is split by the divider at its unread part and keeps its position when whole", () => {
  const tools = ["one", "two", "three"].map(text => ({ role: "tool", text }));
  const groups = after => renderModel([{ turn_seq: 2, role: "user", state: "done", blocks: tools }], after)[0].groups.filter(g => !g.divider).map(g => g.startPos);
  assert.deepEqual(groups(pos(2, 1)), [pos(2, 0), pos(2, 2)]);
  assert.deepEqual(groups(pos(2, 3)), [pos(2, 0)]);
});

test("a tool row outside of a turn is a bubble of its own, a system notice is not shown", () => {
  const [row] = renderModel([{ role: "tool", text: "Compaction" }]);
  assert.deepEqual([row.kind, row.cls, row.md], ["bubble", "tool", false]);
  assert.deepEqual(renderModel([{ role: "notice", text: "restart" }]), []);
});
