// What the search has found stays in sight, whatever takes its room.
import { expect, LONG, test } from "./stand.js";

test("the found word of a header stays in sight with its counter", async ({ stand }) => {
  const long = "A very long name of a group for the check, sum", t = await stand({ ui: "groups" }), head = t.group(long).locator(":scope > .folder-head");
  await t.patch("Texts", { groups: [long], unread: 1234 });
  await t.$("[data-module=search] input").fill("sum");
  const look = async () => {
    await t.idle(); await t.wait(400);
    return head.evaluate(head => {
      const name = head.querySelector(".sought"), own = box(name), tint = box(name.querySelector("i:not(.leaving)"));
      return [tint.width > 5 && tint.left >= own.left - .5 && tint.right <= own.right + .5, getComputedStyle(head.querySelector(".scopecount")).visibility];
    });
  };
  expect(await look()).toEqual([true, "hidden"]);
  await head.locator("> button").first().click();
  expect(await look(), "folded").toEqual([true, "visible"]);
  await head.locator("> button").first().click();
  expect(await look(), "open again").toEqual([true, "hidden"]);
});

// The row of a session by its id: the tests give it other names.
const sought = async stand => {
  const t = await stand({ ui: "groups" }), row = t.page.locator(`.tab:not(.leaving)[data-klax_id="${t.byName(LONG).klax_id}"]`);
  const look = async () => {
    await t.wait(350); await t.idle();
    return row.evaluate(row => {
      const name = row.querySelector(".tname"), path = row.querySelector(".tpath:not(.hidden)"), frame = box(row.querySelector(".frame")), pin = box(row.querySelector(".pin"));
      const inside = el => { const tint = box(el.querySelector("i:not(.leaving)")), own = box(el); return tint.width > 5 && tint.left >= own.left - .5 && tint.right <= own.right + .5; };
      const text = new Range();
      text.selectNode(name.firstChild);
      const cut = text.getBoundingClientRect().width > box(name).width + 1, end = path ? box(path).left - 8 : pin.left;
      return {
        found: inside(name) && (!path || inside(path.firstElementChild)), shifted: parseFloat(getComputedStyle(name).textIndent) < 0,
        // A cut name leaves no room unused.
        fits: frame.right <= end + .5 && (!cut || frame.right >= end - 1.5) && (!path || box(path).right <= pin.left + .5),
      };
    });
  };
  return { t, row, look, input: t.$("[data-module=search] input"), away: () => t.page.mouse.move(890, 400) };
};

test("a found name that fits is seen from its beginning, else by the found word", async ({ stand }) => {
  const { t, row, look, input, away } = await sought(stand), name = "Half a year and a year, the sum";
  await t.patch(LONG, { name, unread: 0 }); await input.fill("sum");
  expect(await look()).toEqual({ found: true, shifted: false, fits: true });
  await row.hover();
  expect(await look(), "under the pointer").toEqual({ found: true, shifted: false, fits: true });
  await away(); await t.patch(name, { unread: 1000 });
  expect(await look(), "with a counter").toEqual({ found: true, shifted: true, fits: true });
  await t.patch(name, { unread: 0 });
  expect(await look(), "without it").toEqual({ found: true, shifted: false, fits: true });
});

test("the found word of a long name stays in sight", async ({ stand }) => {
  const { t, row, look, input, away } = await sought(stand), name = LONG + ", the sum", pin = () => row.locator(".pin").evaluate(pin => pin.click());
  const seen = async what => expect.soft(await look(), what).toMatchObject({ found: true, fits: true });
  await t.patch(LONG, { name, unread: 0 }); await input.fill("sum");
  await seen("at rest");
  await row.hover(); await seen("under the pointer"); await away();
  await row.locator(".tname").focus(); await t.page.keyboard.press("Shift"); await seen("in focus");
  await t.page.evaluate(() => document.activeElement.blur());
  await pin(); await seen("pinned");
  for(const unread of [9, 10, 123, 0]){ await t.patch(name, { unread }); await seen(`with ${unread} unread`); }
  await pin(); await input.fill("sum libr"); await seen("with its directory");
  await row.hover(); await seen("with its directory, under the pointer"); await away();
  for(const unread of [1000, 0]){ await t.patch(name, { unread }); await seen(`with its directory and ${unread} unread`); }
});

