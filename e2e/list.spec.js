// How the list of sessions looks: frames, columns, counters.
import { PNG } from "pngjs";
import { expect, LONG, test } from "./stand.js";

const LISTS = [["groups"], ["folders"], ["groups-folders"], ["groups", true], ["folders", true]];
const on = mobile => mobile ? " on a phone" : "";

for(const ui of ["groups", "groups-folders"]) test(`the window of one group shows its sessions: ${ui}`, async ({ stand }) => {
  const t = await stand({ ui }); // Build is both in Work and in Site
  const look = () => t.page.evaluate(() => {
    const texts = selector => all(selector).filter(el => !el.closest(".leaving")).map(el => el.textContent);
    return { heads: texts("#tabs > section > .folder-head .sought"), sessions: texts("#tabs .tab .tname").sort() };
  });
  const go = async group => { await t.page.evaluate(hash => { location.hash = hash; }, encodeURIComponent(group)); await t.idle(); await t.wait(600); };
  const everything = await look();
  await go("Work");
  expect(await look()).toEqual({ heads: ["Work"], sessions: ["Build", "Contract", LONG] });
  await go("");
  expect(await look()).toEqual(everything);
});

test("Escape closes the menu of groups and gives the focus back to its button", async ({ stand }) => {
  const t = await stand(), button = t.$(".scopebtn"), menu = t.$(".scopemenu");
  await button.focus(); await t.page.keyboard.press("Enter");
  await expect(menu).toBeVisible();
  await expect(button).toHaveAttribute("aria-expanded", "true");
  await menu.locator("a").first().focus(); await t.page.keyboard.press("Escape");
  await expect(menu).toBeHidden();
  await expect(button).toHaveAttribute("aria-expanded", "false");
  await expect(button).toBeFocused();
});

// Sessions with counters of every width, some of them pinned.
const filled = async (stand, ui, mobile) => {
  const t = await stand({ ui, mobile, scale: mobile ? 3 : 1 });
  await t.openList();
  for(const [name, unread] of [[LONG, 4], ["Texts", 42], ["Contract", 100], ["Repair", 1000]]) await t.patch(name, { unread });
  if(ui !== "classic") for(const name of [LONG, "Texts", "Contract", "Trip"]) await t.row(name).locator(".pin").evaluate(pin => pin.click());
  if(!mobile) await t.page.mouse.move(890, 400);
  await t.idle(); await t.wait(400);
  return t;
};

for(const [ui, mobile] of LISTS) test(`a session in the list has the frame of a tab: ${ui}${on(mobile)}`, async ({ stand }) => {
  const frames = async ui => (await filled(stand, ui, mobile)).page.evaluate(() => Object.fromEntries(all("#tabs .tab:not(.leaving)").map(row => {
    const frame = row.querySelector(".frame"), name = row.querySelector(".tname"), badge = row.querySelector(".badge:not(.hidden)");
    return [name.textContent, {
      width: name.scrollWidth > name.clientWidth ? "cut" : near(box(frame).width), height: near(box(frame).height), radius: getComputedStyle(frame).borderRadius,
      count: badge?.textContent, gap: badge && near(box(badge).left - box(name).right), end: near(box(frame).right - box(badge || name).right),
    }];
  })));
  const tabs = await frames("classic"), rows = await frames(ui);
  for(const [name, row] of Object.entries(rows)){
    const cut = [row.width, tabs[name].width].includes("cut") && { width: "cut" };
    expect.soft({ ...row, ...cut }, name).toEqual({ ...tabs[name], ...cut });
  }
});

