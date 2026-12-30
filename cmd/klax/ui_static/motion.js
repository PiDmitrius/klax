// What changes on the screen starts from its present look and flows into the next one.
// A repeated change turns back from where the first one has got to.
export const MOTION_MS = 250;
const timing = {duration: MOTION_MS, easing: "ease-in-out"};

// sight tells of an element in a list, or of its way to another place, whether any of it is on the screen.
// In a changing list its place is the one `seen` before. What is out of sight changes at once.
export function sight(list, seen = []){
  const {left, top, right, bottom} = list.getBoundingClientRect(), places = new Map(seen.map(({el, box}) => [el, box]));
  const x = [Math.max(left, 0), Math.min(right, innerWidth)], y = [Math.max(top, 0), Math.min(bottom, innerHeight)];
  return (el, to) => {
    const from = places.get(el) || el.getBoundingClientRect(), {left, top, right, bottom} = to || from;
    return Math.max(from.right, right) > x[0] && Math.min(from.left, left) < x[1]
      && Math.max(from.bottom, bottom) > y[0] && Math.min(from.top, top) < y[1];
  };
}

// Where an element is on the screen and within its list. A list is measured once.
function placing(){
  const lists = new Map();
  return el => {
    const box = el.getBoundingClientRect(), list = el.parentNode;
    if(!lists.has(list)) lists.set(list, list.getBoundingClientRect());
    const {left, top} = lists.get(list);
    return {box, x: box.left - left, y: box.top - top, width: box.width};
  };
}
const running = (el, id) => el.getAnimations().filter(a => a.id === id);
// At its very start an animation would turn back from the other end.
const reverse = a => { a.currentTime ||= 1; a.reverse(); };

// places remembers where elements are and stops their slides. Once the lists have changed, slide moves
// the elements from there to where they have got. One caught on its way keeps its place in the pile.
export function places(els){
  const own = new Set(els), place = placing();
  const ways = document.getAnimations().filter(a => a.id === "slide" && own.has(a.effect.target));
  const caught = new Set(ways.map(a => a.effect.target));
  const seen = els.map((el, i) => ({el, ...place(el), zIndex: caught.has(el) ? Number(getComputedStyle(el).zIndex) || i + 1 : "auto"}));
  for(const a of ways) a.cancel();
  return seen;
}
export function slide(seen, inSight = () => true){
  const play = {duration: MOTION_MS, easing: "ease-out", id: "slide"}, place = placing();
  const moves = seen.filter(was => was.el.isConnected).map(was => [was, place(was.el)]).filter(([was, now]) => inSight(was.el, now.box));
  for(const [{el, x, y, width, zIndex}, now] of moves){
    if(Math.hypot(x - now.x, y - now.y) > .1)
      el.animate([{transform: `translate(${x - now.x}px, ${y - now.y}px)`, zIndex}, {transform: "none", zIndex}], play);
    // The box takes its new width while the margin keeps the neighbours in their final places.
    if(Math.abs(width - now.width) > .1)
      el.animate([{width: width + "px", marginRight: now.width - width + "px"}, {width: now.width + "px", marginRight: "0px"}], play);
  }
}

// move puts an element before `at` in its list. What CSS plays there goes on, and the changes that follow
// play from the present look. insertBefore alone drops both. Safari has no moveBefore, and Chromium
// leaves the last one in a list with a stale style after it.
export function move(el, list, at){
  const {marginBlock, paddingBlock} = getComputedStyle(el); // they depend on the place in the list
  const plays = el.getAnimations({subtree: true})
    .filter(a => a.animationName || a.transitionProperty && !(a.effect.target === el && /^(margin|padding)/.test(a.transitionProperty)))
    .map(({effect, animationName, currentTime}) => ({effect, animationName, currentTime}));
  list.insertBefore(el, at);
  Object.assign(el.style, {marginBlock, paddingBlock});
  const again = el.getAnimations({subtree: true}); // settles the look as well
  Object.assign(el.style, {marginBlock: "", paddingBlock: ""});
  for(const {effect, animationName, currentTime} of plays){
    const {target, pseudoElement} = effect;
    const play = animationName
      ? again.find(a => a.animationName === animationName && a.effect.target === target && a.effect.pseudoElement === pseudoElement)
      : target.animate(effect.getKeyframes(), {...effect.getTiming(), pseudoElement});
    if(play) play.currentTime = currentTime;
  }
}

