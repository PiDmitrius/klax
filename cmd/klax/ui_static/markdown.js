// markdown.js — the in-browser Markdown→HTML engine, extracted from the old monolith
// (escape-first, finished HTML out of reach, bounded regexes, our /api/file capability
// images). Pure functions; the only dependency is apiHref for mount-aware image/link URLs.

import { apiHref } from "./base.js";

export function esc(s){ return (s||"").replace(/[&<>"]/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c])); }

// --- time (hover-revealed stamp: Y.m.d over H:i:s) ---
export function fmtDate(unix){
  if(!unix) return "";
  const d = new Date(unix), p = n => String(n).padStart(2,"0");
  return d.getFullYear()+"."+p(d.getMonth()+1)+"."+p(d.getDate());
}
export function fmtTime(unix){
  if(!unix) return "";
  const d = new Date(unix), p = n => String(n).padStart(2,"0");
  return p(d.getHours())+":"+p(d.getMinutes())+":"+p(d.getSeconds());
}

// Inline-level Markdown for a single line.
export function inline(s){
  // Code spans, images and links are held aside finished, a NUL-delimited number stands for each. So bold
  // and italic can span them, and no later replacement reaches into their HTML: an attribute only ever
  // has escaped text of the message. _underscore_ emphasis stays unsupported (snake_case fills this
  // tool's output).
  s = (s || "").replaceAll("\0", "");
  const held = [];
  const hold = html => "\0" + (held.push(html) - 1) + "\0";
  const bring = h => h.replace(/\0(\d+)\0/g, (_, i) => bring(held[i]));
  let h = "";
  for(let i = 0; i < s.length;){
    const j = s.indexOf("`", i);
    if(j < 0){ h += s.slice(i); break; }
    const span = codeSpan(s, j);
    h += s.slice(i, j) + (span.text === null ? s.slice(j, span.end) : hold("<code>" + esc(span.text) + "</code>"));
    i = span.end;
  }
  h = esc(h);
  // Images: ![alt](url) -> <img> for our /api/file capability refs or remote http(s).
  if(h.indexOf("![") !== -1)
    h = h.replace(/!\[([^\]]*)\]\((\/api\/file\?[^)\s\0]+|https?:\/\/[^)\s\0]+)\)/g,
      (_, alt, href) => hold('<img class="att" src="'+apiHref(href)+'" alt="'+bring(alt).replace(/<\/?code>/g, "")+'" loading="lazy"'+imageSizeAttrs(href)+'>'));
  // Bound the link regex (it backtracks O(n^2) on bracket-heavy text with no early "]").
  if(h.indexOf("](") !== -1 && h.length < 50000 && (h.match(/\[/g) || []).length < 200)
    h = h.replace(/\[([^\]]+)\]\(([^)]+)\)/g, (_, text, href) =>
      hold(/^(https?:\/\/[^\s\0]+|\/api\/file\?[^\0]*)$/.test(href)
        ? '<a href="'+apiHref(href)+'" target="_blank" rel="noopener">'+emphasis(text)+'</a>' : '<u>'+emphasis(text)+'</u>'));
  return bring(linkifyBare(emphasis(h)));
}

function emphasis(h){
  if(h.indexOf("**") !== -1) h = h.replace(/\*\*([^*]+)\*\*/g, '<b>$1</b>');
  if(h.indexOf("~~") !== -1) h = h.replace(/~~([^~]+)~~/g, '<s>$1</s>');
  if(h.indexOf("*")  !== -1) h = h.replace(/(^|[^*])\*([^*\n]+)\*/g, '$1<i>$2</i>'); // *italic*, never part of **bold**
  return h;
}

// codeSpan reads the backtick run at i as a CommonMark code span: it closes at the next run of
// the same length, so ``a `b` c`` holds single backticks, and one space is stripped from each
// end of padded content. text is null when the run has no closer and stays literal.
function codeSpan(s, i){
  let n = i;
  while(s[n] === "`") n++;
  for(let k = s.indexOf("`", n); k >= 0; k = s.indexOf("`", k)){
    let e = k;
    while(s[e] === "`") e++;
    if(e - k === n - i){
      let text = s.slice(n, k);
      if(text[0] === " " && text[text.length - 1] === " " && text.trim()) text = text.slice(1, -1);
      return { text, end: e };
    }
    k = e;
  }
  return { text: null, end: n };
}

