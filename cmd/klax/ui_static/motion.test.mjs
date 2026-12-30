import { test } from "node:test";
import assert from "node:assert/strict";
import { crossfade, flow, places, sight, slide, turn } from "./motion.js";

// An animation under way: `end` finishes it.
function play(options = {}){
  const a = { ...options, live: true, get playState(){ return a.live ? "running" : "finished"; }, turns: 0, reverse(){ a.turns++; }, end(){ a.live = false; a.onfinish?.(); } };
  a.finished = new Promise((resolve, reject) => { a.resolve = resolve; a.cancel = () => reject(new Error("cancelled")); });
  return a;
}
function row(){
  const names = new Set(), played = [];
  return {
    played, names, inert: false, offsetHeight: 40, clientHeight: 38,
    classList: { toggle(name, on){ on ? names.add(name) : names.delete(name); }, remove: name => names.delete(name) },
    getBoundingClientRect: () => ({ height: 40 }),
    getAnimations: () => played.filter(a => a.live),
    animate(frames, options){ const a = play({ ...options, frames }); played.push(a); return a; },
    // Whichever is leaving has no margins of its own in the column.
    style: () => names.has("leaving") ? { paddingBlock: "0px", marginBlock: "0px" } : { paddingBlock: "0px 10px", marginBlock: "0px -11px" },
  };
}

test("a row caught on its way turns back and is let go only when it has left", t => {
  globalThis.getComputedStyle = el => el.style();
  t.after(() => { delete globalThis.getComputedStyle; });
  const el = row(), gone = [];
  flow([el], false);
  flow([el], true, el => gone.push(el));
  assert.deepEqual([el.played.length, el.played[0].turns, el.inert], [1, 1, true]);
  el.played[0].end();
  assert.deepEqual(gone, [el]);
  flow([el], true, el => gone.push(el));
  flow([el], false);
  el.played[1].end();
  assert.deepEqual([gone.length, el.inert, el.names.size], [1, false, 0]);
  assert.deepEqual(el.played[1].frames[1], { height: "40px", paddingBlock: "0px 10px", marginBlock: "0px -11px", overflow: "hidden" });
});

test("a row that comes opens to its final margins, not to those CSS still plays", t => {
  globalThis.getComputedStyle = el => el.style();
  t.after(() => { delete globalThis.getComputedStyle; });
  const el = row(), plays = new Set(["margin-bottom", "color"]);
  el.getAnimations = () => Array.from(plays, transitionProperty => ({ transitionProperty, cancel: () => plays.delete(transitionProperty) }));
  el.style = () => ({ paddingBlock: "0px", marginBlock: plays.has("margin-bottom") ? "0px 6px" : "0px -11px" });
  flow([el], false);
  assert.equal(el.played[0].frames[1].marginBlock, "0px -11px");
  assert.deepEqual([...plays], ["color"]);
});

test("a section caught on its way turns back, and one at rest starts from its look", () => {
  const el = row(), body = row(), parts = [[el, "closed", "open"], [body, "closed", "open"]];
  turn(el, false, parts);
  turn(el, true, parts);
  assert.deepEqual([el, body].map(part => part.played.map(a => a.turns)), [[1], [1]]);
  for(const part of [el, body]) part.played[0].end();
  turn(el, true, parts);
  assert.deepEqual([el, body].map(part => part.played.map(a => a.frames)), [[["closed", "open"], ["open", "closed"]], [["closed", "open"], ["open", "closed"]]]);
});

test("a crossfade turns back on another press and gives way to the next one", async () => {
  const theme = {}, layers = [], listeners = new Set(), done = [];
  globalThis.document = {
    startViewTransition(apply){ apply(); layers.push(play({ effect: { pseudoElement: "::view-transition-new(root)" } })); return { ready: Promise.resolve(), updateCallbackDone: Promise.resolve() }; },
    getAnimations: () => layers.slice(-1),
    addEventListener: (_, f) => listeners.add(f), removeEventListener: (_, f) => listeners.delete(f),
  };
  try {
    const first = crossfade(() => done.push("dark"), theme, () => done.push("light"));
    await Promise.resolve();
    crossfade(() => done.push("again"), theme);
    assert.deepEqual([layers.length, layers[0].turns], [1, 1]);
    layers[0].resolve();
    await first;
    assert.deepEqual(done, ["dark", "light"]);
    const second = crossfade(() => done.push("dark"), theme, () => done.push("light"));
    await Promise.resolve();
    const view = crossfade(() => done.push("groups"));
    await Promise.resolve();
    layers[1].cancel();
    layers[2].resolve();
    await Promise.all([second, view]);
    assert.deepEqual([done.slice(2), listeners.size], [["dark", "groups"], 0]);
  } finally { delete globalThis.document; }
});

test("an element slides only where a part of its way is on the screen", t => {
  Object.assign(globalThis, { document: { getAnimations: () => [] }, innerWidth: 300, innerHeight: 80 });
  t.after(() => { for(const name of ["document", "innerWidth", "innerHeight"]) delete globalThis[name]; });
  const box = (top, height) => ({ left: 0, top, right: 50, bottom: top + height, width: 50 });
  const list = { getBoundingClientRect: () => box(10, 90) }; // the window cuts its last 20 px off
  const ways = [[-40, -20], [-20, 0], [30, 50], [60, 90], [80, 100], [-40, 120]], slid = [];
  const rows = ways.map(([from]) => {
    const row = { parentNode: list, isConnected: true, top: from, getBoundingClientRect: () => box(row.top, 20), animate: () => slid.push(row) };
    return row;
  });
  const seen = places(rows);
  rows.forEach((row, i) => { row.top = ways[i][1]; });
  const inSight = sight(list, seen);
  slide(seen, inSight);
  assert.deepEqual(slid.map(row => rows.indexOf(row)), [1, 2, 3, 5]);
  assert.deepEqual(rows.filter(row => inSight(row)).map(row => rows.indexOf(row)), [2, 3]); // where it has been, a change shows
});
