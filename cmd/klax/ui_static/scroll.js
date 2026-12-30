export const TOUCH_TAP_PX = 10;

// The end of a touch comes to its target even after a render has taken that out of the page. The document
// does not see it then.
export function onTouchEnd(target, end, options){
  target.addEventListener("touchend", end, options);
  target.addEventListener("touchcancel", end, options);
}

// Track only the innermost short pane. A flick may report its last position only
// in changedTouches, or deliver moves after the browser has claimed the gesture.
export function initShortScroll(){
  let pane, horizontal, startX, startY, limit, lastTime, speed, offset, frame;

  function paint(value){
    pane.style.setProperty("--pull", horizontal ? value + "px 0" : "0 " + value + "px");
  }
  function clear(){
    if(!pane) return;
    cancelAnimationFrame(frame);
    pane.removeEventListener("touchmove", move);
    pane.style.removeProperty("--pull");
    pane.classList.remove("pulling");
    pane = null;
  }
  function follow(e, point){
    if(document.body.classList.contains("dragging-tab")) return clear();
    const dx = point.clientX - startX, dy = point.clientY - startY;
    const distance = horizontal ? dx : dy;
    if(!pane.classList.contains("pulling")){
      if(Math.hypot(dx, dy) <= TOUCH_TAP_PX) return;
      if(Math.abs(distance) <= Math.abs(horizontal ? dy : dx) || selectionInLog(pane)) return clear();
      pane.classList.add("pulling");
    }
    if(e.cancelable) e.preventDefault();
    const pull = Math.max(0, Math.abs(distance) - TOUCH_TAP_PX);
    const next = Math.sign(distance) * limit * pull / (2 * limit + pull);
    if(next === offset) return;
    speed = (next - offset) / Math.max(16, e.timeStamp - lastTime);
    lastTime = e.timeStamp;
    offset = next;
    paint(offset);
  }
  function move(e){
    if(e.touches.length !== 1 || !pane.isConnected) return clear();
    follow(e, e.touches[0]);
  }
  function release(e){
    if(!pane || frame) return;
    pane.removeEventListener("touchmove", move);
    if(e.type === "touchend" && e.changedTouches?.length) follow(e, e.changedTouches[0]);
    if(!pane || !offset) return clear();
    // Critically damped return. Carry recent outward velocity into the first frames.
    const tau = 65;
    const kick = e.timeStamp - lastTime < 80 && speed * offset > 0
      ? Math.sign(offset) * Math.min(limit - Math.abs(offset), Math.abs(speed) * tau) : 0;
    let from;
    function settle(now){
      if(from === undefined) from = now;
      const t = (now - from) / tau;
      if(t >= 8 || !pane.isConnected) return clear();
      paint((offset + (offset + kick) * t) * Math.exp(-t));
      frame = requestAnimationFrame(settle);
    }
    frame = requestAnimationFrame(settle);
  }
  document.addEventListener("touchstart", e => {
    clear();
    if(e.touches.length !== 1 || e.target.closest("input, textarea, [contenteditable], [inert]")) return;
    const area = e.target.closest(".layout-row #tabs, .layout-panel #tabswrap, .modal-body, .sselect-menu, .scopemenu, #log");
    if(!area) return;
    horizontal = area.id === "tabs";
    const size = horizontal ? area.clientWidth : area.clientHeight;
    if(!size || (horizontal ? area.scrollWidth : area.scrollHeight) > size) return;
    pane = area;
    limit = Math.min(56, size / 5);
    startX = e.touches[0].clientX;
    startY = e.touches[0].clientY;
    lastTime = e.timeStamp;
    offset = speed = frame = 0;
    pane.addEventListener("touchmove", move, {passive:false});
    onTouchEnd(e.target, release, {passive:false});
  }, {passive:true});
  onTouchEnd(document, release, {capture:true, passive:false});
}

// selectionInLog reports a live, non-collapsed text selection with an endpoint inside el.
export function selectionInLog(el){
  const sel = typeof document !== "undefined" && document.getSelection && document.getSelection();
  if(!sel || sel.isCollapsed || !sel.rangeCount) return false;
  try { return (sel.anchorNode && el.contains(sel.anchorNode)) || (sel.focusNode && el.contains(sel.focusNode)) || el.contains(sel.getRangeAt(0).commonAncestorContainer); }
  catch(e){ return false; }
}

// A point in the log is kept as its top-level item (render key) and a character
// offset in the item's message text (the .body elements, in order; a picture counts as one). That text
// does not change when the unread line splits or merges a message, or when a message node is patched,
// rebuilt or moved.
// A selection endpoint outside the log is kept as is.
function inBody(el){ return el.nodeType === 1 && el.classList.contains("body"); }
function textOffset(root, node, offset){
  let n = 0, found = false;
  const visit = (el, body) => {
    body = body || inBody(el);
    if(el === node){
      if(el.nodeType === 3){ if(body) n += offset; }
      else for(let i = 0; i < offset; i++) visit(el.childNodes[i], body);
      found = true;
      return;
    }
    if(el.nodeType === 3 || el.nodeName === "IMG"){ if(body) n += el.data?.length ?? 1; return; }
    for(const c of el.childNodes){ visit(c, body); if(found) return; }
  };
  visit(root, false);
  return found ? n : null;
}
function textPoint(root, chars){
  const point = (el, end) => el.nodeType === 3 ? [el, end] : [el.parentNode, Array.from(el.parentNode.childNodes).indexOf(el) + end];
  let last = null;
  const visit = (el, body) => {
    body = body || inBody(el);
    if(el.nodeType === 3 || el.nodeName === "IMG"){
      if(!body) return null;
      const size = el.data?.length ?? 1;
      if(chars <= size) return point(el, chars);
      chars -= size; last = point(el, size);
      return null;
    }
    for(const c of el.childNodes){ const p = visit(c, body); if(p) return p; }
    return null;
  };
  return visit(root, false) || last;
}
export function savePoint(col, node, offset){
  if(!col.contains(node)) return { node, offset };
  const el = node.nodeType === 3 ? node.parentElement : node;
  const body = el && el.closest(".body"), top = body && body.closest("[data-render-key]");
  if(!top || !col.contains(top)) return null;
  const chars = textOffset(top, node, offset);
  return chars === null ? null : { key: top.dataset.renderKey, chars };
}
export function findPoint(col, p){
  if(!p.key) return p.node.isConnected ? [p.node, p.offset] : null;
  const top = Array.from(col.children).find(c => c.dataset && c.dataset.renderKey === p.key);
  return top ? textPoint(top, p.chars) : null;
}

// saveSelection records the log's selection before a render; restoreSelection puts it back after.
export function saveSelection(col){
  if(!col || !selectionInLog(col)) return null;
  const sel = document.getSelection();
  const anchor = savePoint(col, sel.anchorNode, sel.anchorOffset), focus = savePoint(col, sel.focusNode, sel.focusOffset);
  return anchor && focus ? { anchor, focus, raw: [sel.anchorNode, sel.anchorOffset, sel.focusNode, sel.focusOffset] } : null;
}
export function restoreSelection(col, saved){
  if(!saved) return;
  const sel = document.getSelection(), [an, ao, fn, fo] = saved.raw;
  if(an.isConnected && fn.isConnected && sel.anchorNode === an && sel.anchorOffset === ao && sel.focusNode === fn && sel.focusOffset === fo) return;
  const a = findPoint(col, saved.anchor), f = findPoint(col, saved.focus);
  if(a && f) sel.setBaseAndExtent(a[0], a[1], f[0], f[1]);
}
