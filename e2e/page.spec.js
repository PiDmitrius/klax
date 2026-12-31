// The page as a whole: its address, its colours and insets, the notices, an update of the service.
import { readFileSync } from "node:fs";
import { iphone } from "./keyboard.js";
import { expect, test, UI } from "./stand.js";

test("the page works under a path of a proxy", async ({ stand }) => {
  const t = await stand({ ui: "groups", root: "/klax" }); // whatever it asks for outside of the path is an error
  await t.$("#input").fill("A question"); await t.$("#sendbtn").click();
  await expect.poll(() => t.sent("/api/send").length).toBe(1);
  await t.$("#sysbtn").click();
  await expect(t.$("#sysversion")).toHaveText("v0.0.1");
});

// The renderer lets no markup of a message through. Should it ever do so, the page still runs only its own files.
test("a script in the markup of the page does not run", async ({ stand }) => {
  const t = await stand();
  expect(await t.page.evaluate(() => new Promise(done => {
    const el = document.createElement("p");
    el.innerHTML = '<img src="data:," onerror="window.ran = true">';
    el.firstChild.addEventListener("error", () => done(!!window.ran)); // comes after the handler of the markup
    document.body.append(el);
  }))).toBe(false);
  t.errors.splice(0); // the browser reports what it has refused
});

test("the session name can reach beyond the margin of the chat and half a phone", async ({ stand }) => {
  const t = await stand({ ui: "groups", width: 1524, height: 600 });
  await t.patch("Layout", { name: "An evening at the water" }); await t.idle();
  for(const width of [1524, 393, 1920]){
    await t.page.setViewportSize({ width, height: 600 }); await t.frames();
    const header = await t.page.evaluate(() => {
      const name = document.querySelector("[data-module=title] strong"), bar = box(name.parentElement.parentElement);
      return { clipped: name.scrollWidth > name.clientWidth, clear: bar.bottom <= box("#logwrap").top || bar.right < box(".msg.assistant").left, end: rest() };
    });
    expect(header, String(width)).toEqual({ clipped: false, clear: true, end: 0 });
  }
});

test("the browser takes the colour of the header, whatever the theme", async ({ stand }) => {
  const t = await stand({ ui: "classic", mobile: true }), seen = new Set();
  const look = () => t.page.evaluate(() => {
    const el = document.createElement("i"), header = document.querySelector("[data-module=chat]").previousElementSibling;
    el.style.color = document.querySelector('meta[name="theme-color"]').content;
    document.body.append(el);
    const { color } = getComputedStyle(el);
    el.remove();
    return [color, ...[document.body, header, document.getElementById("composer")].map(el => getComputedStyle(el).backgroundColor)];
  });
  for(let i = 0; i < 2; i++){
    const [browser, ...page] = await look();
    expect(page).toEqual([browser, browser, browser]);
    seen.add(browser);
    await t.$("#theme").tap(); await t.idle();
  }
  expect(seen.size).toBe(2);
});

// The browsers here leave the insets of iOS empty, so the page gets them as numbers.
test("the header and the field keep off the edges of an iPhone, and the keyboard takes no more room for that", async ({ stand }) => {
  const t = await stand({ ui: "groups", mobile: true }), insets = { top: 59, bottom: 34 };
  await t.page.route(/\/app\.(css|js)$/, route => {
    const { pathname } = new URL(route.request().url());
    return route.fulfill({
      contentType: pathname.endsWith("css") ? "text/css" : "text/javascript",
      body: readFileSync(UI + pathname, "utf8").replace(/env\(safe-area-inset-(top|bottom)[^)]*\)/g, (_, side) => insets[side] + "px"),
    });
  });
  const phone = await iphone(t), look = () => t.page.evaluate(() => ({ above: box("[data-module=title]").top, below: Math.round(innerHeight - box("#cbar").bottom) }));
  const rest = await look();
  expect(rest.above).toBeGreaterThanOrEqual(insets.top);
  expect(rest.below).toBeGreaterThanOrEqual(insets.bottom);
  await phone.rise();
  expect(await look()).toEqual({ above: rest.above, below: rest.below - insets.bottom + 370 });
});

test("notices stand in a stack above the field, the newest below, ten at most", async ({ stand }) => {
  const t = await stand({ ui: "groups" }), notices = t.page.locator(".notify:not(.fade-out)");
  await t.page.goto("http://localhost/?ui=groups&debug"); await t.page.locator(".msg").last().waitFor();
  await t.page.getByRole("button", { name: "Стек ×12" }).click();
  await expect(notices).toHaveText(Array.from({ length: 10 }, (_, i) => new RegExp(`Тестовое уведомление ${i + 3}\\D`)));
  await t.page.waitForFunction(() => !finite().length);
  const places = await t.page.evaluate(() => {
    const last = box(".notify:last-child");
    return { tops: all(".notify").map(el => box(el).top), above: box("#composer").top - last.bottom, beside: !!document.elementFromPoint(last.right + 4, last.top + 4).closest("#log") };
  });
  expect(places.tops).toEqual([...places.tops].sort((a, b) => a - b));
  expect(places.above).toBeGreaterThanOrEqual(0);
  expect(places.beside, "the chat beside them can be pressed").toBe(true);
  await notices.last().click();
  await expect(notices).toHaveCount(9);
});

test("an accepted update closes k, and the new service tells its version", async ({ stand }) => {
  const t = await stand({ ui: "groups" }), k = t.$("#sysmodal"), notice = t.page.locator(".notify-text");
  t.releases = [{ tag: "v0.0.2", age: "1 ч назад", action: "update", source: "release" }];
  await t.page.route("**/api/system/update", route => route.fulfill({ json: { message: "Устанавливается klax v0.0.2..." } }));
  await t.$("#sysbtn").click(); await t.$(".sysaction").click(); await t.$("#modal .modal-ok").click();
  await expect(k).toBeHidden();
  await expect(notice).toHaveText(["Устанавливается klax v0.0.2..."]);
  expect(t.sent("/api/system/update")).toEqual([{ tag: "v0.0.2", source: "release" }]);
  await t.$("#sysbtn").click();
  await expect(k).toBeVisible();
  await t.restart({ version: "0.0.2", startup: "installed" });
  await expect(notice.last()).toHaveText("Установлен klax v0.0.2");
  await expect(k).toBeHidden();
});

test("the time and the button of a message do not make the chat wider than a phone", async ({ stand }) => {
  const t = await stand({ ui: "groups", mobile: true });
  for(const message of [".msg.user", ".msg.assistant"]){
    await t.page.locator(message + " .body").last().tap(); await t.idle();
    const shown = await t.page.evaluate(() => [".meta", ".block-copy"].map(part => { const el = document.querySelector(".msg.show-actions > " + part), css = getComputedStyle(el); return css.visibility === "visible" && +css.opacity > .5 && box(el).width > 0; }));
    expect(shown).toEqual([true, true]);
    await expect(t.$(".msg.show-actions > .meta")).toHaveText(/\d\d:\d\d/);
    expect(await t.page.evaluate(() => { const log = document.getElementById("log"); return log.scrollWidth - log.clientWidth; })).toBe(0);
  }
});
