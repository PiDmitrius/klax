// The place of reading: whatever comes, the line in sight stays where it is.
import { expect, long, numbered, test, turn } from "./stand.js";

const PICTURE = '<svg xmlns="http://www.w3.org/2000/svg" width="640" height="420"><rect width="640" height="420" fill="#89a"/></svg>';
const servePictures = (t, delay = 0) => t.page.route("**/api/file**", async route => { await t.wait(delay); await route.fulfill({ contentType: "image/svg+xml", body: PICTURE }); });
// near takes what a browser rounds its own way.
const expectPlace = ([word, top], [wanted, was]) => { expect(word).toBe(wanted); expect(Math.abs(top - was), word).toBeLessThanOrEqual(2); };

test("older messages, a picture in them and a new answer do not move the line", async ({ stand }) => {
  const t = await stand({ ui: "classic" });
  await servePictures(t, 60);
  const klax_id = t.tell("Layout", Array.from({ length: 40 }, (_, i) => turn(i + 1, i === 39 ? "run" : "done", [
    ...i === 19 ? ["![a picture](/api/file?t=demo)"] : [], ...[1, 2, 3].map(part => `Answer ${i + 1}, part ${part}. ` + "words ".repeat(20)),
  ])));
  t.byName("Layout").read_pos = "40.2";
  t.turns = 20;
  await t.reload();
  const top = () => t.page.evaluate(() => Math.round(below('#logcol .turn[data-seq="22"]')));
  const answer = t.hold("/api/transcript");
  await t.page.evaluate(() => wheelTo(150)); await t.wait(600);
  const before = await top();
  await t.send([{ klax_id, group: { key: "t:40", ord: "40", blocks: { start: 3, append: [{ role: "assistant", text: long(20) }] } } }]); await t.wait(600);
  expect(await top(), "an answer below").toBe(before);
  answer();
  await expect(t.page.locator("#logcol .turn")).toHaveCount(40);
  await t.page.waitForFunction(() => document.querySelector("img.att")?.naturalHeight); await t.wait(600);
  expect(await t.page.evaluate(() => box("img.att").height)).toBeGreaterThan(100);
  expect(await top(), "messages above").toBe(before);
});

// The line of the unread divides an answer. When it leaves, the answer is drawn as a whole, and an image made anew would have no height at first.
test("the picture of an answer stays when the line of the unread leaves", async ({ stand }) => {
  const t = await stand({ ui: "groups" });
  await servePictures(t);
  t.tell("Layout", [turn(1, "run", ["The first block.", "A screenshot.\n\n![a picture](/api/file?t=demo)", "The last block."])]);
  Object.assign(t.byName("Layout"), { read_pos: "1.0", unread: 2 });
  await t.page.reload(); await t.page.waitForFunction(() => document.querySelector("img.att")?.naturalHeight);
  await expect(t.page.locator(".readline")).toHaveCount(1);
  const seen = await t.page.evaluate(async () => {
    const image = () => document.querySelector("img.att"), first = image();
    let height = Infinity, left = 25; // frames after the line has gone
    while(left){
      await new Promise(done => requestAnimationFrame(done));
      height = Math.min(height, box(image()).height);
      if(!document.querySelector(".readline")) left--;
    }
    return { same: image() === first, height };
  });
  expect(seen.same).toBe(true);
  expect(seen.height).toBeGreaterThan(100);
});

