import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import vm from "node:vm";
import { setHome, tildePath } from "./base.js";
import { fmtDate, fmtTime, mdSafe } from "./markdown.js";
import * as still from "./still.mjs";

function harness(){
  const rows = [];
  function element(){
    return {
      children: [], dataset: {}, classList: { contains: () => true },
      append(...nodes){ this.children.push(...nodes); },
      replaceChildren(...nodes){ this.children = nodes; },
    };
  }
  const body = {
    append(...values){
      for(const row of values){
        const [label, wrapper] = row.children, value = wrapper.children[0];
        rows.push({label:label.textContent, value:value.textContent || value});
      }
    },
    replaceChildren(...values){ rows.length = 0; this.append(...values); }
  };
  const modal = element();
  const context = vm.createContext({
    ...still, rows, tildePath, fmtDate, fmtTime, isReadOnly: () => true, clearTimeout() {}, setTimeout: () => 0,
    document: { getElementById: id => id === "sysbody" ? body : modal, createElement: element },
  });
  const source = readFileSync(new URL("./system.js", import.meta.url), "utf8")
    .replace(/^import .*;\n/gm, "").replace(/^export /gm, "");
  vm.runInContext(source, context);
  return { rows, run: code => vm.runInContext(code, context) };
}

test("source directory stays absolute in data and is abbreviated for display", () => {
  const h = harness();
  setHome("/home/u");
  try {
    h.run('render({ update: { source_dir: "/home/u/work/klax" } })');
    assert.equal(h.rows.find(r => r.label === "Исходники").value, "~/work/klax");
    assert.equal(h.run("lastData.update.source_dir"), "/home/u/work/klax");
  } finally { setHome(""); }
});

test("system display orders elapsed time, CPU time, current and peak RSS", () => {
  const h = harness();
  h.run(`render({ version: "0.9.0", started_at: new Date(2001, 1, 3, 4, 5, 6).toISOString(), uptime_sec: 990,
    cpu_time_sec: 72, rss_bytes: 46.125 * 1024 * 1024, rss_peak_bytes: Math.round(1.1 * 1024 ** 3), platform: "linux/amd64", update: {} })`);
  const values = Object.fromEntries(h.rows.map(r => [r.label, r.value]));
  assert.equal(values["Запуск"], "2001.02.03 04:05:06");
  assert.deepEqual(h.rows.slice(2, 6).map(r => r.label), ["Время работы", "Время CPU", "Память", "Пик памяти"]);
  assert.equal(values["Время работы"], "16 мин 30 с");
  assert.equal(values["Время CPU"], "1 мин 12 с");
  assert.equal(values["Память"], "46.1 МиБ");
  assert.equal(values["Пик памяти"], "1.1 ГиБ");
  assert.equal(Object.hasOwn(values, "Процесс"), false);
});

test("unavailable resource metrics remain unknown", () => {
  const h = harness();
  h.run('render({ rss_bytes: null, rss_peak_bytes: null, cpu_time_sec: null, update: {} })');
  const values = Object.fromEntries(h.rows.map(r => [r.label, r.value]));
  assert.equal(values["Память"], "—");
  assert.equal(values["Пик памяти"], "—");
  assert.equal(values["Время CPU"], "—");
});

test("durations retain CPU fractions and carry rounded seconds", () => {
  const h = harness();
  for(const [sec, text] of [[0, "0 с"], [0.14, "0.1 с"], [59.96, "1 мин 0 с"], [3661.24, "1 ч 1 мин 1.2 с"], [86400, "1 д 0 с"]]){
    assert.equal(h.run(`elapsed(${sec})`), text);
  }
});

