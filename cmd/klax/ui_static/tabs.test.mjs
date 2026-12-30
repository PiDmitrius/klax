import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import vm from "node:vm";
import { TabStrip, groupFolders, reorder } from "./tabs.js";
import { setHome } from "./base.js";
import { setMenuOpen } from "./modal.js";
import { ROOT, setScope } from "./scope.js";
import * as still from "./still.mjs";

Object.assign(globalThis, { innerWidth: 1280, innerHeight: 800 });

test("folder filters preserve the order within each directory and the window totals", () => {
  const sessions = [
    {klax_id:"3", name:"Build", cwd:"/src", busy:true},
    {klax_id:"2", name:"Tests", cwd:"/test"},
    {klax_id:"1", name:"Docs", cwd:"/src"},
  ];
  const list = (query, filter, keepRead) => groupFolders(sessions, id => id === "1" ? 4 : 0, query, filter, keepRead);
  const {groups, total, busy, fresh} = list("SRC");
  assert.deepEqual(groups.get("/src").rows.map(({s})=>s.klax_id), ["3", "1"]);
  assert.deepEqual([groups.size, total, busy, fresh], [1, 4, 1, 1]);
  assert.equal(list("tests").groups.get("/test").rows.length, 1);
  const ids = (filter, keep) => [...list("", filter, keep).groups.values()].flatMap(g => g.rows.map(({s}) => s.klax_id));
  assert.deepEqual(ids("busy"), ["3"]);
  assert.deepEqual(ids("unread"), ["1"]);
  assert.deepEqual(ids("unread", "2"), ["2", "1"]);
  assert.equal(list("missing").total, 4);
});

test("search looks only at what the list shows and tells where it has found a session", t => {
  setHome("/home/studio");
  t.after(() => setHome(""));
  const sessions = [
    {name:"Studio (старая)", cwd:"/home/studio/web", groups:["studio"]},
    {name:"v2.10.x", cwd:"/home/studio/web", groups:["studio"]},
    {name:"Отчёт", cwd:"/home/studio/web/news"},
    {name:"news (бот)", cwd:"/home/studio/web"},
  ];
  const list = (query, ...sections) => [...groupFolders(sessions, () => 0, query, "", "", sections).groups]
    .map(([key, {rows}]) => [key, ...rows.map(({s, path}) => path ? s.name + ": " + path : s.name)]);
  assert.deepEqual(list("studio", "group"), [["studio", "Studio (старая)", "v2.10.x"]]);
  assert.deepEqual(list("studio", "folder"), [["/home/studio/web", "Studio (старая)"]]);
  assert.deepEqual(list("NEWS", "group"), [["", "Отчёт: ~/web/news", "news (бот)"]]);
  assert.deepEqual(list("news", "folder"), [["/home/studio/web/news", "Отчёт"], ["/home/studio/web", "news (бот)"]]);
  assert.deepEqual(list("news", "group", "folder"), [["", "Отчёт", "news (бот)"]]);
  assert.deepEqual(list(" /home/studio/web/news", "group"), [["", "Отчёт: ~/web/news"]]);
  assert.deepEqual(list("(бот", "group"), [["", "news (бот)"]]);
  assert.deepEqual(list("v2x10", "group"), []);
  // Every word has to be found, each in any of the texts.
  assert.deepEqual(list("web news", "group"), [["", "Отчёт: ~/web/news", "news (бот): ~/web"]]);
  assert.deepEqual(list(" News  WEB ", "folder"), [["/home/studio/web/news", "Отчёт"], ["/home/studio/web", "news (бот)"]]);
  assert.deepEqual(list("2.10 studio", "group"), [["studio", "v2.10.x"]]);
  assert.deepEqual(list("бот news", "group"), [["", "news (бот)"]]);
  assert.deepEqual(list("studio news", "group"), []);
});