// The top of the chat goes across a picture or the very end of a turn: no text holds the place there.
for(const [name, options, waiting, known] of [["a waiting message and a context", { width: 900 }, true, true], ["a waiting message", { width: 900 }, true], ["a phone", { mobile: true }]])
  for(const at of ["a picture", "the end of a turn"]) test(`reading from ${at} goes on in its place: ${name}`, async ({ stand }) => {
    const t = await stand({ ui: "groups", ...options }), layout = t.byName("Layout"), seq = 9;
    const context = known && { ctx_used: 52000, ctx_window: 258400, model_used: "gpt-5.5" }, picture = at === "a picture";
    await servePictures(t);
    const blocks = ["A screenshot.", "![a picture](/api/file?t=demo&w=640&h=420)", ...picture ? [] : ["The last answer."]];
    t.tell("Layout", [
      ...Array.from({ length: seq - 1 }, (_, i) => turn(i + 1, "done", [long(3, 20)], context)), turn(seq, "run", blocks, context),
      ...waiting ? [turn(seq + 1, "enq", [], { text: "A waiting message" })] : [],
    ]);
    layout.read_pos = `${seq}.${blocks.length - 1}`;
    await t.page.reload(); await t.page.locator("img.att").waitFor(); await t.idle();
    const top = () => t.page.evaluate(picture => Math.round(picture ? below("img.att") : below(all("#logcol .body p").find(p => p.textContent === "The last answer.")) + 20), picture);
    const add = async text => {
      const { blocks } = t.talks.get(layout.klax_id)[seq - 1], block = { role: "assistant", text }, start = blocks.push(block) - 1;
      await t.send([{ klax_id: layout.klax_id, group: { key: "t:" + seq, ord: String(seq), blocks: { start, append: [block] } } }, { klax_id: layout.klax_id, tab: { unread: 1 } }]);
      return start;
    };
    await t.page.addStyleTag({ content: "#logcol { padding-bottom: 900px !important }" }); // room to scroll beyond the last block
    const now = await top();
    await t.page.evaluate(by => wheelTo(document.getElementById("log").scrollTop + by), now - (picture ? -30 : 0)); await t.wait(500);
    const before = await top();
    await add(long(4, 30)); await t.wait(700); await t.idle();
    expect(await top()).toBe(before);
    if(options.mobile) return;
    await t.row("Texts").click(); await t.idle();
    const last = await add("One more block.\n\n" + long(2, 30)), count = t.row("Layout").locator(".badge:not(.hidden)");
    await expect(count).toHaveCount(1);
    await t.patch("Layout", { read_pos: `${seq}.${last}`, unread: 0 }); // another window has read them
    await expect(count).toHaveCount(0);
    await t.row("Layout").click(); await t.idle(); await t.wait(200);
    expect(await top(), "after another session, with the new blocks read in another window").toBe(before);
  });

for(const visit of [false, true]) test(`a session opened while its history comes anew keeps the place${visit ? ", though it was left at once" : ""}`, async ({ stand }) => {
  const t = await stand({ ui: "classic" });
  t.tell("Texts", [1, 2].map(i => turn(i, "done", [numbered(30, i)])));
  await t.reload();
  const go = async name => { await t.row(name).click(); await t.idle(); };
  await go("Texts"); await t.readAt(.4);
  const before = await t.page.evaluate(() => firstWord());
  await go("Layout");
  const answer = t.hold("/api/transcript");
  await t.resync(); await t.wait(500);
  await t.row("Texts").click(); await t.wait(300);
  if(visit){ await t.row("Build").click(); await t.wait(300); }
  answer(); await t.wait(700);
  if(visit) await go("Texts");
  await t.wait(300);
  expectPlace(await t.page.evaluate(() => firstWord()), before);
});

// The first upward scroll needs the older page before the button comes into sight.
test("a scroll into trimmed history has the next screen ready", async ({ stand }) => {
  const t = await stand(), { page } = t;
  t.tell("Layout", Array.from({ length: 40 }, (_, i) => ({
    ...turn(i + 1, "done", [...Array.from({ length: 8 }, (_, j) => ({ role: "tool", text: "Step " + j })), long(4)]),
    ord: (i + 1) + "." + (10 * i),
  })));
  t.byName("Layout").read_pos = "40.8";
  t.turns = 20;
  await t.reload();
  await page.waitForFunction(() => parseFloat(document.getElementById("more")?.style.marginTop) > 0);
  const give = t.hold("/api/transcript");
  const calls = [];
  page.on("request", r => { if(new URL(r.url()).searchParams.has("to")) calls.push(r); });
  await page.evaluate(() => wheelTo(document.getElementById("log").scrollTop - 300));
  await t.frames(3);
  expect(calls).toHaveLength(0);
  const first = await page.evaluate(() => {
    const log = document.getElementById("log"), first = document.querySelector("#logcol .turn");
    wheelTo(log.scrollTop + below(first) + 3 * log.clientHeight);
    return first.dataset.seq;
  });
  await expect.poll(() => calls.length).toBe(1);
  const place = () => page.evaluate(id => below(document.querySelector(`.turn[data-seq="${id}"]`)), first);
  const top = await place();
  give();
  await expect(page.locator("#logcol .turn").first()).not.toHaveAttribute("data-seq", first);
  expect(Math.abs(await place() - top)).toBeLessThanOrEqual(1);
});

