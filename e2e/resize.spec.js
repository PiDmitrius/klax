// A window of another size, a turned phone: the text wraps anew, and the first line in sight stays where it stood.
import { iphone } from "./keyboard.js";
import { expect, numbered, test, turn } from "./stand.js";

const fill = (t, name, first = 1) => t.tell(name, [0, 1, 2, 3].map(i => turn(i + 1, "done", [numbered(14, first + i)])));
const resize = async (t, width, height) => { await t.page.setViewportSize({ width, height }); await t.wait(200); await t.frames(); };
const TURNS = [[852, 393], [393, 852], [852, 393], [393, 852]], SIZES = [[900, 800], [700, 500], [1000, 700], [1280, 800]];

// watch notes where the word stands in every painted frame. An IntersectionObserver counts it last, after all that the page
// corrects. A reading by a timer lays the page out itself, and in WebKit it sees what has never been on the screen.
const watch = (t, word) => t.page.evaluate(word => {
  const mark = document.createElement("span"), root = document.getElementById("logwrap");
  wrapWord(word, mark);
  window.painted = [];
  requestAnimationFrame(function frame(){
    if(!window.painted) return;
    const eye = new IntersectionObserver(([entry]) => { eye.disconnect(); window.painted?.push(Math.round(entry.boundingClientRect.top - entry.rootBounds.top)); }, { root });
    eye.observe(mark);
    requestAnimationFrame(frame);
  });
}, word);
const painted = t => t.page.evaluate(() => { const { painted } = window; window.painted = null; return painted; });
const expectStill = (places, top) => {
  expect(places.length).toBeGreaterThan(9);
  expect(places.filter(place => Math.abs(place - top) > 1)).toEqual([]);
};

const SCREENS = [["classic", false, 1.5], ["groups", false, 1], ["classic", true, 1], ["groups", true, 3]];
for(const [ui, mobile, scale] of SCREENS) test(`the line stays in every frame of a resize: ${ui}${mobile ? ", a phone" : ""}, ${scale}x`, async ({ stand }) => {
  const t = await stand({ ui, mobile, scale });
  fill(t, "Layout"); await t.reload();
  for(const share of [.3, .62]){
    await t.readAt(share);
    const [word, top] = await t.page.evaluate(() => firstWord());
    await watch(t, word);
    for(const size of mobile ? TURNS : SIZES){
      await resize(t, ...size);
      expect(Math.abs(await t.page.evaluate(word => wordAt(word), word) - top), size.join("×")).toBeLessThanOrEqual(1);
    }
    expectStill(await painted(t), top);
    expect(await t.page.evaluate(() => firstWord())).toEqual([word, top]);
  }
});

test("the line stays while a corner of the window is dragged", async ({ stand }) => {
  const t = await stand({ ui: "groups" });
  fill(t, "Layout"); await t.reload();
  await t.readAt(.4);
  const [word, top] = await t.page.evaluate(() => firstWord()), way = Array.from({ length: 25 }, (_, i) => 1280 - 30 * i);
  await watch(t, word);
  const drag = async widths => { for(const width of widths) await t.page.setViewportSize({ width, height: 480 + (width >> 2) }); await t.wait(200); await t.frames(); };
  await drag(way);
  expect(Math.abs(await t.page.evaluate(word => wordAt(word), word) - top)).toBeLessThanOrEqual(1);
  await drag(way.reverse());
  expectStill(await painted(t), top);
  expect(await t.page.evaluate(() => firstWord())).toEqual([word, top]);
});

for(const [ui, mobile] of [["classic"], ["groups"], ["groups", true]]) test(`a chat at its end stays there: ${ui}${mobile ? ", a phone" : ""}`, async ({ stand }) => {
  const t = await stand({ ui, mobile });
  fill(t, "Layout"); await t.reload();
  const rest = () => t.page.evaluate(() => rest());
  expect(await rest()).toBe(0);
  for(const size of mobile ? TURNS.slice(0, 3) : SIZES){ await resize(t, ...size); expect(await rest(), size.join("×")).toBe(0); }
  await t.readAt(.5); await resize(t, mobile ? 393 : 900, 700);
  expect(await rest(), "and one in the middle does not come there").toBeGreaterThan(1000);
});

