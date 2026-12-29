package history

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDecodeCodexExecTools(t *testing.T) {
	cases := []struct {
		name      string
		input     string
		wantName  string // expected single tool Name; "" means expect nil (fallback)
		wantLabel string // substring the label must contain (when wantName != "")
	}{
		{
			name:      "exec_command quoted keys",
			input:     `const r = await tools.exec_command({"cmd":"brave-search 'CVE-2026-53359'","workdir":"/h","yield_time_ms":10000}); text(r.output);`,
			wantName:  "Exec",
			wantLabel: "brave-search 'CVE-2026-53359'",
		},
		{
			name:      "exec_command unquoted keys",
			input:     `const r = await tools.exec_command({cmd:"sed -n '1,240p' /etc/hosts"}); text(r.output)`,
			wantName:  "Exec",
			wantLabel: "sed -n '1,240p' /etc/hosts",
		},
		{
			name:      "exec_command with escaped backslashes",
			input:     `const r = await tools.exec_command({cmd:"find ~ -type f \\( -name '*.jsonl' \\)"}); text(r.output)`,
			wantName:  "Exec",
			wantLabel: `find ~ -type f \( -name '*.jsonl' \)`,
		},
		{
			name:      "view_image",
			input:     `const a = await tools.view_image({path:"/tmp/klax-attach/image.png", detail:"original"}); image(a.image_url);`,
			wantName:  "ViewImage",
			wantLabel: "/tmp/klax-attach/image.png",
		},
		{
			name:      "apply_patch via const alias (add file -> Write)",
			input:     "const patch = \"*** Begin Patch\\n*** Add File: /tmp/note.md\\n+hi\\n*** End Patch\";\nconst r = await tools.apply_patch(patch); text(r.output);",
			wantName:  "Write",
			wantLabel: "/tmp/note.md",
		},
		{
			name:      "web__run",
			input:     `const r = await tools.web__run({"open":[{"ref_id":"https://x/y"}],"response_length":"long"}); text(JSON.stringify(r));`,
			wantName:  "Web",
			wantLabel: "🌐 Web",
		},
		{
			name:      "write_stdin poll (empty chars) -> Wait, no session id",
			input:     `const r = await tools.write_stdin({session_id: 12345, chars: ""}); text(r.output);`,
			wantName:  "Wait",
			wantLabel: "⏳ Wait",
		},
		{
			name:      "write_stdin with input chars -> Exec input",
			input:     `const r = await tools.write_stdin({session_id: 7, chars: "y\n"}); text(r.output);`,
			wantName:  "Exec",
			wantLabel: "ввод: y",
		},
		{
			name:      "write_stdin with a control character -> Exec input",
			input:     `await tools.write_stdin({session_id: 7, chars: "\u0003"})`,
			wantName:  "Exec",
			wantLabel: "ввод: ^C`",
		},
		{
			name:      "string-aware: tools.* inside the command is not a call",
			input:     `const r = await tools.exec_command({cmd:"echo 'await tools.exec_command(fake)'"}); text(r.output);`,
			wantName:  "Exec",
			wantLabel: "echo 'await tools.exec_command(fake)'",
		},
		{
			name:      "unknown nested tool stays visible",
			input:     `const r = await tools.frobnicate({x:1}); text(r);`,
			wantName:  "frobnicate",
			wantLabel: "🔧 frobnicate",
		},
		{
			name:     "no tools.* call -> nil (keep exec fallback)",
			input:    `text("just a message"); notify("done");`,
			wantName: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows := decodedTools(tc.input, codexStore{})
			if tc.wantName == "" {
				if rows != nil {
					t.Fatalf("want nil (fallback), got %+v", rows)
				}
				return
			}
			if len(rows) != 1 {
				t.Fatalf("want 1 tool, got %d: %+v", len(rows), rows)
			}
			got := rows[:1]
			if got[0].Name != tc.wantName {
				t.Fatalf("name = %q, want %q (label %q)", got[0].Name, tc.wantName, got[0].Label)
			}
			if !strings.Contains(got[0].Label, tc.wantLabel) {
				t.Fatalf("label %q must contain %q", got[0].Label, tc.wantLabel)
			}
		})
	}
}

// The wrapper must decode through readCodex end-to-end, replacing the opaque 🔧 exec.
func TestReadCodexDecodesExecWrapper(t *testing.T) {
	path := writeLines(t, []string{
		`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","input":"const r = await tools.exec_command({cmd:\"pwd\"}); text(r.output);"}}`,
	})
	items, err := readCodex(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || len(items[0].Tools) != 1 {
		t.Fatalf("want 1 tool item, got %+v", items)
	}
	if tc := items[0].Tools[0]; tc.Name != "Exec" || !strings.Contains(tc.Label, "pwd") {
		t.Fatalf("exec wrapper not decoded: %+v", tc)
	}
}

// Every write_stdin poll (empty chars) is a real Wait progress event. None are collapsed, and the
// internal session id remains hidden.
func TestReadCodexWriteStdinPollsStayVisible(t *testing.T) {
	poll := `{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","input":"await tools.write_stdin({session_id: 9, chars: \"\"});"}}`
	cmd := `{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","input":"await tools.exec_command({cmd:\"ls\"});"}}`

	// Three consecutive polls remain three honest progress rows.
	items, err := readCodex(writeLines(t, []string{poll, poll, poll}))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("consecutive polls must remain visible, got %d: %+v", len(items), items)
	}
	for _, item := range items {
		if len(item.Tools) != 1 || item.Tools[0].Name != "Wait" || item.Tools[0].Label != "⏳ Wait" {
			t.Fatalf("want canonical Wait row, got %+v", item)
		}
		if strings.Contains(item.Tools[0].Label, "9") || strings.Contains(item.Tools[0].Label, "session") {
			t.Fatalf("wait row must not expose the internal session id: %q", item.Tools[0].Label)
		}
	}

	// A real command between polls preserves every record in order.
	items, err = readCodex(writeLines(t, []string{poll, poll, cmd, poll}))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 {
		t.Fatalf("poll,poll,cmd,poll must yield four rows, got %d: %+v", len(items), items)
	}
}

// An undecodable wrapper without completion items stays one visible row once its output lands,
// never dropped.
func TestReadCodexExecFallback(t *testing.T) {
	path := writeLines(t, []string{
		`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c","input":"yield_control();"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c","output":[]}}`,
	})
	items, err := readCodex(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || len(items[0].Tools) != 1 {
		t.Fatalf("want single fallback row, got %+v", items)
	}
	if tc := items[0].Tools[0]; tc.Name != "exec" || tc.Label != "🔧 exec" {
		t.Fatalf("want the exec fallback row, got %+v", tc)
	}
}

const batchSrc = `const calls = [{cmd:"pwd", workdir:"/work"}, {cmd:"false", workdir:"/work"}]; await Promise.allSettled(calls.map(x => tools.exec_command(x)))`

func TestDecodeCodexExecBatch(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"const array", batchSrc, "pwd|false"},
		{"inline array, async parenthesized", `await Promise.all([{"cmd":"a"},{cmd:'b'}].map(async (c) => await tools.exec_command(c)));`, "a|b"},
		{"array of command strings", `await Promise.allSettled(["nl -ba x","git diff"].map(async cmd=>text((await tools.exec_command({cmd,workdir:"/w"})).output)))`, "nl -ba x|git diff"},
		{"array of direct calls", `await Promise.allSettled([tools.exec_command({cmd:"a"}), tools.exec_command({cmd:"b"})])`, "a|b"},
		{"concatenated command", `await tools.exec_command({cmd: "ssh " + host, workdir: "/w"})`, "ssh ${host}"},
		{"concatenated literals", `await tools.exec_command({cmd: "cd /w && " + 'ls'})`, "cd /w && ls"},
		{"array before the next statement", "const calls = [{cmd:\"pwd\"}]\nawait Promise.all(calls.map(x => tools.exec_command(x)))", "pwd"},
		{"interpolating template", "await Promise.all(files.map(f => tools.exec_command({cmd: `cat ${f}`})))", "cat ${f}"},
		{"array of calls mapped to outputs", `text([await tools.exec_command({cmd:"pwd"}), await tools.exec_command({cmd:"ls"})].map(r => r.output))`, "pwd|ls"},
		{"regex with a quote", `const q=s=>"'"+s.replace(/'/g,"'\\''")+"'"; text(await tools.exec_command({cmd:"cat "+q("a b")}));`, `cat '${s.replace(/'/g,"'\\''")}'`},
		{"array of ids", "await Promise.all([31,65].map(id => tools.exec_command({cmd:`gh run watch ${id}`})))", "gh run watch 31|gh run watch 65"},
		{"arithmetic of numbers stays open", "await tools.exec_command({cmd:'sleep '+(1+2)}); await tools.exec_command({cmd:1+2+'s'}); await Promise.all([1.50,07].map(n => tools.exec_command({cmd:`x ${n}`})))", "sleep ${1+2}|${1+2}s|x ${n}|x ${n}"},
		{"division is not a regex", `const n = a / 2; await tools.exec_command({cmd:"x/y"})`, "x/y"},
		{"escaped interpolation", "await tools.exec_command({cmd:`echo \\${x} \\`q\\``})", "echo ${x} `q`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := strings.Join(execCommands(t, decodedTools(tc.src, codexStore{})), "|"); got != tc.want {
				t.Fatalf("commands = %q, want %q", got, tc.want)
			}
		})
	}
}

