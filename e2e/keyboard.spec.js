// The on-screen keyboard of a phone: the field goes along with it, the text stays at the field, the header in its place.
import { PNG } from "pngjs";
import { comes, iphone, leap, shiver, sway } from "./keyboard.js";
import { expect, strangers, test } from "./stand.js";

const PHONE = { ui: "groups", mobile: true };
const lowered = { way: 370, after: true, straight: true }; // the text has waited for the keyboard to leave, and come down

for(const [ui, rule] of [["groups", "last"], ["classic", "first"]]) test(`the keyboard moves the field and the text, not the page: ${ui}, iOS obeys the ${rule} focus`, async ({ stand }) => {
  const t = await stand({ ui, mobile: true }), phone = await iphone(t, { rule, back: 260 });
  const before = await phone.look(), up = await phone.rise(), held = await phone.look(), carried = await t.page.evaluate(() => panned), down = await phone.fall();
  expect(held).toMatchObject({ keys: 482, field: 482 });
  expect(carried).toBe(false);
  expect(sway([...up, ...down], "head")).toBe(0);
  expect(sway(up, "line")).toBeLessThan(1.5);
  expect(comes(down)).toEqual(lowered);
  expect(await phone.look()).toEqual(before);
});

for(const ui of ["groups", "classic"]) test(`the field and the keyboard go together, frame by frame: ${ui}`, { tag: "@alone" }, async ({ stand }) => {
  const t = await stand({ ui, mobile: true }), phone = await iphone(t, { back: 260 });
  const gaps = film => { const all = film.map(frame => frame.gap); return [Math.min(...all), Math.max(...all)]; };
  await phone.rise(); await phone.fall();
  await t.page.evaluate(() => document.getElementById("input").addEventListener("blur", e => { window.blurred = e.timeStamp; }));
  // The page hears of ✓ when the keyboard is on its way already, and of a tap before that. The field sets off after it, from its place.
  for(const [name, act, limit] of [["a tap on the field", phone.rise, 40], ["a tap on the page", phone.fall, 90], ["a tap on the field again", phone.rise, 40], ["✓", phone.check, 110]]){
    const up = act === phone.rise, run = act();
    const starts = await t.page.evaluate(async ids => {
      const start = id => document.getElementById(id).getAnimations().find(a => a.effect.getKeyframes()[0].transform)?.startTime;
      while(ids.some(id => start(id) == null)) await new Promise(done => requestAnimationFrame(done));
      return ids.map(start);
    }, ["composer", up ? "logwrap" : "tobottom"]);
    const film = await run, [least, most] = gaps(film);
    expect.soft(film.length, name + ": frames").toBeGreaterThan(12);
    expect.soft(least, name + ": the field under the keyboard").toBeGreaterThan(up ? -limit : -10);
    expect.soft(most, name + ": the gap").toBeLessThan(limit);
    expect.soft(starts[1], name + ": all set off at once").toBe(starts[0]);
    if(up) expect.soft(shiver(film), name + ": the text at the field").toBeLessThan(.2);
    else {
      const late = starts[0] - await t.page.evaluate(() => blurred);
      expect.soft(late, name + ": the start").toBeGreaterThan(-17);
      expect.soft(late, name + ": the start").toBeLessThan(45);
      expect.soft(comes(film), name + ": the text").toEqual(lowered);
    }
  }
  await phone.reload();
  const [least, most] = gaps(await phone.rise());
  expect(Math.max(-least, most), "the first time after a reload").toBeLessThan(40);
});

test("a tap on a message closes the keyboard, and its button appears when all is in place", { tag: "@alone" }, async ({ stand }) => {
  const t = await stand(PHONE), phone = await iphone(t, { back: 260 });
  for(let i = 0; i < 2; i++){
    await phone.rise(); await t.wait(400);
    expect(await t.page.locator(".msg.show-actions").count(), "a tap on the field hides it").toBe(0);
    const at = await t.page.evaluate(() => {
      const { top } = box("#logwrap"), bottom = box("#composer").top;
      const { left, top: line } = all("#logcol .msg.has-actions .body p").map(box).find(p => p.top > top + 30 && p.bottom < bottom - 20);
      return [left + 30, line + 10];
    });
    // From the loss of the focus to the end of the movement.
    const way = t.page.evaluate(async () => {
      const shown = () => all(".msg.show-actions").length, before = shown(), seen = [];
      for(let gone = false, moved = false; ; await new Promise(done => requestAnimationFrame(done))){
        const moving = !!document.getElementById("composer").getAnimations().length;
        gone ||= document.activeElement === document.body; moved ||= moving;
        if(gone && moved && !moving) return seen;
        if(gone) seen.push(shown() !== before || document.getElementById("log").getAnimations({ subtree: true }).some(a => a.transitionProperty));
      }
    });
    await t.page.touchscreen.tap(...at);
    const seen = await way;
    expect(seen.length).toBeGreaterThan(5);
    expect(seen).not.toContain(true);
    await phone.quiet(); await t.wait(300);
    expect(await t.page.evaluate(() => all(".msg.show-actions > .block-copy").map(el => getComputedStyle(el).visibility))).toEqual(["visible"]);
    expect((await phone.look()).field).toBe(852);
  }
});