test("folder order uses matching rows, exact activity and stable tab order for ties", () => {
  const sessions = [
    {name:"Б", cwd:"/b"},
    {name:"А10", cwd:"/a", last_activity:"1798300000000000001"},
    {name:"Г", cwd:"/b", last_activity:"1798300000000000001"},
    {name:"В", cwd:"/b", last_activity:"1798300000000000001"},
    {name:"А2", cwd:"/a", last_activity:"1798300000000000002"},
    {name:"Д", cwd:"/c"},
  ];
  function names(query = ""){
    const {groups} = groupFolders(sessions, () => 0, query, "", "");
    return [...groups.values()].map(g => g.rows.map(({s}) => s.name));
  }
  assert.deepEqual(names(), [["А2", "А10"], ["Г", "В", "Б"], ["Д"]]);
  sessions[4].last_activity = sessions[1].last_activity;
  assert.deepEqual(names(), [["Г", "В", "Б"], ["А10", "А2"], ["Д"]]);
  sessions[5].last_activity = "1798300000000000003";
  assert.deepEqual(names()[0], ["Д"]);
  assert.deepEqual(names("А"), [["А10", "А2"]]);
  assert.deepEqual(sessions.map(s => s.name), ["Б", "А10", "Г", "В", "А2", "Д"]);
});

test("folder totals sum unread events in matching rows without changing the window total", () => {
  const sessions = [
    {klax_id:"1", name:"Build", cwd:"/src", busy:true},
    {klax_id:"2", name:"Docs", cwd:"/src"},
    {klax_id:"3", name:"Test", cwd:"/test"},
  ];
  const counts = {"1":4, "2":8, "3":2};
  const list = (query, filter) => groupFolders(sessions, id => counts[id], query, filter);
  const {groups, fresh, total} = list("");
  assert.equal(groups.get("/src").unread, 12);
  assert.equal(groups.get("/test").unread, 2);
  assert.deepEqual([fresh, total], [3, 14]);
  assert.equal(list("docs").groups.get("/src").unread, 8);
  assert.equal(list("", "busy").groups.get("/src").unread, 4);
  counts["2"] = 0;
  assert.equal(list("docs").groups.get("/src").unread, 0);
  assert.equal(list("docs").total, 6);
});

test("groups rank by activity at every level, count sessions once and keep ungrouped sessions last", () => {
  const sessions = [
    {klax_id:"1", name:"One", cwd:"/docs", last_activity:"9"},
    {klax_id:"2", name:"Two", cwd:"/app", groups:["Фронт","Релиз"], busy:true, last_activity:"1"},
    {klax_id:"3", name:"Three", cwd:"/docs", groups:["Релиз"], last_activity:"5"},
    {klax_id:"4", name:"Four", cwd:"/app", groups:["Релиз"], last_activity:"3"},
  ];
  const list = (query="", filter="", levels=["group","folder"]) =>
    groupFolders(sessions, id => id === "2" ? 4 : id === "3" ? 2 : 0, query, filter, "", levels);
  const flat = list("", "", ["group"]);
  assert.deepEqual([...flat.groups.keys()], ["Релиз","Фронт",""]);
  assert.deepEqual(flat.groups.get("Релиз").rows.map(r=>r.s.name), ["Three","Four","Two"]);
  assert.equal(flat.groups.get("Релиз").groups, undefined);
  assert.deepEqual([flat.total,flat.fresh,flat.busy], [6,2,1]);
  const {groups, total, fresh, busy} = list();
  assert.deepEqual([total,fresh,busy], [6,2,1]);
  assert.deepEqual([...groups.keys()], ["Релиз","Фронт",""]);
  const release = groups.get("Релиз");
  assert.equal(release.unread, 6);
  assert.equal(groups.get("Фронт").unread, 4);
  assert.deepEqual([...release.groups.keys()], ["/docs","/app"]);
  assert.equal(release.groups.get("/docs").unread, 2);
  assert.equal(release.groups.get("/app").unread, 4);
  assert.deepEqual(release.groups.get("/app").rows.map(r=>r.s.name), ["Four","Two"]);
  assert.deepEqual([...list("фРОНТ").groups.keys()], ["Фронт"]);
  assert.deepEqual([...list("/app").groups.keys()], ["Релиз","Фронт"]);
  assert.deepEqual([...list("Two").groups.keys()], ["Фронт","Релиз"]);
  assert.deepEqual([...list("Без группы").groups.keys()], [""]);
  const filtered = list("", "busy");
  assert.deepEqual([...filtered.groups.keys()], ["Фронт","Релиз"]);
  assert.equal(filtered.groups.get("Релиз").unread, 4);
  assert.equal(filtered.total, 6);
  // A window limited to a group shows no other group of its sessions, nor finds them by its name.
  const limited = query => groupFolders(sessions, () => 0, query, "", "", ["group","folder"], new Map(), undefined, "Релиз").groups;
  assert.deepEqual([...limited("").keys()], ["Релиз"]);
  assert.deepEqual(limited("").get("Релиз").rows.map(r=>r.s.name), ["Three","Four","Two"]);
  assert.deepEqual([...limited("").get("Релиз").groups.keys()], ["/docs","/app"]);
  assert.equal(limited("Фронт").size, 0);
});

