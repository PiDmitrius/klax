// The open session: its run, its settings and the window of a new one.
import { expect, test, turn } from "./stand.js";

test("✕ stops the run of the session that is open", async ({ stand }) => {
  const t = await stand({ ui: "classic" });
  for(const name of ["Layout", "Texts"]) t.tell(name, [turn(1, "run", ["Writing"])]);
  await t.page.route("**/api/abort", r => r.fulfill({ status: 204 }));
  await t.reload();
  await t.row("Texts").click(); await t.idle();
  await t.$(".stop").click();
  await expect.poll(() => t.sent("/api/abort")).toEqual([{ klax_id: t.byName("Texts").klax_id }]);
});

test("✕ that has not reached klax says so and can be pressed again", async ({ stand }) => {
  const t = await stand({ ui: "groups" }), ends = [r => r.abort(), r => r.fulfill({ status: 500, body: "{}" }), r => r.fulfill({ status: 204 })];
  t.tell("Layout", [turn(1, "run", ["Writing"])]);
  await t.page.route("**/api/abort", r => ends.shift()(r));
  await t.reload();
  const stop = t.$(".stop"), said = t.page.locator("#notifications .notify-text");
  for(const notices of [1, 2]){
    await stop.click();
    await expect(said).toHaveText(Array(notices).fill("Остановка не подтверждена — агент может работать дальше"));
    await expect(stop).toBeEnabled();
  }
  await stop.click();
  await expect.poll(() => ends.length).toBe(0);
  await expect(stop).toBeDisabled();
  await expect(said).toHaveCount(2);
});

test("a turn that waits for its file keeps its dots but cannot be stopped", async ({ stand }) => {
  const t = await stand({ ui: "groups" });
  const klax_id = t.tell("Layout", [turn(1, "run", ["Writing"])]);
  const change = group => t.send([{ klax_id, group: { key: "t:1", ord: "1", ...group } }]);
  const tail = () => t.page.evaluate(() => {
    const dots = document.querySelector(".typing"), texts = document.querySelectorAll(".msg.assistant:not(.typing) .body");
    return { stoppable: dots && !dots.querySelector(".stop").disabled, height: dots?.offsetHeight, texts: Array.from(texts, body => body.textContent) };
  });
  await t.reload();
  const running = await tail();
  expect(running).toMatchObject({ stoppable: true, texts: ["Writing"] });
  await change({ head: { storing: true } });
  await expect.poll(tail).toEqual({ ...running, stoppable: false });
  await change({ head: { state: "done", storing: null }, blocks: { start: 1, append: [{ role: "assistant", text: "Here is the file" }] } });
  await expect.poll(tail).toMatchObject({ stoppable: null, texts: ["WritingHere is the file"] });
});

test("a new session takes the directory and the group of the pressed folder, whatever answer comes first", async ({ stand }) => {
  const t = await stand(), answers = [];
  await t.page.route("**/api/settings*", r => r.request().method() === "GET" ? void answers.push(() => r.fallback()) : r.fallback());
  const folder = group => t.group(group).locator(".folder-rows .folder-head").first();
  const directory = group => folder(group).locator("[aria-expanded]").getAttribute("title");
  const create = t.$(".smodal-ok");
  expect(await directory("Site")).not.toBe(await directory("Home"));
  await folder("Site").locator(".plus").click();
  await expect.poll(() => answers.length).toBe(1);
  await expect(create).toBeDisabled();
  await t.page.keyboard.press("Escape"); await t.idle();
  await folder("Home").locator(".plus").click();
  await expect.poll(() => answers.length).toBe(2);
  await answers[1](); await t.wait(300);
  await answers[0](); await t.wait(300);
  await expect(t.$(".scwd")).toHaveValue(await directory("Home"));
  await expect(t.page.locator(".sgroup")).toHaveText(["Home"]);
  await expect(create).toBeEnabled();
});

test("settings that come anew leave an open menu and a typed name alone", async ({ stand }) => {
  const t = await stand({ ui: "groups" }), leave = () => t.page.evaluate(() => document.activeElement.blur());
  await t.$("[data-module=title]").click(); await t.idle();
  let answer = t.hold("/api/settings");
  await leave(); await t.patch("Layout", { busy: true });
  await t.$("#s-model .sselect-btn").click();
  answer(); await t.wait(500);
  await expect(t.page.locator("#s-model.open")).toHaveCount(1);
  await t.page.keyboard.press("Escape"); await t.idle();
  answer = t.hold("/api/settings");
  await leave(); await t.patch("Layout", { busy: false });
  await t.$(".sname").fill("Another name");
  answer(); await t.wait(500);
  await expect(t.$(".sname")).toHaveValue("Another name");
});