for(const [ui, mobile] of LISTS) test(`names, pins and buttons stand in columns: ${ui}${on(mobile)}`, async ({ stand }) => {
  const t = await filled(stand, ui, mobile);
  const columns = await t.page.evaluate(() => {
    const found = { pin: new Set(), plus: new Set(), name: new Set(), gap: new Set(), glyph: new Set(), long: new Set(), covered: [], filled: [] };
    for(const section of all("#tabs section")){
      const { left, right } = box(section), head = section.querySelector(":scope > .folder-head"), title = head.querySelector("span");
      const glyph = box(head.querySelector("button").firstElementChild), plus = head.querySelector(".plus");
      const pinAt = item => found.pin.add(near(right - middle(item.querySelector(".pin"))));
      pinAt(head);
      if(plus) found.plus.add(near(right - middle(plus)));
      found.glyph.add(near(glyph.width) + (glyph.height > 8 ? " and too high" : ""));
      found.gap.add(near(box(title).left - glyph.right));
      for(const row of section.querySelectorAll(":scope > .folder-rows > .tab")){
        const name = row.querySelector(".tname"), frame = box(row.querySelector(".frame"));
        pinAt(row);
        found.name.add(near(box(name).left - box(title).left));
        found.gap.add(near(box(name).left - box(row.querySelector(".dot")).right));
        if(frame.right > box(row.querySelector(".pin")).left || frame.left < box(row).left) found.covered.push(name.textContent);
        if(name.scrollWidth > name.clientWidth && row.querySelector(".tpath.hidden")) found.long.add(near(frame.left - left) + "/" + near(right - frame.right));
      }
    }
    for(const pin of all("#tabs .pin")){
      const pinned = (pin.closest(".tab") || pin.closest("section")).classList.contains("pinned");
      if(getComputedStyle(pin.firstElementChild).fillOpacity !== (pinned ? "1" : "0")) found.filled.push(pin.getAttribute("aria-label"));
    }
    return Object.fromEntries(Object.entries(found).map(([key, values]) => [key, [...values]]));
  });
  // From the right edge of a section to the middle of a pin and of ＋, from the name of a section to those of its sessions, before a name.
  expect(columns).toEqual({ pin: [10], plus: [32], name: [0], gap: [6], glyph: ["8"], long: ["19/19"], covered: [], filled: [] });
});

for(const [ui, mobile] of [["groups"], ["folders"], ["groups", true]]) test(`the search and k stand level with the title: ${ui}${on(mobile)}`, async ({ stand }) => {
  const t = await stand({ ui, mobile });
  await t.openList();
  const [search, title, k, toggle] = await t.page.evaluate(() =>
    ["[data-module=search] input", ".layout-row > .layout-row", ".layout-panel .logo-btn", "[data-module=toggle]"].map(el => [box(el).top, box(el).bottom]));
  expect([search, k]).toEqual([title, toggle]);
});

for(const mobile of [false, true]) test(`a folded group tells its unread right after the name${on(mobile)}`, async ({ stand }) => {
  const long = "A very long name of a group for the check";
  const t = await stand({ ui: "groups", mobile, scale: mobile ? 3 : 1 });
  await t.openList();
  for(const [name, group, unread] of [["Texts", "Site", 15], ["Contract", long, 3], ["Repair", "Home", 0], ["Trip", "Home", 0]]) await t.patch(name, { groups: [group], unread });
  await t.idle();
  const head = group => t.group(group).locator(":scope > .folder-head");
  const look = () => Promise.all(["Site", long, "Home"].map(group => head(group).evaluate(head => {
    const button = head.querySelector("button"), name = head.querySelector("span"), count = head.querySelector(".scopecount");
    const shown = getComputedStyle(count).visibility === "visible", end = box(shown ? count : name).right, inner = box(button).right - 13;
    return { count: shown ? count.textContent : "", gap: shown ? near(box(count).left - box(name).right) : null, cut: name.scrollWidth > name.clientWidth,
      fits: Math.abs(end - inner) <= .6 && box(button).right <= box(button.nextElementSibling).left - 3.5 };
  })));
  const plain = { count: "", gap: null, cut: false, fits: true };
  expect(await look()).toEqual([plain, { ...plain, cut: true }, plain]); // open sections need no number
  for(const group of ["Site", long, "Home"]) await t.press(head(group).locator("button").first());
  await t.idle(); await t.wait(350);
  expect(await look()).toEqual([{ ...plain, count: "15", gap: 6 }, { count: "3", gap: 6, cut: true, fits: true }, plain]);
});

for(const ui of ["groups", "folders", "groups-folders"]) test(`a header is lit up to the end of its name and pressed up to its buttons: ${ui}`, async ({ stand }) => {
  const t = await stand({ ui }), { mouse } = t.page, NONE = "rgba(0, 0, 0, 0)";
  await t.$(".tab:not(.active):not(.leaving)").hover(); await t.wait(350);
  const fill = await t.$(".tab:not(.active):hover > .frame").evaluate(frame => getComputedStyle(frame).backgroundColor);
  for(const i of [0, 1]){
    const head = t.page.locator("#tabs section:not(.leaving) > .folder-head").nth(i), section = head.locator("xpath=.."), pin = head.locator("> .pin"), plus = head.locator("> .plus");
    const look = () => head.evaluate(head => {
      const button = head.firstElementChild, css = getComputedStyle(button);
      return { color: css.backgroundColor, end: near(box(button).right - box(button.querySelector("span")).right), radius: css.borderRadius };
    });
    const pressBeforeButtons = async () => { // half way between the lit part and the first button
      const label = await head.locator("> button").first().boundingBox(), next = await (await plus.count() ? plus : pin).boundingBox();
      const at = [(label.x + label.width + next.x) / 2, label.y + label.height / 2];
      return { over: async () => { await mouse.move(...at); await t.wait(350); }, click: async () => { await mouse.click(...at); await t.idle(); await t.wait(300); } };
    };
    await mouse.move(890, 400); await t.wait(350);
    expect.soft((await look()).color).toBe(NONE);
    await (await pressBeforeButtons()).over();
    expect.soft(await look()).toEqual({ color: fill, end: 13, radius: "8px" });
    await pin.hover(); await t.wait(350);
    expect.soft((await look()).color, "the pin is a button of its own").toBe(NONE);
    await (await pressBeforeButtons()).click();
    await expect.soft(section).toHaveClass(/collapsed/);
    await (await pressBeforeButtons()).click();
    await expect.soft(section).not.toHaveClass(/collapsed/);
    await pin.click(); await t.idle();
    await expect.soft(section).toHaveClass("pinned");
    await t.wait(400);
  }
});