test("at the beginning of the chat the text gives way as much as it has to", async ({ stand }) => {
  const t = await stand(PHONE), phone = await iphone(t);
  await phone.rise();
  await t.page.evaluate(() => new Promise(done => { document.getElementById("log").addEventListener("scroll", done, { once: true }); wheelTo(0); })); await t.wait(400);
  const { first } = await phone.look();
  const more = await phone.film(() => t.page.evaluate(() => resizeKeys(408))), higher = await phone.look();
  const down = await phone.fall(), end = await phone.look();
  expect([higher.field, higher.first - first]).toEqual([444, -38]);
  expect([end.field, end.first - first]).toEqual([852, 0]);
  expect(sway(more, "first")).toBeLessThanOrEqual(38);
  expect(sway(down, "first")).toBeLessThanOrEqual(38);
});

test("at its end the chat stays there on the way up, and comes there on the way down", async ({ stand }) => {
  const t = await stand(PHONE), phone = await iphone(t);
  const up = await phone.rise(), down = await phone.fall();
  expect(Math.max(...up.map(frame => frame.rest))).toBe(0);
  expect(comes(down)).toEqual(lowered);
  expect(down.at(-1).rest).toBe(0);
});

test("scrolling on the way of the keyboard moves the text by just that", async ({ stand }) => {
  const t = await stand(PHONE), phone = await iphone(t, { back: 260 });
  const film = await phone.film(async () => {
    await t.$("#input").tap();
    await t.page.evaluate(() => wheelTo(document.getElementById("log").scrollTop - 50));
  });
  expect((await phone.look()).rest).toBe(310);
  expect(Math.abs(shiver(film) - 50)).toBeLessThan(1);
});

test("a busy page brings the place of reading back all the same", async ({ stand }) => {
  const t = await stand(PHONE), phone = await iphone(t);
  const block = () => t.page.evaluate(() => { setTimeout(() => { const till = performance.now() + 250; while(performance.now() < till); }, 70); });
  for(const back of [12, 120, 260]){
    await phone.reload(back);
    const { top, rest } = await phone.look();
    await block(); await phone.rise();
    await block(); await phone.fall();
    expect(await phone.look(), `${back} px above the end`).toMatchObject({ top, rest });
  }
});

for(const busy of [false, true]) test(`a keyboard interrupted on its way does not shift the text${busy ? " of a busy page" : ""}`, async ({ stand }) => {
  const t = await stand(PHONE), phone = await iphone(t, { back: 260 }), { top, rest, head } = await phone.look();
  if(busy) await t.page.evaluate(() => { window.load = setInterval(() => { const till = performance.now() + 45; while(performance.now() < till); }, 60); });
  for(let i = 0; i < 6; i++){
    await t.page.evaluate(() => enter()); await t.wait(70 + 35 * i);
    await t.page.evaluate(() => document.activeElement.blur()); await t.wait(60 + 30 * i);
  }
  await t.page.evaluate(() => clearInterval(window.load)); await t.wait(300); await phone.quiet(); await t.wait(150);
  expect(await phone.look()).toMatchObject({ top, rest, head });
});

test("a keyboard that tells its size in jumps does not shift the text", async ({ stand }) => {
  const t = await stand(PHONE), phone = await iphone(t, { back: 260 }), { top, rest } = await phone.look();
  for(let i = 0; i < 4; i++){
    await t.page.evaluate(async () => {
      document.getElementById("input").focus({ preventScroll: true });
      let now = 0;
      for(const [ms, height] of [[0, 750], [40, 650], [80, 650], [120, 482], [210, 620], [280, 852]]){
        await new Promise(done => setTimeout(done, ms - now)); now = ms;
        visualViewport.height = height; visualViewport.dispatchEvent(new Event("resize"));
      }
    });
    await phone.quiet(); await t.wait(100);
    expect(await phone.look()).toMatchObject({ top, rest });
  }
});