test("pinned items come first as they were placed, and the rest follow by activity", () => {
  const sessions = [
    {klax_id:"1", cwd:"/docs", groups:["Релиз"], last_activity:"9"},
    {klax_id:"2", cwd:"/app", groups:["Релиз"], last_activity:"8"},
    {klax_id:"3", cwd:"/app", groups:["Фронт","Релиз"], last_activity:"7"},
    {klax_id:"4", cwd:"/app", last_activity:"10"},
  ];
  const list = (pins, ...sections) => groupFolders(sessions, () => 0, "", "", "", sections, new Map(pins)).groups;
  const ids = ({rows}) => rows.map(({s}) => s.klax_id);
  // What is not listed now keeps its pin.
  assert.deepEqual([...list([[null, ["Фронт","Архив"]]], "group").keys()], ["Фронт","Релиз",""]);
  assert.deepEqual([...list([[null, ["","Фронт"]]], "group").keys()], ["","Фронт","Релиз"]);
  assert.deepEqual([...list([[null, ["/app"]]], "folder").keys()], ["/app","/docs"]);
  // A pin belongs to one list. The freshest session ranks its section wherever it stands there.
  const flat = list([['[null,"Релиз"]', ["3","2"]]], "group");
  assert.deepEqual([...flat.keys()], ["Релиз","Фронт",""]);
  assert.deepEqual(ids(flat.get("Релиз")), ["3","2","1"]);
  const {groups} = list([['[null,"Релиз"]', ["/app"]], ['["Релиз","/app"]', ["3"]]], "group", "folder").get("Релиз");
  assert.deepEqual([...groups.keys()], ["/app","/docs"]);
  assert.deepEqual(ids(groups.get("/app")), ["3","2"]);
});

test("a new pin goes below the others, and windows keep the pins of one another", () => {
  let stored = new Map(), focused = 0;
  const group = '[null,"C"]';
  const open = () => {
    const strip = new TabStrip(new Element(), {}), shown = new Set();
    strip.loadPins = () => new Map(stored);
    strip.savePins = pins => { stored = pins; };
    strip.renderTabs = () => {};
    return (list, key) => { // a press on a pin, by what this window shows
      const item = new Element();
      item.dataset = {group:key};
      item.classList.toggle("pinned", shown.has(key));
      if(!shown.delete(key)) shown.add(key);
      strip.togglePin(item, list);
    };
  };
  globalThis.document = {activeElement:{focus: () => focused++}};
  try {
    const first = open(), second = open();
    for(const key of ["A","","C","A"]) first(null, key);
    second(group, "7");
    second(null, "D");
    assert.deepEqual([...stored], [[null, ["","C","D"]], [group, ["7"]]]);
    first(null, "D"); // pinned there already
    second(null, "D");
    first(null, "D"); // unpinned there already
    assert.deepEqual(stored.get(null), ["","C"]);
  } finally { delete globalThis.document; }
  assert.equal(focused, 9);
});

