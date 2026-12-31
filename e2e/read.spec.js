// What counts as read, and when it is reported.
import { expect, long, test, turn } from "./stand.js";

const reported = (t, timeout) => t.page.waitForRequest(r => r.url().endsWith("/api/read"), { timeout }).then(r => r.postDataJSON().read_pos);

for(const [ui, mobile] of [["groups", false], ["folders", true], ["classic", false]]) test(`choosing the open session reads to the end: ${ui}`, async ({ stand }) => {
  const t = await stand({ ui, mobile });
  const klax_id = t.tell("Texts", [turn(1, "done", [long(8), "Last answer"])]);
  Object.assign(t.byName("Texts"), { read_pos: "1.-1", unread: 2 });
  await t.reload();
  const choose = async () => { await t.openList(); await t.press(t.row("Texts")); };
  await choose(); await t.$("#tobottom").waitFor(); await t.idle();
  expect(Math.abs(await t.unread())).toBeLessThan(2);
  expect(t.sent("/api/read")).toEqual([]);
  await t.wait(350); // two separate presses
  await choose();
  await expect.poll(() => t.sent("/api/read")).toEqual([{ klax_id, read_pos: "1.1" }]);
  await expect(t.page.locator(".readline")).toHaveCount(0);
  expect(await t.page.evaluate(() => rest())).toBeLessThanOrEqual(1);
});

for(const mobile of [false, true]) test(`a session can be marked read and left while an answer appears${mobile ? ", on a phone" : ""}`, async ({ stand }) => {
  const t = await stand({ ui: "groups", mobile });
  const klax_id = t.tell("Layout", [turn(1, "run", [])]);
  t.byName("Layout").read_pos = "1.-1";
  await t.reload(); await t.openList();
  await t.page.evaluate(() => {
    new MutationObserver((_, observer) => {
      if(!document.querySelector(".readline")) return;
      observer.disconnect();
      document.querySelector(".tab.active").click();
      document.querySelector(".tab:not(.active)").click();
    }).observe(document.getElementById("logcol"), { childList: true, subtree: true });
  });
  await t.send([{ klax_id, group: { key: "t:1", ord: "1", blocks: { start: 0, append: [{ role: "assistant", text: long(8) }] } } }]);
  await expect.poll(() => t.sent("/api/read")).toEqual([{ klax_id, read_pos: "1.0" }]);
  await expect(t.$(".tab.active .tname")).toHaveText("Texts");
});

test("what is read while the history comes anew is reported", async ({ stand }) => {
  const t = await stand({ ui: "classic" });
  t.tell("Layout", [turn(1, "done", ["A short answer"])]);
  Object.assign(t.byName("Layout"), { read_pos: "0.0", unread: 1 });
  const read = reported(t, 9000);
  await t.reload(); await t.wait(300);
  const answer = t.hold("/api/transcript");
  await t.resync(); await t.wait(2300);
  answer();
  expect(await read).toBe("1.0");
});

test("what is read under the closing list of a phone is reported", async ({ stand }) => {
  const t = await stand({ ui: "groups", mobile: true });
  t.tell("Layout", [turn(1, "done", [long(6)]), turn(2, "done", ["The last one"])]);
  Object.assign(t.byName("Layout"), { read_pos: "1.-1", unread: 2 });
  await t.reload();
  const read = reported(t, 12000);
  await t.page.evaluate(() => wheelTo(1e6)); await t.wait(40);
  await t.$("[data-module=toggle]").tap();
  await t.page.waitForFunction(() => +getComputedStyle(document.querySelector(".drawer-dismiss")).opacity === 1);
  await t.page.touchscreen.tap(385, 500);
  expect(await read).toBe("2.0");
});