test("a double click on the title opens the settings, a click beside them closes them", async ({ stand }) => {
  const t = await stand({ ui: "groups" }), open = t.page.locator("#smodal:not(.hidden)");
  await t.$("[data-module=title]").dblclick(); await t.idle();
  await expect(open).toHaveCount(1);
  await t.page.mouse.click(5, 5); await t.idle();
  await expect(open).toHaveCount(0);
});

test("focus goes into the opened list and back to the message field", async ({ stand }) => {
  const t = await stand({ ui: "groups", width: 500 }), focused = () => t.page.evaluate(() => document.activeElement.id);
  await t.$("[data-module=toggle]").focus();
  await t.page.keyboard.press("Enter"); await t.idle();
  expect(await focused()).toBe("sysbtn");
  await t.page.keyboard.press("Escape"); await t.idle();
  expect(await focused()).toBe("input");
});

const create = (t, group) => t.group(group).locator(".folder-rows .folder-head .plus").first().click();

test("a late answer about a new session leaves another window of settings alone", async ({ stand }) => {
  const t = await stand(), { hash } = new URL(t.page.url()), started = t.page.waitForRequest("**/api/new"), ok = t.$(".smodal-ok"), name = t.$(".sname");
  let answer = t.hold("/api/new");
  await create(t, "Site"); await name.fill("The first"); await t.page.keyboard.press("Enter"); await started;
  expect(await t.page.evaluate(() => document.getElementById("sbody").inert), "the form waits for the server").toBe(true);
  await expect(ok).toBeDisabled();
  await t.page.keyboard.press("Escape"); await t.idle();
  await create(t, "Home"); await name.fill("The second");
  answer(); await t.row("The first").waitFor(); await t.wait(300);
  await expect(t.page.locator("#smodal:not(.hidden)")).toHaveCount(1);
  await expect(name).toHaveValue("The second");
  await expect(ok).toBeEnabled();
  expect(new URL(t.page.url()).hash).toBe(hash);
  const refused = Promise.withResolvers();
  await t.page.route("**/api/new", async route => { await refused.promise; return route.fulfill({ status: 500, json: { error: { code: "x", message: "No such directory" } } }); });
  await ok.click(); await t.wait(100); await t.page.keyboard.press("Escape"); await t.idle();
  answer = t.hold("/api/settings"); await create(t, "Home");
  refused.resolve(); await t.page.locator(".notify-text", { hasText: "No such directory" }).waitFor();
  await expect(ok, "an error of the window before").toBeDisabled();
  answer(); await name.waitFor();
  await expect(ok).toBeEnabled();
});

test("another backend comes with its own models, and a failure changes nothing", async ({ stand }) => {
  const t = await stand(), ok = t.$(".smodal-ok"), name = t.$(".sname"), chosen = id => t.$(id + " .sselect-cur");
  const pick = async (id, label) => { await t.$(id + " .sselect-btn").click(); await t.page.locator(id + " .sselect-opt", { hasText: label }).click(); };
  let fail = true;
  await t.page.route("**/api/settings?backend=claude", async route => { await t.wait(400); return fail ? route.fulfill({ status: 502, body: "" }) : route.fallback(); });
  await create(t, "Site"); await name.fill("A name"); await pick("#s-model", "Model 2"); await t.wait(300);
  await pick("#s-backend", "Claude");
  await expect(ok, "until the answer").toBeDisabled();
  await t.page.locator(".notify-text", { hasText: "Не удалось загрузить настройки движка" }).waitFor();
  await expect(chosen("#s-backend")).toHaveText("Codex");
  await expect(chosen("#s-model")).toHaveText("Model 2");
  await expect(name).toHaveValue("A name");
  await expect(ok).toBeEnabled();
  fail = false;
  await pick("#s-backend", "Claude");
  await expect(chosen("#s-backend")).toHaveText("Claude");
  await expect(chosen("#s-model")).toHaveText("По умолчанию");
  await expect(name).toHaveValue("A name");
  await ok.click(); await t.row("A name").waitFor();
  expect(t.sent("/api/new")).toMatchObject([{ backend: "claude", model_requested: "", name: "A name" }]);
});