// Under a finger and coasting the system carries the chat. On a phone the page knows only where it was some frames ago,
// and what it scrolls by itself then, or moves in sight, is seen as a jump.
for(const way of ["under a finger", "coasting"]) test(`older messages that come ${way} are out of its way`, async ({ stand }) => {
  const t = await stand({ ui: "groups", mobile: true }), { page } = t;
  // The height of a heading is not of whole pixels.
  t.tell("Layout", Array.from({ length: 100 }, (_, i) => turn(i + 1, "done", [`### Answer ${i + 1}\n\n` + "words ".repeat(40 + i)])));
  t.byName("Layout").read_pos = "100.0";
  t.turns = 20;
  await t.reload();
  const give = t.hold("/api/transcript"), send = await t.finger(), calls = [];
  const touch = async type => { await send(type, { x: 200, y: 400 }); await page.waitForFunction(type => touched === type.toLowerCase(), type); };
  page.on("request", r => { if(new URL(r.url()).searchParams.has("to")) calls.push(r); });
  await page.evaluate(() => {
    const log = document.getElementById("log"), { get, set } = Object.getOwnPropertyDescriptor(Element.prototype, "scrollTop");
    window.scrolls = []; window.film = []; window.touched = "";
    Object.defineProperty(log, "scrollTop", { get, set(top){ scrolls.push("to " + top); set.call(this, top); } });
    log.scrollBy = (x, y) => { scrolls.push(y); Element.prototype.scrollBy.call(log, x, y); };
    // carry goes on up as the system does, a little a frame until it is stopped, with one end for all the way. The film
    // has where a message is seen that has been there all along, apart from this way.
    const kept = document.querySelector("#logcol .turn");
    let gone = 0;
    window.shot = () => ({ seen: below(kept) - gone, turns: all("#logcol .turn").length });
    window.carry = async () => {
      window.carried = true;
      while(carried){ set.call(log, get.call(log) - 2); gone += 2; await new Promise(done => requestAnimationFrame(done)); film.push(shot()); }
    };
    document.addEventListener("scrollend", e => { if(window.carried) e.stopPropagation(); }, true);
    for(const type of ["touchstart", "touchend"]) log.addEventListener(type, () => { window.touched = type; });
    log.addEventListener("touchstart", () => { window.carried = false; });
    set.call(log, 3 * log.clientHeight);
  });
  await expect.poll(() => calls.length).toBe(1);
  await touch("touchStart");
  const before = await page.evaluate(() => { film.push(shot()); return shot(); }), up = page.evaluate(() => carry());
  await page.waitForFunction(() => film.length > 3); // the finger has set it going
  if(way === "coasting") await touch("touchEnd");
  give();
  await expect.poll(() => page.evaluate(() => shot().turns)).toBe(before.turns + 20);
  const { film, scrolls } = await page.evaluate(() => ({ film, scrolls }));
  for(const { seen } of film) expect(seen).toBeCloseTo(before.seen, 1);
  expect(scrolls, "scrolled by the page").toEqual([]);
  // A frame for each part of them: it has no time for them all.
  expect(Math.max(...film.map(({ turns }, i) => i && turns - film[i - 1].turns))).toBeLessThanOrEqual(8);
  expect(calls).toHaveLength(1);
  // They come within reach once a finger stops the chat or it is at rest, and nothing moves.
  if(way === "coasting") await touch("touchStart");
  else { await page.evaluate(() => { carried = false; }); await touch("touchEnd"); }
  await up;
  await expect.poll(() => page.evaluate(() => scrolls.length)).toBe(1);
  const [{ seen }, [by]] = await page.evaluate(() => [shot(), scrolls]);
  expect(by).toBeGreaterThan(2000);
  expect(seen).toBeCloseTo(before.seen, 1);
  if(way === "coasting") await touch("touchEnd");
});

