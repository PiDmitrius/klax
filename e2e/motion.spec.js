// Every change begins with the picture before it and ends with the one after it: nothing leaps.
// Chromium is a computer here, WebKit a phone.
import { PNG } from "pngjs";
import { change, difference, turnBack } from "./motion.js";
import { activity, expect, LONG, test } from "./stand.js";

const PIXEL = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPj/HwADBwIAMCbHYQAAAABJRU5ErkJggg==", "base64");

const open = async (stand, browserName, ui) => {
  const t = await stand({ ui, mobile: browserName === "webkit" }), { page } = t, drawn = t.mobile && ui !== "classic";
  const tab = name => page.locator(".tab:not(.leaving):not([inert])").filter({ has: page.locator(".tname", { hasText: name }) }).first();
  const press = async (element, times) => { await t.press(element, times); await t.rest(); };
  const list = async open => { // the list of a phone lies over the chat
    if(!drawn || await page.evaluate(() => document.getElementById("app").classList.contains("panel-open")) === open) return;
    await (open ? t.$("[data-module=toggle]").tap() : page.touchscreen.tap(385, 500)); await t.idle();
  };
  return {
    t, press, list, tab,
    step: (name, act, options) => change(t, name, act, options),
    // A press scrolls to the tab itself, and an event in one out of sight changes nothing: so it is in sight before.
    async reach(name){ await list(true); await tab(name).scrollIntoViewIfNeeded(); await t.idle(); },
    async settings(name){ await list(false); if(ui !== "classic") await press(t.$("[data-module=title]")); else await press(tab(name), 2); },
  };
};