for(const mobile of [true, false]) test(`the chat goes on under ${mobile ? "the list of a phone" : "a dialog"}, and nothing there is read`, async ({ stand }) => {
  const t = await stand({ ui: "groups", mobile }), { klax_id } = t.byName("Layout"), seq = t.talks.get(klax_id).length + 1;
  t.byName("Layout").read_pos = seq - 1 + ".0";
  await t.reload();
  const group = { key: "t:" + seq, ord: String(seq) }, reads = () => t.sent("/api/read").length;
  let size = 0;
  const say = text => t.send([{ klax_id, group: { ...group, blocks: { start: size++, append: [{ role: "assistant", text }] } } }]);
  const look = () => t.page.evaluate(() => {
    const log = document.getElementById("log"), line = document.querySelector(".readline");
    return { last: all("#logcol [data-pos]").at(-1).textContent, end: document.getElementById("logcol").offsetHeight - log.scrollTop - log.clientHeight < 2,
      line: line ? Math.round(below(line)) : NaN, unread: document.querySelector(".tab.active .badge:not(.hidden)")?.textContent };
  });
  await (mobile ? t.$("[data-module=toggle]").tap() : t.$("#sysbtn").click()); await t.idle();
  const before = reads();
  await t.send([{ klax_id, group: { ...group, create: turn(seq, "run", []) } }]);
  await say("The first answer"); await say("The second answer"); await t.wait(2500);
  expect(await look()).toMatchObject({ last: "The second answer", end: true, unread: "2" });
  for(let i = 0; i < 14; i++) await say(`Answer ${i}. ` + "words ".repeat(40));
  await t.wait(1200);
  const many = await t.steady(look); // the first unread stays on the screen
  expect(many).toMatchObject({ last: expect.stringMatching(/^Answer 13/), end: false, unread: "16" });
  expect(Math.abs(many.line)).toBeLessThan(60);
  expect(reads()).toBe(before);
  await (mobile ? t.page.touchscreen.tap(385, 500) : t.page.keyboard.press("Escape")); await t.wait(350);
  expect((await t.steady(look)).line, "closing moves nothing").toBe(many.line);
  await expect.poll(reads).toBeGreaterThan(before);
});

// What another one writes into the queue is unread from the beginning of its own turn.
test("a waiting message holds neither the line nor the counter of the running turn", async ({ stand }) => {
  const t = await stand({ ui: "groups", mobile: true }), { klax_id } = t.byName("Layout"), seq = t.talks.get(klax_id).length + 1;
  t.byName("Layout").read_pos = seq - 1 + ".0";
  await t.reload();
  const group = (seq, change) => ({ klax_id, group: { key: "t:" + seq, ord: String(seq), ...change } });
  const note = "A note\n\n```text\n" + "It comes from outside, into the queue.\n".repeat(5) + "```";
  await t.send([group(seq, { create: turn(seq, "run", []) }), ...[1, 2].map(i => group(seq + i, { create: turn(seq + i, "enq", [], { text: note, read: false }) }))]);
  await t.page.locator(`.turn[data-seq="${seq + 2}"]`).waitFor(); await t.idle();
  await t.page.evaluate(seq => { wheelTo(document.getElementById("log").scrollTop); document.querySelector(`.turn[data-seq="${seq}"]`).scrollIntoView(); }, seq); await t.wait(300);
  const run = (start, ...commands) => t.send([group(seq, { blocks: { start, append: commands.map(text => ({ role: "tool", text: "⚙️ Exec: `" + text + "`" })) } })]);
  const look = () => t.page.evaluate(() => [all(".readline").length, document.querySelector(".tab.active .badge:not(.hidden)")?.textContent]);
  const read = () => t.sent("/api/read").at(-1)?.read_pos;
  await run(0, "git status", "go vet ./...");
  await expect.poll(read).toBe(seq + ".1");
  await expect.poll(look).toEqual([0, undefined]);
  await run(2, "gofmt -l cmd");
  await expect.poll(read).toBe(seq + ".2");
  await expect.poll(look).toEqual([0, undefined]);
  await t.send([group(seq, { head: { state: "done" } }), group(seq + 1, { head: { state: "run" } })]); await t.wait(500);
  expect(await look(), "the turn of the queue has begun").toEqual([1, undefined]);
  await expect.poll(read).toBe(seq + 1 + ".-1");
  await expect.poll(look).toEqual([0, undefined]);
});