// flow opens places for elements in a column or, when they leave, closes the places and calls
// `gone` for each. The neighbours follow the layout. The full size is fixed at the start, as the last
// one in a column has other margins and may stop being the last on the way.
export function flow(els, leave, gone){
  const now = els.map(el => {
    // One that comes may have been the last for a moment, while the others were not there yet. CSS plays its margins from that.
    if(!leave && !el.inert) for(const a of el.getAnimations({subtree: true})) if(/^(margin|padding)/.test(a.transitionProperty)) a.cancel();
    const {paddingBlock, marginBlock} = getComputedStyle(el);
    return [el, {height: el.getBoundingClientRect().height + "px", paddingBlock, marginBlock, overflow: "hidden"},
      el.offsetHeight - el.clientHeight, ...running(el, "flow")];
  });
  for(let [el, full, border, move] of now){
    el.classList.toggle("leaving", leave);
    el.inert = leave;
    if(move) reverse(move);
    else move = el.animate([ // a border keeps a whole pixel down to the end, the margin makes up for it
      {height: "0px", minHeight: "0px", paddingBlock: "0px", marginBlock: `0px ${-border}px`, opacity: 0, overflow: "hidden"},
      full,
    ], {...timing, id: "flow", direction: leave ? "reverse" : "normal"});
    move.onfinish = leave ? () => {
      el.classList.remove("leaving");
      el.inert = false;
      gone(el);
    } : null;
  }
}

// turn plays parts of an element between two looks, `back` from the second one to the first. Called again
// on the way, it goes back from there. It goes on when the element moves in the page, where a CSS
// transition breaks off.
const turns = new WeakMap();
export function turn(el, back, parts){
  const ways = (turns.get(el) || []).filter(a => a.playState === "running");
  ways.forEach(reverse);
  if(ways.length) return;
  const play = {duration: 450, easing: "cubic-bezier(.22, .61, .36, 1)"}; // --panel-motion
  turns.set(el, parts.map(([part, one, two, pseudoElement]) => part.animate(back ? [two, one] : [one, two], {...play, pseudoElement})));
}

// resize plays the change of size that `change` makes. The layout follows it. In a widening row the
// parts have their new width at once, or their text would be cut and wrapped on the way.
export function resize(el, side, change){
  const from = el.getBoundingClientRect()[side];
  for(const a of [el, ...el.children].flatMap(part => running(part, "resize"))) a.cancel();
  change();
  const to = el.getBoundingClientRect()[side], play = {...timing, id: "resize"};
  if(Math.abs(to - from) < 1) return;
  if(side === "width") for(const [part, width] of Array.from(el.children, part => [part, part.getBoundingClientRect().width + "px"]))
    part.animate({minWidth: [width, width]}, play);
  el.animate([{[side]: from + "px", overflow: "hidden"}, {[side]: to + "px", overflow: "hidden"}], play);
}

// capture copies the present look of an element. A copy has neither the focus nor the animations
// under way, and the state around it goes on changing. So it takes the present values along.
export function capture(el, copy = () => el.cloneNode(true)){
  const live = new Set([el, ...el.getAnimations({subtree: true}).filter(a => !a.effect.pseudoElement).map(a => a.effect.target)]);
  if(el.contains(document.activeElement)) live.add(document.activeElement);
  const held = Array.from(live, (part, i) => {
    part.dataset.held = i;
    const now = getComputedStyle(part);
    return ["opacity", "transform", "filter", "color", "background-color", "background-image", "border-color", "box-shadow", "outline", "outline-offset"]
      .map(name => `;${name}:${now.getPropertyValue(name)}`).join("") + `;animation:none;display:${now.display}!important`;
  });
  const look = copy();
  for(const part of live) delete part.dataset.held;
  for(const part of [look, ...look.querySelectorAll("[data-held]")]) part.style.cssText += held[part.dataset.held];
  return look;
}
// A copy that `put` inserts lies where `box` was on the screen.
function lay(look, box, put){
  look.classList.add("ghost");
  look.inert = true;
  look.setAttribute("aria-hidden", "true");
  Object.assign(look.style, {left: "0px", top: "0px", width: box.width + "px", height: box.height + "px", maxWidth: "none"});
  put(look);
  const at = look.getBoundingClientRect();
  look.style.left = box.left - at.left + "px";
  look.style.top = box.top - at.top + "px";
}
const fade = look => { look.animate({opacity: 0}, {...timing, fill: "forwards"}).onfinish = () => look.remove(); };