for(const [what, ui, mobile, from, to, back] of [
  ["a phone", "groups", true, [852, 393], [393, 852], 150],
  ["a tablet", "classic", true, [1366, 1024], [1024, 1366], 150],
  ["a taller window", "groups", false, [1400, 700], [1400, 1000], 150],
  ["the header fits in the margin", "groups", false, [1400, 700], [1900, 700], 25],
]) test(`a line near the end goes to the end and comes back: ${what}`, async ({ stand }) => {
  const t = await stand({ ui, mobile });
  fill(t, "Layout"); await t.reload(); await resize(t, ...from);
  await t.page.evaluate(back => wheelTo(document.getElementById("log").scrollTop - back), back); await t.wait(400);
  const before = await t.page.evaluate(() => firstWord());
  await resize(t, ...to);
  expect(await t.page.evaluate(() => rest())).toBe(0);
  await resize(t, ...from);
  expect(await t.page.evaluate(() => [firstWord(), rest()])).toEqual([before, back]);
});

test("a session left at another width opens at the same line, one left at its end at the end", async ({ stand }) => {
  const t = await stand({ ui: "classic", mobile: true }), open = async name => { await t.row(name).tap(); await t.idle(); await t.wait(300); };
  fill(t, "Layout"); fill(t, "Texts", 5); await t.reload();
  await t.readAt(.3);
  const [word, top] = await t.page.evaluate(() => firstWord());
  await open("Texts"); await resize(t, 852, 393); await open("Layout");
  expect(Math.abs(await t.page.evaluate(word => wordAt(word), word) - top)).toBeLessThanOrEqual(2);
  await open("Texts");
  expect(await t.page.evaluate(() => rest())).toBe(0);
  await open("Layout"); await resize(t, 393, 852); await open("Texts");
  expect(await t.page.evaluate(() => rest())).toBe(0);
});

test("a session chosen while the sidebar is on its way opens at its line", async ({ stand }) => {
  const t = await stand({ ui: "groups", width: 1000 }), open = async name => { await t.row(name).click(); await t.idle(); await t.wait(250); };
  fill(t, "Layout"); fill(t, "Texts", 5); await t.reload();
  await open("Texts"); await t.readAt(.3);
  const [word, top] = await t.page.evaluate(() => firstWord());
  await open("Layout"); await t.$("[data-module=toggle]").click(); await t.wait(700);
  await t.page.evaluate(async () => {
    document.querySelector("[data-module=toggle]").click(); await new Promise(done => setTimeout(done, 150));
    all(".tab").find(tab => tab.textContent.includes("Texts")).click();
  }); await t.wait(900);
  expect(Math.abs(await t.page.evaluate(word => wordAt(word), word) - top)).toBeLessThanOrEqual(2);
  await open("Layout"); await t.$("#input").fill("one\ntwo\nthree\nfour");
  await open("Texts"); await t.readAt(.4); await t.wait(200);
  await open("Layout");
  expect(await t.page.evaluate(() => rest()), "at its end over a high draft").toBe(0);
  await resize(t, 800, 700);
  expect(await t.page.evaluate(() => rest())).toBe(0);
});

// The keyboard turns with the phone. The page hears of it in the frame of the new size or later.
for(const late of [false, true]) for(const atEnd of [false, true]) test(`a phone is turned with its keyboard: ${atEnd ? "the end of the chat" : "the line"} stays${late ? ", the keyboard tells later" : ""}`, async ({ stand }) => {
  const t = await stand({ ui: "groups", mobile: true });
  fill(t, "Layout");
  const phone = await iphone(t);
  if(!atEnd) await t.readAt(.4);
  await t.$("#input").tap(); await t.wait(600); await phone.quiet(); await t.wait(300);
  const [word, top] = await t.page.evaluate(() => firstWord());
  await t.page.evaluate(late => addEventListener("resize", () => {
    visualViewport.width = innerWidth; visualViewport.height = innerHeight - (innerWidth > innerHeight ? 190 : 370);
    const tell = () => visualViewport.dispatchEvent(new Event("resize"));
    if(late) setTimeout(tell, 40); else tell();
  }), late);
  for(const [width, height, keys] of [[852, 393, 190], [393, 852, 370]]){
    await resize(t, width, height);
    expect(await t.page.evaluate(([word, atEnd]) => ({
      place: atEnd ? rest() : wordAt(word), covered: innerHeight - Math.round(box("#composer").bottom),
      moving: ["logwrap", "logcol", "composer"].flatMap(id => document.getElementById(id).getAnimations()).length,
    }), [word, atEnd])).toEqual({ place: atEnd ? 0 : top, covered: keys, moving: 0 });
  }
});
