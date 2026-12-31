// stand.js — the page of klax in a browser, on made-up answers of its server.
import { existsSync, readFileSync } from "node:fs";
import { randomBytes, randomUUID } from "node:crypto";
import { test as base, expect } from "@playwright/test";
import { PNG } from "pngjs";
import { freeze } from "./freeze.js";

export { expect };
export const UI = "/ui"; // the files of the page
const id = () => randomBytes(4).toString("hex");
const POLICY = { request_ms: 10000, retry_min_ms: 625, retry_max_ms: 5000, sync_ms: 250, attach_bytes: 63 << 20 };
const START = BigInt(Date.now()) * 1000000n, BACKEND_ID = randomUUID();

export const LONG = "Third quarter report for the whole team"; // no list has room for it
// Sessions as [name, groups, directory], the latest first. The first one is open.
export const SESSIONS = [
  ["Layout", ["Site"], "studio"],
  ["Texts", ["Site"], "library"],
  ["Build", ["Work", "Site"], "studio"],
  [LONG, ["Work"], "library"],
  ["Contract", ["Work"], "papers"],
  ["Repair", ["Home"], "papers"],
  ["Trip", ["Home"], "library"],
  ["Notes", [], "papers"],
  ["Drafts", [], "studio"],
];

const TALK = [
  ["What is going on today?", "Two sessions are at work. **Build** checks the changes, and in **Layout** the page is tried on a phone."],
  ["Where do I find new answers?", "Open the list of sessions and press the envelope. It leaves the sessions with unread messages."],
  ["How is the sidebar arranged?", "Sessions are gathered by their directories. An arrow is on the left of a folder, a button for a new session on the right."],
  ["What does the search look at?", "Both the name of a session and the path of its directory. The open conversation stays on the screen."],
  ["Can the groups be moved?", "Yes. Drag a group by its header. On a phone hold the finger first."],
];

// long is a text of so many paragraphs.
export const long = (paragraphs, words = 60) => Array.from({ length: paragraphs }, (_, i) => `Paragraph ${i}. ` + "words ".repeat(words)).join("\n\n");

// numbered is a text of so many paragraphs, each word with a number of its own.
export const numbered = (paragraphs, first = 1) => Array.from({ length: paragraphs }, (_, i) =>
  Array.from({ length: 40 }, (_, j) => "w" + (first * 10000 + i * 100 + j)).join(" ")).join("\n\n");

// turn is a question with its answer: `blocks` are texts of the agent or whole blocks.
const TIME = "2026-01-02T03:04:05Z";
export const turn = (seq, state, blocks, head) => ({
  key: "t:" + seq, ord: String(seq),
  head: { role: "user", turn_seq: seq, text: "Question " + seq, state, read: true, time: TIME, ...head },
  blocks: blocks.map(block => ({ time: TIME, ...typeof block === "string" ? { role: "assistant", text: block } : block })),
});

const conversation = (length, shift) => Array.from({ length }, (_, i) => {
  const [text, answer] = TALK[(i + shift) % TALK.length];
  return turn(i + 1, "done", [answer], { text, ctx_used: 18900 + 3600 * i, ctx_window: 258400, model_used: "gpt-5.5" });
});

// strangers counts the points of a picture that are not of the colour.
export const strangers = (picture, color) => {
  const { data } = PNG.sync.read(picture);
  let count = 0;
  for(let i = 0; i < data.length; i += 4) if(color.some((value, k) => Math.abs(value - data[i + k]) > 2)) count++;
  return count;
};

