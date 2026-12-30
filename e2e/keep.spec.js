// What the browser remembers of the sidebar: folded sections and whether it is shown, for each view apart.
import { difference } from "./motion.js";
import { expect, test } from "./stand.js";

const open = async (stand, options) => {
  const t = await stand({ ui: "groups", ...options }), { page } = t;
  // What has moved since the page was loaded: a remembered view is there at once.
  await page.addInitScript(() => {
    window.moved = [];
    document.addEventListener("transitionrun", e => { if(["margin-left", "transform"].includes(e.propertyName) && e.target.matches?.(".layout-panel")) moved.push("the sidebar"); }, true);
    const { animate } = Element.prototype;
    Element.prototype.animate = function(frames){ if("gridTemplateRows" in (Array.isArray(frames) ? frames[0] || {} : frames || {})) moved.push("a section"); return animate.apply(this, arguments); };
  });
  return Object.assign(t, {
    folded: () => page.evaluate(() => all("#tabs section.collapsed").filter(section => !section.closest(".leaving")).map(section => section.querySelector(".folder-head span").textContent).sort()),
    async fold(name){ await t.press(page.locator("#tabs section:not(.leaving) > .folder-head > [aria-expanded]").filter({ hasText: name }).first()); await t.idle(); },
    async find(text){ await t.$("[data-module=search] input").fill(text); await t.idle(); },
    async toggle(){ await t.press(t.$("[data-module=toggle]")); await t.idle(); },
    async size(width, height = 800){ await page.setViewportSize({ width, height }); await t.idle(); },
    // sides tells whether the sidebar is in sight and whether it covers the chat.
    sides: () => page.evaluate(() => {
      const panel = document.querySelector(".layout-panel");
      return { panel: box(panel).right > 0 && getComputedStyle(panel).visibility === "visible", covers: !!document.getElementById("log").closest("[inert]") };
    }),
    async same(){ // a reload changes nothing on the screen and moves nothing
      await t.$("#input").focus(); await t.rest(); await t.idle();
      const before = await t.picture();
      await t.reload(); await t.rest(); await t.idle();
      expect(difference(before, await t.picture()).where).toBe("");
      expect(await page.evaluate(() => moved)).toEqual([]);
    },
  });
};

test("folded sections stay folded after a reload, those folded in a search do not", async ({ stand }) => {
  const t = await open(stand);
  expect(await t.folded()).toEqual([]);
  await t.fold("Home"); await t.fold("Без группы"); await t.same();
  expect(await t.folded()).toEqual(["Home", "Без группы"]);
  await t.find("work");
  expect(await t.folded(), "the search unfolds what it finds").toEqual([]);
  await t.fold("Work");
  expect(await t.folded()).toEqual(["Work"]);
  await t.find("");
  expect(await t.folded()).toEqual(["Home", "Без группы"]);
  await t.find("home"); await t.fold("Home"); await t.reload();
  expect(await t.folded()).toEqual(["Home", "Без группы"]);
  await t.fold("Home"); await t.reload();
  expect(await t.folded()).toEqual(["Без группы"]);
  await t.setView("Каталоги");
  expect(await t.folded(), "another view has sections of its own").toEqual([]);
  await t.setView("Группы + Каталоги"); await t.fold("studio");
  expect(await t.folded(), "the directory of one group").toEqual(["/work/studio"]);
  await t.reload();
  expect(await t.folded()).toEqual(["/work/studio"]);
  await t.setView("Группы");
  expect(await t.folded()).toEqual(["Без группы"]);
});

test("a hidden sidebar stays hidden after a reload and in a window of another size", async ({ stand }) => {
  const t = await open(stand), hidden = { panel: false, covers: false }, shown = { panel: true, covers: false }, drawn = { panel: true, covers: true };
  await t.toggle();
  expect(await t.sides()).toEqual(hidden);
  await t.same();
  expect(await t.sides()).toEqual(hidden);
  await t.size(420);
  expect(await t.sides(), "a narrow window").toEqual(hidden);
  await t.toggle();
  expect(await t.sides()).toEqual(drawn);
  await t.size(1280);
  expect(await t.sides(), "a wide one again").toEqual(hidden);
  await t.toggle();
  expect(await t.sides()).toEqual(shown);
  await t.size(420);
  expect(await t.sides(), "the list of a narrow window is open as it was left").toEqual(drawn);
  await t.page.keyboard.press("Escape"); await t.idle();
  expect(await t.sides()).toEqual(hidden);
  await t.size(1280); await t.reload();
  expect(await t.sides()).toEqual(shown);
});

test("the section of the open session stays folded, and shows its row when it is unfolded", async ({ stand }) => {
  const t = await open(stand);
  await t.fold("Site"); await t.reload();
  expect(await t.folded()).toEqual(["Site"]);
  await t.fold("Site");
  const row = await t.page.evaluate(() => { const row = box("#tabs .tab.active"), list = box("#tabswrap"); return { height: row.height, above: row.top - list.top, below: list.bottom - row.bottom }; });
  expect(row.height).toBeGreaterThan(20);
  expect(row.above).toBeGreaterThanOrEqual(0);
  expect(row.below).toBeGreaterThanOrEqual(0);
  // Without a storage everything works, only not for long.
  await t.page.evaluate(() => { Storage.prototype.setItem = () => { throw new DOMException("full", "QuotaExceededError"); }; });
  await t.fold("Site"); await t.toggle();
  expect(await t.folded()).toEqual(["Site"]);
  expect((await t.sides()).panel).toBe(false);
  await expect(t.page.locator(".notify")).toHaveCount(0);
});

test("the list of a phone is closed after a reload, its folded sections are folded", async ({ stand }) => {
  const t = await open(stand, { mobile: true });
  await t.toggle(); await t.fold("Home");
  expect(await t.sides()).toEqual({ panel: true, covers: true });
  await t.reload();
  expect(await t.sides()).toEqual({ panel: false, covers: false });
  expect(await t.page.evaluate(() => moved)).toEqual([]);
  await t.toggle();
  expect(await t.folded()).toEqual(["Home"]);
  await t.size(852, 393);
  expect(await t.sides(), "beside the chat of a turned phone").toEqual({ panel: true, covers: false });
});
