// The sidebar beside the chat: its width, the border that is dragged, and the chat meanwhile.
import { readFileSync } from "node:fs";
import { expect, long, numbered, test, turn, UI } from "./stand.js";

const toggle = async t => { await t.$("[data-module=toggle]").click(); await t.idle(); };
const fill = t => t.tell("Layout", [1, 2, 3, 4].map(i => turn(i, "done", [numbered(14, i)])));
// size is the width of the sidebar and the one that is remembered.
const size = t => t.page.evaluate(() => [document.querySelector(".layout-panel").offsetWidth, Number(Object.entries(localStorage).find(([key]) => key.endsWith(":width"))?.[1] || 0)]);

// pull drags the border and returns the width under the pointer and after it. The list goes along with the border.
const pull = async (t, from, to) => {
  const { mouse } = t.page, gap = () => t.page.evaluate(() => Math.round(box(".layout-panel").right - box("#tabs > section").right));
  await mouse.move(from, 380); await mouse.down(); await mouse.move(to, 400, { steps: 6 });
  const [held] = await size(t);
  expect(await gap()).toBe(11);
  await mouse.up(); await t.wait(60);
  expect(await gap()).toBe(11);
  expect(await size(t)).toEqual([held, held]);
  return held;
};

test("the border goes between its limits, and its place is kept in every view", async ({ stand }) => {
  const t = await stand({ ui: "groups", width: 1200 }), width = async () => (await size(t))[0];
  await t.page.mouse.click(321, 380);
  expect(await size(t), "a click changes nothing").toEqual([320, 0]);
  for(const [from, to, wanted] of [[321, 421, 420], [421, 1100, 760], [761, 20, 272], [273, 401, 400]]) expect(await pull(t, from, to), `${from} → ${to}`).toBe(wanted);
  for(const label of ["Каталоги", "Группы + Каталоги"]){ await t.setView(label); expect(await width(), label).toBe(400); }
  await t.reload();
  expect(await width(), "after a reload").toBe(400);
  await toggle(t);
  expect(await t.page.evaluate(() => document.elementFromPoint(3, 380).closest("[data-module=edge]")), "a hidden sidebar has no border").toBe(null);
  await toggle(t);
  expect(await width(), "shown again").toBe(400);
  for(const [window, sizes, border] of [[800, [360, 400], "block"], [700, [320, 400], "none"], [1200, [400, 400], "block"]]){
    await t.page.setViewportSize({ width: window, height: 800 }); await t.wait(150);
    expect(await size(t), `a window of ${window} px`).toEqual(sizes);
    expect(await t.page.evaluate(() => getComputedStyle(document.querySelector("[data-module=edge]")).display)).toBe(border);
  }
});

test("the text of the chat gets narrower only when its margins are used up", async ({ stand }) => {
  const t = await stand({ ui: "groups", width: 1440 }), text = () => t.page.evaluate(() => document.querySelector(".msg.assistant").offsetWidth);
  expect(await text()).toBe(788);
  for(const [from, to] of [[321, 273], [273, 600]]){ await pull(t, from, to); expect(await text()).toBe(788); }
  await pull(t, 601, 740);
  expect(await text()).toBeLessThan(700);
});

test("a drag of the border selects nothing and leaves the focus in the field", async ({ stand }) => {
  const t = await stand({ ui: "folders", width: 1200 });
  await t.$("#input").fill("a draft"); await pull(t, 321, 500);
  expect(await t.page.evaluate(() => [document.activeElement.id, String(getSelection())])).toEqual(["input", ""]);
});

// iOS keeps 59 px for the notch on both sides. The browsers know nothing of it, so the styles get the numbers.
const NOTCH = readFileSync(UI + "/app.css", "utf8").replace(/env\(safe-area-inset-(left|right)[^)]*\)/g, "var(--notch, 59px)");
const turned = async stand => {
  const t = await stand({ ui: "groups", mobile: true });
  await t.page.route("**/app.css", route => route.fulfill({ contentType: "text/css", body: NOTCH }));
  await t.page.setViewportSize({ width: 852, height: 393 }); await t.reload();
  return t;
};

