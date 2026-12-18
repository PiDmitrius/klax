package history

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"path/filepath"
	"reflect"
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
		{"regex with a quote", `const q=s=>"'"+s.replace(/'/g,"'\\''")+"'"; text(await tools.exec_command({cmd:"cat "+q("a b")}));`, `cat ${q("a b")}`},
		{"array of ids", "await Promise.all([31,65].map(id => tools.exec_command({cmd:`gh run watch ${id}`})))", "gh run watch ${id}|gh run watch ${id}"},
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
		got[2].Tools[0].Label != "🔧 exec" || !reflect.DeepEqual(execCommands(t, got[3].Tools), []string{"ls"}) {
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
	for _, a := range decodeCodexExecTools(src, store) {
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
// the source does not state show from their completion items; a wrapper that left something
// open and got no completion item shows its decoded rows, or 🔧 exec, at its output or at the
// end of the turn.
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
		execCall(200, "c2", "const fs=['a.go','b.go'];await eval(load('h'))(...fs.map(f=>'sed -n 1,20p '+f))"),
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
		// No completion items: the decoded row with its ${}, then a wrapper with no tools call.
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
		"⚙️ Exec: `cat ${f}`",
		"🔧 exec",
		"⚙️ Exec: `make`",
		"⏳ Wait",
		"🔧 exec",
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
		{"a patch concatenated over lines stays open", []string{
			execUser(0, "go"),
			execCall(100, "a", "const f = \"a\";\nconst p = \"*** Begin Patch\\n*** Add File: \"\n  + f + \"\\n+x\\n*** End Patch\";\nawait tools.apply_patch(p)"),
			execFileChange(110, map[string]string{"/w/a": "add"}),
			execOutput(120, "a"),
		}, []string{"📝 Write: /w/a"}},
		{"a turn's late item after its end is not shown", []string{
			execUser(0, "go"),
			execCall(100, "a", "await eval(load('x'))()"),
			execOutput(110, "a"),
			`{"timestamp":"` + execStamp(200) + `","type":"event_msg","payload":{"type":"task_complete","turn_id":"u","error":{"message":"boom"}}}`,
			execDone(300, "make", 0),
			execUser(400, "next"),
			execDone(410, "date", 0),
		}, []string{"🔧 exec", "⚙️ Exec: `date`"}},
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