// execCommands returns the command of each Exec row.
func execCommands(t *testing.T, tools []ToolCall) []string {
	t.Helper()
	var out []string
	for _, tc := range tools {
		cmd, ok := strings.CutPrefix(tc.Label, "⚙️ Exec: `")
		if tc.Name != "Exec" || !ok {
			t.Fatalf("not an Exec row: %+v", tc)
		}
		out = append(out, strings.TrimSuffix(cmd, "`"))
	}
	return out
}

// Polling several sessions maps their ids to one Wait row each.
func TestDecodeCodexExecMapPolls(t *testing.T) {
	got := decodedTools(`await Promise.allSettled([1,2].map(async session_id => text(await tools.write_stdin({session_id, chars:""}))))`, codexStore{})
	if len(got) != 2 || got[0].Label != "⏳ Wait" || got[1].Label != "⏳ Wait" {
		t.Fatalf("got %+v", got)
	}
}

// A helper stored by one wrapper expands where a later wrapper calls it: its parameters take the
// call's arguments, and load() reads stored values.
func TestDecodeCodexExecStoredHelpers(t *testing.T) {
	store := codexStore{}
	for _, tc := range []struct{ src, want string }{
		{"store(\"c\",`async cmd=>text((await tools.exec_command({cmd,workdir:'/w'})).output)`);await eval(load(\"c\"))(`git status`)", "git status"},
		{`await eval(load('c'))("ls; pwd")`, "ls; pwd"},
		{"store(\"d\",`async cmd=>text((await tools.exec_command({cmd:\"cd /w && \"+cmd})).output)`)\nawait eval(load(\"d\"))(`make`)", "cd /w && make"},
		{"store('dir','work/x');store('s',`async (q,n)=>{let r=await tools.exec_command({cmd:\"search '\"+q+\"' > \"+load('dir')+\"/\"+n});text(r.output)}`)", ""},
		{`await eval(load('s'))('пульт 4 в 1','p')`, "search 'пульт 4 в 1' > work/x/p"},
		{"store('dir',dir);await eval(load('s'))('q','n')", "search 'q' > ${load('dir')}/n"},
		{"store(\"run\",\"async (cmd, n=3000) => tools.exec_command({cmd,max_output_tokens:n})\");await eval(load(\"run\"))(\"git status\")", "git status"},
		{`await eval(load('missing'))('x')`, ""},
	} {
		if got := strings.Join(execCommands(t, decodedTools(tc.src, store)), "|"); got != tc.want {
			t.Fatalf("%s: commands = %q, want %q", tc.src, got, tc.want)
		}
	}
}

// The names of an array pattern — in a declaration, a loop head or a parameter — stand for the
// elements the source states. A command it states nothing of, also because a name may have got
// another value, is unknown.
func TestDecodeCodexExecArrayPatterns(t *testing.T) {
	const none = "команда не определена"
	for _, tc := range []struct{ name, src, want string }{
		{"declaration", `const [cmd, n] = ["pwd", 3000]; await tools.exec_command({cmd, max_output_tokens: n})`, "`pwd`"},
		{"loop head", `for (const [n, cmd] of [["a","pwd"],["b","date"]]) { text(n); await tools.exec_command({cmd}) }`, "`pwd`|`date`"},
		{"parameter", `await Promise.all([["a","pwd"],["b","date"]].map(async ([n, cmd]) => tools.exec_command({cmd})))`, "`pwd`|`date`"},
		{"skipped, nested and default", `const [, [cmd = "ls"], dir = "/w"] = ["x", ["pwd"], "/v"]; await tools.exec_command({cmd: cmd + " " + dir})`, "`pwd /v`"},
		{"flattened", `const [a, b, c] = ["pwd", ["ls", "date"]].flat(); await tools.exec_command({cmd: c})`, "`date`"},
		{"a flattened parameter", `await Promise.all([[["pwd"], 10]].map(c => { const [cmd] = c.flat(); return tools.exec_command({cmd}) }))`, "`pwd`"},
		{"a function called at once", "store('go',`async (cmd, n) => await (async (cmd, n = 2600) => { text(await tools.exec_command({cmd, max_output_tokens: n})) })('cd /w && ' + cmd, n)`); await eval(load('go'))('make', 100)", "`cd /w && make`"},
		{"called at once twice over", "store('go',`async cmd => (async cmd => (async cmd => tools.exec_command({cmd}))('a && ' + cmd))('b && ' + cmd)`); await eval(load('go'))('c')", "`a && b && c`"},
		{"called at once with a call", `(r => text(r.output))(await tools.exec_command({cmd: "pwd"}))`, "`pwd`"},
		{"a literal that looks like a name", "const [cmd] = ['${cmd}']; await tools.exec_command({cmd})", "`${cmd}`"},
		{"an index is no change", `const out = {}; for (const [cmd] of [["pwd"]]) out[cmd] = await tools.exec_command({cmd})`, "`pwd`"},
		{"partly stated", "const [f] = pick(); await tools.exec_command({cmd: `cat ${f}`}); await tools.exec_command({cmd: 'ls ' + f})", "`cat ${f}`|`ls ${f}`"},
		{"computed", "const cmd = select(); await tools.exec_command({cmd}); await tools.exec_command({cmd: `${pick({a: 1})}`}); await tools.exec_command(opts)", none + "|" + none + "|" + none},
		{"computed array", `const [cmd] = pick(); await tools.exec_command({cmd})`, none},
		{"after a spread", `const [cmd] = [...xs, "pwd"]; await tools.exec_command({cmd})`, none},
		{"after an unknown flattened element", `const [a, cmd] = [xs, "pwd"].flat(); await tools.exec_command({cmd})`, none},
		{"assigned", `let [cmd] = ["pwd"]; if (f) cmd = "rm x"; await tools.exec_command({cmd})`, none},
		{"assigned by a pattern", `let [cmd, b] = ["pwd", "date"]; [cmd, b] = [b, cmd]; await tools.exec_command({cmd})`, "`date`"},
		{"shadowed by a parameter", `const [cmd] = ["pwd"]; const run = cmd => tools.exec_command({cmd}); await run("date")`, "`date`"},
		{"a block's name ends with it", `const [cmd] = pick(); { const [cmd] = ["date"]; await tools.exec_command({cmd}) } await tools.exec_command({cmd})`, "`date`|" + none},
		{"shadowed in a stored function", "store('a',`async x => { const cmd = pick(x); await tools.exec_command({cmd}) }`); store('b',`async cmd => { await tools.exec_command({cmd}); await eval(load('a'))('x') }`); await eval(load('b'))('pwd')", "`pwd`|" + none},
		{"a changed rest parameter", "store('r',`async (...cs) => { cs.push('ls'); await Promise.all(cs.map(cmd => tools.exec_command({cmd}))) }`); await eval(load('r'))('pwd')", "`pwd`|`ls`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, tool := range decodedTools(tc.src, codexStore{}) {
				got = append(got, strings.TrimPrefix(tool.Label, "⚙️ Exec: "))
			}
			if got := strings.Join(got, "|"); got != tc.want {
				t.Fatalf("commands = %q, want %q", got, tc.want)
			}
		})
	}
}

