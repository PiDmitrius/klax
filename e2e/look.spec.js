// The page at rest looks as an earlier version of it: BEFORE=<its ui_static> e2e/run.sh look.spec.js
import { existsSync } from "node:fs";
import { difference, save } from "./motion.js";
import { expect, test, UI } from "./stand.js";

test.skip(!existsSync("/before/index.html"), "no earlier version is given");

// walk goes through the page and returns its pictures.
const walk = async t => {
  const { page, ui, mobile } = t, panel = ui !== "classic", pictures = {};
  const idle = async () => { await page.evaluate(() => release(true)); await t.idle(); };
  const step = async (name, act, back) => { await act?.(); await t.rest(); await idle(); pictures[name] = await t.picture(); if(back){ await back(); await idle(); } };
  const press = selector => () => t.press(t.$(selector)), escape = () => page.keyboard.press("Escape"), escapeTwice = async () => { await escape(); await idle(); await escape(); await idle(); };
  const list = async () => { if(mobile && panel && !await page.evaluate(() => document.getElementById("app").classList.contains("panel-open"))) await t.openList(); };
  await step("the chat");
  await step("the list", list);
  if(panel){
    const find = text => () => t.$("[data-module=search] input").fill(text), unread = press("[data-filter=unread]"), fold = press("#tabs > section > .folder-head > [aria-expanded]");
    await step("the search", find("re"), find(""));
    await step("the unread", unread, unread);
    await step("a folded section", fold, fold);
  }
  await step("k", press("#sysbtn"));
  await step("the views", press("#viewbtn"), async () => { await escapeTwice(); if(mobile && panel) await page.touchscreen.tap(385, 500); });
  await step("the settings", async () => {
    if(panel) return t.press(t.$("[data-module=title]"));
    for(let i = 0; i < 4 && !await t.$(".end-session").isVisible(); i++){ await t.press(t.$(".tab.active"), 2); await idle(); } // two taps may come too late one after the other
  });
  await step("the question", press(".end-session"), async () => { await escapeTwice(); await list(); });
  await step("a new session", press(["classic", "folders"].includes(ui) ? "#newtab" : ".folder-head .plus"), escape);
  await page.evaluate(() => { location.hash = "Work"; }); await t.reload(); await list();
  await step("the menu of groups", press(".scopebtn"), escape);
  await t.context.close();
  return pictures;
};

const SCREENS = { "a computer": {}, "a window of 1000 px": { width: 1000 }, "a phone": { mobile: true } };
for(const ui of ["classic", "groups", "folders", "groups-folders"]) for(const [screen, options] of Object.entries(SCREENS)) for(const theme of options.width ? ["light"] : ["light", "dark"])
  test(`the same look: ${ui}, ${screen}, ${theme}`, async ({ stand }) => {
    const before = await walk(await stand({ ui, theme, files: "/before", ...options })), now = await walk(await stand({ ui, theme, files: UI, ...options }));
    for(const name of Object.keys(now)){
      const { where } = difference(before[name], now[name]);
      if(where) save(name, { before: before[name], now: now[name] });
      expect.soft(where, name).toBe("");
    }
  });