test("a move leaves the hidden pins where they are and does not bring back a pin gone meanwhile", () => {
  assert.deepEqual(reorder(["","C","D"], ["D",""]), ["D","C",""]);
  assert.deepEqual(reorder(["C","D"], ["D","B","C"]), ["D","C"]);
});

function classes(){
  const names = new Set();
  return { contains: name => names.has(name), add: name => names.add(name), remove: name => names.delete(name), toggle:(name,on)=>on?names.add(name):names.delete(name) };
}

class Element {
  scrollLeft = 0;
  clientLeft = 0;
  clientWidth = 0;
  getBoundingClientRect() { return { left: 0, top: 0, right: 0, bottom: 0, width: 0 }; }
  children = [];
  dataset = {};
  style = {};
  inert = false;
  parentNode = null;
  classList = classes();
  parts = new Map();
  addEventListener() {}
  get firstElementChild() { return this.children[0] || null; }
  get nextElementSibling() { const siblings = this.parentNode.children; return siblings[siblings.indexOf(this) + 1] || null; }
  getClientRects() { return []; }
  getAnimations() { return []; }
  animate() { return { set onfinish(done) { done(); } }; }
  querySelector(selector) {
    if(!this.parts.has(selector)) this.parts.set(selector, new Element());
    return this.parts.get(selector);
  }
  querySelectorAll() { return this.children.slice(); }
  remove() {
    if(this.parentNode) {
      const siblings = this.parentNode.children;
      siblings.splice(siblings.indexOf(this), 1);
      this.parentNode = null;
    }
  }
  insertBefore(node, ref) {
    if(node === ref) return node;
    node.remove();
    const index = ref == null ? this.children.length : this.children.indexOf(ref);
    assert.ok(index >= 0);
    this.children.splice(index, 0, node);
    node.parentNode = this;
    return node;
  }
  appendChild(node) { return this.insertBefore(node, null); }
}

test("clearing folder search keeps focus and only consumes Escape with a query", () => {
  const search = new Element(), input = search.querySelector("input");
  const strip = new TabStrip(new Element(), {});
  const queries = [];
  strip.strip.replaceChildren = () => {};
  strip.renderTabs = () => queries.push(input.value);
  strip.setFolders({search, filters:new Element(), title:new Element()});
  let focused = 0, prevented = 0;
  input.focus = () => focused++;
  const escape = {key:"Escape", preventDefault:() => prevented++};
  input.value = "docs";
  input.oninput();
  input.onkeydown({...escape, isComposing:true});
  assert.equal(input.value, "docs");
  input.onkeydown(escape);
  input.onkeydown(escape);
  input.value = "src";
  input.oninput();
  search.querySelector("button").onclick();
  assert.deepEqual(queries, ["docs", "", "src", ""]);
  assert.equal(focused, 2);
  assert.equal(prevented, 1);
});

