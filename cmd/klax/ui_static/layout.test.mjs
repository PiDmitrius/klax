import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { classic, dragEdge, folders, groups, mountLayout, nested, presets, viewPreference } from "./layout.js";

const page = readFileSync(new URL("./index.html", import.meta.url), "utf8");
const modules = Array.from(page.matchAll(/data-module="(\w+)"/g), ([, module]) => ({
  dataset: { module }, cloneNode(){ return { module }; }
}));
function box(){
  return { children: [], appendChild(el){ this.children.push(el); } };
}
function mount(preset, existing){
  const host = { ownerDocument: { createElement: box, createDocumentFragment: box }, replaceChildren(tree){ this.tree = tree; } };
  const roots = mountLayout(host, {content:{children:modules}}, preset, existing);
  return { roots, column: host.tree.children[0] };
}

test("the interface menu offers tabs, groups, directories and directories within groups", () => {
  assert.deepEqual(presets.map(({label, sections}) => [label, sections]),
    [["Классика", undefined], ["Группы", ["group"]], ["Каталоги", ["folder"]], ["Группы + Каталоги", ["group", "folder"]]]);
});

test("Classic keeps the toolbar, chat and editor in reading order", () => {
  const { roots, column } = mount(classic);
  assert.equal(column.className, "layout-column");
  const [bar, log, editor] = column.children;
  assert.equal(bar.className, "layout-row");
  assert.deepEqual(bar.children.map(el => el.module), ["system", "groups", "sessions", "new", "theme"]);
  assert.equal(log, roots.chat);
  assert.equal(editor, roots.composer);
  assert.equal(Object.keys(roots).length, 7);
});

test("switching between layouts moves the existing chat, editor and session controls", () => {
  const {roots} = mount(classic);
  const old = {...roots};
  const {column:split} = mount(folders, roots);
  assert.equal(split.className, "layout-split");
  const [sidebar, main] = split.children;
  assert.deepEqual(sidebar.children[0].children.map(el => el.module), ["system", "groups", "search", "new"]);
  assert.equal(sidebar.children[1], old.sessions);
  assert.equal(sidebar.children[2], roots.filters);
  assert.equal(sidebar.children[3], roots.edge);
  assert.equal(main.children[0].children.length, 1);
  const [left] = main.children[0].children;
  assert.deepEqual(left.children.map(el => el.module), ["toggle", "title"]);
  assert.equal(main.children[1], old.chat);
  assert.equal(main.children[2], old.composer);
  assert.equal(Object.keys(roots).length, modules.length);
  const grouped = mount(groups, roots);
  assert.deepEqual(grouped.column.children[0].children[0].children.map(el => el.module), ["system", "groups", "search"]);
  assert.equal(grouped.column.children[0].children[1], old.sessions);
  assert.equal(grouped.column.children[1].children[1], old.chat);
  const back = mount(classic, roots);
  assert.equal(back.column.children[0].children[2], old.sessions);
  assert.equal(back.column.children[0].children[3], old.new);
  assert.equal(back.column.children[0].children[4], old.theme);
  assert.equal(back.column.children[1], old.chat);
});

test("view choice is local to user, role and application, with a reversible URL override", () => {
  const store = new Map(), urls = [];
  globalThis.location = {pathname:"/demo/", search:"", hash:"#work/session"};
  globalThis.localStorage = {getItem:k=>store.get(k) ?? null, setItem:(k,v)=>store.set(k,v)};
  globalThis.history = {replaceState:(_s,_t,url)=>urls.push(url)};
  try {
    const current = () => viewPreference("demo", false);
    assert.equal(current().preset, classic);
    current().save(folders);
    assert.equal(current().preset, folders);
    assert.equal(viewPreference("other", false).preset, classic);
    assert.equal(viewPreference("demo", true).preset, classic);
    location.pathname = "/other/";
    assert.equal(current().preset, classic);
    location.pathname = "/demo/";
    location.search = "?ui=classic&x=1";
    assert.equal(current().preset, classic);
    current().save(classic);
    assert.deepEqual(urls, ["/demo/?x=1#work/session"]);
    location.search = "?ui=missing";
    assert.equal(current().invalid, true);
    assert.equal(current().preset, classic);
    for(const preset of presets){
      location.search = "?ui=" + preset.name;
      assert.equal(current().preset, preset);
    }
  } finally {
    delete globalThis.location;
    delete globalThis.localStorage;
    delete globalThis.history;
  }
});

