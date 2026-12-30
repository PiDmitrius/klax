// The field: its growth, its files, and what becomes of them after a reload.
import { iphone } from "./keyboard.js";
import { expect, test, turn } from "./stand.js";

const files = count => Array.from({ length: count }, (_, i) => ({ name: `attached-file-${i}.txt`, mimeType: "text/plain", buffer: Buffer.from("file " + i) }));

// The field grows smoothly. A scroll event of the frame before must not take the chat off its end.
test("a chat at its end stays there while the field grows and shrinks", async ({ stand }) => {
  const t = await stand({ ui: "groups" }), { klax_id } = t.byName("Layout"), seq = t.talks.get(klax_id).length + 1;
  const end = async () => { await t.frames(); return t.page.evaluate(() => [rest(), document.getElementById("tobottom").classList.contains("hidden")]); };
  await t.$("#file").setInputFiles(files(1)); await t.wait(500);
  expect(await end(), "a file").toEqual([0, true]);
  await t.$("#chips .rm").click(); await t.wait(500);
  expect(await end(), "no file").toEqual([0, true]);
  await t.$("#input").fill("one\ntwo\nthree"); await t.wait(300);
  expect(await end(), "three lines").toEqual([0, true]);
  await t.$("#input").fill(""); await t.wait(300);
  for(let i = 0; i < 3; i++){
    await t.page.evaluate(() => {
      const log = document.getElementById("log"), input = document.getElementById("input");
      log.scrollTop -= 1; log.scrollTop += 1;
      input.value += "a line\n"; input.dispatchEvent(new Event("input", { bubbles: true }));
    }); await t.wait(120);
  }
  expect(await end(), "lines in the frame of a scroll").toEqual([0, true]);
  await t.send([{ klax_id, group: { key: "t:" + seq, ord: String(seq), create: turn(seq, "done", ["An answer. ".repeat(20)]) } }]); await t.wait(700);
  expect(await end(), "and the chat goes on with an answer").toEqual([0, true]);
});

for(const [name, options, turned, keys, count] of [
  ["a turned phone with its keyboard", { ui: "groups", mobile: true }, true, 250, 6], ["a phone with its keyboard", { ui: "classic", mobile: true }, false, 370, 36],
  ["a low window", { ui: "groups", width: 852, height: 393 }, false, 0, 40],
]) test(`of more files than fit each can be reached: ${name}`, async ({ stand }) => {
  const t = await stand(options);
  if(turned) await t.page.setViewportSize({ width: 852, height: 393 });
  const phone = keys && await iphone(t, { keys });
  await t.$("#file").setInputFiles(files(count)); await t.wait(700);
  if(phone) await phone.rise();
  await t.wait(300);
  const reach = last => t.page.evaluate(last => {
    const chips = document.getElementById("chips"), remove = [...chips.querySelectorAll(".rm")].at(last ? -1 : 0);
    chips.scrollTop += box(remove).top + box(remove).height / 2 - box(chips).top - chips.clientHeight / 2;
    const { left, top, width, height } = box(remove), at = document.elementFromPoint(left + width / 2, top + height / 2);
    return top >= 0 && remove.contains(at);
  }, last);
  expect([await reach(false), await reach(true)]).toEqual([true, true]);
  const field = await t.page.evaluate(() => {
    const keys = document.getElementById("keys"), edge = keys ? box(keys).top : innerHeight;
    return { height: box("#input").height, above: edge - box("#input").bottom, send: edge - box("#sendbtn").bottom };
  });
  expect(field.height).toBeGreaterThanOrEqual(40);
  expect(field.above).toBeGreaterThanOrEqual(0);
  expect(field.send).toBeGreaterThanOrEqual(0);
});

test("a file that was on its way when the page was reloaded is named once", async ({ stand }) => {
  const t = await stand({ ui: "classic" });
  t.hold("/api/send");
  await t.$("#file").setInputFiles({ name: "note.txt", mimeType: "text/plain", buffer: Buffer.from("a note") }); await t.$("#chips .chip").waitFor();
  const sent = t.page.waitForRequest("**/api/send");
  await t.$("#sendbtn").click(); await sent;
  const notices = async () => { await t.page.reload(); await t.page.locator(".msg").last().waitFor(); await t.wait(400); return t.page.locator(".notify-text", { hasText: "«note.txt»" }).count(); };
  expect([await notices(), await notices()]).toEqual([1, 0]);
});