// A command is stated to run, without a mark, only when the wrapper surely runs it with exactly this
// text, whatever the values klax does not know. `~` marks a text with something unknown in it, `?` a
// command that may not run.
func TestDecodeCodexExecCertainty(t *testing.T) {
	const none = "команда не определена"
	run := "const run = cmd => tools.exec_command({cmd}); "
	for _, tc := range []struct{ name, src, want string }{
		{"arguments run before the call", run + `const both = async (a, b) => { await a; await run("c") }; await both(run("a"), run("b"))`, "a|b|c"},
		{"a function nobody calls", `const clean = () => tools.exec_command({cmd:"rm x"}); await tools.exec_command({cmd:"ls"})`, "ls"},
		{"unknown conditions", run + `if (x) run("a"); x && run("b"); x ? run("c") : run("d"); x || run("e"); await run("f")`, "a?|b?|c?|d?|e?|f"},
		{"known conditions", run + `const dry = false; if (dry) run("a"); else run("b"); dry || run("c"); run(dry ? "d" : "e")`, "b|c|e"},
		{"an optional call", run + `x?.each(await run("a")); run("b")`, "a?|b"},
		{"braces in the strings of a template", "await tools.exec_command({cmd: `echo ${'}'} ${`{${'`'}`}.`})", "echo } {`."},
		{"keys after a spread and before it", `await tools.exec_command({...opts, cmd:"a"}); await tools.exec_command({cmd:"b", ...opts}); await tools.exec_command({cmd:"c", ...undefined})`, "a|" + none + "~|c"},
		{"places after a flattened list", run + `const [, b] = [["x", "y"], "z"].flat(); run(b); const [, c] = [list(), "z"].flat(); run(c)`, "y|" + none + "~"},
		{"one list under two names", run + `const a = ["x"], b = a; b.push("y"); a.map(run); seen(b); a.map(run)`, "x|y|" + none + "~?"},
		{"a value set in a part that may not run", run + `let a = "x"; if (y) a = "z"; run(a); const o = {a: "x"}; try { o.a = "y" } catch {} run(o.a)`, none + "~|" + none + "~"},
		{"a loop that may be left", run + `let a = "x"; for (const m of ["y", "z"]) { a = m; if (y) break } run(a); for (const m of ["1", "2"]) { if (y) continue; a = m } run(a)`, none + "~|" + none + "~"},
		{"a list walk that may be cut short", run + `let a = "x"; (async () => { ["y", "z"].map(m => { a = m; if (y) throw 1 }) })(); run(a)`, none + "~"},
		{"after a way out", run + `run("a"); if (x) exit(); run("b")`, "a|b?"},
		{"after a function that may throw", run + `const check = r => { if (r) throw 1 }; run("a"); check(x); run("b"); try { check(x) } finally { run("c") }`, "a|b?|c?"},
		{"after code that is not followed", run + `run("a"); await eval(load("x"))(); run("b")`, "a|b?"},
		{"a return ends its function only", run + `const f = a => { if (a) return "x"; return "y" }; run(f(1)); run(f(z)); run("a")`, "x|" + none + "~|a"},
		{"a task runs on by itself", run + `let a = "x"; const job = async () => { run("a"); await wait(); a = "y"; run("b") }; const j = job(); run(a); await j`, "a|b?|" + none + "~"},
		{"a failure waits for its await", run + `const job = async m => { run(m); if (x) throw 1 }; await Promise.all(["a", "b"].map(job)); run("c")`, "a|b|c?"},
		{"strings", `await tools.exec_command({cmd: "\x41\u0042\t" + '\'' + "a\` + "\n" + `b"}); await tools.exec_command({cmd: "\ud83d\ude00 " + "x"})`, "AB '" + "ab|" + `${"\ud83d\ude00 "}x~`},
		{"ends of statements and comments", "const a = 1 /* x\n */ const b = 4 / 2 / 1\nconst c = /[/']/.test(b) // tools.exec_command({cmd:'x'})\n;[1].map(n => tools.exec_command({cmd: 'n ' + n}))\nif (a) { } else tools.exec_command({cmd:'x'})", "n 1"},
		{"what is no wrapper", `await tools.exec_command({cmd:"a"}); class X {}`, ""},
		{"what an optional chain leaves out", run + `const a = null, b = ["x"]; a?.[run("a")].c(run("b")); b?.map(run); b.missing?.(run("c"))`, "x|c?"},
		{"a value a pattern starts with", run + `let a = "x", b = "x"; try { throw {} } catch ({c = (a = "y")}) {} run(a); const l = [2, "y"]; [l.length, b = "z"] = l; run(b)`, none + "~|" + none + "~"},
		{"eval under another name", run + `let a = "x"; const f = eval; f("a = 'y'"); run(a)`, none + "~?"},
		{"parameters and the names of the body", run + `const a = "x"; function f(get = () => a) { const a = "y"; return get() + a } run(f()); run(((b, get = () => b) => { var b; b += "y"; return get() + b })("x"))`, "xy|xxy"},
		{"arguments change along with parameters", `const o = {cmd: "x"}; function f(p) { arguments[0].cmd = "y" } f(o); await tools.exec_command(o)`, ""},
		{"functions JavaScript calls itself", run + `let a = "x", b = "x"; const o = {toString: () => { a = "y"; return "" }}; text("" + o); run(a); await {then: f => { b = "y"; f() }}; run(b); if (await {then: f => f("")}) run("c")`, none + "~|" + none + "~|c?"},
		{"a tag", "const f = (texts, o) => { o.cmd = 'y' }, o = {cmd: 'x'}; f`a ${o}`; await tools.exec_command(o)", "y"},
		{"what a pass of a loop leaves to the next", run + `const o = {cmd: "x"}, seen = []; for (const f of list()) { if (seen.length) o.cmd = "y"; seen.push(f) } await tools.exec_command(o); let a = "x", on = false; const set = () => { a = "y" }, turn = () => { on = true }; [...list()].map(() => { if (on) set(); turn() }); run(a)`, none + "~|" + none + "~"},
		{"a way out of a later pass", run + `let on = false; do { if (on) run("a"); run("b"); on = true } while (x); run("c"); const s = {on}; for (let i = 0; i < 2; i++) { if (!s.on) exit(); s.on = false } run("d")`, "b|a?|c|d?"},
		{"a pass waits for the one before", run + `let j; for (const f of list()) { await j; j = (async () => { throw 1 })() } run("a")`, "a?"},
		{"what a task has made and changes later", run + `let get; const box = {}; (async () => { let a = "x"; const o = {cmd: a}; get = () => a; box.o = o; await wait(); a = o.cmd = "y" })(); run(get()); await tools.exec_command(box.o)`, none + "~|" + none + "~"},
		{"a task that waits in a loop", run + `let a = "x"; (async () => { for (const f of list()) await f; a = "y" })(); run(a)`, none + "~"},
		{"a helper called in a loop", "const run = async cmd => tools.exec_command({cmd}); for (const f of list()) run(`cat ${f}`)", "cat ${f}~?"},
		{"a finally that may be left by itself", run + `let a = "x"; for (const m of ["y"]) { try { if (q) break } finally { if (q) break; a = m } } run(a)`, none + "~"},
		{"a function given to unknown code may throw later", run + `try { keep(() => { throw 1 }) } catch {} run("a"); text(1); run("b")`, "a|b?"},
		{"members of the kernel's functions", run + `if (x) globalThis.exit(); run("a"); globalThis.exit(); run("b")`, "a?"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			acts, _, _ := decodeCodexExecTools(tc.src, codexStore{})
			var got []string
			for _, a := range acts {
				cmd := strings.Trim(strings.TrimPrefix(a.tool.Label, "⚙️ Exec: "), "`")
				if a.key == "" {
					cmd += "~"
				}
				if a.maybe {
					cmd += "?"
				} else if a.open != (a.key == "") {
					t.Errorf("%s: open = %v", cmd, a.open)
				}
				got = append(got, cmd)
			}
			if got := strings.Join(got, "|"); got != tc.want {
				t.Fatalf("commands = %q, want %q", got, tc.want)
			}
		})
	}
}

