// The page supplies the module roots. A preset only describes their arrangement.
export const classic = {
  name: "classic", label: "Классика",
  layout: { column: [
    { row: ["system", "groups", "sessions", "new", "theme"] },
    "chat",
    "composer"
  ] }
};

const panelLayout = (...actions) => ({ row: [
  { panel: "list", column: [
    { row: ["system", "groups", "search", ...actions] },
    "sessions", "filters", "edge"
  ] },
  { column: [
    { row: [{ row: ["toggle", "title"] }] },
    "chat", "composer"
  ] },
  "dismiss"
] });
export const groups = { name: "groups", label: "Группы", layout: panelLayout(), sections: ["group"] };
export const folders = { name: "folders", label: "Каталоги", layout: panelLayout("new"), sections: ["folder"] };
export const nested = { name: "groups-folders", label: "Группы + Каталоги", layout: panelLayout(), sections: ["group", "folder"] };
export const presets = [classic, groups, folders, nested];

export function viewPreference(user, readOnly){
  const key = "klax_ui:" + JSON.stringify([location.pathname, user, readOnly]);
  const own = (preset, what) => key + ":" + preset.name + ":" + what;
  function read(k){
    try { return localStorage.getItem(k); } catch(_){ return null; }
  }
  // A damaged list counts as none.
  function readList(k, List){
    try { return new List(JSON.parse(read(k))); } catch(_){ return new List(); }
  }
  // For what is not worth a warning when it cannot be saved.
  function write(k, v){
    try { localStorage.setItem(k, v); } catch(_){}
  }
  const query = new URLSearchParams(location.search);
  const name = query.get("ui") ?? read(key);
  const selected = presets.find(p => p.name === name);
  return {
    preset: selected || classic,
    // Pinned items, as in TabStrip.pins.
    pins: preset => readList(own(preset, "pins"), Map),
    savePins(preset, pins){ localStorage.setItem(own(preset, "pins"), JSON.stringify([...pins])); },
    // Folded sections, as in TabStrip.closed.
    closed: preset => readList(own(preset, "closed"), Set),
    saveClosed(preset, closed){ write(own(preset, "closed"), JSON.stringify([...closed])); },
    // The docked sidebar is put away.
    hidden: preset => read(own(preset, "hidden")) === "true",
    saveHidden(preset, hidden){ write(own(preset, "hidden"), String(hidden)); },
    // The width the docked sidebar has been dragged to, one for all presets.
    width: () => parseInt(read(key + ":width"), 10) || 0,
    saveWidth(px){ write(key + ":width", String(px)); },
    invalid: name !== null && !selected,
    save(preset){
      if(query.has("ui")){
        query.delete("ui");
        const search = query.toString();
        history.replaceState(null, "", location.pathname + (search ? "?" + search : "") + location.hash);
      }
      localStorage.setItem(key, preset.name);
    }
  };
}

// The border of the docked sidebar follows the pointer, within the limits of --sidebar. `begin` gets the promise of its
// release, `save` the width it is left at.
export function dragEdge(edge, begin, save){
  edge.onmousedown = e => e.preventDefault(); // the message field keeps the focus
  edge.onpointerdown = e => {
    if(e.button || !e.isPrimary || edge.onpointermove) return;
    const panel = edge.parentElement, {style} = panel, start = panel.offsetWidth - e.clientX;
    const was = style.getPropertyValue("--panel-width"), set = width => style.setProperty("--panel-width", width);
    const own = handle => event => { if(event.pointerId === e.pointerId) handle(event); }; // held, the edge gets the other fingers as well
    let release, kept = true;
    edge.setPointerCapture(e.pointerId);
    edge.onpointermove = own(({buttons, clientX}) => {
      if(!buttons) return edge.releasePointerCapture(e.pointerId); // released over a browser menu
      if(!release){
        if(clientX === e.clientX) return;
        begin(new Promise(done => { release = done; }));
        edge.classList.add("held");
      }
      set(Math.round(start + clientX) + "px");
    });
    edge.onpointercancel = own(() => { kept = false; set(was); }); // the finger scrolls
    edge.onlostpointercapture = own(() => {
      edge.onpointermove = edge.onpointercancel = edge.onlostpointercapture = null;
      if(!release) return;
      edge.classList.remove("held");
      release();
      if(!kept) return;
      const {offsetWidth} = panel; // the pointer may have gone beyond the limits
      set(offsetWidth + "px");
      save(offsetWidth);
    });
  };
}

// A view change moves existing roots, including the live transcript and pending composer.
export function mountLayout(host, template, preset, modules = Object.create(null)){
  const doc = host.ownerDocument;
  const roots = new Map(Array.from(template.content.children, el => [el.dataset.module, el]));
  const used = new Set();
  function mount(node, parent){
    if(typeof node === "string"){
      const root = roots.get(node);
      if(!root || used.has(node)) throw new Error("Invalid layout module: " + node);
      used.add(node);
      if(!modules[node]) modules[node] = root.cloneNode(true);
      parent.appendChild(modules[node]);
      return;
    }
    const row = Array.isArray(node.row);
    const children = row ? node.row : node.column;
    if(!Array.isArray(children) || !children.length || (row && node.column)) throw new Error("Invalid layout container");
    const box = doc.createElement("div");
    box.className = row ? (children.some(c => c.column) ? "layout-split" : "layout-row") : "layout-column";
    if(node.panel) box.className += " layout-panel";
    for(const child of children) mount(child, box);
    parent.appendChild(box);
  }
  const tree = doc.createDocumentFragment();
  mount(preset.layout, tree);
  host.replaceChildren(tree);
  return modules;
}
