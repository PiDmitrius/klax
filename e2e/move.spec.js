// Pinned groups, folders and sessions stand first in their lists, in the order the reader gives them. The rest goes by its activity.
import { expect, LONG, test } from "./stand.js";

const open = async (stand, options) => {
  const t = await stand({ ui: "groups", ...options }), { page } = t, { mouse } = page;
  await t.openList();
  let now = BigInt(Date.now() + 60000) * 1000000n;
  const keys = list => list.locator(":scope > section:not(.leaving)").evaluateAll(sections => sections.map(el => el.dataset.group ?? el.dataset.path));
  return Object.assign(t, {
    active: () => ({ last_activity: String(++now) }),
    groups: () => keys(page.locator("#tabs")),
    folders: name => t.group(name).locator(":scope > .folder-rows > section"),
    paths: name => keys(t.group(name).locator(":scope > .folder-rows")),
    names: name => t.group(name).locator(".tab:not(.leaving) .tname").allInnerTexts(),
    head: item => (typeof item === "string" ? t.group(item) : item).locator(":scope > .folder-head button").first(),
    session: (group, name) => t.group(group).locator(".tab").filter({ has: page.locator(".tname", { hasText: name }) }).first(),
    pins: () => page.evaluate(() => Object.fromEntries(Object.entries(localStorage).filter(([key]) => key.endsWith(":pins")))),
    lifted: () => page.locator(".lifted").count(),
    async pin(item){
      const pin = (typeof item === "string" ? t.group(item) : item).locator(".pin").first();
      if(t.mobile) await pin.tap(); else { await pin.evaluate(pin => pin.scrollIntoView({ block: "nearest" })); await pin.locator("xpath=..").hover({ position: { x: 60, y: 12 } }); await pin.click(); await t.rest(); }
      await t.idle();
    },
    // drag carries an item by its handle so far down. `held` runs before the drop with the distance the item has to keep to the pointer.
    async drag(handle, by, { held, drop = true, lifts = true } = {}){
      await handle.scrollIntoViewIfNeeded();
      const rect = await handle.boundingBox(), x = rect.x + rect.width / 2, y = rect.y + rect.height / 2;
      await mouse.move(x, y); await mouse.down(); await mouse.move(x, y + 8 * Math.sign(by));
      expect(await t.lifted()).toBe(lifts ? 1 : 0);
      const offset = lifts && await t.offset(y + 8 * Math.sign(by));
      for(let i = 2; i <= 12; i++) await mouse.move(x, y + by * i / 12);
      if(held) await held(async () => expect(Math.abs(await t.offset(y + by) - offset)).toBeLessThan(1.5));
      if(drop){ await mouse.up(); await t.idle(); expect(await t.lifted()).toBe(0); }
    },
    offset: y => page.evaluate(y => { const el = document.querySelector(".lifted"); return box(el).top + el.offsetHeight * .01 - y; }, y), // it is drawn larger
  });
};

// Pinned groups and folders are a stack of their own, 8 px from the others. Sessions stand without a gap.
const evenly = async list => {
  const { inside, seams } = await list.evaluate(list => {
    const items = [...list.children], apart = (a, b) => a.matches("section.pinned") && !b.matches(".pinned"), gaps = { inside: new Set(), seams: new Set() };
    items.slice(1).forEach((el, i) => gaps[apart(items[i], el) ? "seams" : "inside"].add(near(box(el).top - box(items[i]).bottom, .1)));
    return { inside: [...gaps.inside], seams: [...gaps.seams] };
  });
  expect(inside.length).toBeLessThanOrEqual(1);
  expect(seams.filter(gap => gap !== 8)).toEqual([]);
};