// load gives back exactly what store kept last, or nothing is known of it.
func TestDecodeCodexExecMemory(t *testing.T) {
	store := codexStore{}
	const none = "команда не определена"
	for _, tc := range []struct{ src, want string }{
		{`store("a", "x"); store("b", ["y", {c: "z"}]); store("part-1", "p")`, ""},
		{`const b = load("b"); b.push("w"); await tools.exec_command({cmd: load("a") + b[1].c + load("b").length})`, "`xz2`"},
		{`if (q) store("a", "w"); const keep = async (n, v) => { await v; store("part-" + n, v) }; keep(q, 1)`, ""},
		{`await tools.exec_command({cmd: load("a")}); await tools.exec_command({cmd: load("part-1")}); await tools.exec_command({cmd: load("b")[0]})`, none + "|" + none + "|`y`"},
		{`store("a", "v"); if (q) exit(); store("b", ["u"])`, ""},
		{`await tools.exec_command({cmd: load("a")}); await tools.exec_command({cmd: load("b")[0]})`, "`v`|" + none},
		{`store("a", "broken"`, ""},
		{`await tools.exec_command({cmd: load("a")})`, none},
		{`store("a", "x"); store("b", "x"); store("c", ["x", undefined]); const l = null; l?.[store("a", "y")]; try { throw {} } catch ({e = store("b", "y")}) {}`, ""},
		{`await tools.exec_command({cmd: load("a")}); await tools.exec_command({cmd: load("b")}); await tools.exec_command({cmd: load("c")[1] + "x"})`, "`x`|" + none + "|`${load(\"c\")[1]}x`"},
		{`store("b", "x"); const s = {}; for (const f of list()) { if (s.on) store("b", "y"); s.on = 1 }`, ""},
		{`await tools.exec_command({cmd: load("a")}); await tools.exec_command({cmd: load("b")}); store.call(null, "a", "y")`, "`x`|" + none},
		{`await tools.exec_command({cmd: load("a")})`, none},
	} {
		var got []string
		for _, tool := range decodedTools(tc.src, store) {
			got = append(got, strings.TrimPrefix(tool.Label, "⚙️ Exec: "))
		}
		if got := strings.Join(got, "|"); got != tc.want {
			t.Fatalf("%s: commands = %q, want %q", tc.src, got, tc.want)
		}
	}
}

// Decoding takes bounded work, whatever the wrapper holds.
func TestDecodeCodexExecLimits(t *testing.T) {
	for name, src := range map[string]string{
		"nesting":   strings.Repeat("[", maxExecInput/2) + strings.Repeat("]", maxExecInput/2),
		"recursion": `const f = n => { f(n); f(n) }; f(1)`,
		"loops":     `const l = [1,2,3,4,5,6,7,8,9]; ` + strings.Repeat("for (const a of l) ", 9) + `text(a)`,
		"doubling":  `let l = ["x"]; ` + strings.Repeat("l = [...l, ...l]; ", 40),
		"growth":    `const l = ["x"]; for (const a of l) l.push(a)`,
		"length":    `text("` + strings.Repeat("x", maxExecInput) + `")`,
		"copies":    `const l = [` + strings.Repeat("0,", 4000) + `]; [` + strings.Repeat("l,", 4000) + `].flat()`,
		"holes":     `const f = ([` + strings.Repeat(",", 50000) + `]) => 1; ` + strings.Repeat("f(); ", 10000),
		"cycle":     `const l = [` + strings.Repeat("0,", 20000) + `]; l[0] = l; store("l", l)`,
		"changes":   `let v; ` + strings.Repeat("if (a) { ", 180) + strings.Repeat("v = 1; ", 15000) + strings.Repeat("}", 180),
		"long rows": `let s = "x"; ` + strings.Repeat("s += s; ", 16) + `tools.view_image({path: s})`,
	} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		if acts, _, opaque := decodeCodexExecTools(src, codexStore{}); len(acts) > 0 || !opaque {
			t.Errorf("%s: %d actions, opaque %v", name, len(acts), opaque)
		}
		if runtime.ReadMemStats(&after); after.TotalAlloc-before.TotalAlloc > 64<<20 {
			t.Errorf("%s takes %d bytes", name, after.TotalAlloc-before.TotalAlloc)
		}
	}
	store := codexStore{}
	for i := range 100 {
		decodeCodexExecTools(fmt.Sprintf(`let s = "x"; %s store("a%d", s)`, strings.Repeat("s += s; ", 16), i), store)
	}
	if size := jsSize(&jsObject{fields: store}); size > maxJSMemory+64 || size < maxJSMemory/2 {
		t.Errorf("%d bytes are kept between wrappers", size)
	}
	store = codexStore{}
	for i := range 4 {
		decodeCodexExecTools(fmt.Sprintf(`[%s].forEach((v, i) => { store("%d-" + i, 1) })`, strings.Repeat("0,", 1000), i), store)
	}
	if n := len(store); n > maxJSMemory/jsNameCost || n < 900 {
		t.Errorf("%d names are kept between wrappers", n)
	}
	store = codexStore{}
	heap := func() int64 {
		var m runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m)
		return int64(m.HeapAlloc)
	}
	before := heap()
	for i := range 40 {
		decodeCodexExecTools(fmt.Sprintf(`store("a%d", ["x", 1, true, {b: "y"}]) //%s`, i, strings.Repeat("-", 100000)), store)
	}
	if size := heap() - before; len(store) != 40 || size > 1<<20 {
		t.Errorf("%d values between wrappers take %d bytes", len(store), size)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

var execT0 = time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)

func execStamp(ms int) string {
	return execT0.Add(time.Duration(ms) * time.Millisecond).Format(time.RFC3339Nano)
}

func execUser(ms int, text string) string {
	return `{"timestamp":"` + execStamp(ms) + `","type":"event_msg","payload":{"type":"user_message","message":` + jsonString(text) + `}}`
}

// execUserItem is a turn's start in a rollout that carries completed items.
func execUserItem(ms int, text string) string {
	return `{"timestamp":"` + execStamp(ms) + `","type":"event_msg","payload":{"type":"item_completed","thread_id":"t","turn_id":"u","item":{"type":"UserMessage","id":"m","content":[{"type":"text","text":` + jsonString(text) + `}]}}}`
}

func execCall(ms int, id, src string) string {
	return `{"timestamp":"` + execStamp(ms) + `","type":"response_item","payload":{"type":"custom_tool_call","status":"completed","call_id":"` + id + `","name":"exec","input":` + jsonString(src) + `}}`
}

func execOutput(ms int, id string) string {
	return `{"timestamp":"` + execStamp(ms) + `","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"` + id + `","output":[{"type":"input_text","text":"x"}]}}`
}

func execDone(ms int, cmd string, exit int) string {
	argv, _ := json.Marshal([]string{"/bin/bash", "-lc", cmd})
	return fmt.Sprintf(`{"timestamp":"%s","type":"event_msg","payload":{"type":"item_completed","thread_id":"t","turn_id":"u","item":{"type":"CommandExecution","id":"exec-%d","command":%s,"cwd":"file:///work","status":"completed","aggregated_output":"","exit_code":%d,"duration":{"secs":0,"nanos":1000000}},"completed_at_ms":%d}}`,
		execStamp(ms), ms, argv, exit, execT0.Add(time.Duration(ms)*time.Millisecond).UnixMilli())
}

var batchLines = []string{
	execUser(0, "go"),
	execCall(100, "call_1", batchSrc),
	execDone(130, "false", 1),
	execDone(150, "pwd", 0),
	execOutput(160, "call_1"),
	execCall(200, "call_2", `store("c",`+"`async cmd=>text((await tools.exec_command({cmd})).output)`"+`)`),
	execOutput(210, "call_2"),
	execCall(300, "call_3", `await eval(load("c"))("ls")`),
	execDone(320, "ls", 0),
	execOutput(330, "call_3"),
}

// A wrapper row is final when it lands: completion events and outputs never change it, and
// indexing record by record or at arbitrary byte boundaries never mutates a published snapshot
// and ends where indexing the finished file once ends.
func TestCodexExecRowsAreFinal(t *testing.T) {
	got := checkFinalRows(t, batchLines)
	if len(got) != 4 || !reflect.DeepEqual(execCommands(t, got[1].Tools), []string{"pwd", "false"}) ||
		got[2].Tools[0].Label != "🧮 JS · store" || !reflect.DeepEqual(execCommands(t, got[3].Tools), []string{"ls"}) {
		t.Fatalf("items = %+v", got)
	}
}

