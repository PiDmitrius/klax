// keyboard.js — the on-screen keyboard of an iPhone, made up after the sources of WebKit and recordings of the screen.

// It comes and goes on a spring. It sets off 15 ms after the focus, and the page learns its size some 35 ms later. A tap
// on the page takes it away 38 ms after the field has lost the focus, its own ✓ 11 ms before that. A tap on the field is
// a focus at mousedown, the focus of the browser and a focus at click: Safari 26 obeys the first of them, later versions
// the last. Unless told not to scroll, iOS carries the page up to the field.
function keyboard({ keys, rule, width, height }){
  const view = Object.assign(new EventTarget(), { offsetTop: 0, pageTop: 0, offsetLeft: 0, pageLeft: 0, scale: 1, width, height });
  Object.defineProperty(window, "visualViewport", { value: view });
  const tell = (pan, height) => {
    const moved = view.pageTop !== pan;
    document.documentElement.style.translate = `0px ${-pan}px`;
    view.pageTop = view.offsetTop = pan; view.height = height;
    if(moved) view.dispatchEvent(new Event("scroll"));
    view.dispatchEvent(new Event("resize"));
  };
  const spring = t => (1 - (1 + .0233 * t) * Math.exp(-.0233 * t)) / (1 - (1 + .0233 * 400) * Math.exp(-.0233 * 400));
  let focused = 0, tapped = false;

  // show brings the keyboard or takes it away. With `pan` iOS has carried the page up.
  window.show = (on, pan) => {
    window.keysUp = on; window.panned = !!(on && pan);
    let bar = document.getElementById("keys");
    if(!bar){
      bar = document.createElement("div"); bar.id = "keys";
      bar.style.cssText = `position: fixed; inset: auto 0 0; z-index: 9999; height: ${keys}px; background: #bbbdc6; border-radius: 28px 28px 0 0; pointer-events: none; transform: translateY(100%)`;
      document.documentElement.append(bar);
    }
    const from = new DOMMatrix(getComputedStyle(bar).transform).f, to = on ? 0 : keys;
    for(const a of bar.getAnimations()) a.cancel();
    bar.style.transform = on ? "none" : "translateY(100%)";
    // In pieces, not with linear(): WebKit counts that by frames, and the movement of the page by the clock.
    const steps = Array.from({ length: 41 }, (_, i) => ({ transform: `translateY(${from + (to - from) * spring(i * 10)}px)` }));
    const way = bar.animate(steps, { duration: 400, id: "keys", fill: "backwards" });
    if(on) way.startTime = focused + 15;
    // The browser tells of the size at the beginning of a frame.
    setTimeout(() => requestAnimationFrame(() => {
      if(window.keysUp === on) tell(on && window.panned ? keys : 0, on ? height - keys : height);
    }), on ? 42 : 55);
    return way;
  };
  window.resizeKeys = size => {
    keys = size;
    document.getElementById("keys").style.height = size + "px";
    tell(0, height - size);
  };
  // enter puts the cursor into the field, leave is a tap on the page, check is ✓.
  window.enter = () => { document.getElementById("input").focus({ preventScroll: true }); show(true, false); };
  window.leave = () => { document.body.dispatchEvent(new PointerEvent("pointerup", { bubbles: true })); document.activeElement.blur(); };
  window.check = () => {
    const way = show(false);
    way.startTime = performance.now() + 1e6;
    setTimeout(() => { way.startTime = performance.now() - 11; document.activeElement.blur(); }, 11);
  };

  const calls = [], { focus } = HTMLElement.prototype, field = e => e.target.closest?.("input, textarea");
  HTMLElement.prototype.focus = function(options){ calls.push(!!options?.preventScroll); return focus.call(this, options); };
  addEventListener("mousedown", e => { calls.length = 0; tapped = !!field(e); }, true);
  addEventListener("mousedown", e => { if(field(e)) calls.push(false); });
  addEventListener("focus", e => { // before the page hears of it
    focused = performance.now();
    if(tapped && !window.keysUp && !e.target.readOnly) show(true);
  }, true);
  addEventListener("click", e => {
    if(tapped && !window.keysUp && document.activeElement === field(e)){ focused = performance.now(); show(true); }
    if(tapped && window.keysUp) window.panned = !(rule === "first" ? calls[0] : calls.at(-1));
    tapped = false;
  });
  addEventListener("blur", () => { if(window.keysUp) show(false).startTime = performance.now() + 38; }, true);
}

