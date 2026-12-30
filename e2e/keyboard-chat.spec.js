// The chat, the field and the sidebar while the on-screen keyboard is there, comes or leaves.
import { comes, iphone, leap, shiver } from "./keyboard.js";
import { expect, long, strangers, test, turn } from "./stand.js";

const PHONE = { ui: "groups", mobile: true };
const TABLET = { ui: "groups", width: 900 }; // the sidebar stands beside the chat
const answered = (t, seq, timeout = 6000) => t.page.waitForRequest(r => r.url().endsWith("/api/read") && r.postDataJSON().read_pos === seq + ".0", { timeout });

// --- answers and other sessions ---

for(const ui of ["groups", "classic"]) test(`over the keyboard a short answer is read, and a long one shows its beginning: ${ui}`, async ({ stand }) => {
  const t = await stand({ ui, mobile: true }), { klax_id } = t.byName("Layout"), seq = t.talks.get(klax_id).length + 1;
  t.byName("Layout").read_pos = seq - 1 + ".0";
  const phone = await iphone(t);
  await phone.rise();
  const read = answered(t, seq);
  await t.send([{ klax_id, group: { key: "t:" + seq, ord: String(seq), create: turn(seq, "run", ["A short answer"]) } }]);
  await read;
  await t.send([{ klax_id, group: { key: "t:" + seq, ord: String(seq), blocks: { start: 1, append: [{ role: "assistant", text: long(12) }] } } }]); await t.wait(900);
  const line = await t.unread();
  expect(line).toBeGreaterThanOrEqual(0);
  expect(line).toBeLessThan(60);
});

test("a short chat stays in its place, and a long answer in it shows its beginning", async ({ stand }) => {
  const t = await stand(PHONE), klax_id = t.tell("Layout", [turn(1, "run", [])]);
  t.byName("Layout").read_pos = "1.-1";
  const phone = await iphone(t), film = [...await phone.rise(), ...await phone.fall()];
  expect(new Set(film.map(frame => frame.first)).size).toBe(1);
  await phone.rise();
  await t.send([{ klax_id, group: { key: "t:1", ord: "1", head: { state: "done" }, blocks: { start: 0, append: [{ role: "assistant", text: long(12) }] } } }]); await t.wait(900);
  const top = () => t.page.evaluate(() => box(".msg.assistant .body").top);
  for(const place of ["over the keyboard", "without it"]){
    expect(await top(), place).toBeGreaterThan(0);
    expect(await top(), place).toBeLessThan(200);
    await phone.fall();
  }
});

test("a long answer that comes on the way of the keyboard waits and shows its beginning", async ({ stand }) => {
  const t = await stand(PHONE), { klax_id } = t.byName("Layout"), seq = t.talks.get(klax_id).length + 1;
  t.byName("Layout").read_pos = seq - 1 + ".0";
  const phone = await iphone(t);
  await phone.rise(); await phone.fall();
  await t.page.evaluate(() => {
    enter();
    window.ways = ["logwrap", "logcol", "composer"].flatMap(id => document.getElementById(id).getAnimations());
    for(const a of ways) a.pause();
  });
  await t.send([{ klax_id, group: { key: "t:" + seq, ord: String(seq), create: turn(seq, "done", ["word ".repeat(600)]) } }]); await t.wait(500);
  expect(await t.unread()).toBeNaN();
  await t.page.evaluate(() => { for(const a of ways) a.play(); }); await phone.quiet(); await t.page.locator(".readline").waitFor();
  expect(await t.steady(() => t.unread())).toBe(0);
  expect((await phone.look()).field).toBe(482);
});

for(const busy of [false, true]) test(`answers coming one after another do not shake the text on the way of the keyboard${busy ? ", on a busy page" : ""}`, async ({ stand }) => {
  const t = await stand(PHONE), { klax_id } = t.byName("Layout"), phone = await iphone(t, { back: 260 });
  let seq = t.talks.get(klax_id).length;
  await phone.rise(); await phone.fall();
  if(busy) await t.page.evaluate(() => { window.load = setInterval(() => { const till = performance.now() + 30; while(performance.now() < till); }, 50); });
  const answers = async () => {
    for(let i = 0; i < 4; i++){
      seq++;
      await t.send([{ klax_id, group: { key: "t:" + seq, ord: String(seq), create: turn(seq, "done", ["An answer. ".repeat(20)]) } }]); await t.wait(45);
    }
  };
  const tap = () => t.$("#input").tap(), done = () => t.page.evaluate(() => check());
  for(const [up, act] of [[true, tap], [false, phone.away], [true, tap], [false, done]]){
    const film = await phone.film(async () => { const sent = answers(); await act(); await sent; });
    if(up){ expect.soft(shiver(film)).toBeLessThan(.5); continue; }
    const { way, ...went } = comes(film);
    expect.soft(Math.abs(way - 370)).toBeLessThanOrEqual(1);
    expect.soft(went).toEqual({ after: true, straight: true });
  }
  await t.page.evaluate(() => clearInterval(window.load));
  await expect(t.page.locator("#logcol .turn")).toHaveCount(seq);
});