test("what is read under a finger is reported, though the message under it has been drawn anew", async ({ stand }) => {
  const t = await stand({ ui: "classic", mobile: true }), tool = n => ({ role: "tool", text: "$ command " + n });
  const klax_id = t.tell("Layout", [turn(1, "run", [tool(1), tool(2)])]);
  Object.assign(t.byName("Layout"), { read_pos: "1.-1", unread: 2 });
  // The finger comes down as soon as the message is there: once that is read, it is not drawn anew.
  await t.page.addInitScript(() => {
    window.touch = (type, ...touches) => target.dispatchEvent(Object.assign(new Event(type, { bubbles: true, cancelable: true }), { touches, changedTouches: [{ clientX: 50, clientY: 300 }] }));
    new MutationObserver((_, observer) => {
      window.target = document.querySelector(".msg.tool [data-pos]");
      if(!target) return;
      observer.disconnect();
      setTimeout(() => touch("touchstart", { clientX: 50, clientY: 300 }));
    }).observe(document, { childList: true, subtree: true });
  });
  await t.reload();
  await t.send([{ klax_id, group: { key: "t:1", ord: "1", blocks: { start: 2, append: [tool(3)] } } }]);
  await t.page.waitForFunction(() => !target.isConnected); await t.wait(200);
  await t.page.evaluate(() => touch("touchend"));
  await expect.poll(() => t.sent("/api/read").at(-1)?.read_pos).toBe("1.2");
});

// One session at work, so that nothing else is counted.
const alone = async (stand, options, waiting) => {
  const t = await stand({ ui: "folders", list: [["Layout", ["Site"], "studio"]], ...options }), seq = 7;
  const klax_id = t.tell("Layout", [
    ...Array.from({ length: seq - 1 }, (_, i) => turn(i + 1, "done", ["An evening at the water. The lights are in it as well. ".repeat(8)])), turn(seq, "run", []),
    ...Array.from({ length: waiting }, (_, i) => turn(seq + 1 + i, "enq", [])),
  ]);
  Object.assign(t.byName("Layout"), { read_pos: seq - 1 + ".0", busy: true, queued: waiting });
  await t.reload();
  return Object.assign(t, {
    line: t.page.locator(".readline"), reads: () => t.sent("/api/read").map(({ read_pos }) => read_pos),
    rest: () => t.page.evaluate(() => rest()), calm: () => t.steady(() => t.page.evaluate(() => rest())),
    put: (start, text) => t.send([{ klax_id, group: { key: "t:" + seq, ord: String(seq), blocks: { start, append: [{ role: "assistant", text }] } } }]),
  });
};

for(const [ui, mobile] of [
  ["classic", false], ["classic", true], ["groups", false], ["folders", false], ["groups-folders", false], ["groups", true],
])
test(`opening the settings by a double ${mobile ? "tap" : "click"} leaves the answer unread and in place: ${ui}`, async ({ stand }) => {
  const t = await alone(stand, { ui, mobile }, 0), tab = t.row("Layout");
  await t.put(0, long(16)); await t.line.waitFor(); await t.idle();
  const before = await t.rest();
  await t.openList();
  if(mobile){ await tab.tap(); await t.wait(100); await tab.tap(); }
  else await tab.dblclick({ delay: 75 });
  await expect(t.$("#smodal")).toBeVisible();
  await t.page.keyboard.press("Escape"); await t.idle();
  expect(await t.calm()).toBe(before);
  expect(t.reads()).toEqual([]);
});

test("a double click on another session opens its settings without reading it", async ({ stand }) => {
  const t = await stand({ ui: "groups" });
  t.tell("Texts", [turn(1, "done", [long(8)])]);
  Object.assign(t.byName("Texts"), { read_pos: "1.-1", unread: 1 });
  await t.reload();
  await t.row("Texts").dblclick();
  await expect(t.$("#sbody .sname")).toHaveValue("Texts");
  await t.page.keyboard.press("Escape"); await t.idle();
  expect(Math.abs(await t.unread())).toBeLessThan(2);
  expect(t.sent("/api/read")).toEqual([]);
});

for(const ui of ["classic", "groups"]) test(`manual scrolling cancels a pending jump: ${ui}`, async ({ stand }) => {
  const t = await alone(stand, { ui }, 0);
  await t.put(0, long(16)); await t.line.waitFor(); await t.idle();
  await t.row("Layout").click();
  await t.readAt(.5);
  const left = await t.rest();
  expect(left).toBeGreaterThan(0);
  expect(await t.calm()).toBe(left);
  expect(t.reads()).toEqual([]);
});