test("each sidebar keeps its pinned items, its folded sections and whether it is hidden", () => {
  const store = new Map();
  globalThis.location = {pathname:"/demo/", search:""};
  globalThis.localStorage = {getItem:k=>store.get(k) ?? null, setItem:(k,v)=>store.set(k,v)};
  try {
    const current = (readOnly = false) => viewPreference("demo", readOnly);
    const kept = (preset, readOnly) => ["pins","closed","hidden"].map(what => current(readOnly)[what](preset));
    const none = [new Map(), new Set(), false];
    assert.deepEqual(kept(groups), none);
    const pins = new Map([[null, ["","Релиз"]], ['["Релиз","/app"]', ["3"]]]);
    const closed = new Set(['[null,"Релиз"]', '["Релиз","/app"]']);
    current().savePins(groups, pins);
    current().saveClosed(groups, closed);
    current().saveHidden(groups, true);
    assert.deepEqual(kept(groups), [pins, closed, true]);
    for(const preset of [folders, nested]) assert.deepEqual(kept(preset), none);
    assert.deepEqual(kept(groups, true), none);
    current().saveHidden(groups, false);
    assert.equal(current().hidden(groups), false);
    assert.equal(current().width(), 0);
    current().saveWidth(412); // the same for every sidebar
    assert.deepEqual([current().width(), current(true).width()], [412, 0]);
    for(const key of store.keys()) store.set(key, "[[");
    assert.deepEqual([...kept(groups), current().width()], [...none, 0]);
    localStorage.setItem = () => { throw new Error("storage is full"); };
    assert.throws(() => current().savePins(groups, pins));
    current().saveClosed(groups, closed);
    current().saveHidden(groups, true);
    current().saveWidth(300);
  } finally {
    delete globalThis.location;
    delete globalThis.localStorage;
  }
});

test("the border of the sidebar follows the pointer and keeps the width it is left at", async () => {
  const widths = [], saved = [], events = [];
  const panel = { offsetWidth: 320, style: { getPropertyValue: () => widths.at(-1) || "", setProperty(name, value){
    assert.equal(name, "--panel-width");
    widths.push(value);
    panel.offsetWidth = Math.max(272, Math.min(700, parseInt(value))); // the limits are set by the styles
  } } };
  const held = new Set(), captured = new Set();
  const edge = { parentElement: panel, classList: { add: name => held.add(name), remove: name => held.delete(name) },
    setPointerCapture: id => captured.add(id), releasePointerCapture(id){ captured.delete(id); this.onlostpointercapture({pointerId:id}); } };
  dragEdge(edge, finished => { events.push("begin"); finished.then(() => events.push("end")); }, px => saved.push(px));
  const press = (clientX, more) => edge.onpointerdown({button:0, isPrimary:true, pointerId:1, clientX, ...more});
  const move = (clientX, buttons = 1, pointerId = 1) => edge.onpointermove?.({buttons, clientX, pointerId});
  let kept = true;
  edge.onmousedown({preventDefault(){ kept = false; }});
  assert.equal(kept, false); // the focus stays in the message field
  press(322, {button:2});
  press(322, {isPrimary:false});
  assert.equal(captured.size, 0);
  press(322); // a click alone changes nothing
  move(322);
  assert.deepEqual([...captured], [1]);
  edge.releasePointerCapture(1);
  assert.deepEqual([widths, saved, events, held.size], [[], [], [], 0]);
  press(322);
  move(402.4);
  move(1500);
  assert.deepEqual([widths, saved, [...held]], [["400px", "1498px"], [], ["held"]]);
  move(1400, 0); // released where the page could not see it
  await null;
  assert.deepEqual([widths, saved, events, held.size], [["400px", "1498px", "700px"], [700], ["begin", "end"], 0]);
  move(500);
  assert.equal(widths.length, 3);
  press(701); // from where the border stands, not from where the pointer went
  move(691);
  edge.releasePointerCapture(1);
  assert.deepEqual(saved, [700, 690]);
  press(691);
  press(400, {pointerId:2}); // a mouse beside the finger, or one more finger, does not take over
  move(300, 1, 2);
  edge.onpointercancel({pointerId:2});
  edge.onlostpointercapture({pointerId:2});
  assert.deepEqual([[...captured], widths.at(-1)], [[1], "690px"]);
  move(688);
  edge.onpointercancel({pointerId:1}); // the finger has turned out to scroll
  edge.releasePointerCapture(1);
  await null;
  assert.deepEqual([widths.slice(-2), saved, events.length, held.size], [["687px", "690px"], [700, 690], 6, 0]);
});

test("position follows the preset and roots are local to the mount", () => {
  const bottom = mount({ layout: { column: ["chat", "composer", classic.layout.column[0]] } });
  assert.equal(bottom.column.children[2].children[2], bottom.roots.sessions);
  assert.notEqual(bottom.roots.chat, mount(classic).roots.chat);
  for(const name of ["chat", "unknown"]){
    assert.throws(() => mount({layout:{column:["chat", name]}}), /Invalid layout module/);
  }
});
