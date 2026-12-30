// The numbers of unread messages: they come and go in two steps, and their place closes behind them.
import { expect, LONG, test } from "./stand.js";

// counters sets the numbers of several sessions at once.
const counters = (t, unread) => t.send(Object.entries(unread).map(([name, unread]) => {
  const { klax_id } = Object.assign(t.byName(name), { unread });
  return { klax_id, tab: { unread } };
}));

// film looks at a change every 50 ms. What begins at the end of one part of the way is the next one.
const film = async (t, act, look) => {
  const seen = [];
  await t.page.evaluate(() => { window.freeze = "start"; });
  await act(); await t.wait(120);
  for(let part = 0; part < 4; part++){
    const end = await t.page.evaluate(() => Math.max(0, ...finite().map(a => a.effect.getComputedTiming().endTime)));
    if(!end) break;
    for(let ms = 25; ms < end; ms += 50){
      await t.page.evaluate(ms => { window.freeze = ms; return new Promise(done => setTimeout(() => requestAnimationFrame(done), 12)); }, ms);
      seen.push(await look());
    }
    await t.page.evaluate(() => { const played = finite(); window.freeze = "start"; for(const a of played) a.finish(); });
    await t.frames(3); await t.wait(40);
  }
  await t.page.evaluate(() => release(true)); await t.idle();
  return seen;
};

for(const ui of ["groups", "classic"]) test(`a counter goes before its frame narrows and comes once it is wide: ${ui}`, async ({ stand }) => {
  const t = await stand({ ui }), row = name => t.page.locator(".tab").filter({ hasText: name }).first().locator(".frame");
  // In every frame of `act` a number that is seen stands as far from the end of its frame as at rest.
  const check = async (what, act, frames, count = ".badge", end = 13) => {
    const look = () => Promise.all(frames.map(frame => frame.evaluate((frame, count) => {
      const el = frame.querySelector(count), css = el && getComputedStyle(el);
      return { seen: css?.visibility === "visible" ? +css.opacity : 0, end: el && box(frame).right - box(el).right, width: box(frame).width };
    }, count)));
    await t.idle();
    const before = await look(), seen = await film(t, act, look), after = await look();
    for(const i of frames.keys()){
      const way = seen.map(frame => frame[i]), [narrow, wide] = [before[i].width, after[i].width].sort((a, b) => a - b);
      expect.soft(way.some(now => now.seen > .02 && now.seen < .98), `${what}: the number fades`).toBe(true);
      expect.soft(way.some(now => now.width > narrow + .5 && now.width < wide - .5), `${what}: the frame moves`).toBe(true);
      expect.soft(way.filter(now => now.seen > .02 && Math.abs(now.end - end) > .6), `${what}: the number is out of its place`).toEqual([]);
      expect.soft(Math.abs(way.at(-1).width - after[i].width), `${what}: the jump at the end`).toBeLessThanOrEqual(1);
    }
  };
  const Repair = unread => () => counters(t, { Repair: unread });
  const comesAndGoes = async (what, ...where) => {
    for(const unread of [3, 123]) for(const [does, now] of [["comes", unread], ["goes", 0]]) await check(`${what}, ${unread} ${does}`, Repair(now), ...where);
  };
  await comesAndGoes("session", [row("Repair")]);
  await Repair(9)();
  await check("two sessions, 9 goes as 123 comes", () => counters(t, { Repair: 0, Trip: 123 }), [row("Repair"), row("Trip")]);
  await check("two sessions, 123 goes as 7 comes", () => counters(t, { Trip: 0, Repair: 7 }), [row("Repair"), row("Trip")]);
  await Repair(0)();
  if(ui === "groups"){
    const head = t.group("Home").locator(":scope > .folder-head > button").first();
    await head.click();
    await comesAndGoes("folded group", [head], ".scopecount");
    await Repair(3)(); await head.click();
    await check("a group folds", () => head.click(), [head], ".scopecount");
    await check("a group opens", () => head.click(), [head], ".scopecount");
    await Repair(0)();
  }
  await counters(t, { [LONG]: 0 });
  await t.page.evaluate(() => { location.hash = "Site"; });
  await comesAndGoes("button of groups", [t.$(".scopebtn")], ".scopecount", 9);
});

test("a counter that changes faster than it is drawn ends right", async ({ stand }) => {
  const t = await stand({ ui: "groups" });
  await t.page.evaluate(() => { location.hash = "Site"; }); await t.idle();
  for(const [first, ...next] of [[3, 5, 6], [3, 7, 0], [3, 8, 0, 9], [1, 12, 123]]){
    await counters(t, { Repair: first, [LONG]: 4 }); await t.idle();
    for(const unread of next){ await counters(t, { Repair: unread }); await t.wait(45); }
    await t.idle(); await t.wait(300);
    await expect(t.$(".scopebtn").locator(".scopecount")).toHaveText([String(4 + next.at(-1))]);
  }
});

test("the place of a gone counter closes, whatever cuts it short", async ({ stand }) => {
  const t = await stand({ ui: "classic" }), { mouse } = t.page;
  const frame = name => t.page.locator(".tab:not([inert])").filter({ hasText: name }).first().locator(".frame");
  const width = async name => Math.round((await frame(name).boundingBox()).width);
  const Build = await width("Build"), Texts = await width("Texts");
  const drag = async (dx, during) => {
    const { x, y, height } = await frame("Layout").boundingBox();
    await mouse.move(x + 20, y + height / 2); await mouse.down();
    await mouse.move(x + 30, y + height / 2, { steps: 2 }); await mouse.move(x + 20 + dx, y + height / 2, { steps: 6 });
    await during();
    await mouse.up(); await t.wait(900); await t.idle();
  };
  await t.patch("Build", { unread: 9 }); await t.idle();
  await t.patch("Build", { unread: 123 }); await t.wait(70); await t.patch("Build", { unread: 0 });
  await expect.poll(() => width("Build"), "a quick change").toBe(Build);

  await t.patch("Build", { unread: 123 }); await t.idle();
  const { tabs } = t.order();
  [tabs[1], tabs[2]] = [tabs[2], tabs[1]];
  await t.send([{ klax_id: t.byName("Build").klax_id, tab: { unread: 0 } }, { tabs }]); await t.wait(600);
  await expect.poll(() => width("Build"), "another order").toBe(Build);
  await t.send([t.order()]); await t.idle();

  await t.patch("Texts", { unread: 123 }); await t.idle();
  await t.patch("Texts", { unread: 0 }); await t.wait(60);
  await drag(14, () => t.wait(500));
  expect(await width("Texts"), "a drag").toBe(Texts);
  await drag(14, async () => { await t.patch("Texts", { unread: 7 }); await t.wait(200); });
  await expect(frame("Texts").locator(".badge:not(.hidden)"), "what comes during a drag").toHaveText("7");
});