test("another session opened over the keyboard is where it was left", async ({ stand }) => {
  const t = await stand({ ui: "classic", mobile: true }), phone = await iphone(t);
  const go = async name => { await t.row(name).tap(); await t.idle(); };
  const back = async () => { await go("Layout"); await phone.rise(); await phone.film(() => t.row("Texts").tap()); await t.wait(300); };
  const scrolled = () => t.page.evaluate(() => Math.round(document.getElementById("log").scrollTop));
  const end = async () => [(await phone.look()).rest, await t.page.evaluate(() => document.getElementById("tobottom").classList.contains("hidden"))];
  await go("Texts"); await t.page.evaluate(() => wheelTo(40)); await t.wait(400);
  const left = await scrolled();
  expect(left).toBeGreaterThan(0);
  await back();
  expect(await scrolled()).toBe(left);
  await t.page.evaluate(() => wheelTo(1e6)); await t.wait(400); await back();
  expect(await end(), "at its end").toEqual([0, true]);
  const { klax_id } = t.byName("Texts"), seq = t.talks.get(klax_id).length + 1;
  await t.send([{ klax_id, group: { key: "t:" + seq, ord: String(seq), create: turn(seq, "done", ["An answer. ".repeat(40)]) } }]); await t.wait(900);
  expect(await end(), "and goes on with a new answer").toEqual([0, true]);
});

// --- the field ---

test("when a long message is sent, the text waits for the keyboard to leave and comes to the end", async ({ stand }) => {
  const t = await stand(PHONE), { klax_id } = t.byName("Layout"), seq = t.talks.get(klax_id).length + 1, phone = await iphone(t, { back: 260 });
  const text = "The first line\nsecond\nthird\nfourth\nfifth";
  await phone.rise(); await t.$("#input").fill(text); await t.wait(400);
  expect(await t.page.evaluate(() => box("#composer").height)).toBeGreaterThan(120);
  expect(comes(await phone.film(() => t.$("#sendbtn").tap()))).toMatchObject({ after: true, straight: true });
  expect(await phone.look()).toMatchObject({ field: 852, rest: 0 });
  await expect(t.$("#input")).toHaveValue("");
  await t.send([{ klax_id, group: { key: "t:" + seq, ord: String(seq), create: turn(seq, "run", [], { text }) } }]); await t.wait(700);
  expect(await phone.look()).toMatchObject({ field: 852, rest: 0 });
  await expect(t.page.locator(".msg.user .body").last()).toContainText("The first line");
});

test("while a message is being sent, a tap on the field does not bring the keyboard", async ({ stand }) => {
  const t = await stand(PHONE), phone = await iphone(t);
  await phone.rise(); await t.$("#input").fill("A question");
  const answer = t.hold("/api/send");
  await phone.film(() => t.$("#sendbtn").tap());
  expect(await t.page.evaluate(() => [keysUp, document.getElementById("input").readOnly])).toEqual([false, true]);
  await t.$("#input").tap(); await t.wait(300);
  expect(await t.page.evaluate(() => [keysUp, document.activeElement.id])).toEqual([false, ""]);
  answer(); await t.wait(300);
});