for(const ui of ["groups", "classic"]) test(`an answer arriving after the press gets its own unread line: ${ui}`, async ({ stand }) => {
  const t = await alone(stand, { ui }, 0);
  await t.put(0, long(16)); await t.line.waitFor(); await t.idle();
  await t.row("Layout").click();
  await t.put(1, long(18));
  await expect.poll(t.reads).toEqual(["7.0"]);
  await t.calm();
  await expect(t.$(".msg.assistant + .readline")).toBeVisible();
  expect(t.reads()).toEqual(["7.0"]);
});

for(const mobile of [false, true]) test(`an answer is counted when it has not been read for a while${mobile ? ", on a phone" : ""}`, async ({ stand }) => {
  const t = await alone(stand, { mobile }, 0);
  await t.page.evaluate(() => {
    const begun = performance.now(), titles = [];
    (function watch(){
      if(titles.at(-1) !== document.title) titles.push(document.title);
      if(document.querySelector(".tab.active .badge:not(.ghost, .hidden)")) window.counted = { after: performance.now() - begun, titles }; else setTimeout(watch, 20);
    })();
  });
  await t.put(0, long(24, 16)); await t.line.waitFor();
  await expect(t.line).toHaveAttribute("aria-label", "Непрочитанные сообщения");
  const { after, titles } = await (await t.page.waitForFunction(() => window.counted)).jsonValue();
  expect(after).toBeGreaterThan(2300);
  expect(titles).toEqual(["(*) klax", "(1*) klax"]);
  await expect(t.page.locator(".folder-head .scopecount")).toHaveText("1");
  await expect(t.page.locator("[data-filter=unread] span:not(.ghost)")).toHaveText("1");
  expect(t.reads()).toEqual([]);
  expect(Math.abs(await t.unread()), "a long answer shows its beginning").toBeLessThan(2);
  await t.press(t.$("#tobottom"));
  await expect(t.line).toHaveCount(0);
  expect(await t.calm()).toBeLessThanOrEqual(1);
  expect(t.reads()).toEqual(["7.0"]);
  await expect(t.page).toHaveTitle("(*) klax");
  // Answers in sight are read one after another, each in its time.
  await t.put(1, "Now back to the bridge."); await t.line.waitFor(); await t.wait(650);
  expect(t.reads()).toEqual(["7.0"]);
  await t.put(2, "And once more from another place.");
  await expect.poll(t.reads).toEqual(["7.0", "7.1", "7.2"]);
  await expect(t.line).toHaveCount(0);
  expect(await t.calm()).toBeLessThanOrEqual(1);
});

for(const mobile of [false, true]) test(`answers above a long queue are read where they stand${mobile ? ", on a phone" : ""}`, async ({ stand }) => {
  const t = await alone(stand, { mobile }, 13), line = () => t.page.evaluate(() => { const line = box(".readline"); return { top: line.top, bottom: line.bottom, end: innerHeight }; });
  await t.put(0, "An evening at the water."); await t.$("#tounread").waitFor(); await t.wait(1500);
  expect(await t.rest(), "the end of the queue stays in sight").toBeLessThanOrEqual(1);
  expect(t.reads()).toEqual([]);
  await t.press(t.$("#tounread"));
  await t.page.waitForFunction(() => rest() > 250); await t.calm();
  expect(Math.abs(await t.unread())).toBeLessThan(2);
  await expect(t.line).toHaveCount(0);
  expect(t.reads()).toEqual(["7.0"]);
  for(const i of [1, 2, 3]){
    await t.page.evaluate(() => wheelTo(1e6)); await t.calm();
    await t.put(i, "An addition " + i); await t.$("#tounread").waitFor(); await t.wait(650);
    expect(await t.rest()).toBeLessThanOrEqual(1);
    // Without a gesture: what the reader scrolls past is read, in both directions.
    await t.page.evaluate(up => { const log = document.getElementById("log"); log.scrollTop = up ? log.scrollTop - 120 : 0; }, i < 3); await t.$("#tobottom").waitFor(); await t.wait(300);
    const place = await line();
    if(i < 3) expect(place.bottom, "above the screen").toBeLessThan(0); else expect(place.top, "below it").toBeGreaterThan(place.end);
    expect(t.reads().at(-1)).toBe("7." + (i - 1));
    if(i === 1) await t.press(t.$("#tobottom")); else await t.page.evaluate(() => wheelTo(1e6));
    await expect(t.line).toHaveCount(0);
    expect(t.reads().at(-1), "what has been passed is read").toBe("7." + i);
  }
});