// tools are what the tests measure with inside the page.
function tools(){
  window.all = selector => Array.from(document.querySelectorAll(selector));
  window.box = el => (typeof el === "string" ? document.querySelector(el) : el).getBoundingClientRect();
  window.middle = el => (box(el).left + box(el).right) / 2;
  window.near = (value, step = .5) => Math.round(value / step) * step;
  // wheelTo scrolls the chat to a place, as a wheel does.
  window.wheelTo = top => {
    const log = document.getElementById("log");
    log.dispatchEvent(new WheelEvent("wheel", { deltaY: top - log.scrollTop, bubbles: true }));
    log.scrollTop = top;
  };
  // rest is how far the chat is from its end.
  window.rest = () => { const log = document.getElementById("log"); return Math.round(log.scrollHeight - log.clientHeight - log.scrollTop); };
  // below is how far an element is from the top of the chat.
  window.below = el => box(el).top - box("#logwrap").top;
  window.paragraphs = () => all("#logcol .body p");
  // readFrom scrolls the chat to a paragraph of its texts.
  window.readFrom = (index, top = 5) => wheelTo(document.getElementById("log").scrollTop + below(paragraphs()[index]) - top);
  // place is the paragraph being read and where it stands.
  window.place = () => {
    const el = paragraphs().find(p => below(p) + box(p).height > 4);
    return [el.textContent.split(".")[0], Math.round(below(el))];
  };
  // firstWord is the first word in sight of a numbered text and where it stands, wordAt tells where a word stands now.
  const find = accept => {
    const walk = document.createTreeWalker(document.getElementById("logcol"), NodeFilter.SHOW_TEXT), range = new Range();
    while(walk.nextNode()){
      const node = walk.currentNode;
      if(!node.parentElement.closest(".body")) continue;
      for(const { 0: word, index } of node.data.matchAll(/w\d+/g)){
        range.setStart(node, index); range.setEnd(node, index + word.length);
        if(accept(word, range)) return [word, Math.round(below(range)), range];
      }
    }
  };
  window.firstWord = () => find((_, range) => below(range) + box(range).height > 1).slice(0, 2);
  window.wordAt = wanted => find(word => word === wanted)[1];
  window.wrapWord = (wanted, el) => find(word => word === wanted)[2].surroundContents(el);
}

// activity is the time of a session that has just had something.
export const activity = () => String(BigInt(Date.now() + 60000) * 1000000n);

class Stand {
  errors = []; posts = [];
  held = new Map(); // answers held back, by path
  talks = new Map(); // conversations, by klax_id
  turns = Infinity; // how many turns the server gives at a time
  readOnly = false;
  system = { version: "0.0.1", uptime_sec: 31629, home: "/home/demo" };
  releases = [];
  cursor = id() + ".1";
  #changes; #next = Promise.withResolvers(); #offline = false; #idle;

