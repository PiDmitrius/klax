// Nothing flickers: a line that an event does not move looks the same in every frame of the screen.
import { writeFileSync } from "node:fs";
import { PNG } from "pngjs";
import { activity, expect, LONG, test } from "./stand.js";

test.use({ launchOptions: {} }); // text is smoothed as for a user: a layer of its own shows by that

const COMMANDS = [
  "⚙️ Exec: `git status --short`", "⚙️ Read: `/work/studio/ui/app.js`", "⚙️ Edit: `/work/studio/docs/CONTRACT.md`",
  '⚙️ Exec: `docker run --rm --network none -v "$PWD":/src:ro -w /src node:24 sh -c "node --test"`', // longer than a line
];
const command = i => ({ role: "tool", text: COMMANDS[i % COMMANDS.length] + " " + i });
const say = (what, times = 4) => ({ role: "assistant", text: `The answer ${what}. ` + "I look at how the chat behaves when new commands come. ".repeat(times) });
const NOTE = "A note\n\nIt has a block of code:\n\n```text\n" + "A line that is longer than the block scrolls sideways and does not wrap, whatever the width of the window is.\n".repeat(3) + "```";
const turn = (seq, state, blocks, head) => ({
  key: "t:" + seq, ord: state === "enq" ? String(seq) : `${seq}.${10 * seq}`, blocks,
  head: { role: "user", turn_seq: seq, text: "Question " + seq, state, read: true, ctx_used: 18900 + 100 * seq, ctx_window: 258400, model_used: "gpt-5.5", ...head },
});

// atWork gives a session a long history, a running turn with its commands and two messages in the queue.
const atWork = async (t, name, turns, commands) => {
  const seq = turns + 1, { klax_id } = t.byName(name);
  t.tell(name, [
    ...Array.from({ length: turns }, (_, i) => turn(i + 1, "done", [say(i + 1), command(3 * i), command(3 * i + 1), { role: "assistant", text: "- one\n- two\n\nThe result " + (i + 1) }])),
    turn(seq, "run", [say(seq), ...Array.from({ length: commands }, (_, i) => command(i))]),
    turn(seq + 1, "enq", [], { text: NOTE, read: false }), turn(seq + 2, "enq", [], { text: "One more message in the queue", read: false }),
  ]);
  Object.assign(t.byName(name), { read_pos: `${seq}.${commands}`, unread: 0 });
  await t.page.route("**/api/read", async route => { // the server tells what has been read
    const { klax_id, read_pos } = route.request().postDataJSON();
    await route.fulfill({ status: 204 });
    t.send([{ klax_id, tab: { read_pos, unread: 0 } }]).catch(() => {});
  });
  let size = commands + 1;
  const event = (seq, group) => ({ klax_id, group: { key: "t:" + seq, ord: String(seq), ...group } });
  return {
    command: () => command(size),
    add(...blocks){
      const start = size; size += blocks.length;
      return t.send([event(seq, { ord: `${seq}.${10 * seq}`, blocks: { start, append: blocks } }), { klax_id, tab: { unread: blocks.length } }]);
    },
    next: () => t.send([event(seq, { ord: `${seq}.${10 * seq}`, head: { state: "done" } }), event(seq + 1, { ord: `${seq + 1}.${10 * seq + 10}`, head: { state: "run" } }), event(seq + 2, { head: {} })]),
    wait: () => t.send([event(seq + 3, { create: turn(seq + 3, "enq", [], { text: "The third one in the queue" }) })]),
  };
};

// shown makes a change and waits for the line of the unread that it brings.
const shown = (t, act) => async () => { await act(); await t.page.locator(".readline").waitFor(); };

// leaving runs a step while the line of the unread goes by itself.
const leaving = async (t, step, name) => {
  const lines = () => t.page.locator(".readline").count();
  expect.soft(await lines(), name + ": before").toBe(1);
  await step(name, () => t.wait(1000), 1700);
  expect.soft(await lines(), name + ": after").toBe(0);
};