test("a name without the found word stands in its place", async ({ stand }) => {
  const { t, row, look, input } = await sought(stand), name = LONG + ", the sum";
  const loose = () => row.evaluate(row => {
    const name = row.querySelector(".tname"), text = new Range();
    text.selectNode(name.firstChild);
    return [row.querySelector(".frame").style.marginRight, name.style.width, parseFloat(getComputedStyle(name).textIndent) || 0, Math.abs(text.getBoundingClientRect().left - box(name).left) < 1];
  });
  await t.patch(LONG, { name, groups: ["sum"], unread: 0 }); await input.fill("sum"); await look();
  await t.patch(name, { name: "B" }); await t.idle(); await t.wait(350); // its group is still found
  expect(await loose()).toEqual(["", "", 0, true]);
  await input.fill(""); await t.idle(); await t.wait(350);
  expect(await loose()).toEqual(["", "", 0, true]);
});

// On the narrowest screen the end of the found word gives way to an ellipsis.
for(const [width, seen] of [[320, .5], [393, 1]]) test(`a found directory and a wide counter leave room for the name, ${width} px`, async ({ stand }) => {
  const t = await stand({ ui: "groups", width, mobile: true }), row = t.row(LONG);
  await t.openList();
  await t.patch(LONG, { cwd: "~/projects/long-directory/backend/library" });
  await t.$("[data-module=search] input").fill("library");
  for(const unread of [0, 42, 9999]){
    await t.patch(LONG, { unread }); await t.wait(400); await t.idle();
    expect.soft(await row.evaluate((row, seen) => {
      const at = selector => box(row.querySelector(selector)), badge = row.querySelector(".badge:not(.hidden)"), found = at(".tpath i:not(.leaving)");
      return { name: at(".tname").width >= 40, path: at(".frame").right <= at(".tpath").left, badge: !badge || box(badge).right <= at(".frame").right - 12,
        found: found.left + found.width * seen <= at(".tpath .sought").right + 1 };
    }, seen), `${unread} unread`).toEqual({ name: true, path: true, badge: true, found: true });
  }
});

test("a search among 300 sessions does not keep the reader waiting", { tag: "@alone" }, async ({ stand }) => {
  const t = await stand({ bare: true, extra: 300 });
  await t.$("[data-module=search] input").fill("session"); await t.wait(1200);
  const median = await t.page.evaluate(async () => {
    const input = document.querySelector("[data-module=search] input"), times = [];
    for(const text of Array.from({ length: 10 }, (_, i) => i % 2 ? "session" : "session 1")){
      input.value = text;
      const begun = performance.now();
      input.oninput(); void document.body.offsetHeight;
      times.push(performance.now() - begun);
      await new Promise(done => setTimeout(done, 400));
    }
    return times.sort((a, b) => a - b)[5];
  });
  expect(median).toBeLessThan(500);
});

test("the directory comes next to the name again when only it is found again", async ({ stand }) => {
  const name = "we have a long session name for the page";
  const t = await stand({ ui: "groups", list: [[name, ["Site"], "web/frontend-and-something-else"], ["Texts", ["Site"], "library"]] });
  const gap = () => t.row(name).evaluate(row => row.querySelector(".tpath").classList.contains("hidden") ? null : Math.round(box(row.querySelector(".tpath .sought")).left - box(row.querySelector(".tname")).right));
  await t.$("[data-module=search] input").click(); await t.page.keyboard.type("web"); await t.idle();
  const found = await gap();
  expect(found).toBeGreaterThanOrEqual(0);
  await t.page.keyboard.press("Backspace"); await t.idle();
  expect(await gap(), "the name has the shorter word itself").toBe(null);
  await t.page.keyboard.type("b"); await t.idle();
  expect(await gap()).toBe(found);
});
