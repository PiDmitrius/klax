// model.js — the read model of a session, the single client-side source of truth. It holds the
// server's turn groups (a user row with its blocks, plus the standalone rows that follow it)
// ordered by `ord`, and the start of the range they cover. A page replaces a range, a group event
// patches one group. rows() is the flat list render works on. Pure data; no DOM, no fetch.

// ord is a group's place in the feed: "<turn_seq>.<event>" (the transcript record of the turn, or of
// the transcript turn a queued one stands before), or "<turn_seq>" for a turn with no record after it,
// which sorts after every record. null is the history start, below every group.
function ordParts(o){
  const i = o.indexOf(".");
  return i < 0 ? { last: true, event: 0, seq: +o } : { last: false, event: +o.slice(i + 1), seq: +o.slice(0, i) };
}
function ordEvent(o){ const p = ordParts(o); return p.last ? null : p.event; }
export function ordLess(a, b){
  if(b === null) return false;
  if(a === null) return true;
  const x = ordParts(a), y = ordParts(b);
  if(x.last !== y.last) return y.last;
  if(!x.last && x.event !== y.event) return x.event < y.event;
  return x.seq < y.seq;
}

// applyMerge applies a JSON Merge Patch to an object: a key set to null is dropped.
export function applyMerge(obj, patch){
  const out = { ...(obj || {}) };
  for(const k in patch){ if(patch[k] === null) delete out[k]; else out[k] = patch[k]; }
  return out;
}

// applyArray applies an array delta: patches by index, then the elements appended from `start`,
// then a shorter length. Every step is positional, so a repeated delta changes nothing. Null when
// the array is too short for the delta: the client lost track of it.
function applyArray(arr, d){
  if(!d) return arr;
  if(arr.length < (d.start || 0) || Object.keys(d.set || {}).some(i => +i >= arr.length)) return null;
  const out = arr.slice();
  for(const i in (d.set || {})) out[i] = applyMerge(out[i], d.set[i]);
  if(d.append){ out.length = d.start || 0; for(const e of d.append) out.push(e); }
  if(d.length !== undefined) out.length = d.length;
  return out;
}

const byOrd = (a, b) => ordLess(a.ord, b.ord) ? -1 : 1;

export class TurnModel {
  // A new model holds the newest window.
  constructor(w){
    this.groups = (w.groups || []).map(normGroup);
    this.from = w.from ?? null;
    this.flat = null;
  }

  rows(){
    if(!this.flat){
      this.flat = [];
      for(const g of this.groups){
        if(g.head) this.flat.push({ ...g.head, blocks: g.blocks });
        g.rows.forEach((r, i) => this.flat.push({ ...r, key: g.key + ":" + i }));
      }
    }
    return this.flat;
  }

  // loadPage merges an older page: it replaces every held group inside [from, to) and every held
  // copy of a key the page carries (a group that moved into the page's range).
  loadPage(w){
    const from = w.from ?? null;
    const inside = o => !ordLess(o, from) && (!w.to || ordLess(o, w.to));
    const keys = new Set((w.groups || []).map(g => g.key));
    this.groups = this.groups.filter(g => !inside(g.ord) && !keys.has(g.key)).concat((w.groups || []).map(normGroup));
    if(ordLess(from, this.from)) this.from = from;
    this.groups.sort(byOrd);
    this.flat = null;
  }

  // applyGroup applies one group event — a full create, or patches of the head, blocks and rows;
  // returns false when the model lost track of that group (a patch for a group it should hold but
  // does not) and the session needs a fresh window.
  applyGroup(d){
    const i = this.groups.findIndex(g => g.key === d.key);
    if(i < 0){
      if(ordLess(d.ord, this.from)) return true;
      if(!d.create) return false;
      this.groups.push(normGroup({ key: d.key, ord: d.ord, ...d.create }));
    } else {
      const g = this.groups[i];
      if(ordLess(d.ord, this.from)) return false; // a held group moved below the range: the history was renumbered
      if(d.create) this.groups[i] = normGroup({ key: d.key, ord: d.ord, ...d.create });
      else {
        const blocks = applyArray(g.blocks, d.blocks), rows = applyArray(g.rows, d.rows);
        if(!blocks || !rows) return false;
        g.ord = d.ord;
        if(d.head) g.head = applyMerge(g.head, d.head);
        g.blocks = blocks;
        g.rows = rows;
      }
    }
    this.groups.sort(byOrd);
    this.flat = null;
    return true;
  }

  applyRemoved(key){
    this.groups = this.groups.filter(g => g.key !== key);
    this.flat = null;
  }

  // evictTop drops whole groups covered by the oldest n rows (windowing — early history unloaded to
  // keep a long session responsive) and raises the range start. Returns the rows actually removed.
  evictTop(n){
    let groups = 0, rows = 0;
    while(groups < this.groups.length - 1){
      const g = this.groups[groups], size = (g.head ? 1 : 0) + g.rows.length;
      if(rows + size > n) break;
      rows += size; groups++;
    }
    // The range starts at a transcript position: not at a queued turn, which sorts last or shares
    // the event of the transcript turn after it.
    const event = i => ordEvent(this.groups[i].ord);
    const queued = i => event(i) === null || (i + 1 < this.groups.length && event(i) === event(i + 1));
    while(groups > 0 && queued(groups)) groups--;
    if(!groups) return 0;
    this.groups = this.groups.slice(groups);
    this.from = this.groups[0].ord;
    this.flat = null;
    return rows;
  }
}

function normGroup(g){
  return { key: g.key, ord: g.ord, head: g.head || null, blocks: g.blocks || [], rows: g.rows || [] };
}