test("the sidebar of a turned phone keeps off the notch", async ({ stand }) => {
  const t = await turned(stand);
  const look = () => t.page.evaluate(() => {
    const panel = box(".layout-panel"), list = box("#tabs > section"), text = box(".msg.assistant"), round = Object.entries({
      panel: panel.right, k: box("#sysbtn").left, list: list.left, afterList: panel.right - list.right, buttons: box("[data-filter]").left, afterSearch: panel.right - box("[data-module=search] input").right,
      toggle: box("[data-module=toggle]").left, text: text.left, field: box("#cbar").left, afterText: innerWidth - text.right,
    });
    return Object.fromEntries(round.map(([key, value]) => [key, Math.round(value)]));
  });
  const docked = panel => ({ panel, k: 73, list: 69, afterList: 11, buttons: 71, afterSearch: 11, toggle: panel + 18, text: panel + 16, field: panel + 16, afterText: 75 });
  expect(await look()).toEqual(docked(379));
  await pull(t, 380, 700);
  expect(await look(), "at its widest").toEqual(docked(412));
  await pull(t, 413, 20);
  expect(await look(), "at its narrowest").toEqual(docked(331));
  await toggle(t);
  expect(await look(), "without the sidebar").toMatchObject({ toggle: 77, text: 91, field: 75, afterText: 91 });
  await toggle(t);
  // An empty group has no field. The leaving one fades where it was.
  const places = await t.page.evaluate(async () => {
    const at = selector => { const { left, width } = box(selector); return [left, width].map(Math.round); }, before = at("#composer #cbar");
    location.hash = "#" + encodeURIComponent("no such group") + "/";
    while(!document.querySelector("#composer.ghost")) await new Promise(done => requestAnimationFrame(done));
    return [before, at("#composer.ghost #cbar")];
  });
  expect(places[1]).toEqual(places[0]);
});

test("the notch comes after the turn beside a sidebar of a saved width", async ({ stand }) => {
  const t = await turned(stand);
  fill(t); await t.reload(); await pull(t, 380, 361);
  const rotate = async wide => {
    await t.page.setViewportSize(wide ? { width: 852, height: 393 } : { width: 393, height: 852 });
    await t.frames();
    await t.page.evaluate(wide => document.documentElement.style.setProperty("--notch", wide ? "59px" : "0px"), wide);
    await t.frames();
  };
  for(const wide of [false, true, false, true, false]){
    await rotate(wide);
    expect(await t.page.evaluate(() => rest())).toBe(0);
  }
  await t.readAt(.4);
  const [word, top] = await t.page.evaluate(() => firstWord());
  await rotate(true);
  expect(Math.abs(await t.page.evaluate(word => wordAt(word), word) - top)).toBeLessThanOrEqual(1);
  await t.page.evaluate(() => {
    const log = document.getElementById("log");
    wheelTo(log.scrollHeight - log.clientHeight - 150);
  });
  await t.wait(350);
  const before = await t.page.evaluate(() => firstWord());
  await rotate(false);
  expect(await t.page.evaluate(() => rest())).toBe(0);
  await rotate(true);
  expect(await t.page.evaluate(() => [firstWord(), rest()])).toEqual([before, 150]);
});

// When a phone is turned, the sidebar is in its place at once or not there at all, and so is the text beside it.
for(const hidden of [true, false]) test(`turning a phone does not slide the sidebar: ${hidden ? "hidden" : "docked"}`, async ({ stand }) => {
  const t = await turned(stand);
  if(hidden) await toggle(t);
  await t.page.setViewportSize({ width: 393, height: 852 }); await t.wait(700);
  await t.page.evaluate(() => {
    window.seen = [];
    requestAnimationFrame(function look(){ seen.push([innerWidth, Math.round(box(".layout-panel").right), Math.round(box(".msg.assistant").left)]); requestAnimationFrame(look); });
  });
  const turn = async (width, height) => {
    await t.page.evaluate(() => { seen.length = 0; });
    await t.page.setViewportSize({ width, height }); await t.wait(700);
    return (await t.page.evaluate(() => seen)).filter(frame => frame[0] === width);
  };
  const side = await turn(852, 393), docked = new Set(side.filter(frame => frame[1]).map(String));
  expect(side.length).toBeGreaterThan(9);
  expect([...docked]).toEqual(hidden ? [] : ["852,379,395"]);
  expect(side.at(-1)).toEqual(hidden ? [852, 0, 91] : [852, 379, 395]);
  const upright = await turn(393, 852);
  expect(upright.filter(([, right]) => right && right !== 379)).toEqual([]);
  expect(upright.at(-1)[1]).toBe(0);
});

