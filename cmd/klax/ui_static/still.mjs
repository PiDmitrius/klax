// motion.js for sources executed without a page: every change is at its end at once.
export const MOTION_MS = 0;
export const sight = () => () => true;
export const places = els => els.map(el => ({el, x: 0, y: 0, width: 0}));
export function slide(){}
export function move(el, list, at){ list.insertBefore(el, at); }
export function flow(els, leave, gone){ if(leave) els.forEach(gone); }
export function turn(){}
export function resize(el, side, change){ change(); }
export function capture(el){ return el; }
export function leave(){}
export function meet(){}
export function dissolve(el, change){ change?.(); }
export function retext(el, text){ el.textContent = text; }
export function crossfade(apply){ apply(); }