test("markdown code spans close on a backtick run of their own length", () => {
  assert.equal(mdSafe("``a `b` c`` and `d`"), "<p><code>a `b` c</code> and <code>d</code></p>");
  assert.equal(mdSafe("`` `x` ``"), "<p><code>`x`</code></p>");
  assert.equal(mdSafe("a ``b` c"), "<p>a ``b` c</p>");
  assert.equal(mdSafe("a ``` ``x`` ``` b"), "<p>a <code>``x``</code> b</p>");
  assert.equal(mdSafe("``` ``x`` ```. b"), "<p><code>``x``</code>. b</p>");
  assert.equal(mdSafe("```x``` b"), "<p><code>x</code> b</p>");
  assert.equal(mdSafe("````md\n```sh\n**x**\n```\n````\nb"), '<pre><button class="copy" title="Копировать">⧉</button><code>```sh\n**x**\n```</code></pre><p>b</p>');
  assert.equal(mdSafe("````\nprintf ````\n**x**\n`````\nb"), '<pre><button class="copy" title="Копировать">⧉</button><code>printf ````\n**x**</code></pre><p>b</p>');
  assert.equal(mdSafe("a\n```sh\nls\n```\nb"), '<p>a</p><pre><button class="copy" title="Копировать">⧉</button><code>ls</code></pre><p>b</p>');
  assert.equal(mdSafe("| k | v |\n|---|---|\n| ``a|`b`` | c |"),
    "<table><thead><tr><th>k</th><th>v</th></tr></thead><tbody><tr><td><code>a|`b</code></td><td>c</td></tr></tbody></table>");
  assert.equal(mdSafe("| k | v |\n|---|---|\n| `a \\| b` | e |"),
    "<table><thead><tr><th>k</th><th>v</th></tr></thead><tbody><tr><td><code>a | b</code></td><td>e</td></tr></tbody></table>");
});

globalThis.location = { pathname: "/mount/" }; // the files of a message are asked for under it
test("markdown writes links and images out of the message", () => {
  const link = (href, text) => `<a href="${href}" target="_blank" rel="noopener">${text}</a>`;
  for(const [text, html] of [
    ["[**a** `b`](https://x/y)", link("https://x/y", "<b>a</b> <code>b</code>")],
    ["**see [a*b](https://x/*y*).**", "<b>see " + link("https://x/*y*", "a*b") + ".</b>"],
    ["[f](/api/file?ref=t&w=2)", link("/mount/api/file?ref=t&amp;w=2", "f")],
    ["[a](b/c) [https://x](d)", "<u>a</u> <u>https://x</u>"],
    ["![*a* `b`](/api/file?ref=t&w=2&h=3)", '<img class="att" src="/mount/api/file?ref=t&amp;w=2&amp;h=3" alt="*a* b" loading="lazy" width="2" height="3">'],
    ["[![a](https://x/b.png)](https://y)", link("https://y", '<img class="att" src="https://x/b.png" alt="a" loading="lazy">')],
    ["(https://x/a_(b)). **https://y** `https://z`", "(" + link("https://x/a_(b)", "https://x/a_(b)") + "). <b>" + link("https://y", "https://y") + "</b> <code>https://z</code>"],
  ]) assert.equal(mdSafe(text), "<p>" + html + "</p>", text);
});

// Apart from these tags the page gets nothing but escaped text, so a message cannot bring a script.
test("no message reaches into the tags of markdown", () => {
  const url = String.raw`(?:\/mount\/api\/file\?|https?:\/\/)[^"<>\0]*`;
  const tags = new RegExp(String.raw`<(?:\/?(?:p|b|i|s|u|h[1-6]|ul|ol|li|blockquote|table|thead|tbody|tr|pre|code)|\/(?:a|td|th|button)|br|hr|ol start="\d+"|t[dh](?: style="text-align:(?:left|center|right)")?`
    + String.raw`|button class="copy" title="Копировать"|a href="${url}" target="_blank" rel="noopener"|img class="att" src="${url}" alt="[^"<>\0]*" loading="lazy"(?: width="\d+" height="\d+")?)>`, "g");
  const parts = ["![a](https://x/b)", "![a](https://x/", "[a](https://x/", "![", "[", "](", ")", "]", "https://x/", "/api/file?ref=t", "&w=1&h=1", "*", "**", "~~", "`a`", "`", "```", "\n", " ", "|", "|-|-|\n", "- ", "> ", "# ", "a", "0", '"', "'", "<", ">", "&", "\0"];
  let seed = 1;
  const next = n => (seed = seed * 48271 % 2147483647) % n;
  for(let i = 0; i < 30000; i++){
    const text = Array.from({ length: 3 + next(14) }, () => parts[next(parts.length)]).join("");
    assert.doesNotMatch(mdSafe(text).replace(tags, ""), /[<>"]/, JSON.stringify(text));
  }
});

test("markdown reads CRLF line breaks as LF", () => {
  assert.equal(mdSafe("- one\r\n\r\ntwo"), mdSafe("- one\n\ntwo"));
  assert.equal(mdSafe("- one\r\n\r\ntwo"), "<ul><li>one</li></ul><p>two</p>");
  assert.equal(mdSafe("- a\u2028b"), "<ul><li>a\u2028b</li></ul>");
});