// watch finds the lines that are in sight and covered by nothing: text, place, opacity.
function watch(){
  const range = new Range(), app = document.getElementById("app");
  window.lines = () => {
    const found = [], opacity = new Map(), walk = document.createTreeWalker(app, NodeFilter.SHOW_TEXT);
    const shown = el => {
      if(el === app) return 1;
      if(!opacity.has(el)){ const css = getComputedStyle(el); opacity.set(el, css.visibility === "hidden" ? 0 : css.opacity * shown(el.parentElement)); }
      return opacity.get(el);
    };
    while(walk.nextNode()){
      const node = walk.currentNode, el = node.parentElement;
      if(!node.data.trim() || el.closest("style, script, textarea")) continue;
      range.selectNodeContents(node);
      const clip = getComputedStyle(el).overflowX === "visible" ? null : box(el);
      for(const rect of range.getClientRects()){
        const x = Math.max(rect.left, clip?.left ?? -Infinity), width = Math.min(rect.right, clip?.right ?? Infinity) - x, { top: y, height } = rect;
        if(width < 4 || height < 6 || x < 0 || x + width > innerWidth || y < 0 || y + height > innerHeight || shown(el) < .02) continue;
        const over = document.elementFromPoint(x + width / 2, y + height / 2);
        if(!over || !over.contains(el) && !el.contains(over)) continue;
        found.push({ text: node.data, x: near(x, .25), y: near(y, .25), width: near(width, .25), height: near(height, .25), opacity: near(shown(el), .02) });
      }
    }
    return found;
  };
}

for(const [ui, mobile] of [["groups"], ["classic"], ["groups", true]]) test(`text that stands still does not flicker: ${ui}${mobile ? " on a phone" : ""}`, { tag: "@alone" }, async ({ stand, browserName }) => {
  test.skip(browserName !== "chromium", "only Chromium gives the frames of its screen");
  test.setTimeout(240000);
  const t = await stand({ ui, mobile, bare: true, theme: "dark", scale: 2 }), { page } = t, build = await atWork(t, "Build", 40, 70);
  await page.reload(); await page.locator(".msg.assistant").last().waitFor(); await t.wait(500);
  await page.evaluate(watch);
  const devtools = await t.context.newCDPSession(page), inList = line => !mobile && ui !== "classic" && line.x < 320;
  const films = [];
  let screens = [], watched = 0;
  devtools.on("Page.screencastFrame", ({ data, sessionId }) => { screens.push(data); devtools.send("Page.screencastFrameAck", { sessionId }).catch(() => {}); });
  const list = async open => {
    if(!mobile || await page.evaluate(() => !!document.querySelector(".panel-open")) === open) return;
    await (open ? t.$("[data-module=toggle]").tap() : page.touchscreen.tap(385, 500)); await t.wait(700);
  };
  const go = async name => { await list(true); await t.press(t.row(name)); await list(false); };
  const film = async (name, act, ms) => {
    await t.rest();
    screens = [];
    const before = await page.evaluate(() => lines());
    await devtools.send("Page.startScreencast", { format: "png", everyNthFrame: 1 }); await t.wait(120);
    await act(); await t.wait(ms);
    const after = new Set((await page.evaluate(() => lines())).map(line => JSON.stringify(line)));
    await devtools.send("Page.stopScreencast");
    films.push({ name, screens, lines: before.filter(line => after.has(JSON.stringify(line))) });
  };
  const compare = async ({ name, screens, lines }) => {
    const changes = lines.map(() => 0);
    let last, compared = 0;
    for(const screen of screens){
      await new Promise(setImmediate); // the page goes on asking its server
      const next = PNG.sync.read(Buffer.from(screen, "base64")), { data: A } = last || next, { data: B, width } = next, scale = width / page.viewportSize().width;
      last = next;
      if(A === B || A.length !== B.length) continue;
      compared++;
      lines.forEach((line, k) => {
        let count = 0;
        for(let y = Math.ceil(line.y * scale); y < (line.y + line.height) * scale; y++) for(let x = Math.ceil(line.x * scale); x < (line.x + line.width) * scale; x++){
          const o = 4 * (y * width + x);
          if([0, 1, 2].some(c => Math.abs(A[o + c] - B[o + c]) > 16)) count++;
        }
        if(count > 8) changes[k]++;
      });
    }
    // A flicker goes there and back. Once Chromium smooths text anew by itself: a few lines of the chat, not many of the list.
    const once = lines.filter((line, k) => changes[k] === 1 && inList(line)).length > 5;
    expect.soft(compared, name + ": frames").toBeGreaterThan(5);
    const flickers = lines.filter((line, k) => changes[k] > 1 || once && changes[k] && inList(line)).map(({ text, x, y }) => `${Math.round(x)},${Math.round(y)} ${text.slice(0, 60)}`);
    if(flickers.length) screens.forEach((data, i) => writeFileSync(test.info().outputPath(`${name.replace(/\W+/g, "-")}-${String(i).padStart(3, "0")}.png`), Buffer.from(data, "base64")));
    expect.soft(flickers, name).toEqual([]);
    watched += lines.filter(line => !inList(line)).length;
  };
  // The line of the unread does not wait for the comparison of what came before.
  const step = async (name, act, ms, goes) => {
    await film(name, goes ? shown(t, act) : act, ms);
    if(goes) await leaving(t, film, goes);
    for(const film of films.splice(0)) await compare(film);
  };
  await go("Build"); await t.wait(1200); await go("Layout"); await t.wait(700);
  for(let i = 0; i < 5; i++) await build.add(build.command());
  await t.wait(500);
  await step("back: the line of the unread over the commands, the queue below", () => go("Build"), 500, "the line goes, the commands come together");
  await step("a new command", () => build.add(build.command()), 600, "the line over the command goes");
  await step("a new answer", () => build.add(say("is new", 2)), 600, "the line over the answer goes");
  await step("the turn is done, the next one begins", () => build.next(), 900, "the line over the message goes");
  await step("a message in the queue", () => build.wait(), 600);
  await step("commands in another session", async () => { for(let i = 1; i < 4; i++){ await t.patch(LONG, { unread: 4 + i }); await t.wait(350); } }, 500);
  await step("another session comes up", () => t.patch("Trip", { last_activity: activity() }), 700);
  if(!mobile && ui !== "classic") await step("the pointer over the list", async () => { for(const name of ["Contract", "Repair"]){ await t.row(name).hover(); await t.wait(400); } await t.rest(); }, 500);
  expect(watched, "lines of the chat").toBeGreaterThan(50);
});