for(const pause of [60, 300, 480, 560]) test(`the keyboard is called back after ${pause} ms: the text returns without a jump`, async ({ stand, browserName }) => {
  const t = await stand(PHONE), phone = await iphone(t, { back: 260 });
  await phone.rise();
  const before = await phone.look();
  const film = await phone.film(() => t.page.evaluate(async pause => { leave(); await new Promise(done => setTimeout(done, pause)); enter(); }, pause));
  const now = await phone.look(), off = now.first - before.first, hung = pause < 400; // until then the text hangs in its place
  expect(now.field).toBe(482);
  expect(now.rest - before.rest).toBe(off);
  // Chromium does not stop a running scroll at once and adds what it had time for.
  expect(Math.abs(off)).toBeLessThan(browserName === "chromium" && !hung ? 90 : 1);
  expect(leap(film, hung ? 0 : 4)).toBeLessThan(hung ? 2 : 40);
});

test("a keyboard of another height than before, and no keyboard at all", { tag: "@alone" }, async ({ stand }) => {
  const t = await stand(PHONE), phone = await iphone(t, { keys: 330, back: 260 });
  const known = () => t.page.evaluate(() => localStorage.klax_keyboard), highest = film => Math.min(...film.map(frame => frame.field));
  await t.page.evaluate(() => { localStorage.klax_keyboard = '{"393":370}'; });
  await phone.reload();
  const before = await phone.look(), lower = await phone.rise();
  expect([lower.at(-1).field, highest(lower), await known()], "the field goes right to it").toEqual([522, 522, '{"393":330}']);
  await phone.fall();
  const focus = () => phone.film(() => t.page.evaluate(() => document.getElementById("input").focus()));
  const none = await focus(); await t.wait(900); await phone.quiet();
  expect([highest(none), await known()], "the field has waited for the keyboard").toEqual([522, '{"393":0}']);
  expect(await phone.look(), "and come back").toEqual(before);
  await t.page.evaluate(() => document.activeElement.blur()); await t.wait(400);
  expect(sway([...await focus(), await phone.look()], "field"), "it waits no more").toBe(0);
});

test("a page that iOS has carried up keeps its header and field in sight", async ({ stand }) => {
  const t = await stand(PHONE), phone = await iphone(t, { back: 260 }), before = await phone.look();
  await phone.film(() => t.page.evaluate(() => { document.getElementById("input").focus(); show(true, true); }));
  expect(await phone.look()).toMatchObject({ head: before.head, field: 482, line: before.line });
  await phone.fall();
  expect(await phone.look()).toEqual(before);
});

test("a zoomed page is left to iOS", async ({ stand }) => {
  const t = await stand(PHONE), phone = await iphone(t);
  await t.page.evaluate(() => { visualViewport.scale = 2; });
  await phone.rise();
  expect(await t.page.evaluate(() => [panned, getComputedStyle(document.getElementById("app")).margin])).toEqual([true, "0px"]);
});

// --- how it looks on the way ---

// At a fractional place between the field and what covers the page below it a seam could open.
for(const [ui, theme] of [["groups", "light"], ["classic", "dark"]]) test(`below the moving field there is its own colour: ${ui}, ${theme}`, async ({ stand }) => {
  const t = await stand({ ui, theme, scale: 2, mobile: true }), phone = await iphone(t, { back: 260 });
  await phone.rise(); await phone.fall();
  for(const on of [true, false]){
    await t.page.evaluate(async on => {
      if(on) enter(); else { document.activeElement.blur(); show(false); }
      document.getElementById("keys").style.visibility = "hidden";
      for(let i = 0; i < 2; i++) await new Promise(done => requestAnimationFrame(done));
      window.ways = document.getAnimations().filter(a => a.id !== "keys" && a.effect.getKeyframes()[0].transform);
      for(const a of ways) a.pause();
    }, on);
    for(const ms of [71, 80, 90, 103]){
      const { y, color } = await t.page.evaluate(ms => {
        for(const a of ways) a.currentTime = ms;
        return { y: Math.floor(box("#composer").bottom) - 3, color: getComputedStyle(document.body).backgroundColor.match(/\d+/g).map(Number) };
      }, ms);
      expect(852 - y).toBeGreaterThan(80);
      const picture = await t.page.screenshot({ animations: "allow", clip: { x: 0, y, width: 393, height: 852 - y } });
      expect(strangers(picture, color), `${on ? "up" : "down"}, ${ms} ms`).toBe(0);
    }
    await t.page.evaluate(() => { for(const a of ways) a.play(); }); await t.wait(500); await phone.quiet();
  }
});