test("a new pin goes below the others, and only pinned groups are moved, among themselves", async ({ stand }) => {
  const t = await open(stand);
  expect(await t.groups()).toEqual(["Site", "Work", "Home", ""]);
  await t.drag(t.head("Home"), -300, { lifts: false });
  await t.drag(t.session("Work", "Contract").locator(".tname"), -60, { lifts: false });
  await t.pin("Home");
  expect(await t.groups()).toEqual(["Home", "Site", "Work", ""]);
  await t.drag(t.head("Home"), 200, { lifts: false }); // the only one
  await t.pin("Work");
  expect(await t.groups()).toEqual(["Home", "Work", "Site", ""]);
  await evenly(t.$("#tabs"));
  await t.drag(t.head("Home"), 900);
  expect(await t.groups()).toEqual(["Work", "Home", "Site", ""]);
  await expect(t.head("Home"), "a drop does not fold").toHaveAttribute("aria-expanded", "true");
  await t.head("Home").click(); await t.idle();
  await expect(t.head("Home"), "a click does").toHaveAttribute("aria-expanded", "false");
  await t.head("Home").click(); await t.idle();
  await t.patch("Trip", t.active()); await t.patch("Notes", { groups: ["Garden"], ...t.active() }); await t.idle();
  expect(await t.groups(), "new activity moves only the others").toEqual(["Work", "Home", "Garden", "Site", ""]);
  expect(await t.names("Home")).toEqual(["Trip", "Repair"]);
  await t.drag(t.head("Home"), -60, { held: async inPlace => { await t.patch("Contract", { groups: ["Work", "Site"] }); await t.wait(400); await inPlace(); } });
});

test("sessions are pinned and moved within one list, and a drop does not open them", async ({ stand }) => {
  const t = await open(stand);
  await t.pin(t.session("Work", LONG)); await t.pin(t.session("Work", "Build"));
  expect(await t.names("Work")).toEqual([LONG, "Build", "Contract"]);
  expect(await t.names("Site"), "the other list of Build").toEqual(["Layout", "Texts", "Build"]);
  await evenly(t.group("Work").locator(".folder-rows"));
  await t.patch("Contract", t.active()); await t.idle();
  expect(await t.names("Work")).toEqual([LONG, "Build", "Contract"]);
  await t.drag(t.session("Work", LONG).locator(".tname"), 400);
  expect(await t.names("Work")).toEqual(["Build", LONG, "Contract"]);
  await expect(t.$(".tab.active .tname")).toHaveText("Layout");
  // A session in the hand goes with its group.
  await t.pin(t.session("Site", "Texts")); await t.pin(t.session("Site", "Layout"));
  await t.drag(t.session("Site", "Texts").locator(".tname"), 30, { held: async () => {
    await t.patch("Texts", t.active()); await t.wait(400);
    expect(await t.groups()).toEqual(["Site", "Work", "Home", ""]);
    expect(await t.lifted()).toBe(1);
  } });
});

test("pins outlive a reload, and a search keeps the places of what it hides", async ({ stand }) => {
  const t = await open(stand), search = async text => { await t.page.getByRole("searchbox").fill(text); await t.idle(); };
  for(const name of ["Work", "Home", "Без группы"]) await t.pin(name);
  expect(await t.groups()).toEqual(["Work", "Home", "", "Site"]);
  await t.reload();
  expect(await t.groups()).toEqual(["Work", "Home", "", "Site"]);
  await t.pin("Site"); await search("Build");
  expect(await t.groups()).toEqual(["Work", "Site"]);
  await t.drag(t.head("Work"), 300);
  expect(await t.groups()).toEqual(["Site", "Work"]);
  await search("");
  expect(await t.groups()).toEqual(["Site", "Home", "", "Work"]);
  await t.pin("Home");
  expect(await t.groups(), "without its pin a group goes by its activity").toEqual(["Site", "", "Work", "Home"]);
});

test("a pin is set with the keyboard and keeps the focus", async ({ stand, browserName }) => {
  const t = await open(stand), pin = t.group("Home").locator(".pin").first();
  await pin.focus(); await t.page.keyboard.press("Enter"); await t.idle();
  expect(await t.groups()).toEqual(["Home", "Site", "Work", ""]);
  await expect(pin).toBeFocused();
  await expect(pin).toHaveAttribute("title", "Открепить");
  await t.page.keyboard.press("Enter"); await t.idle();
  await expect(pin).toHaveAttribute("aria-label", "Закрепить «Home»");
  // The pin of a session comes with the focus of the keyboard and does not lose it.
  const row = t.session("Work", "Contract"), own = row.locator(".pin"), shown = () => own.evaluate(pin => getComputedStyle(pin).visibility);
  expect(await shown()).toBe("hidden");
  await t.page.keyboard.press("Tab"); await row.locator(".tname").focus(); await t.idle();
  expect(await shown()).toBe("visible");
  await t.page.keyboard.press(browserName === "webkit" ? "Alt+Tab" : "Tab");
  for(const label of ["Открепить «Contract»", "Закрепить «Contract»"]){
    await t.page.keyboard.press("Enter"); await t.idle();
    await expect(own).toHaveAttribute("aria-label", label);
    await expect(own).toBeFocused();
    expect(await shown()).toBe("visible");
  }
});

