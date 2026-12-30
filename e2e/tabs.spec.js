// Moving the tabs of the classic layout.
import { expect, test } from "./stand.js";

const strip = async stand => {
  const t = await stand({ ui: "classic" }), { mouse } = t.page;
  const tab = name => t.page.locator(".tab:not([inert])").filter({ hasText: name }).first();
  const frame = name => tab(name).locator(".frame").boundingBox();
  const left = name => t.page.evaluate(name => box(all(".tab:not([inert])").find(tab => tab.textContent.includes(name))).left, name);
  const names = async count => (await t.page.locator("#tabs > .tab:not([inert]) .tname").allInnerTexts()).slice(0, count);
  // order puts these sessions first, as another window could.
  const order = (...first) => {
    const ids = first.map(name => t.byName(name).klax_id);
    return t.send([{ tabs: [...ids, ...t.order().tabs.filter(id => !ids.includes(id))] }]);
  };
  // grab takes a tab and carries it by dx. The returned function tells how far it is from its place under the pointer.
  const grab = async (name, dx) => {
    const { x, y, height } = await frame(name), at = y + height / 2;
    await mouse.move(x + 20, at); await mouse.down(); await mouse.move(x + 28, at);
    const under = x + 28 - await left(name);
    await mouse.move(x + 20 + dx, at, { steps: 5 });
    return async () => Math.abs(x + 20 + dx - await left(name) - under);
  };
  const drop = async () => { await mouse.up(); await t.wait(700); await t.idle(); };
  const dragging = () => t.page.evaluate(() => document.body.classList.contains("dragging-tab"));
  const orders = () => t.sent("/api/reorder").map(({ tabs }) => tabs.map(id => t.sessions.find(s => s.klax_id === id).name));
  const open = name => expect(t.page.locator(".tab.active .tname")).toHaveText(name);
  const go = async group => { await t.page.evaluate(group => { location.hash = group; }, group); await t.idle(); await t.wait(300); };
  return { t, mouse, tab, frame, names, order, grab, drop, dragging, orders, open, go };
};

test("a tab put back sends nothing, and the order of another window stays", async ({ stand }) => {
  const { names, order, grab, drop, orders } = await strip(stand);
  await grab("Layout", 14); await order("Layout", "Build", "Texts"); await drop();
  expect(await names(3)).toEqual(["Layout", "Build", "Texts"]);
  expect(orders()).toEqual([]);
});

test("a moved tab takes its place in the order of another window", async ({ stand }) => {
  const { names, order, grab, drop, orders } = await strip(stand);
  await grab("Layout", 100); await order("Layout", "Texts", "Build"); await drop();
  expect(await names(3)).toEqual(["Texts", "Layout", "Build"]);
  expect(orders()).toHaveLength(1);
});

// These browsers do not select under a held finger as iOS does, so the test asks for the style.
test("a finger held on what can be moved selects no text", async ({ stand }) => {
  const styles = (t, selector) => t.page.evaluate(selector => [...new Set(all(selector).map(el => getComputedStyle(el).webkitUserSelect))], selector);
  const { t } = await strip(stand);
  expect(await styles(t, ".tab, .tab *")).toEqual(["none"]);
  await t.setView("Группы"); await t.group("Site").locator(".pin").first().evaluate(pin => pin.click()); await t.row("Texts").locator(".pin").evaluate(pin => pin.click()); await t.idle();
  expect(await styles(t, "#tabs > .pinned > .folder-head *, .tab.pinned, .tab.pinned *")).toEqual(["none"]);
});

// Safari may lose the click of a tap when the leaving keyboard moves the strip.
test("a tap opens a session without its click, a finger that has moved does not", async ({ stand }) => {
  const t = await stand({ ui: "classic", mobile: true }), touch = await t.finger(), open = t.$(".tab.active .tname");
  await t.page.evaluate(() => addEventListener("click", e => e.stopImmediatePropagation(), true));
  const { x, y, width, height } = await t.row("Texts").boundingBox(), at = { x: x + width / 2, y: y + height / 2 };
  await touch("touchStart", at); await touch("touchMove", { x: at.x, y: at.y + 14 }); await touch("touchEnd"); await t.wait(300);
  await expect(open).toHaveText("Layout");
  await touch("touchStart", at); await touch("touchEnd");
  await expect(open).toHaveText("Texts");
});

test("a press released beside the strip is over", async ({ stand }) => {
  const { t, mouse, tab, frame, dragging } = await strip(stand), { x, y } = await frame("Layout");
  await mouse.move(x + 20, y + 1); await mouse.down(); await mouse.move(x + 20, y - 3); await mouse.up();
  await mouse.move(x + 40, y + 12, { steps: 4 }); await mouse.move(x + 60, 300, { steps: 4 });
  await t.patch("Texts", { unread: 5 });
  await expect(tab("Texts").locator(".badge:not(.hidden)")).toHaveText("5");
  expect(await dragging()).toBe(false);
});