// leave shows a captured look where it was and fades it out. It moves along with its parent.
export function leave(look, box, parent){
  lay(look, box, () => parent.append(look));
  look.style.opacity = `calc(${look.style.opacity} * var(--fade))`; // the messages around it stay on the page (app.css)
  look.animate({"--fade": 0}, {...timing, fill: "forwards"}).onfinish = () => look.remove();
}

// meet closes up two parts of a bubble that is one now. The former lower part goes to its place on top of
// the whole, which opens down to it. The upper one was `height` high, the lower one lay in `box` and had
// its text at `text`. That text begins at `joint` in the whole.
export function meet(whole, height, lower, box, text, joint, parent){
  const own = whole.getBoundingClientRect(), at = joint.getBoundingClientRect().top, {borderRadius: r} = getComputedStyle(whole);
  const play = {duration: MOTION_MS, easing: "ease-out"};
  lay(lower, box, () => parent.append(lower));
  const top = parseFloat(lower.style.top);
  lower.animate([
    {top: top + "px", clipPath: "inset(0)"},
    {top: top + at - text + "px", clipPath: `inset(${text - box.top}px 0 0)`},
  ], play).onfinish = () => lower.remove();
  whole.animate([
    {clipPath: `inset(0 0 ${own.height - height}px round ${r})`},
    {clipPath: `inset(0 0 ${own.bottom - at}px round ${r} ${r} 0 0)`},
  ], play);
  joint.animate({visibility: ["hidden", "hidden"]}, play); // it would show in the padding of the upper part
}

// dissolve leaves the present look of an element on top of it and fades it out over what `change`
// sets. Where the look does not hide the new content, that fades in. `ready` puts the fade off.
export function dissolve(el, change, {copy, ready} = {}){
  const box = el.getBoundingClientRect();
  if(!el.getClientRects().length || getComputedStyle(el).visibility === "hidden") return change?.();
  const look = capture(el, copy);
  lay(look, box, () => el.after(look));
  const {backgroundColor, backgroundImage} = getComputedStyle(look);
  const clear = backgroundColor === "rgba(0, 0, 0, 0)" && backgroundImage === "none";
  look.scrollTop = el.scrollTop;
  change?.();
  const next = el.getBoundingClientRect();
  if(clear || next.width > box.width + 1 || next.height > box.height + 1) el.animate({opacity: [0, 1]}, timing);
  if(ready) ready.then(() => fade(look)); else fade(look);
  return look;
}

// retext dissolves a short text into another one.
export function retext(el, text){
  if(el.textContent === text) return;
  const set = () => { el.textContent = text; };
  if(el.textContent) dissolve(el, set); else set();
}

// crossfade dissolves the whole page into the state set by `apply`. Another press on `button` meanwhile
// turns it back to the state set by `undo`. The dissolving page takes no pointer input itself, hence
// the look at the place of the press.
let crossing;
export async function crossfade(apply, button, undo){
  if(!document.startViewTransition) return apply();
  if(button && crossing?.button === button) return crossing.turn();
  let layers = [], back = false;
  const turn = () => { back = !back; layers.forEach(reverse); };
  const press = e => {
    const r = button?.getBoundingClientRect();
    if(r && e.clientX >= r.left && e.clientX <= r.right && e.clientY >= r.top && e.clientY <= r.bottom) turn();
  };
  const view = document.startViewTransition(apply), own = crossing = {button, turn};
  const played = view.ready.then(() => {
    layers = document.getAnimations().filter(a => a.effect.pseudoElement?.startsWith("::view-transition"));
    return back || Promise.all(layers.map(a => a.finished));
  }).catch(() => {}); // the page is hidden or dissolves into another state already
  document.addEventListener("pointerdown", press);
  try {
    await view.updateCallbackDone; // an error of `apply` goes on from here
    await played;
    if(back) undo();
  } finally {
    document.removeEventListener("pointerdown", press);
    if(crossing === own) crossing = null;
  }
}