// A long way up goes on without a stop: the page scrolls before the edge, by what has come and not to a place of its own.
test("a long way up meets no edge where older messages have come", async ({ stand }) => {
  const t = await stand({ ui: "groups", mobile: true }), { page } = t;
  t.tell("Layout", Array.from({ length: 80 }, (_, i) => turn(i + 1, "done", [`Answer ${i + 1}. ` + "words ".repeat(40 + i)])));
  t.byName("Layout").read_pos = "80.0";
  t.turns = 20;
  await t.reload();
  const touch = await t.finger();
  await touch("touchStart", { x: 200, y: 400 });
  const { steps, writes, turns } = await page.evaluate(async () => {
    const log = document.getElementById("log"), { get, set } = Object.getOwnPropertyDescriptor(Element.prototype, "scrollTop");
    const steps = {}, writes = [];
    Object.defineProperty(log, "scrollTop", { get, set(top){ writes.push(top); set.call(this, top); } });
    set.call(log, 3 * log.clientHeight);
    let mark = document.querySelector("#logcol .turn:last-child"), top = below(mark);
    for(let i = 0; i < 220 && document.getElementById("more"); i++){
      set.call(log, get.call(log) - 60); await new Promise(done => requestAnimationFrame(done));
      const step = Math.round(below(mark) - top);
      steps[step] = (steps[step] || 0) + 1;
      top = below(mark);
    }
    return { steps, writes, turns: all("#logcol .turn").length };
  });
  await touch("touchEnd");
  expect(turns).toBeGreaterThan(60);
  expect(Object.keys(steps)).toEqual(["60"]);
  expect(writes, "places written by the page").toEqual([]);
});

// The line of the unread stands where the reader has begun until all below it is read, and then until the chat is at rest.
for(const [name, by] of [["above the screen", 1100], ["about to leave", 1e9]]) test(`older messages leave the unread line alone: ${name}`, async ({ stand }) => {
  const t = await stand({ ui: "groups", mobile: true, height: 1000 }), { page } = t, seq = 70, third = Promise.withResolvers();
  t.tell("Layout", Array.from({ length: seq }, (_, i) => turn(i + 1, "done", [i < seq - 8 ? "Answer " + (i + 1) : long(2)])));
  Object.assign(t.byName("Layout"), { read_pos: `${seq - 8}.0`, unread: 8 });
  t.turns = 20;
  let asked = 0;
  await page.route(url => url.pathname === "/api/transcript" && url.searchParams.has("to"), async route => {
    if(++asked > 1) await third.promise; // the second page belongs to the opening
    await route.fallback();
  });
  await t.reload();
  const touch = await t.finger();
  await page.evaluate(by => { const log = document.getElementById("log"); wheelTo(Math.min(log.scrollTop + by, log.scrollHeight - log.clientHeight)); }, by);
  if(by > 1e6){
    await page.waitForFunction(() => document.querySelector(".readline.leaving"));
    await touch("touchStart", { x: 200, y: 500 });
  } else await expect.poll(() => t.sent("/api/read").length, "a part of them is read").toBeGreaterThan(0);
  expect(asked).toBe(2);
  const film = page.evaluate(async () => {
    const film = new Set(), { length } = all("#logcol .turn"), row = all("#logcol .turn").find(row => below(row) > 0);
    for(let frames = 0, late = 0; late < 20 && frames < 600; frames++, late += all("#logcol .turn").length > length){ // after they have begun to come
      film.add([Math.round(below(".readline")), Math.round(below(row))].join());
      await new Promise(done => requestAnimationFrame(done));
    }
    return { places: [...film], more: all("#logcol .turn").length - length };
  });
  await t.frames(2);
  third.resolve();
  const { places, more } = await film;
  expect(places).toHaveLength(1);
  expect(more).toBeGreaterThanOrEqual(20);
  if(by > 1e6) await touch("touchEnd");
});

test("a wheel turned at the edge goes on into the older messages", async ({ stand }) => {
  const t = await stand({ ui: "groups" }), { page } = t;
  t.tell("Layout", Array.from({ length: 60 }, (_, i) => turn(i + 1, "done", [long(2, 20)])));
  t.byName("Layout").read_pos = "60.0";
  t.turns = 20;
  await t.reload();
  const give = t.hold("/api/transcript");
  await page.evaluate(() => wheelTo(0)); await t.frames(2);
  await page.evaluate(() => {
    const log = document.getElementById("log");
    window.turning = setInterval(() => log.dispatchEvent(new WheelEvent("wheel", { deltaY: -100, bubbles: true })), 20); // without a rest
  });
  const { turns, top } = await page.evaluate(() => ({ turns: all("#logcol .turn").length, top: document.getElementById("log").scrollTop }));
  expect(top).toBe(0);
  give();
  await expect.poll(() => page.evaluate(() => all("#logcol .turn").length)).toBe(turns + 20);
  await t.frames(3);
  expect(await page.evaluate(() => { clearInterval(turning); return document.getElementById("log").scrollTop; })).toBeGreaterThan(100);
});