for(const ui of ["groups", "classic"]) test(`over the keyboard of a turned phone a long draft takes the room under the header: ${ui}`, async ({ stand }) => {
  const t = await stand({ ui, mobile: true });
  await t.page.setViewportSize({ width: 852, height: 393 });
  const phone = await iphone(t, { keys: 250 });
  await t.$("#input").fill("line\n".repeat(16) + "the end"); await phone.rise();
  const now = await phone.look();
  expect(now).toMatchObject({ keys: 143, field: 143 });
  expect(now.head).toBeGreaterThanOrEqual(0);
  const field = await t.page.evaluate(() => {
    const input = document.getElementById("input"), header = document.querySelector("[data-module=chat]").previousElementSibling;
    input.setSelectionRange(0, 0); input.scrollTop = 0;
    return { below: box(input).top - box(header).bottom, rows: Math.floor(box(input).height / 20), scrolled: input.scrollTop };
  });
  expect(field.below).toBeGreaterThanOrEqual(-1);
  expect(field.rows).toBeGreaterThanOrEqual(2);
  expect(field.scrolled, "its beginning can be reached").toBe(0);
  await t.$("#input").fill("short"); await t.wait(200);
  expect((await phone.look()).field).toBe(143);
  expect(await t.page.evaluate(() => Math.round(box("#input").height)), "one line").toBe(46);
});

test("the field gives way to the keyboard and keeps the line with the cursor in sight", async ({ stand }) => {
  const t = await stand(PHONE);
  await t.page.setViewportSize({ width: 852, height: 393 });
  const phone = await iphone(t, { keys: 250 });
  await t.$("#input").fill(Array.from({ length: 16 }, (_, i) => "line " + i).join("\n") + "\nthe end"); await phone.fall();
  const height = () => t.page.evaluate(() => document.getElementById("input").clientHeight), full = await height();
  for(const [scroll, line] of [[0, 0], [0, 3], [60, 5], [1e4, 10], [1e4, 16]]){
    const at = await t.page.evaluate(([scroll, line]) => {
      const input = document.getElementById("input"), { lineHeight, paddingTop } = getComputedStyle(input);
      input.scrollTop = scroll;
      return [box(input).left + 70, box(input).top + 1 + parseFloat(paddingTop) + parseFloat(lineHeight) * (line + .5) - input.scrollTop];
    }, [scroll, line]);
    await phone.film(() => t.page.touchscreen.tap(...at));
    expect(await height()).toBeLessThan(full / 2);
    const cursor = await t.page.evaluate(() => {
      const input = document.getElementById("input"), { lineHeight, paddingTop } = getComputedStyle(input), size = parseFloat(lineHeight);
      const line = input.value.slice(0, input.selectionEnd).split("\n").length - 1, top = parseFloat(paddingTop) + line * size - input.scrollTop;
      return { line, inSight: top >= -1 && top + size <= input.clientHeight + 1 };
    });
    expect.soft(cursor).toEqual({ line, inSight: true });
    await phone.fall();
  }
  await t.page.evaluate(() => {
    const input = document.getElementById("input");
    input.setSelectionRange(0, 60, "backward"); input.scrollTop = 0;
    enter();
  });
  await t.wait(500); await phone.quiet();
  expect(await t.page.evaluate(() => document.getElementById("input").scrollTop), "a text selected upwards shows its beginning").toBe(0);
});

// --- a chat that is moved while the keyboard is on its way ---

// missed gives the open session nine unread answers.
const missed = t => {
  t.tell("Layout", Array.from({ length: 9 }, (_, i) => turn(i + 1, "done", [long(2)])));
  Object.assign(t.byName("Layout"), { read_pos: "0.0", unread: 9 });
};

for(const way of ["comes", "leaves"]) test(`↓ pressed while the keyboard ${way} reads all that was missed`, async ({ stand }) => {
  const t = await stand(PHONE);
  missed(t);
  const phone = await iphone(t);
  await phone.rise();
  if(way === "comes") await phone.fall();
  await expect(t.page.locator(".readline")).toHaveCount(1);
  const read = answered(t, 9);
  await t.page.evaluate(async way => {
    if(way === "comes") enter(); else leave();
    await new Promise(done => setTimeout(done, way === "comes" ? 80 : 0));
    document.getElementById("tobottom").click();
  }, way);
  await read;
  await expect(t.page.locator(".readline")).toHaveCount(0);
  expect((await t.steady(phone.look)).rest).toBe(0);
});