for(const ui of ["classic", "groups"]){
  test(`the dialog of k, the themes and a lost connection: ${ui}`, async ({ stand, browserName }) => {
    const { t, press, list, step } = await open(stand, browserName, ui), system = t.hold("/api/system");
    await list(true);
    await step("k opens", () => press(t.$("#sysbtn")));
    await step("its data come", () => system());
    await step("the list of views opens", () => press(t.$("#viewbtn")));
    await step("the list of views closes", () => press(t.$("#viewbtn")));
    await step("k closes", () => press(t.$("#sysclose")));
    await step("the dark theme", () => press(t.$("#theme")));
    await step("the light theme", () => press(t.$("#theme")));
    await list(false);
    await step("the connection is lost", () => t.disconnect());
    await step("the connection is back", () => t.connect());
  });

  test(`the settings of a session: ${ui}`, async ({ stand, browserName }) => {
    const { t, press, list, settings, step } = await open(stand, browserName, ui), answer = t.hold("/api/settings");
    await step("the settings open", () => settings("Layout"));
    await step("the settings come", () => answer());
    await t.$(".sname").evaluate(name => name.setSelectionRange(0, 0));
    await step("the list of models opens", () => press(t.$("#s-model .sselect-btn")));
    await step("a model is chosen", () => press(t.$("#s-model .sselect-opt[data-value=m2]")));
    await step("the list of groups opens", () => press(t.$("#s-groupadd .sselect-btn")));
    await step("a new group is typed", () => press(t.$("#s-groupadd .sgroupnewopt")));
    await t.$(".sgroupnew").fill("Archive");
    await step("the group is added", () => t.page.keyboard.press("Enter"));
    await step("the group is removed", () => press(t.page.locator(".sgroupx").last()));
    await step("the question opens", () => press(t.$(".end-session")));
    await step("the question closes", () => press(t.$("#modal .modal-cancel")));
    await step("the settings close", () => press(t.$(".smodal-ok")));
    await list(true);
    await step("another name", () => t.patch("Layout", { name: "Layout of the main page" }));
  });

  test(`sessions, drafts and files: ${ui}`, async ({ stand, browserName }) => {
    const { t, press, list, tab, reach, step } = await open(stand, browserName, ui), file = name => t.$("#file").setInputFiles({ name, mimeType: "image/png", buffer: PIXEL });
    const select = async (what, name) => { await reach(name); await step(what, () => press(tab(name))); };
    await select("a session opens for the first time", "Texts");
    await select("a loaded session", "Layout");
    const history = t.hold("/api/transcript");
    await select("a slow history", LONG);
    await step("the slow history comes", () => history());
    await reach("Layout"); await press(tab("Layout")); await t.idle();
    await t.$("#input").fill("The first line\nThe second line\nThe third line\nThe fourth line");
    const sent = t.hold("/api/send");
    await step("a message goes out", () => press(t.$("#sendbtn")));
    await step("the message is taken", () => sent());
    await step("a file", () => file("scheme.png"));
    await step("a second file", () => file("plan.png"));
    const remove = t.$("#chips .rm");
    for(const what of ["a file is removed", "the last file is removed"]){ if(!t.mobile) await remove.hover(); await step(what, () => t.press(remove)); }
    await t.$("#input").fill("A draft\nof three\nlines");
    await select("away from the draft", "Texts");
    await select("back to the draft", "Layout");
    await t.page.evaluate(() => wheelTo(document.getElementById("log").scrollTop - 300)); await t.idle();
    await select("away from the middle of the chat", "Texts");
    await select("back to the middle of the chat", "Layout");
    await t.$("#input").fill("");
    await select("a session at work", "Build");
  });

  test(`live messages: ${ui}`, async ({ stand, browserName }) => {
    const { t, press, list, step } = await open(stand, browserName, ui), { klax_id } = t.byName("Layout"), seq = t.talks.get(klax_id).length + 1;
    const head = { role: "user", turn_seq: seq, text: "Sum up the project.", state: "run", read: true };
    const event = (seq, group) => t.send([{ klax_id, group: { key: "t:" + seq, ord: String(seq), ...group } }]);
    let size = 0;
    const say = (role, text) => event(seq, { blocks: { start: size++, append: [{ role, text }] } });
    await step("a message", () => event(seq, { create: { head, blocks: [] } }));
    await step("the first answer", () => say("assistant", "I look at the changes and sum them up."));
    await step("a command", () => say("tool", "⚙️ Exec: `git log --oneline`"));
    await step("a second command", () => say("tool", "⚙️ Exec: `git diff --stat`"));
    await step("an answer after the commands", () => say("assistant", "Done: three changes, all of them checked.\n\nThe first is the files, the second the commands, the third the movement."));
    const cover = async on => { if(t.mobile && ui !== "classic") await list(on); else await press(t.$(on ? "#sysbtn" : "#sysclose")); await t.idle(); };
    await cover(true);
    await step("an answer under the list or a dialog", () => say("assistant", "One more change: messages come under an open dialog as well."));
    await cover(false);
    await step("a message in the queue", () => event(seq + 1, { create: { head: { ...head, turn_seq: seq + 1, text: "And show the chart.", state: "enq" }, blocks: [] } }));
    await step("the turn is done", () => event(seq, { head: { state: "done", ctx_used: 52000, ctx_window: 258400, model_used: "gpt-5.5" } }));
    await step("the turn of the queue", () => event(seq + 1, { head: { state: "run" } }));
    await step("the message is removed", () => t.send([{ klax_id, removed: { key: "t:" + (seq + 1), ord: String(seq + 1) } }]));
  });
}

for(const ui of ["classic", "groups", "groups-folders"]){
  test(`counters, work and new activity in the list: ${ui}`, async ({ stand, browserName }) => {
    const { t, reach, step } = await open(stand, browserName, ui);
    await reach("Repair");
    for(const unread of [3, 4, 12, 0]) await step(`the counter ${unread || "goes"}`, () => t.patch("Repair", { unread }));
    await reach(LONG);
    for(const unread of [0, 4]) await step(`the counter ${unread || "goes"} at a long name`, () => t.patch(LONG, { unread }));
    for(const busy of [true, false]) await step(busy ? "a session at work" : "its work is done", () => t.patch(LONG, { busy }));
    if(ui === "classic") return;
    let now = BigInt(activity());
    const active = tab => ({ last_activity: String(now += 10n ** 12n), ...tab });
    await step("new activity", () => t.patch("Trip", active()));
    await reach("Contract");
    await step("new activity with a counter", () => t.patch("Contract", active({ unread: 2 })));
    await step("new activity and work", () => t.patch("Repair", active({ busy: true })));
    await step("the work is done", () => t.patch("Repair", active({ busy: false, unread: 1 })));
  });

  test(`groups in the menu, a new session, a deleted one, another view: ${ui}`, async ({ stand, browserName }) => {
    const { t, press, list, tab, settings, step } = await open(stand, browserName, ui);
    await list(true);
    await step("the menu of groups opens", () => press(t.$(".scopebtn")));
    await step("a group is chosen", () => press(t.$('.scopeopt:has-text("Work")')));
    await press(t.$(".scopebtn"));
    // Chromium draws a moving tab of a fractional width a pixel narrower than one at rest.
    await step("all sessions", () => press(t.$(".scopeopt")), { limit: ui === "classic" ? 20 : 4 });
    await step("the settings of a new session", () => press(t.$(ui === "classic" ? "#newtab" : "#tabs .folder-head .plus")));
    await t.$(".sname").fill("Trial");
    await step("the new session", () => press(t.$(".smodal-ok")));
    await settings("Trial"); await t.idle();
    await press(t.$(".end-session"));
    await step("the session is deleted", () => press(t.$("#modal .modal-ok")));
    await list(true); await press(t.$("#sysbtn")); await t.idle(); await press(t.$("#viewbtn")); await t.idle();
    await step("another view", () => press(t.$(`#viewmenu [data-value=${{ classic: "groups", groups: "groups-folders" }[ui] || "classic"}]`)));
  });
}

