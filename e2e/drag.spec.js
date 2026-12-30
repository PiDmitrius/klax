// Moving what is pinned while the list changes under the hand.
import { activity, expect, test } from "./stand.js";

const heads = t => t.page.locator("#tabs > section > .folder-head");
const pin = async (t, items) => {
  for(let i = 0; i < await items.count(); i++) await items.nth(i).locator(".pin").first().evaluate(pin => pin.click());
  await t.idle();
};
const grab = async (t, head) => {
  const { x, y, height } = await head.boundingBox(), { mouse } = t.page;
  await mouse.move(x + 60, y + height / 2); await mouse.down();
  await mouse.move(x + 60, y + height / 2 + 8, { steps: 3 }); await t.wait(80);
};
const dragging = t => t.page.evaluate(() => ({ on: document.body.classList.contains("dragging-tab"), lifted: document.querySelectorAll(".lifted").length }));

test("a found name keeps its width while its group is dragged", async ({ stand }) => {
  const t = await stand(), { mouse } = t.page; // a lifted group is drawn larger
  await pin(t, t.page.locator("#tabs > section"));
  await t.$("[data-module=search] input").fill("Build"); await t.idle(); await t.wait(350);
  const widths = () => t.page.evaluate(() => Array.from(document.querySelectorAll("#tabs .sought:has(> i)")).filter(el => !el.closest(".leaving"))
    .flatMap(el => [getComputedStyle(el).width, el.querySelector("i").style.width].map(parseFloat)));
  const before = await widths(), seen = [], look = async () => seen.push(await widths());
  await grab(t, heads(t).first());
  const { x, y } = await heads(t).first().boundingBox();
  for(let i = 0; i < 14; i++){ await mouse.move(x + 60, y + 20 + 12 * i); await t.wait(35); await look(); }
  expect(await dragging(t)).toEqual({ on: true, lifted: 1 });
  await mouse.up(); await t.wait(120); await look();
  await t.idle(); await t.wait(350); await look();
  expect(before.length).toBeGreaterThan(0);
  for(const now of seen) expect(now).toEqual(before.map(width => expect.closeTo(width, 0)));
});

test("a drag goes on when its group moves to the top", async ({ stand }) => {
  const t = await stand(), folders = t.group("Work").locator(".folder-rows > section"), { mouse } = t.page;
  await pin(t, folders);
  const names = () => folders.locator("> .folder-head").allInnerTexts(), [first] = await names();
  await grab(t, folders.locator("> .folder-head").first());
  await t.patch("Contract", { last_activity: activity() }); await t.wait(400);
  await expect(heads(t).first()).toHaveText(/Work/);
  const { y, height } = await t.group("Work").boundingBox();
  await mouse.move(700, y + height + 40, { steps: 8 }); await t.wait(100);
  await mouse.up(); await t.wait(500);
  expect(await dragging(t)).toEqual({ on: false, lifted: 0 });
  expect((await names()).at(-1)).toBe(first);
});

test("a press that begins beside a group moves nothing", async ({ stand }) => {
  const t = await stand({ ui: "groups" }), { mouse } = t.page;
  await pin(t, t.page.locator("#tabs > section"));
  const names = () => heads(t).allInnerTexts(), before = await names(), { x, y } = await heads(t).nth(1).boundingBox();
  await mouse.move(x + 60, y + 2); await mouse.down(); await mouse.move(x + 60, y - 2); await mouse.up();
  await mouse.move(x + 75, y - 2); await mouse.down(); await mouse.move(x + 75, y + 10, { steps: 3 }); await mouse.move(x + 75, y + 260, { steps: 8 });
  await t.wait(200);
  expect(await dragging(t)).toEqual({ on: false, lifted: 0 });
  await mouse.up(); await t.wait(400);
  expect(await names()).toEqual(before);
});

test("a drag ends when what it holds goes away", async ({ stand }) => {
  const t = await stand(), folders = t.group("Home").locator(".folder-rows > section");
  await pin(t, folders);
  await grab(t, folders.locator("> .folder-head").first());
  await t.send(["Repair", "Trip"].map(name => {
    const tab = { groups: ["Site"] }, { klax_id } = Object.assign(t.byName(name), tab);
    return { klax_id, tab };
  }));
  await expect.poll(() => dragging(t)).toEqual({ on: false, lifted: 0 });
  await t.page.mouse.up(); await t.wait(400);
  await t.group("Work").locator("> .folder-head > [aria-expanded]").click(); await t.idle();
  await expect(t.group("Work")).toHaveClass("collapsed");
});

test("a group that appears during a drag comes right below the pinned ones", async ({ stand }) => {
  const t = await stand({ ui: "groups" });
  for(const group of ["Site", "Home"]) await pin(t, t.group(group));
  const pins = () => t.page.evaluate(() => Object.keys(localStorage).filter(key => key.endsWith(":pins")).map(key => localStorage[key])), before = await pins();
  await grab(t, t.group("Site").locator("> .folder-head"));
  await t.patch("Notes", { groups: ["Garden"], last_activity: activity() }); await t.wait(300);
  await t.page.mouse.up(); await t.wait(500); await t.idle();
  expect(await pins()).toEqual(before);
  await expect(heads(t)).toHaveText([/^\s*Site/, /^\s*Home/, /^\s*Garden/, /^\s*Work/, /^\s*Без группы/]);
});