  constructor(context, page, { ui, mobile, viewport, list, extra, read, files, root }){
    Object.assign(this, { context, page, ui, mobile, viewport, files, root });
    this.sessions = list.map(([name, groups, directory], i) => ({
      name, klax_id: id(), groups, active: i === 0, busy: i === 2, queued: 0, unread: i === 3 ? 4 : 0, read_pos: i ? "100.0" : read,
      backend: "codex", cwd: "/work/" + directory, last_activity: String(START - BigInt(i)),
    }));
    for(let i = 0; i < extra; i++) this.sessions.push({
      ...this.sessions[8], klax_id: id(), name: "Session " + (i + 1), groups: ["Group " + (1 + i % 4)],
      cwd: "/work/dir" + i % 4, last_activity: String(START - BigInt(100 + i)),
    });
    this.sessions.forEach((session, i) => this.talks.set(session.klax_id, conversation(i % 2 ? 4 : 9, i)));
    page.setDefaultTimeout(30000);
    page.on("pageerror", e => this.errors.push(e.stack));
    page.on("console", message => {
      if(!["error", "warning"].includes(message.type()) || this.#offline) return;
      // Of a failed request the browser writes itself, and of one for changes late, when the connection is back.
      if(/^Failed to load resource/.test(message.text()) || /manifest|\/api\/changes/.test(message.location().url + message.text())) return;
      this.errors.push(message.text());
    });
    page.on("request", r => {
      if(r.method() !== "POST" || r.url().endsWith("/api/changes")) return;
      this.posts.push([new URL(r.url()).pathname.slice(root.length), /json/.test(r.headers()["content-type"]) ? r.postDataJSON() : null]);
    });
  }

  // --- the server ---

  async answer(route){
    const request = route.request(), url = new URL(request.url());
    if(["blob:", "about:"].includes(url.protocol)) return route.continue();
    if(url.origin !== "http://localhost") return route.abort();
    if(!url.pathname.startsWith(this.root + "/")){ this.errors.push(url.pathname); return route.abort(); }
    const path = url.pathname.slice(this.root.length);
    if(this.held.has(path)) await this.held.get(path).promise;
    const json = json => route.fulfill({ json }), done = () => route.fulfill({ status: 204 });
    const asked = url.searchParams.get("klax_id"), find = klax_id => this.sessions.find(s => s.klax_id === klax_id);
    switch(path){
    case "/": return route.fulfill({ contentType: "text/html; charset=utf-8", body: readFileSync(this.files + "/index.html", "utf8")
      .replaceAll("__KLAX_UI_TITLE__", "klax").replace("__KLAX_REQUEST_POLICY__", JSON.stringify(POLICY)) });
    case "/api/auth": return json({ user: "demo", read_only: this.readOnly });
    case "/api/state": return json({ at: this.cursor, system: this.system, sessions: this.sessions });
    case "/api/system": return json({ version: this.system.version, platform: "linux/amd64", started_at: "2026-01-02T03:04:05Z", uptime_sec: this.system.uptime_sec, cpu_time_sec: 72,
      rss_bytes: 48e6, rss_peak_bytes: 61e6, update: { source_dir: "/home/demo/klax", releases: this.releases } });
    case "/api/transcript": {
      const to = parseFloat(url.searchParams.get("to") || Infinity), older = (this.talks.get(asked) || []).filter(({ ord }) => ord < to);
      const groups = older.slice(-this.turns);
      return json({ at: this.cursor, from: groups[0]?.ord, more: groups.length < older.length, groups });
    }
    case "/api/changes":
      if(this.#offline) return route.abort();
      if(request.postDataJSON().nowait) return json({ at: this.cursor, events: [] });
      clearTimeout(this.#idle);
      this.#changes = route; this.#next.resolve();
      this.#idle = setTimeout(() => this.#deliver([]), POLICY.request_ms / 2).unref();
      return;
    case "/api/settings": {
      if(request.method() === "GET") return json(this.settings(find(asked)));
      const { klax_id, ...tab } = request.postDataJSON(), session = Object.assign(find(klax_id), tab);
      await json(this.settings(session));
      return this.send([{ klax_id, tab }]);
    }
    case "/api/new": {
      const { name = "", groups = [], cwd } = request.postDataJSON();
      const session = { klax_id: id(), name, groups, busy: false, queued: 0, unread: 0, read_pos: "0.0", backend: "codex", cwd,
        last_activity: String(START + BigInt(this.sessions.length)) };
      this.sessions.push(session); this.talks.set(session.klax_id, []);
      await json({ klax_id: session.klax_id });
      return this.send([{ klax_id: session.klax_id, tab: session }, this.order()]);
    }
    case "/api/close":
      this.sessions.splice(this.sessions.indexOf(find(request.postDataJSON().klax_id)), 1);
      await done();
      return this.send([this.order()]);
    case "/api/send": case "/api/read": case "/api/reorder": return done();
    }
    if(existsSync(this.files + path)) return route.fulfill({ path: this.files + path });
    this.errors.push(path);
    return route.abort();
  }

  settings(session){
    return {
      klax_id: session?.klax_id || "", name: session?.name || "", backend: "codex", backend_locked: !!session, cwd_locked: !!session, busy: !!session?.busy,
      backends: [{ value: "codex", label: "Codex" }, { value: "claude", label: "Claude" }],
      models: Array.from({ length: 6 }, (_, i) => ({ value: "m" + i, label: "Model " + i, default: !i, think_levels: ["low", "high"] })),
      model_requested: session?.model_requested || "", think: "", groups: session?.groups || [], cwd: session?.cwd || "/work/papers",
      ...session && { model_used: "gpt-5.5", backend_id: BACKEND_ID },
    };
  }

  order(){ return { tabs: this.sessions.map(s => s.klax_id) }; }

  #takePoll(){
    clearTimeout(this.#idle);
    const route = this.#changes;
    this.#changes = null; this.#next = Promise.withResolvers();
    return route;
  }

  #deliver(events){
    return this.#takePoll().fulfill({ json: { at: this.cursor, events } }).catch(() => {}); // the page may be gone
  }

  // send delivers events and waits until the page has taken them.
  async send(events){
    if(!this.#changes) await this.#next.promise;
    let [epoch, seq] = this.cursor.split(".");
    events = events.map(event => ({ ...event, seq: ++seq }));
    const cursor = this.cursor = epoch + "." + seq;
    const taken = this.page.waitForRequest(r => r.url().endsWith("/api/changes") && r.postDataJSON().after === cursor);
    await this.#deliver(events);
    await taken;
  }

  // patch changes what the list shows of a session.
  patch(name, tab){
    const session = Object.assign(this.byName(name), tab);
    return this.send([{ klax_id: session.klax_id, tab }]);
  }

  // resync tells the page that it has missed something and has to ask for everything anew.
  async resync(){
    if(!this.#changes) await this.#next.promise;
    await this.#takePoll().fulfill({ json: { at: this.cursor, resync: true } });
  }

  // restart is a new process of the service: it has other cursors and has just begun.
  restart(system){
    this.cursor = id() + ".1";
    Object.assign(this.system, { uptime_sec: 1, startup: "started" }, system);
    return this.resync();
  }

  // hold keeps the answers of a path back until the returned function is called.
  hold(path){
    const gate = Promise.withResolvers();
    this.held.set(path, gate);
    return () => { this.held.delete(path); gate.resolve(); };
  }

  // disconnect and connect are what a change of the network does.
  async disconnect(){
    if(!this.#changes) await this.#next.promise;
    this.#offline = true;
    await this.#takePoll().abort();
  }
  connect(){
    this.#offline = false;
    return this.page.evaluate(() => dispatchEvent(new Event("online")));
  }

  // tell gives a session its conversation. The page has it after a reload or on the first visit.
  tell(name, turns){
    const { klax_id } = this.byName(name);
    this.talks.set(klax_id, turns);
    return klax_id;
  }
  sent(path){ return this.posts.filter(([sent]) => sent === path).map(([, body]) => body); }

  // --- the page ---

  byName(name){ return this.sessions.find(s => s.name === name); }
  $(selector){ return this.page.locator(selector).first(); }
  row(name){ return this.page.locator(".tab:not(.leaving)").filter({ hasText: name }).first(); }
  group(name){ return this.page.locator("#tabs > section").filter({ has: this.page.locator(":scope > .folder-head", { hasText: name }) }).first(); }

  async setView(label){
    await this.$("#sysbtn").click(); await this.idle();
    await this.$("#viewbtn").click();
    await this.page.locator("#viewmenu .sselect-opt").getByText(label, { exact: true }).click(); await this.idle();
    await this.page.keyboard.press("Escape"); await this.idle();
  }

  // readAt scrolls the chat to a part of its height and waits until the page has noted the place. Without `rest` the chat
  // goes on being scrolled till it gets another width: a slow machine would let it come to rest before that.
  async readAt(share, rest = true){
    await this.page.evaluate(([share, rest]) => {
      const log = document.getElementById("log"), { clientWidth } = log;
      wheelTo(Math.round((log.scrollHeight - log.clientHeight) * share));
      const scrolling = !rest && setInterval(() => { if(log.clientWidth === clientWidth) log.dispatchEvent(new Event("scroll")); else clearInterval(scrolling); }, 20);
    }, [share, rest]);
    if(rest) await this.wait(350); else await this.frames(1);
  }

  // unread is how far the line of the unread is from the top of the chat, NaN without one: no comparison holds for that.
  unread(){ return this.page.evaluate(() => { const line = document.querySelector(".readline"); return line ? Math.round(below(line)) : NaN; }); }

  wait(ms){ return new Promise(done => setTimeout(done, ms)); }
  frames(count = 2){ return this.page.evaluate(async n => { while(n--) await new Promise(done => requestAnimationFrame(done)); }, count); }

  // idle waits until nothing moves any more.
  async idle(){
    const { page } = this;
    await this.frames(3);
    await page.waitForFunction(() => !finite().length && !document.querySelector(".ghost, .leaving, #tabs > .tab[inert], .notify"), null, { timeout: 12000 });
    await this.wait(60);
    await page.waitForFunction(() => !finite().length);
    await this.frames(2);
  }

  // steady returns what `look` sees once the chat has come to rest.
  async steady(look){
    let before, now;
    do {
      before = now;
      await this.wait(300);
      await this.page.waitForFunction(() => !document.getElementById("logcol").getAnimations({ subtree: true }).some(a => a.effect.getComputedTiming().iterations < Infinity));
      now = await look();
    } while(JSON.stringify(now) !== JSON.stringify(before));
    return now;
  }

  async reload(){
    // Let navigation cancel the held poll. A reply during unload starts a fetch WebKit rejects.
    if(!this.#changes) await this.#next.promise;
    this.#takePoll();
    await this.page.reload();
    await this.page.locator(".msg").last().waitFor();
    await this.idle();
  }

  async press(element, times = 1){
    if(!this.mobile) return element.click({ clickCount: times });
    for(let i = 0; i < times; i++) await element.tap();
  }

  // openList brings the list of sessions of a phone onto the screen.
  async openList(){
    if(!this.mobile || this.ui === "classic") return;
    await this.$("[data-module=toggle]").tap(); await this.idle();
  }

  // finger returns what sends the touches of one finger. Playwright itself has only taps, for WebKit this goes past its public interface.
  async finger(){
    if(this.context.browser().browserType().name() === "chromium"){
      const devtools = await this.context.newCDPSession(this.page);
      return (type, point) => devtools.send("Input.dispatchTouchEvent", { type, touchPoints: point ? [point] : [] });
    }
    const session = this.page._connection.toImpl(this.page).delegate._pageProxySession;
    let last;
    return (type, point) => { last = point || last; return session.send("Input.dispatchTouchEvent", { type, modifiers: 0, touchPoints: [{ ...last, id: 1 }] }); };
  }

  // rest takes the pointer off everything that reacts to it.
  async rest(){ if(!this.mobile) await this.page.mouse.move(this.viewport.width - 3, this.viewport.height / 2); }
  picture(){ return this.page.screenshot({ caret: "hide" }); }
}

async function openStand(browser, {
  ui = "groups-folders", theme = "light",
  mobile = false, width = mobile ? 393 : 1280, height = mobile ? 852 : 800, scale = 1,
  list = SESSIONS, extra = 0, // the sessions, and how many more of them
  read = "100.0", // how far the open one has been read
  bare = false, // the page runs at its own speed, without freeze.js
  files = UI, root = "", // another ui_static, a path it is served under
} = {}){
  const viewport = { width, height };
  const context = await browser.newContext({ viewport, deviceScaleFactor: scale, isMobile: mobile, hasTouch: mobile, locale: "ru-RU" });
  const page = await context.newPage(), stand = new Stand(context, page, { ui, mobile, viewport, list, extra, read, files, root });
  await page.route("**/*", route => stand.answer(route));
  await page.addInitScript(tools);
  if(!bare) await page.addInitScript(freeze);
  await page.addInitScript(theme => localStorage.setItem("klax_theme2", theme), theme);
  // WebKit draws the grey flash of a tap itself, and on a busy machine it comes late, into another picture.
  await page.addInitScript(() => addEventListener("DOMContentLoaded", () => {
    const style = document.createElement("style");
    style.textContent = "*{-webkit-tap-highlight-color:transparent!important}";
    document.head.append(style);
  }));
  await page.goto(`http://localhost${root}/?ui=${ui}#login=${id()}`);
  await page.locator(".msg.assistant").last().waitFor();
  await page.evaluate(() => document.fonts.ready);
  if(!bare) await stand.idle();
  return stand;
}

// `stand` opens the page with the given options. A page that has logged an error fails its test.
export const test = base.extend({
  stand: async ({ browser }, use) => {
    const opened = [];
    await use(async options => {
      const stand = await openStand(browser, options);
      opened.push(stand);
      return stand;
    });
    for(const { context } of opened) await context.close();
    expect(opened.flatMap(stand => stand.errors), "errors of the page").toEqual([]);
  },
});