test("a finger moves the border sideways, and a second one has no part in it", async ({ stand, browserName }) => {
  test.skip(browserName !== "chromium", "only Chromium takes such fingers");
  const t = await stand({ ui: "groups", mobile: true });
  await t.page.setViewportSize({ width: 1024, height: 768 }); await t.wait(200);
  const devtools = await t.context.newCDPSession(t.page);
  const touch = async (type, ...points) => { await devtools.send("Input.dispatchTouchEvent", { type, touchPoints: points.map(([id, x, y = 300]) => ({ id, x, y })) }); await t.wait(35); };
  const swipe = async (x, y, dx, dy) => {
    await touch("touchStart", [1, x, y]);
    for(let i = 1; i < 9; i++) await touch("touchMove", [1, x + dx * i / 8, y + dy * i / 8]);
    await touch("touchEnd"); await t.wait(100);
    return size(t);
  };
  expect(await swipe(326, 300, 6, 200), "down").toEqual([320, 0]);
  expect(await swipe(330, 300, 120, 30), "sideways, from beside the border").toEqual([440, 440]);
  expect(await swipe(470, 300, 80, 0), "too far from it").toEqual([440, 440]);
  await touch("touchStart", [1, 445]);
  for(const x of [430, 410, 400]) await touch("touchMove", [1, x]);
  await touch("touchStart", [1, 400], [2, 800]);
  for(const x of [780, 700, 650]) await touch("touchMove", [1, 400], [2, x]);
  expect((await size(t))[0]).toBe(395);
  await touch("touchMove", [1, 400]); await touch("touchMove", [1, 380]); await touch("touchEnd"); await t.wait(80);
  expect(await size(t)).toEqual([375, 375]);
});

// --- the chat ---

// The observer of the test is younger than that of the page, so it sees every size after the page has put the chat in order.
for(const [what, share, wait] of [["its end", 1, true], ["the first letter in sight", .4, true], ["the first letter in sight, just scrolled to", .4, false]]) test(`under a dragged border the chat keeps ${what}`, async ({ stand }) => {
  const t = await stand({ ui: "groups", width: 900 }), { mouse } = t.page;
  fill(t); await t.reload(); await mouse.move(321, 380); await mouse.down();
  if(share < 1) await t.readAt(share, wait);
  await t.page.evaluate(atEnd => {
    const walk = document.createTreeWalker(document.getElementById("logcol"), NodeFilter.SHOW_TEXT), mark = new Range();
    find: while(walk.nextNode()){
      const node = walk.currentNode;
      if(node.parentElement.closest(".body")) for(let i = 0; i < node.length; i++){
        mark.setStart(node, i); mark.setEnd(node, i + 1);
        if(box(mark).bottom > box("#logwrap").top) break find;
      }
    }
    const look = () => atEnd ? rest() : box(mark).top - box("#composer").bottom;
    window.seen = [look()];
    new ResizeObserver(() => seen.push(look())).observe(document.getElementById("log"));
  }, share === 1);
  for(const [from, to] of [[321, 460], [460, 280], [280, 400], [400, 321]]) for(let i = 1; i < 9; i++){ await mouse.move(from + (to - from) * i / 8, 400); await t.wait(30); }
  await mouse.up(); await t.wait(150);
  const seen = await t.page.evaluate(() => seen);
  expect(seen.length).toBeGreaterThan(6);
  expect(Math.max(...seen.map(place => Math.abs(place - seen[0])))).toBeLessThanOrEqual(1);
});