function imageSizeAttrs(href){
  const wm = href.match(/(?:[?&]|&amp;)w=(\d{1,5})/);
  const hm = href.match(/(?:[?&]|&amp;)h=(\d{1,5})/);
  if(!wm || !hm) return "";
  const w = parseInt(wm[1], 10), h = parseInt(hm[1], 10);
  if(w <= 0 || h <= 0) return "";
  return ' width="'+w+'" height="'+h+'"';
}

// Turn the bare http(s) URLs of escaped text into links.
function linkifyBare(h){
  return h.replace(/https?:\/\/[^\s<\0]+/g, function(u){
    var tail = "";
    var p = u.match(/[.,;:!?]+$/);
    if(p){ tail = p[0]; u = u.slice(0, -p[0].length); }
    var opens = 0, closes = 0;
    for(var k = 0; k < u.length; k++){ var c = u[k]; if(c === "(") opens++; else if(c === ")") closes++; }
    var t = 0; while(t < u.length && u[u.length-1-t] === ")") t++;
    var strip = Math.min(t, closes - opens);
    if(strip > 0){ tail = u.slice(u.length - strip) + tail; u = u.slice(0, u.length - strip); }
    return '<a href="' + u + '" target="_blank" rel="noopener">' + u + '</a>' + tail;
  });
}

// Split a table row into trimmed cells on top-level pipes only.
function splitRow(line){
  const s = line.trim(), cells = [];
  let cur = "";
  for(let i = 0; i < s.length; i++){
    const ch = s[i];
    if(ch === "`"){ const end = codeSpan(s, i).end; cur += s.slice(i, end).split("\\|").join("|"); i = end - 1; }
    else if(ch === "\\" && s[i+1] === "|"){ cur += "|"; i++; }
    else if(ch === "|"){ cells.push(cur.trim()); cur = ""; }
    else cur += ch;
  }
  cells.push(cur.trim());
  if(cells.length && cells[0] === "") cells.shift();
  if(cells.length && cells[cells.length-1] === "") cells.pop();
  return cells;
}

function renderTable(header, aligns, rows){
  const cell = (tag, c, i) => '<'+tag+(aligns[i] ? ' style="text-align:'+aligns[i]+'"' : '')+'>'+inline(c||"")+'</'+tag+'>';
  const head = '<tr>'+header.map((c,i)=>cell("th",c,i)).join("")+'</tr>';
  const body = rows.map(r => '<tr>'+header.map((_,i)=>cell("td",r[i],i)).join("")+'</tr>').join("");
  return '<table><thead>'+head+'</thead><tbody>'+body+'</tbody></table>';
}

function renderList(lines){
  let out = "";
  const stack = [];
  const close = () => { const t = stack.pop(); out += "</li>" + (t.type === "ol" ? "</ol>" : "</ul>"); };
  const open = (indent, type, start) => { out += (type === "ol" ? (start > 1 ? '<ol start="'+start+'">' : "<ol>") : "<ul>"); stack.push({indent, type}); };
  lines.forEach(raw => {
    const m = raw.match(/^(\s*)(?:([-*+])|(\d+)[.)])\s+(.*)$/s);
    if(!m) return;
    const indent = m[1].replace(/\t/g, "  ").length;
    const type = m[3] ? "ol" : "ul";
    const start = m[3] ? parseInt(m[3], 10) : 0;
    while(stack.length && indent < stack[stack.length-1].indent) close();
    const top = stack[stack.length-1];
    if(!top || indent > top.indent) open(indent, type, start);
    else if(top.type !== type){ close(); open(indent, type, start); }
    else out += "</li>";
    out += "<li>" + inline(m[4]);
  });
  while(stack.length) close();
  return out;
}

