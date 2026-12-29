import { test } from "node:test";
import assert from "node:assert/strict";
import { crossfade, flow, turn } from "./motion.js";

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