// The movement ends and the layout changes in one frame. The clip and the arrow may be smoothed otherwise.
for(const [ui, back, scale] of [["groups", 260, 3], ["classic", 0, 1], ["classic", 137, 2]]) test(`nothing on the screen changes when all is in place: ${ui}, ${back} px above the end`, async ({ stand }) => {
  const t = await stand({ ui, scale, mobile: true }), phone = await iphone(t, { back });
  await phone.rise(); await phone.fall();
  await t.page.evaluate(() => { // the news of the end of the scrolling wait for the picture
    window.held = false;
    const set = window.setTimeout;
    window.setTimeout = (act, ms, ...rest) => set(act, held && ms === 1000 ? 1e5 : ms, ...rest);
    addEventListener("scrollend", e => { if(held) e.stopImmediatePropagation(); }, true);
  });
  const moving = () => t.page.evaluate(() => ["logwrap", "composer"].flatMap(id => document.getElementById(id).getAnimations()).length);
  const picture = async () => PNG.sync.read(await t.page.screenshot({ animations: "allow", caret: "hide" }));
  for(const down of [false, true]){
    await t.page.evaluate(down => {
      held = down;
      if(down){ document.activeElement.blur(); show(false); } else enter();
      const ways = document.getElementById("app").getAnimations({ subtree: true }).filter(a => a.effect.getKeyframes()[0]?.transform);
      if(!down) for(const a of ways){ a.pause(); a.currentTime = a.effect.getComputedTiming().endTime; }
      window.land = () => {
        held = false;
        for(const a of ways) a.finish();
        if(down) document.getElementById("log").dispatchEvent(new Event("scrollend"));
      };
    }, down);
    await t.wait(700);
    if(down) await t.page.waitForFunction(async () => {
      const log = document.getElementById("log"), way = document.getElementById("composer").getAnimations()[0], { scrollTop } = log;
      if(way?.playState !== "finished") return false;
      await new Promise(done => setTimeout(done, 250));
      return log.scrollTop === scrollTop && scrollTop <= document.getElementById("logcol").offsetHeight - log.clientHeight;
    });
    const before = await picture();
    expect(await moving()).toBeGreaterThan(0);
    await t.page.evaluate(() => land()); await t.wait(250);
    const after = await picture();
    let other = 0;
    for(let i = 0; i < before.data.length; i += 4) if([0, 1, 2].some(k => Math.abs(before.data[i + k] - after.data[i + k]) > 8)) other++;
    expect(other, down ? "down" : "up").toBeLessThan(100);
    expect(await moving()).toBe(0);
  }
});

test("another session opens over the keyboard: the old one fades in its place, its draft at the field", { tag: "@alone" }, async ({ stand }) => {
  const t = await stand({ ui: "classic", mobile: true }), phone = await iphone(t);
  for(const name of ["Texts", "Layout"]){ await t.row(name).tap(); await t.idle(); }
  await phone.rise(); await t.$("#input").fill("A draft that stays in this session"); await t.wait(200);
  // It is measured before the way and at three places of it: on the way WebKit tells the places of neighbours by different times.
  await t.page.evaluate(() => {
    window.stops = null;
    const field = document.getElementById("composer"), round = value => Math.round(10 * value) / 10;
    const mark = all("#logcol .body p").filter(p => box(p).bottom < box(field).top).at(-1), text = mark.textContent, { top } = box(mark);
    const view = () => {
      const [chat, draft] = ["#logwrap > .ghost", "#composer.ghost"].map(selector => document.querySelector(selector));
      return chat && draft && [round(box([...chat.querySelectorAll("p")].find(p => p.textContent === text)).top - top), round(box(draft).bottom - box(field).bottom)];
    };
    const moving = el => el.getAnimations().filter(a => a.effect.getKeyframes()[0].transform);
    let waiting;
    requestAnimationFrame(function seek(){
      const now = view();
      waiting ??= now;
      if(!now || !moving(field).length) return requestAnimationFrame(seek);
      const ways = [field, document.querySelector("#composer.ghost")].flatMap(moving), starts = new Set(ways.map(a => a.startTime)).size;
      const places = [20, 90, 200].map(ms => { for(const a of ways){ a.pause(); a.currentTime = ms; } return view(); });
      for(const a of ways) a.play();
      window.stops = { starts, places: [waiting, ...places] };
    });
  });
  await t.row("Texts").tap(); await t.page.waitForFunction(() => stops);
  expect(await t.page.evaluate(() => stops)).toEqual({ starts: 1, places: Array(4).fill([0, 0]) });
  await phone.quiet();
});