for(const ui of ["groups", "groups-folders"]){
  test(`filters, the search and folding: ${ui}`, async ({ stand, browserName }) => {
    const { t, press, list, step } = await open(stand, browserName, ui), find = t.page.getByRole("searchbox");
    await list(true);
    for(const filter of ["busy", "unread"]) for(const what of ["on", "off"]) await step(`the filter ${filter} ${what}`, () => press(t.$(`[data-filter=${filter}]`)));
    await find.focus();
    for(const [what, text] of [
      ["a search", "Thi"], ["a letter less", "Th"], ["another word", "b"], ["by the directory", "libr"], ["the whole directory", "library"],
      ["by the name again", "Thi"], ["by two words", "libr Thi"], ["nothing is found", "Thix"],
    ]) await step("the search: " + what, () => find.fill(text), { typed: find });
    const clear = () => press(t.$("[data-module=search] .cross"));
    await step("the search is cleared", clear); await find.blur();
    const [first, second, third] = [0, 1, 2].map(i => t.page.locator("#tabs > section").nth(i).locator(":scope > .folder-head button").first());
    const fold = async head => { await head.scrollIntoViewIfNeeded(); await press(head); await t.idle(); };
    await step("a section folds", () => press(first));
    for(const unread of [5, 0]) await step(`the counter of a section ${unread || "goes"}`, () => t.patch("Texts", { unread }));
    await fold(second); await find.focus();
    await step("the search unfolds a section", () => find.fill("Tex"), { typed: find });
    await step("cleared, the sections are folded", clear);
    await fold(third); await find.focus(); // Build is in two groups, and they change places
    await step("the search unfolds and moves sections", () => find.fill("Buil"), { typed: find });
    await step("cleared, the sections are in their places", clear); await find.blur();
    await fold(third); await fold(second);
    await step("the section unfolds", () => press(first));
  });

  test(`pins: ${ui}`, async ({ stand, browserName }) => {
    const { t, list, step } = await open(stand, browserName, ui);
    await list(true);
    const row = (group, name) => t.group(group).locator(".tab").filter({ has: t.page.locator(".tname", { hasText: name }) }).first();
    // The pointer is on the pin before the step and leaves it after the click: another one comes under it. A pin that a phone
    // does not show is pressed by the page.
    const pin = async (name, item) => {
      const pin = item.locator(".pin").first();
      await pin.scrollIntoViewIfNeeded();
      if(!t.mobile){ await item.locator(".folder-head").or(item).last().hover({ position: { x: 60, y: 12 } }); await pin.hover(); }
      await step(name, async () => {
        if(t.mobile) return pin.evaluate(pin => pin.click());
        await t.page.mouse.down(); await t.page.mouse.up(); await t.rest();
      });
    };
    for(const [name, group] of [["the first group is pinned", "Home"], ["the second one", "Work"], ["the one beside it", "Site"], ["a pin is taken off", "Work"]]) await pin(name, t.group(group));
    for(const [name, session] of [["a session is pinned", "Texts"], ["a second session", "Build"], ["a pin of a session is taken off", "Texts"]]) await pin(name, row("Site", session));
    await step("activity in a pinned group", () => t.patch("Trip", { last_activity: activity() }));
    await step("activity in another group", () => t.patch("Contract", { last_activity: activity(), unread: 2 }));
    for(const [name, group] of [["the last but one pin is taken off", "Site"], ["the last pin is taken off", "Home"]]) await pin(name, t.group(group));
  });
}