// Block-level Markdown -> HTML: headings, paragraphs, ordered & nested lists, blockquotes,
// pipe tables (with alignment), fenced code, thematic breaks. Code fences — a line starting
// with a run of 3+ backticks and no other backtick; otherwise the run opens a code span — are
// isolated first so their contents are never transformed. A ``` fence closes at the next ```;
// a longer one at the next line starting with a run at least as long, as in mdhtml.
function md(src, depth){
  depth = depth || 0;
  let html = "";
  src = src || "";
  const segs = [];
  let last = 0;
  const open = /^[ \t]*(`{3,})[^`\n]*\n/gm;
  for(let m; (m = open.exec(src));){
    const body = open.lastIndex, n = m[1].length;
    let close = -1, next = 0;
    if(n === 3){ close = src.indexOf("```", body); next = close + 3; }
    else {
      const c = src.slice(body).match(new RegExp("^[ \\t]*`{" + n + ",}.*$", "m"));
      if(c){ close = body + c.index; next = close + c[0].length; }
    }
    if(close < 0) continue;
    segs.push(src.slice(last, m.index), { code: src.slice(body, close) });
    last = open.lastIndex = next;
  }
  segs.push(src.slice(last));
  segs.forEach(seg => {
    if(seg.code !== undefined){ html += '<pre><button class="copy" title="Копировать">⧉</button><code>'+esc(seg.code.replace(/\n+$/,""))+'</code></pre>'; return; }
    const lines = seg.split("\n");
    let para = [];
    const flush = () => { if(para.length){ html += '<p>'+para.map(inline).join("<br>")+'</p>'; para = []; } };
    for(let i = 0; i < lines.length; i++){
      const line = lines[i];
      if(line.trim() === ""){ flush(); continue; }
      const hm = line.match(/^(#{1,6})\s+(.*)$/);
      if(hm){ flush(); const l = hm[1].length; html += '<h'+l+'>'+inline(hm[2])+'</h'+l+'>'; continue; }
      if(/^(-{3,}|\*{3,}|_{3,})$/.test(line.trim())){ flush(); html += '<hr>'; continue; }
      if(/^\s*>/.test(line)){
        flush();
        const q = [];
        while(i < lines.length && /^\s*>/.test(lines[i])){ q.push(lines[i].replace(/^\s*>\s?/, "")); i++; }
        i--;
        const inner = q.join("\n");
        html += '<blockquote>'+(depth < 8 ? md(inner, depth+1) : '<p>'+esc(inner)+'</p>')+'</blockquote>';
        continue;
      }
      if(line.indexOf("|") !== -1 && i+1 < lines.length &&
         /^\s*\|?\s*:?-{1,}:?\s*(\|\s*:?-{1,}:?\s*)+\|?\s*$/.test(lines[i+1])){
        flush();
        const header = splitRow(line);
        const aligns = splitRow(lines[i+1]).map(c => {
          const l = c.startsWith(":"), r = c.endsWith(":");
          return l && r ? "center" : r ? "right" : l ? "left" : "";
        });
        i += 2;
        const rows = [];
        while(i < lines.length && lines[i].trim() !== "" && lines[i].indexOf("|") !== -1){ rows.push(splitRow(lines[i])); i++; }
        i--;
        html += renderTable(header, aligns, rows);
        continue;
      }
      if(/^\s*([-*+]|\d+[.)])\s+/.test(line)){
        flush();
        const items = [];
        while(i < lines.length){
          if(/^\s*([-*+]|\d+[.)])\s+/.test(lines[i])){ items.push(lines[i]); i++; }
          else if(lines[i].trim() === "" && i+1 < lines.length && /^\s*([-*+]|\d+[.)])\s+/.test(lines[i+1])){ i++; }
          else break;
        }
        i--;
        html += renderList(items);
        continue;
      }
      para.push(line);
    }
    flush();
  });
  return html;
}

// mdSafe wraps md() so a pathological block degrades to escaped text with line breaks
// instead of throwing. ALL render paths use this, never md() directly.
export function mdSafe(src){
  src = (src || "").replace(/\r\n?/g, "\n");
  try { return md(src); }
  catch(e){ console.error("klax md()", e); return esc(src).replace(/\n/g, "<br>"); }
}