// checkFinalRows indexes lines record by record and at random byte boundaries, checks that no
// published row changes and that every way ends as one full read, and returns its items.
func checkFinalRows(t *testing.T, lines []string) []Item {
	t.Helper()
	data := strings.Join(lines, "\n") + "\n"
	want := fullLoad(t, data)
	path := filepath.Join(t.TempDir(), "lines.jsonl")
	var seen []Item
	for _, line := range lines {
		appendFile(t, path, line+"\n")
		snap, err := loadTranscript("codex", "s", path)
		if err != nil {
			t.Fatal(err)
		}
		if len(seen) > 0 && !reflect.DeepEqual(snap.items[:len(seen)], seen) {
			t.Fatalf("a published row changed: %+v, was %+v", snap.items, seen)
		}
		seen = cloneItems(snap.items)
	}
	rng := rand.New(rand.NewSource(2))
	for round := 0; round < 20; round++ {
		path := filepath.Join(t.TempDir(), "grow.jsonl")
		var snaps []transcriptSnapshot
		var copies [][]Item
		for pos := 0; pos < len(data); {
			n := min(1+rng.Intn(256), len(data)-pos)
			appendFile(t, path, data[pos:pos+n])
			pos += n
			snap, err := loadTranscript("codex", "s", path)
			if err != nil {
				t.Fatal(err)
			}
			snaps, copies = append(snaps, snap), append(copies, cloneItems(snap.items))
		}
		if last := snaps[len(snaps)-1]; !reflect.DeepEqual(last.items, want.items) {
			t.Fatalf("round %d: incremental index differs from full read:\n%+v\n%+v", round, last.items, want.items)
		}
		for i := range snaps {
			if !reflect.DeepEqual(snaps[i].items, copies[i]) {
				t.Fatalf("round %d: published snapshot %d was mutated", round, i)
			}
		}
	}
	return want.items
}

func cloneItems(items []Item) []Item {
	out := slices.Clone(items)
	for i := range out {
		out[i].Tools = slices.Clone(out[i].Tools)
	}
	return out
}

func decodedTools(src string, store codexStore) []ToolCall {
	var out []ToolCall
	acts, _, _ := decodeCodexExecTools(src, store)
	for _, a := range acts {
		out = append(out, a.tool)
	}
	return out
}

func execFileChange(ms int, changes map[string]string) string {
	m := map[string]map[string]string{}
	for path, kind := range changes {
		m[path] = map[string]string{"type": kind, "unified_diff": "@@"}
	}
	b, _ := json.Marshal(m)
	return fmt.Sprintf(`{"timestamp":"%s","type":"event_msg","payload":{"type":"item_completed","thread_id":"t","turn_id":"u","item":{"type":"FileChange","id":"exec-%d","changes":%s,"status":"completed"}}}`, execStamp(ms), ms, b)
}

func execRunning(ms int, id string) string {
	return `{"timestamp":"` + execStamp(ms) + `","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"` + id + `","output":[{"type":"input_text","text":"Script running with cell ID 3\nWall time 10.0 seconds\nOutput:"}]}}`
}

func execWait(ms int) string {
	return `{"timestamp":"` + execStamp(ms) + `","type":"response_item","payload":{"type":"function_call","name":"wait","arguments":"{\"cell_id\":\"3\",\"yield_time_ms\":30000}","call_id":"w` + fmt.Sprint(ms) + `"}}`
}

func execTaskComplete(ms int) string {
	return `{"timestamp":"` + execStamp(ms) + `","type":"event_msg","payload":{"type":"task_complete","turn_id":"u"}}`
}

// toolLabels returns the tool rows of items after the user message, one label per row.
func toolLabels(items []Item) []string {
	var out []string
	for _, it := range items {
		for _, tc := range it.Tools {
			out = append(out, tc.Label)
		}
	}
	return out
}

const execPatch = "*** Begin Patch\n*** Update File: a.go\n@@\n-x\n+y\n*** Update File: b.go\n@@\n-x\n+y\n*** End Patch"