// WebKit tells its layers only to its inspector, and Playwright has no public way to that.
test("nothing in the chat takes a layer for the time of an event", { tag: "@alone" }, async ({ stand, browserName }) => {
  test.skip(browserName !== "webkit", "the inspector of WebKit");
  const t = await stand({ ui: "groups", bare: true, theme: "dark", scale: 2 }), { page } = t, layout = await atWork(t, "Layout", 10, 30);
  await page.reload(); await page.locator(".msg.assistant").last().waitFor(); await t.wait(900);
  const inspector = page._connection.toImpl(page).delegate._session;
  await inspector.send("DOM.enable").catch(() => {}); await inspector.send("LayerTree.enable");
  const layers = async () => {
    const { root } = await inspector.send("DOM.getDocument"), { nodeId } = await inspector.send("DOM.querySelector", { nodeId: root.nodeId, selector: "#log" });
    return (await inspector.send("LayerTree.layersForNode", { nodeId })).layers.length;
  };
  const step = async (name, act, ms) => {
    await t.wait(300);
    const before = await layers(), counts = [];
    let on = true;
    // The chat is found anew every time: a change of the page in between makes one count fail.
    const watching = (async () => { while(on) await layers().then(count => counts.push(count), () => t.wait(10)); })();
    await act(); await t.wait(ms);
    on = false; await watching;
    expect.soft(counts.length, name + ": counts").toBeGreaterThan(20);
    expect.soft(Math.max(...counts), name).toBeLessThanOrEqual(Math.max(before, await layers()));
  };
  await step("a new command", shown(t, () => layout.add(layout.command())), 600);
  await leaving(t, step, "the line over it goes");
  await step("a new answer", shown(t, () => layout.add(say("is new", 2))), 600);
  await leaving(t, step, "the line over the answer goes");
  await step("the turn is done, the next one begins", () => layout.next(), 1200);
});
