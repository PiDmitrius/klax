// The narrow pin of a session: a finger hits it from the empty margin of the frame as well, a mouse only itself.
import { expect, LONG, test } from "./stand.js";

for(const mobile of [true, false]) test(`the pin is taken ${mobile ? "by a finger from 8 px to the left of it" : "by the mouse only on itself"}`, async ({ stand }) => {
  const t = await stand({ ui: "groups", mobile }), open = () => t.page.evaluate(() => document.getElementById("app").classList.contains("panel-open"));
  const list = async () => { if(mobile && !await open()) await t.openList(); await t.idle(); };
  await list();
  await t.press(t.row(LONG)); await t.wait(600);
  await list();
  const pin = async () => {
    await t.page.waitForFunction(() => { const pin = document.querySelector(".tab.active .pin"); return getComputedStyle(pin).visibility === "visible" && !pin.getAnimations().length; });
    return t.page.evaluate(() => {
      const row = document.querySelector(".tab.active"), pin = box(row.querySelector(".pin")), glyph = box(row.querySelector(".pin svg"));
      return { x: pin.left, y: pin.top + pin.height / 2, pinned: row.classList.contains("pinned"), size: [pin.width, glyph.left - pin.left, pin.right - glyph.right] };
    });
  };
  expect((await pin()).size).toEqual([18, 3, 4]); // the picture is further from the edge of the list than from the frame
  for(const [dx, hit] of [[9, true], [-5, mobile], [-12, false]]){
    const { x, y, pinned } = await pin();
    if(mobile) await t.page.touchscreen.tap(x + dx, y); else await t.page.mouse.click(x + dx, y);
    await t.wait(600); await list();
    expect((await pin()).pinned !== pinned, `${dx} px from its left edge`).toBe(hit);
  }
});

test("beside a found directory the finger takes the session, not the pin", async ({ stand }) => {
  const t = await stand({ ui: "groups", mobile: true });
  await t.openList();
  await t.row(LONG).tap(); await t.wait(600);
  await t.openList();
  await t.$("[data-module=search] input").fill("library"); await t.idle(); await t.wait(500);
  // Chromium pulls a tap to a small button by itself, so the test asks what is under the point.
  const under = await t.row(LONG).locator(".pin").evaluate(pin => {
    const { left, top, height } = box(pin);
    return [-4, 1].map(dx => document.elementFromPoint(left + dx, top + height / 2).closest(".pin, .tpath")?.className);
  });
  expect(under).toEqual(["tpath", "pin"]);
});

test("the focus ring lies inside the pin", async ({ stand }) => {
  const t = await stand({ ui: "groups" });
  await t.$(".tab.active .tname").focus(); await t.page.keyboard.press("Tab");
  expect(await t.page.evaluate(() => {
    const el = document.activeElement, css = getComputedStyle(el);
    return [el.className, css.outlineStyle, parseFloat(css.outlineOffset) + parseFloat(css.outlineWidth) <= 0];
  })).toEqual(["pin", "solid", true]);
});