// Rows of a turn whose wrappers batch commands through a stored helper: exactly decoded commands
// show at once in launch order and their completion items add nothing; commands and patches
// the source does not state show from their completion items; a wrapper that left a command
// open and got no completion item shows its decoded rows at the end of the turn, as the command
// may outlive the wrapper's script.
func TestCodexExecCompletionRows(t *testing.T) {
	helper := "store('h',`async(...cmds)=>{const rs=await Promise.allSettled(cmds.map(cmd=>tools.exec_command({cmd,workdir:'/w',yield_time_ms:30000})));for(const r of rs)text(r.status==='fulfilled'?r.value.output:String(r.reason))}`)"
	lines := []string{
		execUser(0, "go"),
		// The helper is defined and called in one wrapper; commands complete out of order.
		execCall(100, "c1", helper+";\nawait eval(load('h'))('head -45 notes.md','date','date')"),
		execDone(110, "date", 0),
		execDone(115, "date", 0),
		execDone(120, "head -45 notes.md", 0),
		execOutput(130, "c1"),
		// Computed commands: only completion items say what ran.
		execCall(200, "c2", "const fs=changed();await eval(load('h'))(...fs.map(f=>'sed -n 1,20p '+f))"),
		execDone(220, "sed -n 1,20p b.go", 0),
		execDone(230, "sed -n 1,20p a.go", 2),
		execOutput(240, "c2"),
		// Mixed: a literal patch and a template command whose ${} only the completion resolves.
		execCall(300, "c3", "const patch = "+jsonString(execPatch)+";\nawait tools.apply_patch(patch);\nawait tools.exec_command({cmd:`go test ./${pkg}`})"),
		execFileChange(310, map[string]string{"/w/a.go": "update", "/w/b.go": "update"}),
		execDone(320, "go test ./internal/x", 0),
		execOutput(330, "c3"),
		// A computed patch shows from its file change.
		execCall(400, "c4", "await tools.apply_patch(mk())"),
		execFileChange(410, map[string]string{"/w/new.md": "add"}),
		execOutput(420, "c4"),
		// No completion items: the decoded row with its ${} at the end of the turn, then a wrapper
		// with no tools call.
		execCall(500, "c5", "await tools.exec_command({cmd:`cat ${f}`})"),
		execOutput(510, "c5"),
		execCall(600, "c6", "text(load('h').length)"),
		execOutput(610, "c6"),
		// A long command decoded in this wrapper completes after its output, during the next one.
		execCall(700, "c7", "await tools.exec_command({cmd:'make',yield_time_ms:1000})"),
		execOutput(710, "c7"),
		execCall(800, "c8", "await tools.write_stdin({session_id:1,chars:''})"),
		execDone(810, "make", 0),
		execOutput(820, "c8"),
		// Interrupted before its output: settled at the end of the turn.
		execCall(900, "c9", "await run()"),
		execTaskComplete(950),
	}
	want := []string{
		"⚙️ Exec: `head -45 notes.md`", "⚙️ Exec: `date`", "⚙️ Exec: `date`",
		"⚙️ Exec: `sed -n 1,20p b.go`", "⚙️ Exec: `sed -n 1,20p a.go`",
		"✏️ Edit: a.go, b.go", "⚙️ Exec: `go test ./internal/x`",
		"📝 Write: /w/new.md",
		"🧮 JS · load",
		"⚙️ Exec: `make`",
		"⏳ Wait",
		"🔧 exec",
		"⚙️ Exec: `cat ${f}`",
	}
	items := checkFinalRows(t, lines)
	if got := toolLabels(items); !reflect.DeepEqual(got, want) {
		t.Fatalf("rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A completion item of a command a shown row stands for is consumed once per row, also after
// the output or in a later turn; a repeat run by an undecodable wrapper still shows.
func TestCodexExecCompletionRepeats(t *testing.T) {
	lines := []string{
		execUser(0, "go"),
		execCall(100, "c1", "await tools.exec_command({cmd:'git status'})"),
		execDone(110, "git status", 0),
		execOutput(120, "c1"),
		execCall(200, "c2", "await eval(load('r'))(cmds)"),
		execDone(210, "git status", 0),
		execOutput(220, "c2"),
		execCall(250, "c5", "await tools.exec_command({cmd:`echo \\${x}`})"),
		execOutput(255, "c5"),
		execDone(260, "echo ${x}", 0),
		execCall(300, "c3", "await tools.exec_command({cmd:'sleep 9'})"),
		execTaskComplete(310),
		execUser(400, "again"),
		execDone(410, "sleep 9", 0),
		execCall(500, "c4", "await eval(load('r'))(cmds)"),
		execDone(510, "sleep 9", 0),
		execOutput(520, "c4"),
	}
	want := []string{"⚙️ Exec: `git status`", "⚙️ Exec: `git status`", "⚙️ Exec: `echo ${x}`", "⚙️ Exec: `sleep 9`", "⚙️ Exec: `sleep 9`"}
	if got := toolLabels(checkFinalRows(t, lines)); !reflect.DeepEqual(got, want) {
		t.Fatalf("rows = %q, want %q", got, want)
	}
}

// A stored function that takes its command out of an array pattern shows every command once and in
// launch order, like the same commands written out: with their completion items, late, out of order
// or without them.
func TestCodexExecPatternCommands(t *testing.T) {
	helper := "store(\"r\",`async (...cs)=>Promise.all(cs.map(async c=>{let [cmd,max_output_tokens]=[c].flat();let r=await tools.exec_command({cmd,max_output_tokens});text(r.output)}))`);"
	for _, src := range []string{
		`await tools.exec_command({cmd:"pwd"});await tools.exec_command({cmd:"date"})`,
		helper + `await eval(load("r"))("pwd","date")`,
		helper + `await eval(load("r"))(["pwd",3000],"date")`,
		helper + `await eval(load("r"))("pwd");await eval(load("r"))("date")`,
	} {
		for _, rest := range [][]string{
			{execOutput(5, "a")},
			{execDone(2, "pwd", 0), execDone(3, "date", 0), execOutput(5, "a")},
			{execDone(2, "date", 0), execOutput(5, "a")},
			{execOutput(5, "a"), execDone(6, "date", 0), execDone(7, "pwd", 0)},
		} {
			lines := append([]string{execUser(0, "go"), execCall(1, "a", src)}, append(rest, execTaskComplete(9))...)
			if got := toolLabels(checkFinalRows(t, lines)); !reflect.DeepEqual(got, []string{"⚙️ Exec: `pwd`", "⚙️ Exec: `date`"}) {
				t.Fatalf("%s\nrows = %q", strings.Join(lines, "\n"), got)
			}
		}
	}
	lines := []string{
		execUser(0, "go"),
		execCall(100, "a", helper+`await eval(load("r"))("pwd","pwd")`),
		execDone(110, "pwd", 0),
		execDone(120, "pwd", 0),
		execOutput(130, "a"),
		execCall(200, "b", `await eval(load("r"))("pwd",["ls",100])`),
		execDone(210, "ls", 0),
		execOutput(220, "b"),
		execTaskComplete(300),
	}
	want := []string{"⚙️ Exec: `pwd`", "⚙️ Exec: `pwd`", "⚙️ Exec: `pwd`", "⚙️ Exec: `ls`"}
	if got := toolLabels(checkFinalRows(t, lines)); !reflect.DeepEqual(got, want) {
		t.Fatalf("rows = %q, want %q", got, want)
	}
}

// Findings of the completion rows: each scenario ends as a full read and keeps published rows.
func TestCodexExecCompletionCases(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lines []string
		want  []string
	}{
		{"a wrapper that runs no tools shows at once and is not hidden by another's item", []string{
			execUser(0, "go"),
			execCall(100, "a", "text(1)"),
			execOutput(110, "a"),
			execCall(200, "b", "await eval(load('x'))()"),
			execDone(210, "date", 0),
			execOutput(220, "b"),
		}, []string{"🔧 exec", "⚙️ Exec: `date`"}},
		{"a computed repeat completing before the shown run's late item", []string{
			execUser(0, "go"),
			execCall(100, "a", "await tools.exec_command({cmd:'date',yield_time_ms:10})"),
			execOutput(110, "a"),
			execCall(200, "b", "await eval(load('x'))()"),
			execDone(210, "date", 0),
			execOutput(220, "b"),
			execDone(300, "date", 0),
		}, []string{"⚙️ Exec: `date`", "⚙️ Exec: `date`"}},
		{"an unbound parameter shadows the outer name", []string{
			execUser(0, "go"),
			execCall(100, "a", "store('h',`async(cmd)=>tools.exec_command({cmd})`);const xs=['a','b'];await Promise.all(xs.map(cmd=>eval(load('h'))(q(cmd))))"),
			execDone(110, "'a'", 0),
			execDone(120, "'b'", 0),
			execOutput(130, "a"),
		}, []string{"⚙️ Exec: `'a'`", "⚙️ Exec: `'b'`"}},
		{"a line continuation is decoded, an undecoded escape waits for the item", []string{
			execUser(0, "go"),
			execCall(100, "a", "await tools.exec_command({cmd:`ls \\\n-la`})"),
			execDone(110, "ls -la", 0),
			execOutput(120, "a"),
			execCall(200, "b", "await tools.exec_command({cmd:'echo \\u0041'})"),
			execDone(210, "echo A", 0),
			execOutput(220, "b"),
		}, []string{"⚙️ Exec: `ls -la`", "⚙️ Exec: `echo A`"}},
		{"a computed patch shows its file change", []string{
			execUser(0, "go"),
			execCall(100, "a", "const p = \"*** Begin Patch\\n*** Add File: \" + f + \"\\n+x\\n*** End Patch\";\nawait tools.apply_patch(p)"),
			execFileChange(110, map[string]string{"/w/a": "add"}),
			execOutput(120, "a"),
		}, []string{"📝 Write: /w/a"}},
		{"a patch concatenated over lines is known", []string{
			execUser(0, "go"),
			execCall(100, "a", "const f = \"a\";\nconst p = \"*** Begin Patch\\n*** Add File: \"\n  + f + \"\\n+x\\n*** End Patch\";\nawait tools.apply_patch(p)"),
			execFileChange(110, map[string]string{"/w/a": "add"}),
			execOutput(120, "a"),
		}, []string{"📝 Write: a"}},
		{"a turn's late item after its end is not shown", []string{
			execUser(0, "go"),
			execCall(100, "a", "await eval(load('x'))()"),
			execOutput(110, "a"),
			`{"timestamp":"` + execStamp(200) + `","type":"event_msg","payload":{"type":"task_complete","turn_id":"u","error":{"message":"boom"}}}`,
			execDone(300, "make", 0),
			execUser(400, "next"),
			execDone(410, "date", 0),
		}, []string{"🔧 exec", "⚙️ Exec: `date`"}},
		{"memory work of the exec kernel is labelled by its calls, a nested tool by itself", []string{
			execUser(0, "go"),
			execCall(100, "a", `text(load("doc").split("\n").filter(l=>l.startsWith("#")))`),
			execOutput(110, "a"),
			execCall(200, "b", `store("part", load("doc").slice(1))`),
			execOutput(210, "b"),
			execCall(300, "c", `let t=eval(load("fmt")); store("out", t(load("part")))`),
			execOutput(310, "c"),
			execCall(400, "d", `text(load("out").length); text((await tools.clock__curr_time({})).current_time)`),
			execOutput(410, "d"),
			execCall(500, "e", `let info=await eval(load("m"))("git status -sb")`),
			execDone(510, "git status -sb", 0),
			execOutput(520, "e"),
		}, []string{"🧮 JS · load", "🧮 JS · store", "🔧 exec", "🕒 Time", "⚙️ Exec: `git status -sb`"}},
		{"calls named in literals or as properties are not the kernel's, unknown tools stay", []string{
			execUser(0, "go"),
			execCall(100, "a", `text("store(x) via tools.exec_command({cmd:'rm -rf /'})")`),
			execOutput(110, "a"),
			execCall(200, "b", `text(doc.load("x")); text(cache .store(1))`),
			execOutput(210, "b"),
			execCall(300, "c", `store("k", 1); text(await tools.frobnicate({}))`),
			execOutput(310, "c"),
			execCall(400, "d", `text(load("k")); await eval(load("run"))()`),
			execOutput(410, "d"),
		}, []string{"🔧 exec", "🔧 exec", "🔧 frobnicate", "🔧 exec"}},
		{"a memory wrapper waiting for its output is replaced by its late command item, one that only names a tool does not wait", []string{
			execUser(0, "go"),
			execCall(100, "a", `store("r", await eval(load("m"))("make"))`),
			execOutput(110, "a"),
			execDone(120, "make", 0),
			execCall(200, "b", `text("tools.")`),
			execDone(210, "date", 0),
			execOutput(220, "b"),
			execCall(300, "c", `store("s", "tools.exec_command")`),
			execTaskComplete(310),
		}, []string{"🔧 exec", "⚙️ Exec: `make`", "🔧 exec", "⚙️ Exec: `date`", "🧮 JS · store"}},
		{"the kernel's memory ends with the turn: a helper of an earlier turn is unknown, a real repeat stays", []string{
			execUser(0, "go"),
			execCall(100, "a", "store(\"b\",`async cmds=>{for(const r of await Promise.allSettled(cmds.map(cmd=>tools.exec_command({cmd}))))text(r)}`)"),
			execOutput(110, "a"),
			execTaskComplete(200),
			`{"timestamp":"` + execStamp(250) + `","type":"event_msg","payload":{"type":"task_started","turn_id":"v"}}`,
			execUser(300, "next"),
			execCall(400, "b", `await eval(load("b"))(["pwd","date","ls"])`),
			`{"timestamp":"` + execStamp(410) + `","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"b","output":[{"type":"input_text","text":"Script failed\nTypeError: eval(...) is not a function"}]}}`,
			execCall(500, "c", "store(\"b\",`async cmds=>{for(const r of await Promise.allSettled(cmds.map(cmd=>tools.exec_command({cmd}))))text(r)}`);await eval(load(\"b\"))([\"pwd\",\"date\",\"ls\"])"),
			execDone(510, "date", 0),
			execDone(520, "pwd", 0),
			execDone(530, "ls", 0),
			execOutput(540, "c"),
			execCall(600, "d", `await eval(load("b"))(["pwd"])`),
			execDone(610, "pwd", 0),
			execOutput(620, "d"),
		}, []string{"🧮 JS · store", "🔧 exec", "⚙️ Exec: `pwd`", "⚙️ Exec: `date`", "⚙️ Exec: `ls`", "⚙️ Exec: `pwd`"}},
		{"images viewed over an array show one row each, an unknown path without a name", []string{
			execUser(0, "go"),
			execCall(100, "a", "for (const name of ['image','image-2']) image((await tools.view_image({path:`/tmp/demo/${name}.png`})).image_url)"),
			execOutput(110, "a"),
			execCall(200, "b", "store(\"show\",`async (d,ns)=>{for(const n of ns)image(await tools.view_image({path:'/tmp/'+d+'/'+n+'.png'}))}`);await eval(load('show'))('demo',[16,32,64])"),
			execOutput(210, "b"),
			execCall(300, "c", `text(await tools.exec_command({cmd:"ls"})); for (const f of ["a","b"]) image(await tools.view_image({path:d+'/icon-'+f+'.png'}))`),
			execDone(310, "ls", 0),
			execOutput(320, "c"),
			execCall(400, "d", `let ps=(await tools.exec_command({cmd:"ls *.png"})).output.split("\n");for(let path of ps){let im=await tools.view_image({path});image(im.image_url)}`),
			execDone(410, "ls *.png", 0),
			execOutput(420, "d"),
			execCall(500, "e", `const rr=pick(); await Promise.all(rr.map(p=>tools.view_image({path:p})))`),
			execOutput(510, "e"),
		}, []string{
			"🖼️ Image: /tmp/demo/image.png", "🖼️ Image: /tmp/demo/image-2.png",
			"🖼️ Image: /tmp/demo/16.png", "🖼️ Image: /tmp/demo/32.png", "🖼️ Image: /tmp/demo/64.png",
			"⚙️ Exec: `ls`", "🖼️ Image", "🖼️ Image",
			"⚙️ Exec: `ls *.png`", "🖼️ Images",
			"🖼️ Images",
		}},
		{"image generation and editing show no prompt or paths", []string{
			execUser(0, "go"),
			execCall(100, "a", `const r = await tools.image_gen__imagegen({prompt:"a cat"})`),
			execOutput(110, "a"),
			execCall(200, "b", `const r=await tools.image_gen__imagegen({referenced_image_paths:["/tmp/a.png"],prompt:"edit"})`),
			execOutput(210, "b"),
			execCall(300, "c", `await tools.image_gen__imagegen({referenced_image_paths:refs,prompt:"edit"})`),
			execOutput(310, "c"),
		}, []string{"🎨 Image gen", "🎨 Image edit", "🎨 Image"}},
		{"a command outliving its script shows once, from its completion item, after the polls", []string{
			execUser(0, "go"),
			execCall(100, "a", "store(\"sh\",`async(cmd,args={})=>{const r=await tools.exec_command({cmd:\"set -eu; \"+cmd,yield_time_ms:30000,...args});text(r)}`);store(\"collect\",pick())"),
			execOutput(110, "a"),
			execCall(200, "b", `await eval(load("sh"))(load("collect"))`),
			execOutput(210, "b"),
			execCall(300, "c", `text(await tools.write_stdin({session_id:5,chars:""}))`),
			execRunning(310, "c"),
			execDone(320, "set -eu; make a && make b", 0),
			execWait(330),
			execCall(400, "d", "store(\"run\",`async cmd=>text(await tools.exec_command({cmd,yield_time_ms:1000}))`);await eval(load(\"run\"))(load(\"collect\"))"),
			execOutput(410, "d"),
			execCall(500, "e", `await eval(load("run"))(load("collect"))`),
			execOutput(510, "e"),
			execDone(520, `echo "${HOME}"`, 0),
			execDone(530, `echo "${HOME}"`, 0),
			execCall(600, "f", `await eval(load("run"))(load("collect"))`),
			execOutput(610, "f"),
			execTaskComplete(700),
		}, []string{
			"🧮 JS · store", "⏳ Wait", "⚙️ Exec: `set -eu; make a && make b`", "⏳ Wait",
			"⚙️ Exec: `echo \"${HOME}\"`", "⚙️ Exec: `echo \"${HOME}\"`",
			"⚙️ Exec: команда не определена",
		}},
		{"a script running on waits for its items; a poll that may not run is no row", []string{
			execUser(0, "go"),
			execCall(100, "a", "store(\"s\",`async s=>{let r=await tools.exec_command({cmd:\"echo \"+s,yield_time_ms:30000});while(r.session_id)r=await tools.write_stdin({session_id:r.session_id,chars:\"\"});return r.output}`);text(await eval(load(\"s\"))(\"hi\"))"),
			execDone(110, "echo hi", 0),
			execOutput(120, "a"),
			execCall(200, "b", `if (r.session_id) { await tools.write_stdin({session_id:1,chars:""}) } else await tools.write_stdin({session_id:1,chars:""}); await tools.write_stdin({session_id:1,chars:""})`),
			execOutput(210, "b"),
			execCall(300, "c", `await eval(load("x"))()`),
			execRunning(310, "c"),
			execWait(320),
			execDone(330, "sleep 5", 0),
		}, []string{"⚙️ Exec: `echo hi`", "⏳ Wait", "⏳ Wait", "⚙️ Exec: `sleep 5`"}},
		{"long commands of several scripts each show once, whatever order they complete in", []string{
			execUser(0, "go"),
			execCall(100, "a", `await tools.exec_command({cmd:a+" build",yield_time_ms:1000})`),
			execOutput(110, "a"),
			execCall(200, "b", `await tools.exec_command({cmd:b+" test",yield_time_ms:1000})`),
			execOutput(210, "b"),
			execDone(300, "make test", 0),
			execDone(310, "make build", 0),
			execCall(400, "c", `await tools.exec_command({cmd:c+" lint",yield_time_ms:1000})`),
			execOutput(410, "c"),
			execCall(500, "d", `await tools.exec_command({cmd:d+" vet",yield_time_ms:1000})`),
			execOutput(510, "d"),
			execDone(600, "go vet", 0),
			execTaskComplete(700),
		}, []string{"⚙️ Exec: `make test`", "⚙️ Exec: `make build`", "⚙️ Exec: `go vet`", "⚙️ Exec: `${d} vet`"}},
		{"a command in a branch that did not run is no row", []string{
			execUser(0, "go"),
			execCall(100, "a", `if (f) await tools.exec_command({cmd:'rm x'}); else await tools.exec_command({cmd:'touch x'})`),
			execDone(110, "touch x", 0),
			execOutput(120, "a"),
			execCall(200, "b", `if (f) await tools.exec_command({cmd:'rm y',yield_time_ms:1000}); else await tools.exec_command({cmd:'sleep 9',yield_time_ms:1000})`),
			execOutput(210, "b"),
			execDone(300, "sleep 9", 0),
			execCall(400, "c", `await tools.exec_command({cmd:'ls'}); while (again()) await tools.exec_command({cmd:'rm z'})`),
			execDone(410, "ls", 0),
			execOutput(420, "c"),
			execTaskComplete(500),
		}, []string{"⚙️ Exec: `touch x`", "⚙️ Exec: `sleep 9`", "⚙️ Exec: `ls`"}},
		{"without completion items in the rollout a branch's command shows as decoded", []string{
			execUser(0, "go"),
			execCall(100, "a", `if (f) await tools.exec_command({cmd:'rm x'})`),
			execOutput(110, "a"),
			execTaskComplete(200),
		}, []string{"⚙️ Exec: `rm x`"}},
		{"an item takes one waiting row: other scripts' commands and unknown work stay", []string{
			execUser(0, "go"),
			execCall(100, "a", `await tools.exec_command({cmd,yield_time_ms:1})`),
			execOutput(110, "a"),
			execCall(200, "b", `await tools.exec_command({cmd,yield_time_ms:1}); await eval(load("missing"))(); await tools.apply_patch(mk())`),
			execDone(210, "make a", 0),
			execFileChange(220, map[string]string{"/w/b.go": "update"}),
			execOutput(230, "b"),
			execTaskComplete(300),
		}, []string{"⚙️ Exec: `make a`", "✏️ Edit: /w/b.go", "🔧 exec", "⚙️ Exec: команда не определена"}},
		{"a command that surely ran takes an item before one in a branch", []string{
			execUser(0, "go"),
			execCall(100, "a", `const cmd="sleep 5"; await tools.exec_command({cmd,yield_time_ms:1})`),
			execOutput(110, "a"),
			execCall(200, "b", `if (f) await tools.exec_command({cmd:"sleep 5"})`),
			execOutput(210, "b"),
			execDone(300, "sleep 5", 0),
			execTaskComplete(400),
		}, []string{"⚙️ Exec: `sleep 5`"}},
		{"branches: else if heads, patches and stores in them, do…while", []string{
			execUserItem(0, "go"),
			execCall(100, "a", `if (ok) text(1); else if (await tools.exec_command({cmd:"ls"})) text(2)`),
			execOutput(110, "a"),
			execCall(200, "b", "if (f) await tools.apply_patch("+jsonString(execPatch)+")"),
			execOutput(210, "b"),
			execCall(300, "c", "await tools.apply_patch(mk())"),
			execFileChange(310, map[string]string{"/w/c.go": "update"}),
			execOutput(320, "c"),
			execCall(400, "d", `store("x","pwd"); if (f) store("x","ls"); cache.store("y","rm"); await tools.exec_command({cmd:load("x")})`),
			execDone(410, "pwd", 0),
			execOutput(420, "d"),
			execCall(500, "e", "do { r = await tools.write_stdin({session_id:1,chars:\"\"}) } while (r.session_id)\nawait tools.write_stdin({session_id:2,chars:\"\"})"),
			execOutput(510, "e"),
			execTaskComplete(600),
		}, []string{"✏️ Edit: /w/c.go", "⚙️ Exec: `pwd`", "⏳ Wait", "⏳ Wait"}},
		{"decoding: a changed array, evaluated code called later, a line after await, spread, numbers", []string{
			execUser(0, "go"),
			execCall(100, "a", `let ps = ['/tmp/a.png']; ps.push('/tmp/b.png'); for (const p of ps) image(await tools.view_image({path:p}))`),
			execOutput(110, "a"),
			execCall(200, "b", "store(\"v\",`async p=>image(await tools.view_image({path:p}))`); const f=eval(load(\"v\")); await f(\"/tmp/a.png\")"),
			execOutput(210, "b"),
			execCall(300, "c", "for (const n of [1,2]) await\n  tools.view_image({path:\"/a\"+n})"),
			execOutput(310, "c"),
			execCall(400, "d", `text([...load("xs")].length)`),
			execOutput(410, "d"),
			execCall(500, "e", `await tools.exec_command({cmd:"echo "+0.0000001})`),
			execDone(510, "echo 1e-7", 0),
			execOutput(520, "e"),
			execCall(600, "f", `await tools.image_gen__imagegen({num_last_images_to_include:1,prompt:"x"})`),
			execOutput(610, "f"),
		}, []string{"🖼️ Image: /tmp/a.png", "🖼️ Image: /tmp/b.png", "🖼️ Image: /tmp/a.png", "🖼️ Image: /a1", "🖼️ Image: /a2", "🧮 JS · load", "⚙️ Exec: `echo 1e-7`", "🎨 Image edit"}},
		{"an item an ended script's command may stand for leaves a running wrapper's own row waiting", []string{
			execUser(0, "go"),
			execCall(100, "a", `await tools.exec_command({cmd:"sleep "+n,yield_time_ms:1})`),
			execOutput(110, "a"),
			execCall(200, "b", `await eval(load("missing"))("pwd")`),
			execDone(210, "pwd", 0),
			execOutput(220, "b"),
			execDone(300, "sleep 5", 0),
			execCall(400, "c", `await tools.exec_command({cmd,yield_time_ms:1})`),
			execOutput(410, "c"),
			execCall(500, "d", `await eval(load("missing"))("ls")`),
			execDone(510, "make", 0),
			execOutput(520, "d"),
			execTaskComplete(600),
		}, []string{"⚙️ Exec: `pwd`", "⚙️ Exec: `sleep 5`", "⚙️ Exec: `make`", "🔧 exec"}},
		{"a file change takes the patch that surely ran; nested evaluated code stays visible", []string{
			execUserItem(0, "go"),
			execCall(100, "a", "if (f) await tools.apply_patch("+jsonString(execPatch)+");\nconst p = "+jsonString("*** Begin Patch\n*** Add File: /w/a\n+x\n*** End Patch")+".trim();\nawait tools.apply_patch(p)"),
			execFileChange(110, map[string]string{"/w/a": "add"}),
			execOutput(120, "a"),
			execCall(200, "b", "store(\"h\",\"async()=>{await tools.clock__curr_time({});await eval(load('missing'))()}\"); await eval(load(\"h\"))()"),
			`{"timestamp":"` + execStamp(210) + `","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"b","output":[{"type":"input_text","text":"Script failed"}]}}`,
		}, []string{"📝 Write: /w/a", "🕒 Time", "🔧 exec"}},
		{"reading an array keeps it expanded; else if bodies and statements ending in ++ are bounded", []string{
			execUserItem(0, "go"),
			execCall(100, "a", `const ps=["/a","/b"]; text(ps.length, ps[0], ps[0] <= "z"); for(const path of ps) await tools.view_image({path})`),
			execOutput(110, "a"),
			execCall(200, "b", "if (a) {\n  text(1)\n} else if (b)\n  await tools.exec_command({cmd:'rm x'})\nawait tools.exec_command({cmd:'ls'})"),
			execDone(210, "ls", 0),
			execOutput(220, "b"),
			execCall(300, "c", "if (r.session_id) n++\nawait tools.write_stdin({session_id:2,chars:\"\"})"),
			execOutput(310, "c"),
			execTaskComplete(400),
		}, []string{"🖼️ Image: /a", "🖼️ Image: /b", "⚙️ Exec: `ls`", "⏳ Wait"}},
		{"a branch command with its text takes its item before another wrapper's waiting own row", []string{
			execUserItem(0, "go"),
			execCall(100, "a", `await tools.exec_command({cmd:"sleep "+n,yield_time_ms:1})`),
			execOutput(110, "a"),
			execCall(200, "b", `await eval(load("missing"))()`),
			execDone(210, "sleep 5", 0),
			`{"timestamp":"` + execStamp(220) + `","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"b","output":[{"type":"input_text","text":"Script failed"}]}}`,
			execCall(300, "c", `if (ok) await tools.exec_command({cmd:"pwd"})`),
			execDone(310, "pwd", 0),
			execOutput(320, "c"),
			execCall(400, "d", `const cmds=["pwd","date"]; --cmds.length; for (const cmd of cmds) await tools.exec_command({cmd})`),
			execDone(410, "pwd", 0),
			execOutput(420, "d"),
			execTaskComplete(500),
		}, []string{"⚙️ Exec: `sleep 5`", "⚙️ Exec: `pwd`", "⚙️ Exec: `pwd`", "🔧 exec"}},
		{"a started command item is not a completion", []string{
			execUser(0, "go"),
			execCall(100, "a", "await tools.exec_command({cmd:'pwd'})"),
			strings.Replace(execDone(105, "pwd", 0), `"item_completed"`, `"item_started"`, 1),
			execDone(110, "pwd", 0),
			execOutput(120, "a"),
		}, []string{"⚙️ Exec: `pwd`"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := toolLabels(checkFinalRows(t, tc.lines)); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("rows = %q, want %q", got, tc.want)
			}
		})
	}
}