test("a pin of another window is kept, whatever is pinned or moved here", async ({ stand }) => {
  const t = await open(stand);
  const elsewhere = (list, key) => t.page.evaluate(([list, key]) => {
    const name = Object.keys(localStorage).find(key => key.endsWith(":groups:pins")), pins = new Map(JSON.parse(localStorage[name]));
    pins.set(list, [...pins.get(list) || [], key]);
    localStorage[name] = JSON.stringify([...pins]);
  }, [list, key]);
  await t.pin("Site"); await t.pin("Work"); await elsewhere(null, "Home"); await t.pin("Site");
  expect(await t.groups()).toEqual(["Work", "Home", "Site", ""]);
  await t.pin("Site");
  await t.drag(t.head("Site"), -500, { held: () => elsewhere(null, "") });
  expect(await t.groups()).toEqual(["Site", "Work", "Home", ""]);
  await expect(t.group("Без группы")).toHaveClass(/pinned/);
});

test("every view has pins of its own, and a folder is moved among the pinned ones of its group", async ({ stand }) => {
  const t = await open(stand);
  await t.pin("Home");
  await t.setView("Группы + Каталоги");
  await expect(t.page.locator("#tabs .pinned")).toHaveCount(0);
  const groups = await t.groups(), others = await t.paths("Site"), [a, b, c] = await t.paths("Work");
  await t.pin(t.folders("Work").last()); await t.pin(t.folders("Work").last());
  expect(await t.paths("Work")).toEqual([c, b, a]);
  await evenly(t.group("Work").locator(":scope > .folder-rows"));
  await t.drag(t.head(t.folders("Work").first()), 500);
  expect(await t.paths("Work")).toEqual([b, c, a]);
  expect([await t.groups(), await t.paths("Site")]).toEqual([groups, others]);
  await t.setView("Группы");
  expect(await t.groups()).toEqual(["Home", "Site", "Work", ""]);
});

test("a group put back and a button released outside of the page change nothing", async ({ stand }) => {
  const t = await open(stand), { mouse } = t.page;
  await t.pin("Site"); await t.pin("Work");
  const pins = await t.pins();
  await t.drag(t.head("Site"), 40, { drop: false });
  const { x, y, height } = await t.head("Site").boundingBox();
  await mouse.move(x + 60, y + height / 2 - 40); await mouse.up(); await t.idle();
  expect(await t.pins()).toEqual(pins);
  const at = await t.head("Site").boundingBox(), middle = at.y + at.height / 2;
  await mouse.move(at.x + 60, middle); await mouse.down();
  await t.group("Site").locator(".folder-head").first().dispatchEvent("pointermove", { clientX: at.x + 60, clientY: middle + 30, buttons: 0 });
  await mouse.move(at.x + 60, middle + 40);
  expect(await t.lifted()).toBe(0);
  await mouse.up();
});

// --- a long list ---

const NAMES = ["Site", "Work", "Home", "Group 1", "Group 2", "Group 3", "Group 4"];
const byPage = async (t, names) => { for(const name of names) await t.group(name).locator(".pin").first().evaluate(pin => pin.click()); await t.idle(); };