// A long history is cut above, and its room is kept until the messages are there again.
for(const ui of ["groups", "classic"]) test(`the room of the cut history is never in sight: ${ui}`, async ({ stand }) => {
  const t = await stand({ ui });
  const klax_id = t.tell("Layout", Array.from({ length: 40 }, (_, i) => ({
    ...turn(i + 1, "done", Array.from({ length: 8 }, (_, j) => `Answer ${i + 1}-${j}. ` + "words ".repeat(60))), ord: `${i + 1}.${10 * i}`, // with its record
  })));
  t.byName("Layout").read_pos = "40.7";
  t.turns = 20;
  let refused = 0, refuse = true;
  await t.page.route(url => url.pathname === "/api/transcript" && url.searchParams.has("to"), async route => {
    await t.wait(500);
    if(!refuse) return route.fallback();
    refused++;
    return route.fulfill({ status: 503, json: { error: { message: "not now" } } });
  });
  await t.reload();
  const by = to => t.page.evaluate(to => wheelTo(document.getElementById("log").scrollTop + to), to);
  for(const to of [-400, 1e9]){ await by(to); await t.wait(700); }
  const look = () => t.page.evaluate(() => {
    const more = document.getElementById("more");
    return { room: parseFloat(more?.style.marginTop) || 0, more: more && Math.round(below(more)), first: Math.round(below("#logcol .turn")), turns: all("#logcol .turn").length };
  });
  const { turns, room } = await look();
  expect(turns).toBeLessThan(20);
  expect(room).toBeGreaterThan(500);
  // Up by 90 px a frame: the room goes on the way, the messages move evenly, and a new answer below stays unread.
  await by(-1500); await t.wait(400);
  await t.send([{ klax_id, group: { key: "t:41", ord: "41.400", create: turn(41, "done", ["A new answer. " + "words ".repeat(60)]) } }]); await t.wait(700);
  const reads = t.sent("/api/read").length;
  const steps = await t.page.evaluate(async () => {
    const first = document.querySelector("#logcol .turn"), log = document.getElementById("log"), steps = new Set();
    let top = box(first).top;
    while(top <= -200){
      wheelTo(log.scrollTop - 90); await new Promise(done => requestAnimationFrame(done));
      steps.add(Math.round(box(first).top - top)); top = box(first).top;
    }
    return [...steps];
  });
  await t.wait(900);
  expect(steps).toEqual([90]);
  expect((await look()).room).toBe(0);
  expect(t.sent("/api/read").length).toBe(reads);
  const beginning = { room: 0, more: expect.closeTo(60, -2), first: expect.closeTo(100, -2) };
  await t.page.evaluate(() => wheelTo(0)); await t.wait(200);
  expect(await look(), "while the older ones are on their way").toMatchObject(beginning); await t.wait(900);
  expect(refused).toBeGreaterThan(0);
  expect(await look(), "and when they have not come").toMatchObject(beginning);
  refuse = false;
  await t.$("#more").click();
  await expect.poll(async () => (await look()).turns).toBeGreaterThan(turns);
});

test("another view leaves the line in its place", async ({ stand }) => {
  const t = await stand({ ui: "groups", width: 1000 });
  t.tell("Layout", [1, 2, 3, 4].map(i => turn(i, "done", [numbered(14, i)])));
  await t.reload();
  for(const share of [.31, .52, .77]){
    await t.readAt(share);
    for(const label of ["Классика", "Каталоги", "Группы + Каталоги", "Группы"]){
      const [word, top] = await t.page.evaluate(() => firstWord());
      await t.setView(label);
      expect(Math.abs(await t.page.evaluate(word => wordAt(word), word) - top), `${label}, ${word}`).toBeLessThanOrEqual(2);
    }
  }
});
