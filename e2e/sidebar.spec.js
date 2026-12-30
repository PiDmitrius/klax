// What the sidebar lists: groups, folders and sessions, their counters, the filters and the search.
import { activity, expect, LONG, test } from "./stand.js";

const sections = t => t.page.locator("#tabs > section:not(.leaving)");
const names = root => root.locator(".tab:not(.leaving) .tname").allInnerTexts();
// tree is the list as it is seen: the sessions of every section, by the names in its header.
const tree = t => t.page.evaluate(() => {
  const read = list => Object.fromEntries([...list.children].filter(el => el.matches("section:not(.leaving)")).map(section => {
    const rows = section.querySelector(".folder-rows"), nested = rows.querySelector(":scope > section");
    return [section.querySelector(".folder-head span").textContent, nested ? read(rows) : [...rows.querySelectorAll(".tab:not(.leaving) .tname")].map(name => name.textContent)];
  }));
  return read(document.getElementById("tabs"));
});

test("every view lists the sessions its own way, the latest first", async ({ stand }) => {
  const t = await stand({ ui: "groups" });
  expect(await tree(t)).toEqual({ Site: ["Layout", "Texts", "Build"], Work: ["Build", LONG, "Contract"], Home: ["Repair", "Trip"], "Без группы": ["Notes", "Drafts"] });
  await t.setView("Каталоги");
  expect(await tree(t)).toEqual({ "/work/studio": ["Layout", "Build", "Drafts"], "/work/library": ["Texts", LONG, "Trip"], "/work/papers": ["Contract", "Repair", "Notes"] });
  await t.setView("Группы + Каталоги");
  expect(await tree(t)).toEqual({
    Site: { "/work/studio": ["Layout", "Build"], "/work/library": ["Texts"] }, Work: { "/work/studio": ["Build"], "/work/library": [LONG], "/work/papers": ["Contract"] },
    Home: { "/work/papers": ["Repair"], "/work/library": ["Trip"] }, "Без группы": { "/work/papers": ["Notes"], "/work/studio": ["Drafts"] },
  });
  await t.patch("Trip", { last_activity: activity() }); await t.idle();
  expect(Object.keys(await tree(t))).toEqual(["Home", "Site", "Work", "Без группы"]);
  expect((await tree(t)).Home).toEqual({ "/work/library": ["Trip"], "/work/papers": ["Repair"] });
  await t.row("Build").click(); await t.idle();
  await expect(t.page.locator(".tab.active .tname"), "the open session is marked in both of its groups").toHaveText(["Build", "Build"]);
  await t.setView("Классика");
  expect(await names(t.$("#tabs")), "the order of the tabs is given by hand").toEqual(t.sessions.map(session => session.name));
});

for(const mobile of [false, true]) test(`the filters and the search leave what they ask for${mobile ? " on a phone" : ""}`, async ({ stand }) => {
  const t = await stand({ ui: "folders", mobile }), search = t.page.getByRole("searchbox"), list = () => names(t.$("#tabs"));
  await t.patch("Notes", { unread: 2 }); await t.openList();
  const all = await list(), find = async text => { await search.fill(text); await t.idle(); };
  const filters = { "В работе 1": ["Build"], "Новые 2": [LONG, "Notes"] };
  for(const [label, found] of Object.entries(filters)){
    const button = t.page.getByRole("button", { name: label, exact: true });
    await expect(button).toHaveAttribute("title", /./);
    await t.press(button); await t.idle();
    await expect(button).toHaveAttribute("aria-pressed", "true");
    expect(await list()).toEqual(found);
    await find("papers");
    expect(await list(), "and the search in what is left").toEqual(found.filter(name => name === "Notes"));
    await find(""); await t.press(button); await t.idle();
    expect(await list()).toEqual(all);
  }
  for(const [text, found] of [["build", ["Build"]], ["PAPERS", ["Contract", "Repair", "Notes"]], ["papers re", ["Repair"]], ["re papers", ["Repair"]], ["papers build", []]]){
    await find(text);
    expect(await list(), text).toEqual(found);
  }
  await t.press(t.$("[data-module=search] .cross")); await t.idle();
  expect(await list()).toEqual(all);
});

// The icon with its number stands in the middle of a button, and one line of the field is level with the buttons.
test("the buttons below the list are in line", async ({ stand }) => {
  const t = await stand({ ui: "groups" });
  const look = await t.page.evaluate(() => ({
    buttons: all("[data-filter]").map(button => {
      const icon = box(button.querySelector("svg")), label = button.querySelector("span"), frame = box(button);
      return { icon: [icon.width, icon.height], height: frame.height, across: near(icon.left + box(label).right - frame.left - frame.right), down: near(icon.top + icon.bottom - frame.top - frame.bottom) };
    }),
    apart: box("[data-module=filters]").top - box("#composer").top,
  }));
  expect(look.apart).toBe(0);
  for(const button of look.buttons){
    expect(button).toMatchObject({ icon: [16, 16], height: 44 });
    expect(Math.abs(button.across)).toBeLessThan(1);
    expect(Math.abs(button.down)).toBeLessThan(1);
  }
});