test("at an edge the list scrolls under the held group, as far as the pinned ones go", async ({ stand }) => {
  const t = await open(stand, { height: 480, extra: 8 }), { mouse } = t.page, list = t.$("#tabswrap");
  await byPage(t, NAMES);
  expect((await t.groups()).slice(0, -1)).toEqual(NAMES);
  const { x, y, height } = await t.head("Site").boundingBox(), wrap = await list.boundingBox();
  await mouse.move(x + 60, y + height / 2); await mouse.down();
  await mouse.move(x + 60, y + height / 2 + 20); await mouse.move(x + 60, wrap.y + wrap.height - 6);
  await expect.poll(async () => (await t.groups()).at(-2)).toBe("Site");
  const state = () => list.evaluate(list => [list.scrollTop, list.scrollHeight]);
  await expect.poll(async () => { const before = await state(); await t.wait(300); return String(await state()) === String(before); }).toBe(true);
  expect(await t.groups()).toEqual([...NAMES.slice(1), "Site", ""]);
  await mouse.move(x + 60, wrap.y + 4);
  await expect.poll(() => list.evaluate(list => list.scrollTop)).toBe(0);
  await t.frames();
  expect((await t.groups())[0]).toBe("Site");
  await mouse.up();
});

test("the list does not scroll beyond the pinned groups", async ({ stand }) => {
  const t = await open(stand, { height: 480, extra: 8 }), { mouse } = t.page, wrap = await t.$("#tabswrap").boundingBox();
  await byPage(t, ["Site", "Work"]);
  const { x, y, height } = await t.head("Site").boundingBox();
  await mouse.move(x + 60, y + height / 2); await mouse.down();
  await mouse.move(x + 60, y + height / 2 + 20); await mouse.move(x + 60, wrap.y + wrap.height - 6); await t.wait(1500);
  expect((await t.groups()).slice(0, 2)).toEqual(["Work", "Site"]);
  expect(await t.page.evaluate(() => box("#tabswrap").bottom - box(all("#tabs > section")[1]).bottom), "they stay in sight").toBeGreaterThan(-12);
  await mouse.up();
});

// The new order meets the neighbours on their way: right after the event each is where its former way has it. Chromium counts
// the place of a moving element by the last frame and WebKit by the clock, so it lies between the two.
test("the neighbours do not leap when the order changes on their way", async ({ stand }) => {
  const t = await open(stand), { mouse } = t.page;
  for(const name of ["Site", "Work", "Home"]) await t.pin(name);
  const { height: size } = await t.group("Site").boundingBox(), head = await t.head("Site").boundingBox(), x = head.x + 60, y = head.y + head.height / 2;
  await mouse.move(x, y); await mouse.down(); await mouse.move(x, y + 8);
  let turns = 0, moving = 0;
  for(const by of [size, 20, size, 20, size * 2, size]){
    const step = await t.page.evaluate(([x, y]) => {
      const others = all("#tabs > section:not(.lifted)"), list = document.getElementById("tabs"), order = () => [...list.children].map(el => el.dataset.group).join();
      const before = order(), ways = others.map(el => {
        const top = box(list).top + el.offsetTop, a = el.getAnimations().find(a => a.id === "slide");
        if(!a) return () => [top];
        const { currentTime, startTime } = a, from = new DOMMatrix(a.effect.getKeyframes()[0].transform).f, effect = new KeyframeEffect(null, null, a.effect.getTiming()), probe = new Animation(effect, null);
        const at = ms => { probe.currentTime = ms; return top + from * (1 - (effect.getComputedTiming().progress ?? 1)); };
        return now => [at(currentTime), at(startTime === null ? currentTime : now - startTime)];
      });
      const moving = document.getAnimations().some(a => a.id === "slide");
      document.querySelector(".lifted > .folder-head").dispatchEvent(new PointerEvent("pointermove", { clientX: x, clientY: y, buttons: 1 }));
      const tops = others.map(el => box(el).top), now = performance.now();
      const leaps = tops.map((top, i) => { const way = ways[i](now); return Math.max(Math.min(...way) - top, top - Math.max(...way)); });
      return { turned: order() !== before, moving, leap: Math.max(...leaps) };
    }, [x, y + by]);
    if(step.turned){ turns++; if(step.moving) moving++; expect(step.leap).toBeLessThan(.5); }
    await t.wait(90);
  }
  await mouse.up(); await t.idle();
  expect(turns).toBeGreaterThanOrEqual(5);
  expect(moving).toBeGreaterThanOrEqual(2);
  expect(await t.groups()).toEqual(["Work", "Site", "Home", ""]);
});