for(const again of [false, true]) test(`a chat scrolled to its end while the keyboard leaves is read${again ? ", though it is touched again" : ""}`, async ({ stand }) => {
  const t = await stand(PHONE);
  missed(t);
  const phone = await iphone(t);
  await phone.rise();
  await t.page.evaluate(() => { const log = document.getElementById("log"); log.scrollTop = log.scrollHeight - log.clientHeight - 190; }); await t.wait(300);
  const read = answered(t, 9);
  await t.page.evaluate(async again => {
    const log = document.getElementById("log"), touch = (type, ...touches) => log.dispatchEvent(Object.assign(new Event(type, { bubbles: true }), { touches }));
    const finger = { clientX: 200, clientY: 400 }, frame = () => new Promise(done => requestAnimationFrame(done));
    leave(); await new Promise(done => setTimeout(done, 60));
    touch("touchstart", finger);
    for(let i = 0; i < 5; i++){ await frame(); log.scrollTop += 40; }
    await frame(); touch("touchend");
    if(again){ touch("touchstart", finger); log.scrollTop -= 60; touch("touchend"); }
  }, again);
  await read;
});

test("↑ pressed while the keyboard leaves goes to the line of the unread", async ({ stand }) => {
  const t = await stand(PHONE);
  missed(t);
  const phone = await iphone(t), toEnd = () => t.page.evaluate(() => { const log = document.getElementById("log"); log.scrollTop = log.scrollHeight; });
  await toEnd(); await t.wait(400); await t.$("#tounread").tap(); await t.wait(1500);
  const calm = await t.unread();
  await toEnd(); await phone.rise();
  await t.page.evaluate(async () => { leave(); await new Promise(done => setTimeout(done, 60)); document.getElementById("tounread").click(); }); await t.wait(2000);
  expect(Math.abs(await t.unread() - calm)).toBeLessThanOrEqual(1); // WebKit scrolls by whole pixels
});

// A real finger on the text while the keyboard leaves: the text obeys it and stays where it was left, but not beyond the end of the chat.
for(const [what, back, path, ends] of [
  ["holds", 500, [[900, 0]], "in place"], ["drags up", 900, [[150, -120], [250, -120]], "where left"],
  ["drags up at the end", 0, [[150, -120], [250, -120]], "in place"], ["flicks down", 0, [[60, 400]], "further"],
]) for(const pause of [80, 470]) test(`a finger ${what} ${pause} ms after the keyboard began to leave`, async ({ stand, browserName }) => {
  test.skip(browserName !== "chromium", "only Chromium takes such a finger");
  const t = await stand(PHONE), phone = await iphone(t, { back });
  await phone.rise();
  const devtools = await t.context.newCDPSession(t.page);
  const touch = (type, y) => devtools.send("Input.dispatchTouchEvent", { type, touchPoints: y === undefined ? [] : [{ x: 200, y }] });
  let left;
  const film = await phone.film(async () => {
    await phone.away(); await t.wait(pause);
    const top = ends === "further" ? 120 : 300;
    let y = top, now = 0;
    await touch("touchStart", y);
    for(const [till, shift] of path){
      const from = y, begun = now;
      while(now < till){
        await t.wait(12); now += 12;
        y = Math.round(from + (top + shift - from) * Math.min(1, (now - begun) / (till - begun)));
        await touch("touchMove", y);
      }
    }
    left = (await phone.look()).first;
    await touch("touchEnd");
  });
  const now = film.at(-1).first, way = now - film[0].first;
  if(ends === "in place") expect(way).toBe(370);
  if(ends === "where left") expect(Math.abs(now - left)).toBeLessThan(3);
  if(ends === "further") expect(way).toBeGreaterThan(380);
  expect(leap(film, 8)).toBeLessThan(40);
  expect(await t.page.evaluate(() => [document.getElementById("logcol").style.marginBottom, document.getElementById("app").classList.contains("lowering")])).toEqual(["", false]);
});

// --- the sidebar ---

test("the button of the sidebar pressed over the keyboard: the chat goes down with the field", async ({ stand }) => {
  const t = await stand(PHONE), phone = await iphone(t, { back: 260 });
  await phone.rise();
  const film = await phone.film(() => t.page.evaluate(() => { leave(); document.querySelector("[data-module=toggle]").click(); }));
  expect(shiver(film)).toBeLessThan(1.5);
  expect(film.at(-1).first - film[0].first).toBe(370);
  expect((await phone.look()).rest).toBe(260);
  await expect(t.$("#app")).toHaveClass(/panel-open/);
});

