// freeze runs in the page before its own code and takes hold of its animations, for pictures of the very first and the
// very last moment of a change. window.freeze says where an animation that starts is held:
//   ""       nowhere
//   "start"  at its beginning, "end" at its end, 0…1 at this part of the way, above 1 after so many milliseconds
//   "turn"   at its beginning, while those already held stay where they are
// An endless animation always stands in one phase.
export function freeze(){
  window.freeze = "";
  window.seen = []; // what has been held, for the report
  // A smooth scroll cannot be held: at the start it waits, at the end it is done at once.
  const waiting = [];
  for(const name of ["scrollTo", "scrollIntoView"]){
    const scroll = Element.prototype[name];
    Element.prototype[name] = function(options){
      if(!window.freeze || options?.behavior !== "smooth") return scroll.apply(this, arguments);
      const go = () => scroll.call(this, {...options, behavior: "auto"});
      if(window.freeze === "start") waiting.push(go); else go();
    };
  }
  const finite = a => a.effect && a.effect.getComputedTiming().iterations !== Infinity;
  window.finite = () => document.getAnimations().filter(a => finite(a) && ["running", "paused"].includes(a.playState));
  // A held animation goes a million times slower. WebKit loses its way when a paused one is reversed.
  const SLOW = 1e-6;
  const nameOf = ({effect: {pseudoElement, target}}) =>
    (pseudoElement || "") + (target?.id || target?.className?.baseVal || target?.className || target?.tagName);
  function hold(){
    const {freeze} = window;
    if(freeze !== "start") while(waiting.length) waiting.shift()();
    for(const a of document.getAnimations()){
      if(!a.effect) continue;
      if(!finite(a)){
        if(a.playState !== "paused"){ a.pause(); a.currentTime = 0; }
        continue;
      }
      if(freeze === "" || a.playState !== "running") continue;
      const {endTime, duration} = a.effect.getComputedTiming(), held = Math.abs(a.playbackRate) < 1;
      if(held && freeze === "turn") continue;
      const at = freeze === "start" || freeze === "turn" ? 0
        : freeze === "end" ? endTime - .01
        : freeze > 1 ? Math.min(freeze, endTime - .01) : endTime * freeze;
      const time = a.playbackRate < 0 ? endTime - at : at;
      if(!held){
        window.seen.push([nameOf(a), a.id || a.transitionProperty || a.animationName || "script", Math.round(duration)].join(":"));
        a.playbackRate = SLOW * Math.sign(a.playbackRate);
      }
      if(!held || Math.abs(a.currentTime - time) > 1) a.currentTime = time;
    }
  }
  window.release = finish => {
    window.freeze = "";
    for(const a of window.finite()) if(finish) a.finish(); else a.playbackRate = Math.sign(a.playbackRate);
  };
  // Frames alone are not enough: on a busy machine WebKit draws none for half a second.
  setInterval(hold, 4);
  const {animate} = Element.prototype;
  Element.prototype.animate = function(){ const a = animate.apply(this, arguments); hold(); return a; };
  (function frame(){ hold(); requestAnimationFrame(frame); })();
}