test("a press that begins beside the strip moves nothing", async ({ stand }) => {
  const { t, mouse, frame, names, drop, dragging, orders } = await strip(stand), { x, y } = await frame("Texts"), before = await names();
  await mouse.move(x + 20, y + 2); await mouse.down(); await mouse.move(x + 20, y - 2); await mouse.up();
  await mouse.move(x + 38, y - 2); await mouse.down(); await mouse.move(x + 38, y + 12, { steps: 3 }); await mouse.move(x + 290, y + 12, { steps: 8 });
  await t.wait(300);
  expect(await dragging()).toBe(false);
  await drop();
  expect(await names()).toEqual(before);
  expect(orders()).toEqual([]);
});

test("the keyboard and a click work right after a drag", async ({ stand }) => {
  const { t, mouse, tab, frame, grab, drop, open } = await strip(stand);
  await grab("Layout", 14); await drop();
  await tab("Build").locator(".tname").focus(); await t.page.keyboard.press("Enter"); await t.idle();
  await open("Build");
  const { x, y, height } = await frame("Texts");
  await grab("Layout", 14); await mouse.up();
  await mouse.click(x + 20, y + height / 2); await t.idle();
  await open("Texts");
});

test("a tab taken while it slides stays under the pointer", async ({ stand }) => {
  const { t, order, grab, drop } = await strip(stand);
  await order("Build", "Contract", "Layout", "Texts");
  await t.page.waitForFunction(() => {
    const slides = document.getAnimations().filter(a => a.id === "slide");
    for(const a of slides){ a.pause(); a.currentTime = 60; }
    return slides.length;
  });
  const away = await grab("Layout", 24); await t.wait(500);
  expect(await away()).toBeLessThan(2);
  await drop();
});

test("a second drag follows the first at once", async ({ stand }) => {
  const { t, mouse, names, order, grab, drop, dragging, orders, open } = await strip(stand);
  await grab("Layout", 150); await mouse.up(); await t.wait(30);
  const away = await grab("Contract", 14); await t.wait(450);
  await order("Texts", "Build", "Layout", "Repair"); await t.wait(300);
  expect(await away()).toBeLessThan(2);
  expect(await dragging()).toBe(true);
  expect(orders()).toHaveLength(1);
  await drop();
  expect(await names(4)).toEqual(["Texts", "Build", "Layout", "Repair"]);
  expect(await dragging()).toBe(false);
  await open("Layout");
});

test("the same tab can be taken again before it has landed", async ({ stand }) => {
  const { t, mouse, grab, drop } = await strip(stand);
  for(const pause of [0, 60, 150]){
    await grab("Layout", 60); await mouse.up(); await t.wait(pause);
    const away = await grab("Layout", 30);
    expect(await away(), `after ${pause} ms`).toBeLessThan(2);
    await t.wait(300);
    expect(await away(), `after ${pause} ms and later`).toBeLessThan(2);
    await drop();
  }
});

for(const [dx, wanted] of [[14, ["Layout", "Texts", "Build"]], [170, ["Texts", "Build", "Layout"]]]) test(`a session that joins the window during a drag takes its place, ${dx} px`, async ({ stand }) => {
  const { t, names, grab, drop, go } = await strip(stand);
  await t.patch("Texts", { groups: [] }); await go("Site");
  expect(await names()).toEqual(["Layout", "Build"]);
  await grab("Layout", dx); await t.patch("Texts", { groups: ["Site"] }); await t.wait(150); await drop();
  expect(await names()).toEqual(wanted);
});

for(const when of ["before", "during"]) test(`a session that leaves the window ${when} a drag has no part in it`, async ({ stand }) => {
  const { t, names, grab, drop, orders, go } = await strip(stand), leave = () => t.patch("Texts", { groups: [] });
  await go("Site");
  if(when === "before"){ await leave(); await t.wait(60); }
  await grab("Layout", 260);
  if(when === "during") await leave();
  await t.wait(400); await drop();
  expect(orders().at(-1)).toEqual(["Build", "Layout"]);
  expect(await names()).toEqual(["Build", "Layout"]);
  await go("");
  const everything = await names();
  expect([everything.length, new Set(everything).size]).toEqual([9, 9]);
});

test("a drag of a session that has left the window ends with nothing", async ({ stand }) => {
  const { t, names, order, grab, drop, orders, go } = await strip(stand);
  await go("Site");
  await grab("Layout", 100); await t.patch("Layout", { groups: [] }); await order("Layout", "Build", "Texts"); await drop();
  expect(await names()).toEqual(["Build", "Texts"]);
  expect(orders()).toEqual([]);
});

test("a tab moved to the front of a group sends the order of the group", async ({ stand }) => {
  const { t, grab, drop, orders, go } = await strip(stand);
  await t.patch("Layout", { groups: [] }); await go("Site");
  await grab("Build", -190); await drop();
  expect(orders().at(-1)).toEqual(["Build", "Texts"]);
});