// eyes watch the keyboard, the field and the text, by the last message above the field.
function eyes(back){
  const header = document.querySelector("[data-module=chat]").previousElementSibling, head = header.querySelector(".layout-row") || header;
  const log = document.getElementById("log"), composer = document.getElementById("composer");
  if(back !== undefined) wheelTo(log.scrollHeight - log.clientHeight - back);
  const mark = all(".msg").filter(el => box(el).top < box(composer).top).at(-1);
  // WebKit tells the place of a moving element by the clock: the field is measured before and after the other one,
  // and the distance between them lies within these bounds.
  const from = (side, el, at) => {
    const values = [box(composer)[side]], place = box(el)[at];
    values.push(box(composer)[side]);
    return values.map(value => value - place).sort((a, b) => a - b);
  };
  // The place of a message is the sum of two movements, each by its own time. One of three measurements may be wrong.
  const surely = measure => [measure(), measure(), measure()].sort((a, b) => a - b)[1];
  window.look = () => {
    const keys = document.getElementById("keys"), near = mark.isConnected ? from("top", mark, "top") : null;
    const [low, high] = keys ? from("bottom", keys, "top") : [0, 0];
    return {
      gap: low > 0 ? -low : Math.max(0, -high), // between the field and the keyboard, below zero where it covers the field
      near, line: near && Math.round(10 * near[0]) / 10,
      head: Math.round(box(head).top), field: Math.round(box(composer).bottom), keys: keys ? Math.round(box(keys).top) : innerHeight,
      first: surely(() => Math.round(box(".msg").top)), top: Math.round(log.scrollTop), rest: Math.round(log.scrollHeight - log.clientHeight - log.scrollTop),
    };
  };
  window.film = [];
  const { port1, port2 } = new MessageChannel(); // its news come right after a frame
  port1.onmessage = () => film.push({ ...look(), ms: performance.now() });
  requestAnimationFrame(function step(){ port2.postMessage(0); requestAnimationFrame(step); });
}

// iphone gives a page of the stand the keyboard of an iPhone. `back` is how far above its end the chat is left.
export async function iphone(t, { keys = 370, rule = "last", back } = {}){
  const { page } = t, look = () => page.evaluate(() => look());
  const quiet = () => page.waitForFunction(() => !["app", "logwrap", "logcol", "composer", "keys"].some(id => document.getElementById(id)?.getAnimations().length)
    && !document.documentElement.getAnimations().length);
  // film returns what has been seen in every frame of `act` and after it, until all is in place.
  const film = async act => {
    await page.evaluate(() => { film.length = 0; });
    await act(); await t.wait(150); await quiet(); await t.wait(100);
    return page.evaluate(() => film.slice());
  };
  const watch = async (place = back) => { await page.evaluate(eyes, place); await t.wait(450); };
  const away = () => page.evaluate(() => leave());
  await page.addInitScript(keyboard, { keys, rule, ...page.viewportSize() });
  await t.reload(); await watch();
  return {
    look, quiet, film, away,
    rise: () => film(() => t.$("#input").tap()), fall: () => film(away), check: () => film(() => page.evaluate(() => check())),
    async reload(place){ await t.reload(); await watch(place); },
  };
}

// --- what a film tells ---

// shiver is how far the text has moved against the field.
export const shiver = film => {
  const near = film.map(frame => frame.near).filter(Boolean);
  return near.length ? Math.max(0, Math.max(...near.map(([low]) => low)) - Math.min(...near.map(([, high]) => high))) : NaN;
};
// sway is how far something has been from where it was.
export const sway = (film, what) => {
  const values = film.map(frame => frame[what]);
  return Math.max(...values) - Math.min(...values);
};
// comes tells how the text goes when the keyboard leaves: how far, whether after the field was in place, and whether straight there.
export const comes = film => {
  const tops = film.map(frame => frame.first), way = tops.at(-1) - tops[0], off = film.find(frame => frame.first !== tops[0]);
  return { way, after: !off || off.field === film.at(-1).field, straight: tops.every((top, i) => !i || Math.sign(way) * (top - tops[i - 1]) >= -1) };
};
// leap is the longest jump of the text between two frames, beyond the way of so many px per ms.
export const leap = (film, speed) => Math.max(0, ...film.slice(1).map((frame, i) => Math.abs(frame.first - film[i].first) - speed * (frame.ms - film[i].ms)));
