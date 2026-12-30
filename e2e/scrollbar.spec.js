// Scroll bars lie in the margin of what they scroll: nothing gets narrower when one comes or goes.
import { expect, test } from "./stand.js";

test.use({ launchOptions: { ignoreDefaultArgs: ["--hide-scrollbars"] } });

for(const [ui, mobile] of [["groups-folders"], ["folders"], ["groups", true]]) test(`the list keeps its margins: ${ui}${mobile ? " on a phone" : ""}`, async ({ stand, browserName }) => {
  const t = await stand({ ui, mobile }), size = t.page.viewportSize();
  await t.openList();
  const height = async height => { await t.page.setViewportSize({ ...size, height }); await t.wait(120); };
  const look = () => t.page.evaluate(() => {
    const list = document.getElementById("tabswrap"), panel = box(".layout-panel"), section = box("#tabs > section");
    return [list.scrollHeight > list.clientHeight, near(section.left - panel.left, .1), near(panel.right - 1 - section.right, .1), list.scrollWidth - list.clientWidth];
  });
  for(const bar of mobile ? [10] : [10, 8, 11, 14]){
    if(bar !== 10) await t.page.addStyleTag({ content:
      `#tabswrap{scrollbar-width:auto!important;scrollbar-color:auto!important} #tabswrap::-webkit-scrollbar{width:${bar}px!important}` });
    // WebKit of the container keeps no room for a bar wider than the margin.
    const free = bar === 14 && browserName === "chromium" ? 13 : 10, full = bar === 14 ? 13 : 10;
    await height(2400);
    expect.soft(await look(), `${bar} px, all in sight`).toEqual([false, 10, free, 0]);
    await height(420);
    expect.soft(await look(), `${bar} px, scrolled`).toEqual([true, 10, full, 0]);
    if(mobile) continue;
    await t.$(".layout-panel .logo-btn").click(); await t.wait(350); // a dialog stops the scrolling behind it
    expect.soft(await look(), `${bar} px, under a dialog`).toEqual([true, 10, free, 0]);
    await t.page.keyboard.press("Escape"); await t.wait(450);
  }
});

test("a lifted section is not cut by the bar", async ({ stand }) => {
  const t = await stand(), { mouse } = t.page;
  for(const pin of await t.page.locator("#tabs > section > .folder-head > .pin").all()) await pin.evaluate(pin => pin.click());
  await t.idle(); await t.page.setViewportSize({ width: 1280, height: 420 }); await t.wait(120);
  const { x, y } = await t.$("#tabs > section.pinned > .folder-head").boundingBox();
  await mouse.move(x + 150, y + 18); await mouse.down(); await mouse.move(x + 150, y + 26, { steps: 4 });
  await t.page.waitForFunction(() => { const el = document.querySelector("#tabs > .lifted"); return el && Math.abs(box(el).width / el.offsetWidth - 1.02) < .0005; });
  const inside = await t.page.evaluate(() => {
    const list = document.getElementById("tabswrap"), lifted = box("#tabs > .lifted"), { left } = box(list);
    return lifted.left >= left && lifted.right <= left + list.clientWidth + .1;
  });
  await mouse.up();
  expect(inside).toBe(true);
});

test("the dialogs keep their margins", async ({ stand }) => {
  const t = await stand({ ui: "groups" });
  const margins = selector => t.page.evaluate(selector => {
    const el = document.querySelector(selector), body = el.closest(".modal-body");
    return [body.scrollHeight > body.clientHeight, near(box(el).left - box(body).left, .1), near(box(body).right - box(el).right, .1), body.scrollWidth - body.clientWidth];
  }, selector);
  const free = [false, 20, 20, 0], scrolled = [true, 20, 20, 0];
  await t.$(".layout-panel .logo-btn").click(); await t.wait(500);
  expect(await margins(".sysview")).toEqual(free);
  await t.page.evaluate(() => { const el = document.createElement("div"); el.style.height = "400px"; document.getElementById("sysbody").append(el); }); await t.wait(200);
  expect(await margins(".sysview")).toEqual(scrolled);
  await t.page.keyboard.press("Escape"); await t.wait(500);
  await t.$("[data-module=title]").click(); await t.$("#sbody .scwd").waitFor(); await t.idle(); await t.wait(100);
  expect(await margins("#sbody > *")).toEqual(free);
  await t.page.setViewportSize({ width: 1280, height: 600 }); await t.wait(200);
  expect(await margins("#sbody > *")).toEqual(scrolled);
  await t.$(".end-session").click(); await t.wait(500);
  expect(await margins("#sbody > *")).toEqual(scrolled);
  expect(await margins("#modalmsg")).toEqual(free);
});