// The buttons of a docked sidebar are over the keyboard as well, and the list does not show through below them.
test("the lower row of a docked sidebar goes along with the field", async ({ stand }) => {
  const t = await stand({ ...TABLET, extra: 20 }), phone = await iphone(t, { keys: 330 });
  const act = up => t.page.evaluate(up => { if(up) enter(); else leave(); }, up);
  for(const up of [true, false]) await phone.film(() => act(up));
  for(const up of [true, false]){
    const apart = t.page.evaluate(async () => {
      const row = document.querySelector("[data-module=filters]"), field = document.getElementById("composer"), bottom = el => box(el).bottom;
      let apart = 0;
      for(let i = 0; i < 40; i++){
        const around = [bottom(field)], at = bottom(row);
        around.push(bottom(field));
        if(at < Math.min(...around) - .5 || at > Math.max(...around) + .5) apart++;
        await new Promise(done => requestAnimationFrame(done));
      }
      return apart;
    });
    await act(up);
    expect(await apart, up ? "up" : "down").toBe(0);
    await phone.quiet();
  }
  const { color, ...clip } = await t.page.evaluate(async () => {
    enter();
    for(let i = 0; i < 2; i++) await new Promise(done => requestAnimationFrame(done));
    const row = document.querySelector("[data-module=filters]");
    for(const a of document.getAnimations()) if([row, document.getElementById("composer"), document.getElementById("logwrap")].includes(a.effect.target)){ a.pause(); a.currentTime = 80; }
    document.getElementById("keys").style.visibility = "hidden";
    const { left, bottom, width } = box(row);
    return { x: left + 2, y: Math.ceil(bottom), width: width - 6, height: 40, color: getComputedStyle(document.body).backgroundColor.match(/\d+/g).map(Number) };
  });
  expect(strangers(await t.page.screenshot({ clip }), color), "below it there is the ground of the sidebar").toBe(0);
});

// The field takes the focus while the sidebar is still on its way: the chat ends where the sidebar alone would have brought it.
for(const [pause, times] of [[0, 1], [60, 1], [150, 1], [340, 4], [400, 4]]) test(`the field focused ${pause} ms after the button of the sidebar`, async ({ stand }) => {
  const t = await stand(TABLET);
  t.tell("Layout", [turn(1, "done", [long(60, 40)])]);
  const phone = await iphone(t, { keys: 330 });
  const toggle = async () => { await t.$("[data-module=toggle]").click(); await t.idle(); };
  const begin = async () => { await t.page.evaluate(() => readFrom(35)); await t.wait(300); };
  await begin(); await toggle(); await t.wait(200);
  const [paragraph, top] = await t.page.evaluate(() => place());
  for(let i = 0; i < times; i++){
    await toggle(); await begin();
    await t.page.evaluate(async pause => { document.querySelector("[data-module=toggle]").click(); await new Promise(done => setTimeout(done, pause)); enter(); }, pause); await t.wait(700); await phone.quiet();
    await t.page.evaluate(() => document.activeElement.blur()); await t.wait(500); await phone.quiet(); await t.wait(100);
    const now = await t.page.evaluate(() => place());
    expect(now[0]).toBe(paragraph);
    expect(Math.abs(now[1] - top)).toBeLessThanOrEqual(1);
  }
});

// The button takes the focus from the field: the keyboard leaves together with the sidebar, and a long draft wraps anew on the way.
for(const pause of [900, 100]) test(`the sidebar pressed ${pause} ms after the focus, over a long draft`, async ({ stand }) => {
  const t = await stand(TABLET);
  t.tell("Layout", [turn(1, "done", [long(60, 40)])]);
  const phone = await iphone(t, { keys: 330 });
  await t.$("#input").fill("words ".repeat(81)); await t.page.evaluate(() => document.activeElement.blur()); await t.wait(500); await phone.quiet();
  await t.page.evaluate(() => readFrom(35, 3)); await t.wait(300);
  const line = () => t.page.evaluate(() => Math.round(below(paragraphs()[35]))), height = () => t.page.evaluate(() => box("#composer").height);
  expect(await line()).toBe(3);
  const heights = new Set([await height()]);
  for(let i = 0; i < 4; i++){
    await t.page.evaluate(() => enter()); await t.wait(pause);
    await t.$("[data-module=toggle]").click(); await t.wait(700); await phone.quiet(); await t.idle(); await t.wait(150);
    expect(await line()).toBe(3);
    heights.add(await height());
  }
  expect(heights.size, "the draft has taken another number of lines").toBeGreaterThan(1);
});