test("a long answer that comes while the border is dragged stays at its beginning", async ({ stand }) => {
  const t = await stand({ ui: "groups", width: 900 }), { mouse } = t.page, { klax_id } = t.byName("Layout"), seq = t.talks.get(klax_id).length + 1;
  t.byName("Layout").read_pos = seq - 1 + ".0";
  await t.reload();
  await mouse.move(321, 380); await mouse.down(); await mouse.move(300, 400);
  await t.send([{ klax_id, group: { key: "t:" + seq, ord: String(seq), create: turn(seq, "done", [long(20)]) } }]); await t.page.locator(".readline").waitFor();
  for(let i = 1; i < 16; i++){ await mouse.move(300 + 10 * i, 400); await t.frames(1); }
  await mouse.up(); await t.idle();
  expect(await t.unread()).toBe(0);
});

// The height of a long draft depends on the width.
for(const lines of [9, 3]) test(`hiding and showing the sidebar leaves the line in its place over a draft of ${lines} lines`, async ({ stand }) => {
  const t = await stand({ ui: "groups", width: 900 });
  t.tell("Layout", [turn(1, "done", [long(60, 40)])]);
  await t.reload(); await t.$("#input").fill("words ".repeat(lines * 9)); await t.idle();
  await t.page.evaluate(() => readFrom(35, 3)); await t.wait(300);
  const line = () => t.page.evaluate(() => Math.round(below(paragraphs()[35]))), height = () => t.page.evaluate(() => box("#composer").height);
  expect(await line()).toBe(3);
  const heights = new Set([await height()]);
  for(let i = 0; i < 6; i++){ await toggle(t); await t.wait(150); expect(await line()).toBe(3); heights.add(await height()); }
  expect(heights.size).toBeGreaterThan(1);
});

test("a live answer that grows while the sidebar moves leaves the line in its place", async ({ stand }) => {
  const t = await stand({ ui: "groups", width: 1000 }), text = numbered(14, 4);
  const klax_id = t.tell("Layout", [...[1, 2, 3].map(i => turn(i, "done", [numbered(14, i)])), turn(4, "run", [text])]);
  await t.reload();
  for(const [i, share] of [.8, .86, .92].entries()){
    await t.readAt(share);
    const [word, top] = await t.page.evaluate(() => firstWord());
    await t.$("[data-module=toggle]").click(); await t.wait(120);
    await t.send([{ klax_id, group: { key: "t:4", ord: "4", blocks: { start: 0, append: [{ role: "assistant", text: text + "\n\n" + "more ".repeat(30 * (i + 1)) }] } } }]);
    await t.idle(); await t.wait(200);
    expect(Math.abs(await t.page.evaluate(word => wordAt(word), word) - top), word).toBeLessThanOrEqual(2);
  }
});

// The movement waits for the answer so long before its end, and ends together with the entrance of the answer.
for(const left of [400, 40]) test(`a long answer that comes ${left} ms before the sidebar is in place shows its beginning`, async ({ stand }) => {
  const t = await stand({ ui: "groups", width: 900 }), { klax_id } = t.byName("Layout"), seq = t.talks.get(klax_id).length + 1;
  t.byName("Layout").read_pos = seq - 1 + ".0";
  await t.reload();
  await t.page.evaluate(left => {
    let ways = [];
    (function seek(){
      ways = document.getAnimations().filter(a => ["margin-bottom", "margin-left"].includes(a.transitionProperty));
      if(!ways.length) return requestAnimationFrame(seek);
      for(const way of ways){ way.pause(); way.currentTime = way.effect.getComputedTiming().endTime - left; }
      window.waiting = true;
    })();
    new MutationObserver((_, observer) => {
      if(!ways.length || !document.querySelector(".readline")) return;
      observer.disconnect();
      for(const way of ways) if(way.playState === "paused") way.play();
    }).observe(document.getElementById("logcol"), { childList: true, subtree: true });
  }, left);
  await t.$("[data-module=toggle]").click(); await t.page.waitForFunction(() => window.waiting);
  await t.send([{ klax_id, group: { key: "t:" + seq, ord: String(seq), create: turn(seq, "done", ["word ".repeat(900)]) } }]);
  await t.page.locator(".readline").waitFor(); await t.idle(); await t.wait(400);
  expect(await t.unread()).toBe(0);
});
