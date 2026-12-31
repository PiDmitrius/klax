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
    ...turn(i + 1, "done", [...Array.from({ length: 8 }, (_, j) => ({ role: "tool", text: "Step " + j })), "Done"]),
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