test("a folded folder tells its unread, and its folded group instead of it", async ({ stand }) => {
  const t = await stand({ ui: "groups-folders" }), work = t.group("Work"), folder = work.locator("section", { hasText: "library" });
  const outer = work.locator(":scope > .folder-head"), inner = folder.locator(".folder-head"), press = async head => { await head.locator("button").first().click(); await t.idle(); };
  const count = head => head.locator(".scopecount").evaluate(count => getComputedStyle(count).visibility === "visible" ? count.textContent : "");
  const counts = async () => [await count(outer), await count(inner)];
  expect(await counts()).toEqual(["", ""]);
  await press(inner);
  expect(await counts()).toEqual(["", "4"]);
  await press(outer);
  expect(await counts()).toEqual(["4", ""]);
  await t.patch(LONG, { unread: 5 }); await t.patch("Contract", { unread: 2 }); await t.idle();
  expect(await counts()).toEqual(["7", ""]);
  await expect(t.page).toHaveTitle(/^\(7\*+\) /);
  await press(outer);
  expect(await counts()).toEqual(["", "5"]);
});

test("a search unfolds what it finds, and the sections fold again after it", async ({ stand }) => {
  const t = await stand({ ui: "groups" }), search = t.page.getByRole("searchbox");
  const fold = async name => { await t.group(name).locator(".folder-head button").first().click(); await t.idle(); };
  const folded = () => t.page.locator("#tabs > section.collapsed:not(.leaving) > .folder-head span:first-of-type").allInnerTexts();
  await fold("Work"); await fold("Без группы");
  await search.fill("build"); await t.idle();
  expect([await names(t.$("#tabs")), await folded()]).toEqual([["Build", "Build"], []]);
  await fold("Site");
  await search.fill("buil"); await t.idle();
  expect(await folded(), "one folded in the search stays so to its end").toEqual(["Site"]);
  await search.fill(""); await t.idle();
  expect(await folded()).toEqual(["Work", "Без группы"]);
});

test("a new session outside of the groups, and in a group that is still empty", async ({ stand }) => {
  const t = await stand({ ui: "groups" });
  const settings = async button => {
    await t.page.getByRole("button", { name: button, exact: true }).click(); await t.$("#sbody .scwd").waitFor();
    const groups = (await t.page.locator("#sbody .sgroup").allInnerTexts()).map(name => name.trim());
    await t.page.keyboard.press("Escape"); await t.idle();
    return groups;
  };
  expect(await settings("Новая сессия без группы")).toEqual([]);
  await t.page.evaluate(() => { location.hash = "Garden"; }); await t.idle();
  await expect(sections(t).locator(".folder-head span").first()).toHaveText("Garden");
  expect(await settings("Новая сессия в группе «Garden»")).toEqual(["Garden"]);
});

test("without sessions there is a place for the first one, a reader has only the list", async ({ stand }) => {
  const t = await stand({ ui: "groups" }), empty = t.$("#scopeempty"), create = t.page.locator(".folder-head .plus");
  t.readOnly = true; await t.reload();
  await expect(sections(t)).toHaveCount(4);
  await expect(create).toHaveCount(0);
  t.sessions.length = 0;
  await t.page.reload(); await empty.waitFor();
  await expect(sections(t)).toHaveCount(0);
  t.readOnly = false;
  await t.page.reload(); await empty.waitFor(); await t.idle();
  await expect(empty).toHaveText("Нет сессий");
  await expect(create).toHaveCount(1);
});

test("the narrowest phone has room for two-digit counters", async ({ stand }) => {
  const list = [["Layout", ["Garden"], "studio"], ...Array.from({ length: 12 }, (_, i) => ["Trial " + (i + 1), ["Garden"], "studio"]), ["Notes", [], "papers"]];
  const t = await stand({ ui: "folders", mobile: true, width: 320, height: 568, list });
  for(const { name } of t.sessions.slice(1)) Object.assign(t.byName(name), { unread: name === "Notes" ? 12 : 1, busy: name !== "Notes" });
  await t.page.evaluate(() => { location.hash = "Garden/"; }); await t.reload(); await t.openList();
  await expect(t.page.locator(".scopebtn .scopecount, [data-filter] span")).toHaveText(["12", "12", "12"]);
  const room = await t.page.evaluate(() => {
    const panel = box(".layout-panel"), input = document.querySelector("[data-module=search] input"), css = getComputedStyle(input), text = document.createElement("canvas").getContext("2d");
    text.font = css.fontSize + " " + css.fontFamily;
    return {
      margins: [panel.right - box("#newtab").right, panel.right - box("#theme").right],
      hint: box(input).width - parseFloat(css.paddingLeft) - parseFloat(css.paddingRight) - 2 - text.measureText(input.placeholder).width,
      cut: all("[data-filter], .scopebtn").filter(button => button.scrollWidth > button.clientWidth).length,
    };
  });
  for(const margin of room.margins) expect(margin).toBeGreaterThanOrEqual(9);
  expect(room.hint).toBeGreaterThanOrEqual(0);
  expect(room.cut).toBe(0);
  await t.$(".scopebtn").tap(); await t.idle();
  const menu = await t.page.evaluate(() => { const menu = box(".scopemenu"); return { below: menu.top - box(".scopebtn").bottom, beside: box(".layout-panel").right - menu.right }; });
  expect(menu.below).toBeGreaterThan(0);
  expect(menu.beside).toBeGreaterThan(0);
});