for(const ui of ["classic", "groups", "groups-folders"]) test(`an action undone half-way goes back from there: ${ui}`, async ({ stand, browserName }) => {
  const { t, press, list, tab } = await open(stand, browserName, ui), turn = (name, there, back, mask) => turnBack(t, name, there, back, mask);
  await list(true);
  if(ui !== "classic"){
    const filter = () => press(t.$("[data-filter=busy]")), find = t.page.getByRole("searchbox"), field = await find.boundingBox();
    const [head, second] = [0, 1].map(i => t.page.locator("#tabs > section").nth(i).locator(":scope > .folder-head button").first());
    const search = text => () => find.evaluate((find, text) => { find.value = text; find.dispatchEvent(new Event("input")); }, text);
    await turn("a filter", filter);
    await filter(); await turn("a filter taken off", filter); await filter();
    await turn("the search", search("Thi"), search(""), field);
    await turn("folding", () => press(head));
    await press(second); await t.idle(); // in the view of groups both have Build and change places
    await turn("the search over a folded section", search("Buil"), search(""), field);
    await search("Buil")();
    await turn("clearing it", search(""), search("Buil"), field);
    await search("")(); await t.idle(); await press(second);
  }
  await turn("the menu of groups", () => press(t.$(".scopebtn")));
  await tab("Repair").scrollIntoViewIfNeeded();
  await turn("a counter", () => t.patch("Repair", { unread: 3 }), () => t.patch("Repair", { unread: 0 }));
  await press(t.$("#sysbtn")); await t.idle();
  await turn("the list of views", () => press(t.$("#viewbtn")));
  await press(t.$("#sysclose")); await t.idle();
  await turn("a dialog", () => press(t.$("#sysbtn")), () => t.page.keyboard.press("Escape"));
});

// The themes cross by the clock, so on the way back only the brightness is compared: it never falls. A press meets the whole
// page there, not the button.
for(const key of [false, true]) test(`a theme undone half-way ${key ? "with a key " : ""}goes back from there`, async ({ stand, browserName }) => {
  test.skip(key && browserName === "webkit", "a phone has no keys");
  const { t, list } = await open(stand, browserName, "groups"), { page } = t;
  await list(true); await t.idle(); await t.rest();
  const button = await t.$("#theme").boundingBox(), at = [button.x + button.width / 2, button.y + button.height / 2];
  const around = { x: button.x - 6, y: button.y - 6, width: button.width + 12, height: button.height + 12 };
  await (key ? t.$("#theme").focus() : t.$("#input").blur()); await t.idle();
  const press = () => key ? page.keyboard.press("Enter") : t.mobile ? page.touchscreen.tap(...at) : page.mouse.click(...at);
  const now = () => page.evaluate(() => [document.documentElement.dataset.theme, localStorage.klax_theme2]);
  const brightness = async () => PNG.sync.read(await page.screenshot({ clip: { x: t.viewport.width - 40, y: 200, width: 1, height: 1 } })).data[0];
  const before = await t.picture(), theme = await now();
  await page.evaluate(() => { window.freeze = .4; });
  await press(); await t.frames(6);
  const halfway = await t.picture();
  await page.evaluate(() => { window.freeze = "turn"; });
  await press(); await t.frames(4);
  const turned = await t.picture();
  await page.evaluate(() => release());
  const way = [];
  for(let i = 0; i < 8; i++) way.push(await brightness());
  await t.idle();
  expect(difference(before, halfway).count).toBeGreaterThan(1000);
  expect(difference(halfway, turned).count).toBeLessThanOrEqual(12);
  expect(way.filter((value, i) => i && value < way[i - 1] - 6)).toEqual([]);
  expect(difference(before, await t.picture(), around).count).toBeLessThanOrEqual(12);
  expect(await now()).toEqual(theme);
});