// The same line as below the list, as far from the search as that one from the buttons. At rest there is none.
const THEMES = [["groups", "light", true], ["folders", "dark", true], ["groups", "dark"], ["groups-folders", "light"]];
for(const [ui, theme, mobile] of THEMES) test(`a scrolled list is cut by a line: ${ui}, ${theme}${on(mobile)}`, async ({ stand }) => {
  const list = ["Site", "Work", "Home"].flatMap(group => [1, 2, 3, 4, 5, 6].map(i => [group + " " + i, [group], group.toLowerCase()]));
  const t = await stand({ ui, theme, mobile, list, width: mobile ? 393 : 1000 });
  await t.openList(); await t.wait(100);
  const scroll = async top => { await t.page.evaluate(top => { document.getElementById("tabswrap").scrollTop = top; }, top); await t.wait(450); };
  const look = async () => {
    const at = await t.page.evaluate(() => {
      const row = box(".layout-panel .layout-row"), foot = box("[data-module=filters]"), wrap = document.getElementById("tabswrap");
      const paint = name => { const el = document.createElement("i"); el.style.color = `var(${name})`; document.body.append(el); const { color } = getComputedStyle(el); el.remove(); return color.match(/\d+/g).map(Number); };
      return { x: row.left, width: Math.floor(row.width), top: Math.round(row.bottom), foot: Math.floor(foot.top), panel: paint("--panel"), line: paint("--border"),
        below: Math.round(box("[data-filter]").top - foot.top) - 1, above: Math.round(row.bottom + 6 - box("[data-module=search] input").bottom), room: wrap.scrollHeight - wrap.clientHeight };
    });
    const rows = async (y, height) => {
      const { data, width } = PNG.sync.read(await t.page.screenshot({ animations: "allow", clip: { x: at.x, y, width: at.width, height } }));
      const solid = (row, color) => Array.from({ length: width }, (_, i) => 4 * (row * width + i)).every(i => color.every((value, k) => Math.abs(value - data[i + k]) < 3));
      return Array.from({ length: height }, (_, row) => ["panel", "line"].find(name => solid(row, at[name])) || "list");
    };
    return { ...at, top: await rows(at.top, 8), foot: await rows(at.foot, 2) };
  };
  const rest = await look();
  expect(rest.room).toBeGreaterThan(100);
  expect(rest.top).toEqual(Array(8).fill("panel"));
  await scroll(60);
  const cut = await look();
  expect(cut.top).toEqual([...Array(6).fill("panel"), "line", "list"]);
  expect(cut.foot).toContain("line");
  expect(cut.above).toBe(cut.below);
  await scroll(0);
  expect((await look()).top).toEqual(rest.top);
  await scroll(60); await t.$("[data-module=search] input").fill("Home 3"); await t.idle(); await t.wait(500);
  expect((await look()).top[6], "a search has left nothing to scroll").toBe("panel");
});

// Another view puts the list back to its beginning without an event, and its height may stay the same.
for(const label of ["Каталоги", "Группы + Каталоги"]) test(`the line above the list goes with the view: ${label}`, async ({ stand }) => {
  const t = await stand({ ui: "groups", width: 1000 }), list = t.$("#tabswrap");
  await t.page.addStyleTag({ content: "#tabs { height: 2000px }" });
  await list.evaluate(list => { list.scrollTop = 300; });
  await expect(list).toHaveClass(/overflow-top/);
  await t.setView(label);
  await expect(list).not.toHaveClass(/overflow-top/);
  expect(await list.evaluate(list => list.scrollTop)).toBe(0);
});