// --- a phone ---

test("a finger scrolls the list, and moves a pinned group after it has been held", async ({ stand, browserName }) => {
  const t = await open(stand, { mobile: true, extra: browserName === "chromium" ? 8 : 0 }), touch = await t.finger(), list = t.$("#tabswrap");
  const middle = async element => { const { x, y, width, height } = await element.boundingBox(); return { x: x + width / 2, y: y + height / 2 }; };
  const slide = async (from, by) => { for(let i = 1; i <= 10; i++){ await touch("touchMove", { x: from.x, y: from.y + by * i / 10 }); await t.frames(); } };
  const hold = async element => { const at = await middle(element); await touch("touchStart", at); await t.wait(550); return at; };
  const first = async () => (await t.groups()).slice(0, 3);
  for(const name of ["Site", "Work", "Home"]) await t.pin(name);
  const pins = await t.pins();
  if(browserName === "chromium"){ // only there a sent touch scrolls
    const at = await middle(t.head("Home"));
    await touch("touchStart", at); await slide(at, -220);
    expect(await t.lifted()).toBe(0);
    await touch("touchEnd"); await t.idle();
    expect(await list.evaluate(list => list.scrollTop)).toBeGreaterThan(100);
    await list.evaluate(list => { list.scrollTop = 0; }); await t.frames();
  }
  await hold(t.head("Site"));
  expect(await t.lifted()).toBe(1);
  await touch("touchEnd"); await t.idle();
  await expect(t.head("Site"), "a hold does not fold").toHaveAttribute("aria-expanded", "true");
  expect(await t.pins()).toEqual(pins);
  const { height } = await t.group("Site").boundingBox(), scrolled = await list.evaluate(list => list.scrollTop);
  await slide(await hold(t.head("Site")), height);
  expect(await list.evaluate(list => list.scrollTop), "the list stands still").toBe(scrolled);
  await expect(t.page.locator(".pulling")).toHaveCount(0);
  expect(await first()).toEqual(["Work", "Site", "Home"]);
  await touch("touchEnd"); await t.idle();
  expect(await first()).toEqual(["Work", "Site", "Home"]);
  await slide(await hold(t.head("Home")), -160);
  expect(await first()).not.toEqual(["Work", "Site", "Home"]);
  await touch("touchCancel"); await t.idle();
  expect(await first(), "a broken gesture puts it back").toEqual(["Work", "Site", "Home"]);
  await t.head("Site").tap(); await t.idle();
  await expect(t.head("Site"), "a tap folds").toHaveAttribute("aria-expanded", "false");
});

test("on a phone a held session is moved and not opened, and a pin out of sight takes no tap", async ({ stand }) => {
  const t = await open(stand, { mobile: true }), touch = await t.finger(), panel = t.page.locator(".panel-open");
  const row = name => t.session("Site", name), hold = async name => {
    const { x, y, width, height } = await row(name).locator(".tname").boundingBox(), at = { x: x + width / 2, y: y + height / 2 };
    await touch("touchStart", at); await t.wait(550);
    return at;
  };
  for(const name of ["Texts", "Build"]){ // the pin is in sight at the open session
    expect(await row(name).locator(".pin").evaluate(pin => getComputedStyle(pin).visibility)).toBe("hidden");
    const { x, y, height } = await row(name).boundingBox();
    await t.page.touchscreen.tap(x + 10, y + height / 2); await t.idle();
    await expect(panel).toHaveCount(0);
    await t.openList(); await t.pin(row(name));
  }
  expect(await t.names("Site")).toEqual(["Texts", "Build", "Layout"]);
  const at = await hold("Texts");
  expect(await t.lifted()).toBe(1);
  for(let i = 1; i <= 10; i++){ await touch("touchMove", { x: at.x, y: at.y + 8 * i }); await t.frames(); }
  await touch("touchEnd"); await t.idle();
  expect(await t.names("Site")).toEqual(["Build", "Texts", "Layout"]);
  await expect(panel).toHaveCount(1);
  await hold("Layout");
  expect(await t.lifted(), "without a pin it stays").toBe(0);
  await touch("touchCancel");
});
