// motion.js — what a movement looks like in its first and last moment.
import { writeFileSync } from "node:fs";
import { PNG } from "pngjs";
import { expect, test } from "./stand.js";

// difference counts the points in which two pictures differ. A point does when its colour is not found around it in the
// other picture and the colour of its surroundings is another one as well: smoothing and a shift of less than a pixel
// do not count. `all` has them too. What is under the mask is left out.
export function difference(before, after, mask){
  if(before.equals(after)) return { all: 0, count: 0, where: "" };
  const { width: w, height: h, data: A } = PNG.sync.read(before), { data: B } = PNG.sync.read(after);
  const at = (x, y) => 4 * (Math.min(h - 1, Math.max(0, y)) * w + Math.min(w - 1, Math.max(0, x)));
  const around = (data, x, y, c) => { const values = []; for(let i = 0; i < 9; i++) values.push(data[at(x + i % 3 - 1, y + (i / 3 | 0) - 1) + c]); return values; };
  const strange = (data, other, x, y) => [0, 1, 2].some(c => {
    const near = around(other, x, y, c), low = Math.min(...near), high = Math.max(...near), off = Math.max(low - data[at(x, y) + c], data[at(x, y) + c] - high);
    return off > 20 && off > high - low; // a line shifted by half a pixel loses up to half of its contrast
  });
  const sum = values => values.reduce((a, b) => a + b);
  let count = 0, all = 0, left = w, top = h, right = 0, bottom = 0;
  for(let y = 0, o = 0; y < h; y++) for(let x = 0; x < w; x++, o += 4){
    if([0, 1, 2].every(c => Math.abs(A[o + c] - B[o + c]) <= 20)) continue;
    if(mask && x >= mask.x && x < mask.x + mask.width && y >= mask.y && y < mask.y + mask.height) continue;
    all++;
    if([0, 1, 2].every(c => Math.abs(sum(around(A, x, y, c)) - sum(around(B, x, y, c))) <= 9 * 36) || !strange(A, B, x, y) && !strange(B, A, x, y)) continue;
    count++; left = Math.min(left, x); right = Math.max(right, x); top = Math.min(top, y); bottom = Math.max(bottom, y);
  }
  return { all, count, where: count ? `${count} points in ${left},${top} ${right - left + 1}×${bottom - top + 1}` : "" };
}

// save keeps the pictures of a failed test in its directory.
export const save = (name, pictures) => {
  for(const [what, picture] of Object.entries(pictures)) writeFileSync(test.info().outputPath(`${name.replace(/\W+/g, "-")}-${what}.png`), picture);
};

// leaps are the properties that take two values over the whole movement: they leap half-way instead of moving.
const leaps = page => page.evaluate(() => {
  const found = new Set();
  for(const a of finite()){
    const { effect, currentTime } = a, { endTime } = effect.getComputedTiming();
    const names = [...new Set(effect.getKeyframes().flatMap(Object.keys))].filter(name => !/^(offset|computedOffset|easing|composite|visibility|zIndex|overflow.*|pointerEvents)$/.test(name));
    const values = Array.from({ length: 11 }, (_, i) => {
      a.currentTime = Math.min(endTime * i / 10, endTime - .01);
      const css = getComputedStyle(effect.target, effect.pseudoElement);
      return names.map(name => name.startsWith("--") ? css.getPropertyValue(name) : css[name]);
    });
    a.currentTime = currentTime;
    names.forEach((name, i) => {
      const taken = [...new Set(values.map(value => value[i]))];
      if(name === "minHeight" && taken.includes("auto")) return; // with overflow: hidden that is 0
      if(taken.length === 2) found.add(`${a.animationName || a.transitionProperty || a.id} ${name}: ${taken.join(" → ")}`);
    });
  }
  return [...found];
});

// change makes a change and checks that its movement begins with the picture before it and ends with the one after it.
// `limit` allows for points that change by themselves, `typed` is a field with a text the reader has changed.
export async function change(t, name, act, { limit = 4, typed } = {}){
  const { page } = t, hold = async where => { await page.evaluate(where => { window.freeze = where; }, where); await t.frames(4); };
  await t.idle();
  const before = await t.picture();
  await page.evaluate(() => { window.seen = []; }); await hold("start");
  await act(); await t.frames(4);
  const moves = await page.waitForFunction(() => finite().length, null, { timeout: 1500 }).then(() => true, () => false);
  await t.frames(3);
  const first = await t.picture(), held = await page.evaluate(() => [...new Set(seen)].join(", ")), faults = await leaps(page);
  await hold("end");
  let last = await t.picture();
  // A next part of the movement begins when this one ends: at the place where that has brought everything.
  for(let part = 0; part < 3; part++){
    await page.evaluate(() => { const now = finite(); window.freeze = "start"; for(const a of now) a.finish(); }); await t.frames(4);
    if(!await page.evaluate(() => finite().length)) break;
    const next = await t.picture(), jump = difference(last, next);
    if(jump.count > limit){ faults.push("the next part begins elsewhere: " + jump.where); save(name, { last, next }); }
    faults.push(...await leaps(page));
    await hold("end");
    last = await t.picture();
  }
  await page.evaluate(() => release(true)); await t.idle();
  const after = await t.picture(), jump = difference(before, first, await typed?.boundingBox()), tail = difference(last, after);
  if(!moves) faults.push("nothing moves");
  if(!difference(before, after).all) faults.push("nothing changes");
  if(jump.count > limit) faults.push("it begins elsewhere: " + jump.where);
  if(tail.count > limit) faults.push("it ends elsewhere: " + tail.where);
  if(faults.length) save(name, { before, first, last, after });
  expect.soft(faults, `${name} (${held})`).toEqual([]);
}

// turnBack does something, undoes it half-way and checks that it goes back from there to the picture before.
export async function turnBack(t, name, there, back = there, mask){
  const { page } = t;
  const quiet = async () => { await t.idle(); await t.rest(); await page.evaluate(() => document.activeElement?.blur()); await t.idle(); };
  await quiet();
  const before = await t.picture();
  await page.evaluate(() => { window.freeze = .4; });
  await there(); await t.frames(5);
  const halfway = await t.picture();
  await page.evaluate(() => { window.freeze = "turn"; });
  await back(); await t.frames(5);
  const turned = await t.picture();
  await page.evaluate(() => release()); await quiet();
  const after = await t.picture(), faults = [];
  const jump = difference(halfway, turned, mask), rest = difference(before, after);
  if(!difference(before, halfway).count) faults.push("nothing moves");
  if(jump.count > 12) faults.push("it leaps when turned back: " + jump.where);
  if(rest.count > 12) faults.push("something is left: " + rest.where);
  if(faults.length) save(name, { before, halfway, turned, after });
  expect.soft(faults, name).toEqual([]);
}