test("deletion requires confirmation for the session whose settings are open", async () => {
  const prompts = [], requests = [], notices = [];
  const context = vm.createContext({
    isReadOnly: () => false,
    uiConfirm(...args){ prompts.push(args); return context.confirmed; },
    api(path, options){ requests.push([path, JSON.parse(options.body)]); return {ok:false}; },
    apiError: () => "last session",
    onNotice: message => notices.push(message),
  });
  const source = readFileSync(new URL("./tabs.js", import.meta.url), "utf8")
    .replace(/^import .*;\n/gm, "").replace(/^export /gm, "");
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

test("strip resize preserves manual browsing and centering yields to a drag", () => {
  let resized;
  const scrolls = [];
  const tab = { offsetLeft: 500, offsetWidth: 100 };
  const strip = {
    scrollLeft: 470, clientLeft: 0, clientWidth: 300, scrollWidth: 1000,
    addEventListener() {},
    querySelector: () => tab,
    getBoundingClientRect: () => ({ left: 80, width: 300 }),
    scrollTo(options) { scrolls.push(options); this.scrollLeft = options.left; },
  };
  const flags = new Map();
  let scrolled;
  const wrap = { scrollTop: 0, classList: { toggle: (name, on) => flags.set(name, on), remove: name => flags.set(name, false) }, addEventListener(name, fn) { scrolled = fn; } };
  const context = vm.createContext({
    document: {
      getElementById: id => id === "tabs" ? strip : id === "tabswrap" ? wrap : null,
      querySelector: () => null, addEventListener() {},
    },
    ResizeObserver: class {
      constructor(callback) { this.callback = callback; }
      observe(element) { assert.equal(element, strip); resized = this.callback; }
    },
  });
  const source = readFileSync(new URL("./tabs.js", import.meta.url), "utf8")
    .replace(/^import .*;\n/gm, "").replace(/^export /gm, "");
  wrap.querySelector = () => strip;
  context.wrap = wrap;
  vm.runInContext(source + "\nconst nav = new TabStrip(wrap, {}); nav.mount();", context);
  strip.clientWidth = 280;
  resized();
  assert.equal(strip.scrollLeft, 470);
  assert.equal(flags.get("overflow-left"), true);
  assert.equal(flags.get("overflow-right"), true);
  vm.runInContext("nav.dragging = true; nav.centerActiveTab(true);", context);
  resized();
  assert.equal(scrolls.length, 0);
  vm.runInContext("nav.dragging = false; nav.centerActiveTab(true);", context);
  assert.equal(strip.scrollLeft, 410);
  assert.equal(scrolls.length, 1);
  flags.clear();
  vm.runInContext("nav.folders = {};", context); // the list in a sidebar has an edge at the top instead
  for(const [top, cut] of [[1, false], [2, true], [0, false], [-30, false]]){ // iOS pulls it past the top
    wrap.scrollTop = top;
    scrolled();
    assert.deepEqual([...flags], [["overflow-top", cut]]);
  }
  wrap.scrollTop = 60;
  scrolled();
  strip.replaceChildren = () => {};
  vm.runInContext("nav.setFolders(null);", context); // another interface starts from the top
  assert.equal(flags.get("overflow-top"), false);
});

test("badge width changes hold a visible active tab without reclaiming manual browsing", () => {
  const strip = new Element();
  strip.clientWidth = 300;
  const width = tab => 100 + (tab.querySelector(".badge").classList.contains("gone") ? 0 : 30);
  const left = tab => strip.children.slice(0, strip.children.indexOf(tab)).reduce((n, t) => n + width(t), 0);
  let faded;
  const context = vm.createContext({
    ...still,
    document: {
      title: "klax",
      getElementById: id => id === "tabs" ? strip : null,
      createElement: () => {
        const tab = new Element();
        tab.getBoundingClientRect = () => ({ left: left(tab) - strip.scrollLeft, width: width(tab) });
        const badge = tab.querySelector(".badge"), ways = [];
        badge.getAnimations = () => ways;
        badge.animate = (frames, {id}) => { const way = {id}; ways.push(way); faded = () => { ways.length = 0; way.onfinish(); }; return way; };
        return Object.defineProperties(tab, { offsetLeft: { get: () => left(tab) }, offsetWidth: { get: () => width(tab) } });
      },
    },
    requestAnimationFrame() {},
    currentScope: () => "root", sameScope: (a, b) => a === b,
    isReadOnly: () => false, titlePrefix: () => "",
  });
  const source = readFileSync(new URL("./tabs.js", import.meta.url), "utf8")
    .replace(/^import .*;\n/gm, "").replace(/^export /gm, "");
  vm.runInContext(source + `
    let unread = {};
    const nav = new TabStrip({querySelector: () => document.getElementById("tabs"), classList:{toggle(){}}, addEventListener(){}}, {unread: id => unread[id] || 0});
    nav.sessions = ["a", "b", "c", "d", "e"].map(klax_id => ({ klax_id }));
    nav.renderTabs("e");
  `, context);
  strip.scrollLeft = 200;
  const render = code => vm.runInContext(code + '; nav.renderTabs("e");', context);
  render('unread.a = 1');
  assert.equal(strip.scrollLeft, 230);
  assert.equal(strip.children[4].getBoundingClientRect().left, 200);
  render('unread.a = 0');
  assert.equal(strip.scrollLeft, 230); // the count keeps its place until it has faded out
  render('');
  assert.equal(strip.scrollLeft, 230);
  faded();
  assert.equal(strip.scrollLeft, 200);
  context.sight = () => () => false;
  render('unread.a = 1');
  render('unread.a = 0');
  assert.equal(strip.scrollLeft, 200); // out of sight the count is gone at once
  context.sight = still.sight;
  render('unread.e = 1');
  assert.equal(strip.scrollLeft, 230);
  strip.scrollLeft = 0;
  render('unread.b = 1');
  assert.equal(strip.scrollLeft, 0);
  strip.scrollLeft = 260;
  render('nav.dragging = true; unread.c = 1');
  assert.equal(strip.scrollLeft, 260);
  const scrolls = [], events = {};
  strip.scrollWidth = 1000;
  strip.scrollTo = options => scrolls.push(options);
  strip.querySelector = () => strip.children[4];
  strip.addEventListener = (name, fn) => { events[name] = fn; };
  vm.runInContext('nav.mount(); nav.dragging = false; unread.c = 0;', context);
  strip.scrollLeft = 320;
  vm.runInContext('nav.centerActiveTab(true)', context);
  const firstTarget = scrolls[0].left;
  render('');
  assert.equal(strip.scrollLeft, 320);
  assert.equal(scrolls.length, 1);
  render('unread.a = 1');
  assert.equal(strip.scrollLeft, 320);
  assert.equal(scrolls.at(-1).left, firstTarget + 30);
  events.pointerdown();
  render('unread.a = 0');
  faded();
  assert.equal(scrolls.length, 2);
  assert.equal(strip.scrollLeft, 290);
  vm.runInContext('nav.centerActiveTab(true)', context);
  strip.scrollLeft = scrolls.at(-1).left;
  events.scroll();
  assert.equal(vm.runInContext('nav.centerTarget', context), null);
});

test("scope changes reconcile tab order in one render and preserve retained nodes", () => {
  const strip = new Element();
  globalThis.document = {
    getElementById: id => id === "tabs" ? strip : null,
    getAnimations: () => [],
    createElement: () => new Element(),
    title: "klax",
  };
  globalThis.requestAnimationFrame = () => {};
  try {
    const nav = new TabStrip({ querySelector: () => strip, classList: strip.classList }, {});
    const sequences = [["a", "b", "c"], ["c"], ["a", "b", "c"], ["b", "c"], ["c", "b", "a"], [], ["d", "e"], ["a", "b", "c"]];
    for(const ids of sequences) {
      const retained = new Map(strip.children.map(node => [node.dataset.klax_id, node]));
      nav.reconcileSessions(ids.map(id => ({ klax_id: id })), ids.at(-1));
      assert.deepEqual(strip.children.map(node => node.dataset.klax_id), ids);
      for(const node of strip.children) {
        const previous = retained.get(node.dataset.klax_id);
        if(previous) assert.equal(node, previous);
      }
      const nodes = strip.children.slice();
      nav.renderTabs(ids[0]);
      assert.deepEqual(strip.children, nodes);
    }
  } finally {
    delete globalThis.document;
    delete globalThis.requestAnimationFrame;
  }
});

test("a new session is drawn without a measure of it, which would lay the page out again", () => {
  const strip = new Element();
  let measured = 0;
  globalThis.requestAnimationFrame = () => {};
  globalThis.document = {
    title: "klax",
    getAnimations: () => [],
    createElement: () => Object.assign(new Element(), { getBoundingClientRect(){ measured++; return strip.getBoundingClientRect(); } }),
  };
  try {
    const nav = new TabStrip({ querySelector: () => strip, classList: strip.classList }, {});
    nav.reconcileSessions([{ klax_id: "a", name: "A", busy: true }, { klax_id: "b", name: "B" }], "a");
    assert.deepEqual(strip.children.map(tab => tab.querySelector(".tname").textContent), ["A", "B"]);
    assert.equal(measured, 0);
  } finally {
    delete globalThis.document;
    delete globalThis.requestAnimationFrame;
  }
});

test("active tabs center on entry and scope changes without overriding manual browsing on refresh", () => {
  const strip = new Element();
  Object.assign(strip, { scrollLeft: 0, clientLeft: 0, clientWidth: 300, scrollWidth: 1000 });
  strip.getBoundingClientRect = () => ({ left: 80, top: 0, right: 380, bottom: 40, width: 300 });
  strip.querySelector = () => strip.children.find(t => t.classList.contains("active"));
  const scrolls = [];
  strip.scrollTo = options => { scrolls.push(options); strip.scrollLeft = options.left; };
  const frames = [];
  globalThis.requestAnimationFrame = fn => frames.push(fn);
  globalThis.document = {
    getElementById: id => id === "tabs" ? strip : null,
    getAnimations: () => [],
    createElement: () => {
      const tab = new Element();
      const left = () => strip.children.indexOf(tab) * 100;
      tab.getBoundingClientRect = () => {
        const x = 80 + left() - strip.scrollLeft;
        return { left: x, top: 0, right: x + 100, bottom: 40, width: 100 };
      };
      return Object.defineProperties(tab, { offsetLeft: { get: left }, offsetWidth: { value: 100 } });
    },
    title: "klax",
  };
  const flush = () => { while(frames.length) frames.shift()(); };
  try {
    const nav = new TabStrip({ querySelector: () => strip, classList: strip.classList }, {});
    setScope(ROOT);
    nav.reconcileSessions(Array.from({ length: 10 }, (_, i) => ({ klax_id: String(100 + i) })), "105");
    flush();
    assert.equal(strip.scrollLeft, 400);

    strip.scrollLeft = 470;
    nav.renderTabs("105");
    flush();
    assert.equal(strip.scrollLeft, 470);
    assert.equal(scrolls.length, 1);

    setScope({ kind: "group", name: "work" });
    nav.renderTabs("105");
    flush();
    assert.equal(strip.scrollLeft, 400);

    nav.renderTabs("100");
    flush();
    assert.equal(strip.scrollLeft, 0);
    nav.renderTabs("109");
    flush();
    assert.equal(strip.scrollLeft, 700);

    // Rapid selections settle on the current DOM's active tab.
    nav.renderTabs("102");
    nav.renderTabs("106");
    flush();
    assert.equal(strip.scrollLeft, 500);
  } finally {
    setScope(ROOT);
    delete globalThis.document;
    delete globalThis.requestAnimationFrame;
  }
});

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
    api(path, options){
      let resolve;
      const promise = new Promise(done => { resolve = done; });
      requests.push({ path, options, resolve });
      return promise;
    },
  });
  const source = readFileSync(new URL("./tabs.js", import.meta.url), "utf8")
    .replace(/^import .*;\n/gm, "").replace(/^export /gm, "");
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
  assert.deepEqual(JSON.parse(h.requests[0].options.body), { backend: "codex" });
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
