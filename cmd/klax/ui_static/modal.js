// The page stays locked until the last dialog closes, including nested confirmations.
import { hasCoarsePointer } from "./base.js";

const dialogs = [];
let syncCover;

export function setMenuOpen(root, open){
  const menu = root.querySelector(".sselect-menu");
  root.classList.toggle("open", open);
  root.querySelector(".sselect-btn").setAttribute("aria-expanded", String(open));
  menu.classList.toggle("hidden", !open);
  if(open) menu.scrollIntoView({block:"nearest", behavior:"smooth"});
}

export function initDialogs(onCover){
  syncCover = onCover;
  document.addEventListener("keydown", e => {
    const top = dialogs.at(-1);
    if(!top || e.defaultPrevented) return;
    if(e.key === "Escape"){
      e.preventDefault();
      const menu = top.root.querySelector(".sselect.open");
      if(menu){ setMenuOpen(menu, false); menu.querySelector(".sselect-btn").focus({preventScroll:true}); }
      else top.dismiss();
    } else if(e.key === "Tab"){
      const items = [...top.root.querySelectorAll("button:enabled, a[href], input:enabled, textarea:enabled")]
        .filter(el => el.getClientRects().length);
      const i = items.indexOf(document.activeElement);
      if(i < 0 || (e.shiftKey ? i === 0 : i === items.length - 1)){
        e.preventDefault();
        items[e.shiftKey ? items.length-1 : 0]?.focus();
      }
    }
  });
}

export function openDialog(root, dismiss, {returnFocus = document.activeElement} = {}){
  const previous = dialogs.at(-1);
  if(previous) previous.root.inert = true;
  else {
    document.getElementById("app").inert = true;
    syncCover();
  }
  dialogs.push({root, dismiss, returnFocus});
  root.classList.remove("hidden");
  root.querySelector(".modal-body").scrollTop = 0;
  // Neither a selection drag ending outside the box nor the rest of a double click that has opened the
  // dialog is a backdrop click.
  let backdrop = false;
  root.onpointerdown = e => { backdrop = e.target === root; };
  root.onpointerup = e => { backdrop = backdrop && e.target === root; };
  root.onclick = e => {
    if((backdrop && e.target === root && e.detail < 2) || e.target.closest(".modal-close")){ dismiss(); return; }
    const menu = root.querySelector(".sselect.open");
    if(menu && !menu.contains(e.target)) setMenuOpen(menu, false);
  };
  root.querySelector(".modal-box").focus({preventScroll:true});
}

export function closeDialog(root){
  if(root.classList.contains("hidden")) return;
  // A daemon restart can dismiss the system window under its confirmation.
  while(dialogs.at(-1).root !== root) dialogs.at(-1).dismiss();
  const {returnFocus} = dialogs.pop();
  root.onpointerdown = root.onpointerup = root.onclick = null;
  root.classList.add("hidden");
  root.inert = false;
  const previous = dialogs.at(-1);
  if(previous) previous.root.inert = false;
  else {
    document.getElementById("app").inert = false;
    syncCover();
  }
  // Wait for the closing click's default action before restoring focus.
  setTimeout(() => {
    if(previous !== dialogs.at(-1)) return;
    if(typeof returnFocus === "function"){ returnFocus(); return; }
    if(!returnFocus?.isConnected || returnFocus.closest(".hidden, [inert]")) return;
    if(hasCoarsePointer() && returnFocus.matches("input, textarea, [contenteditable=true]")) return;
    returnFocus.focus({preventScroll:true});
  }, 0);
}

export function uiConfirm(message, okText, danger){
  return new Promise(resolve => {
    const m = document.getElementById("modal");
    const ok = m.querySelector(".modal-ok");
    const cancel = m.querySelector(".modal-cancel");
    m.querySelector(".modal-msg").textContent = message;
    ok.textContent = okText;
    ok.classList.toggle("danger", !!danger);
    function done(result){
      ok.onclick = cancel.onclick = null;
      closeDialog(m);
      resolve(result);
    }
    ok.onclick = () => done(true);
    cancel.onclick = () => done(false);
    openDialog(m, cancel.onclick);
  });
}
