package history

import (
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

var codexFixture = []string{
	`{"type":"session_meta","payload":{"id":"t"}}`,
	`{"timestamp":"2026-09-30T10:00:00Z","type":"event_msg","payload":{"type":"user_message","message":"first <!-- klax-turn:0123456789abcdef -->"}}`,
	`{"timestamp":"2026-09-30T10:00:01Z","type":"event_msg","payload":{"type":"agent_message","message":"thinking aloud"}}`,
	`{"timestamp":"2026-09-30T10:00:02Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":111},"model_context_window":1000}}}`,
	`{"timestamp":"2026-09-30T10:00:03Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"ls\"}"}}`,
	`{"timestamp":"2026-09-30T10:00:04Z","type":"response_item","payload":{"type":"function_call_output","output":"` + strings.Repeat("x", 3<<20) + `"}}`,
	`{"timestamp":"2026-09-30T10:00:05Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":222},"model_context_window":1000}}}`,
	`{"type":"compacted","payload":{}}`,
	`{"timestamp":"2026-09-30T10:00:06Z","type":"event_msg","payload":{"type":"context_compacted"}}`,
	`{"timestamp":"2026-09-30T10:00:07Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"text":"second"}]}}}`,
	`{"timestamp":"2026-09-30T10:00:08Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","content":[{"text":"answer"}]}}}`,
	`{"timestamp":"2026-09-30T10:00:09Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":333},"model_context_window":1000}}}`,
	`{"timestamp":"2026-09-30T10:00:10Z","type":"event_msg","payload":{"type":"task_complete","error":{"message":"boom"}}}`,
}

func appendFile(t *testing.T, path, data string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(data); err != nil {
		t.Fatal(err)
	}
}

func fullLoad(t *testing.T, data string) transcriptSnapshot {
	t.Helper()
	path := filepath.Join(t.TempDir(), "full.jsonl")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := loadTranscript("codex", "s", path)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

// Appending at arbitrary byte boundaries, including inside a record, yields the
// same items and coordinates as indexing the finished file once, and never
// changes a snapshot already handed out.
func TestIncrementalIndexMatchesFullRead(t *testing.T) {
	data := strings.Join(codexFixture, "\n") + "\n"
	want := fullLoad(t, data)
	if len(want.items) != 7 || want.items[1].CtxUsed != 111 || want.items[2].CtxUsed != 222 {
		t.Fatalf("fixture items = %+v", want.items)
	}
	rng := rand.New(rand.NewSource(1))
	for round := 0; round < 20; round++ {
		path := filepath.Join(t.TempDir(), "grow.jsonl")
		type seen struct {
			snap  transcriptSnapshot
			items []Item
		}
		var history []seen
		for pos := 0; pos < len(data); {
			n := 1 + rng.Intn(len(data)/8)
			if rng.Intn(4) == 0 {
				n = 1 + rng.Intn(64)
			}
			n = min(n, len(data)-pos)
			appendFile(t, path, data[pos:pos+n])
			pos += n
			snap, err := loadTranscript("codex", "s", path)
			if err != nil {
				t.Fatal(err)
			}
			history = append(history, seen{snap, slices.Clone(snap.items)})
		}
		for _, h := range history {
			if h.snap.gen != history[0].snap.gen {
				t.Fatalf("round %d: an append changed the index generation", round)
			}
		}
		last := history[len(history)-1].snap
		if !reflect.DeepEqual(last.items, want.items) || !reflect.DeepEqual(last.ends, want.ends) {
			t.Fatalf("round %d: incremental index differs from full read", round)
		}
		for i, h := range history {
			if !reflect.DeepEqual(h.snap.items, h.items) {
				t.Fatalf("round %d: published snapshot %d was mutated", round, i)
			}
		}
	}
}

func TestIndexUnchangedFileIsNotReparsed(t *testing.T) {
	path := writeLines(t, codexFixture[:3])
	a, err := loadTranscript("codex", "s", path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := loadTranscript("codex", "s", path)
	if err != nil || &a.items[0] != &b.items[0] {
		t.Fatalf("unchanged file was re-indexed: %v", err)
	}
}

// Replacement and truncation re-index from zero instead of appending to stale state.
func TestIndexRebuildsChangedPrefix(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "r.jsonl")
	write := func(lines ...string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var gen uint64
	check := func(name string, lines ...string) {
		t.Helper()
		got, err := loadTranscript("codex", "s", path)
		if err != nil {
			t.Fatal(err)
		}
		if got.gen == gen {
			t.Fatalf("%s: re-index kept generation %d", name, gen)
		}
		gen = got.gen
		want := fullLoad(t, strings.Join(lines, "\n")+"\n")
		if !reflect.DeepEqual(got.items, want.items) || !reflect.DeepEqual(got.ends, want.ends) {
			t.Fatalf("%s: got %+v, want %+v", name, got.items, want.items)
		}
	}
	a, b, c := codexFixture[1], codexFixture[2], codexFixture[10]
	write(a, b)
	check("initial", a, b)

	write(a) // truncation
	check("truncated", a)

	tmp := filepath.Join(dir, "new.jsonl")
	if err := os.WriteFile(tmp, []byte(a+"\n"+c+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil { // replaced by another file
		t.Fatal(err)
	}
	check("replaced", a, c)
}

func TestCodexSilent(t *testing.T) {
	const lead = `{"timestamp":"2026-09-02T12:32:57.061Z","ordinal":44,`
	const ids = `"thread_id":"t","turn_id":"u",`
	for line, want := range map[string]bool{
		lead + `"type":"response_item","payload":{"type":"custom_tool_call_output","id":"o","call_id":"c","output":[]}}`: true,
		lead + `"type":"response_item","payload":{"type":"reasoning","encrypted_content":"x"}}`:                          true,
		lead + `"type":"event_msg","payload":{"type":"item_completed",` + ids + `"item":{"type":"CommandExecution"}}}`:   false,
		lead + `"type":"event_msg","payload":{"type":"item_completed",` + ids + `"item":{"type":"FileChange"}}}`:         false,
		lead + `"type":"event_msg","payload":{"type":"item_completed",` + ids + `"item":{"type":"Reasoning"}}}`:          true,
		lead + `"type":"event_msg","payload":{"type":"item_completed",` + ids + `"item":{"type":"UserMessage"}}}`:        false,
		lead + `"type":"event_msg","payload":{"type":"item_completed",` + ids + `"item":{"type":"AgentMessage"}}}`:       false,
		lead + `"type":"response_item","payload":{"type":"custom_tool_call","name":"exec"}}`:                             false,
		lead + `"type":"event_msg","payload":{"type":"token_count"}}`:                                                    false,
		`{"type":"response_item","payload":{"type":"reasoning"}}`:                                                        false,
	} {
		if got := (&codexParser{}).codexSilent([]byte(line)); got != want {
			t.Errorf("codexSilent(%s) = %v, want %v", line, got, want)
		}
	}
	waiting := &codexParser{pending: []codexPendingExec{{callID: "c"}}}
	if waiting.codexSilent([]byte(lead + `"type":"response_item","payload":{"type":"custom_tool_call_output","id":"o","call_id":"c","output":[]}}`)) {
		t.Error("a tool output must be read while an exec wrapper waits for it")
	}
}

const codexLeadKeys = `{"timestamp":"2026-10-02T12:32:57.061Z","ordinal":44,`

// Codex writes "timestamp" first, and such records are read by their leading keys. The same
// records with other keys first are decoded whole; both must render the same.
func TestCodexLeadMatchesWholeDecoding(t *testing.T) {
	media := `{"type":"input_audio","audio_url":"data:audio/wav;base64,` + strings.Repeat("QUJD", 1<<19) + `"}`
	output := func(callID, name, output string) string {
		return codexLeadKeys + `"type":"response_item","payload":{"type":"custom_tool_call_output","id":"o",` +
			`"call_id":"` + callID + `",` + name + `"output":` + output + `}}`
	}
	call := func(callID string) string {
		return codexLeadKeys + `"type":"response_item","payload":{"type":"custom_tool_call","call_id":"` + callID +
			`","name":"exec","input":"await tools.exec_command({cmd: build(` + callID + `)})"}}`
	}
	done := func(cmd string) string {
		return codexLeadKeys + `"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","command":["bash","-lc","` +
			cmd + `"],"aggregated_output":"` + strings.Repeat("x", 2<<20) + `"}}}`
	}
	text := func(s string) string {
		return `[{"type":"input_text","text":"` + s + `\nWall time 1.0 seconds"},` + media + `]`
	}
	lines := []string{
		codexLeadKeys + `"type":"event_msg","payload":{"type":"user_message","message":"first"}}`,
		codexLeadKeys + `"type":"compacted","payload":{"message":"","replacement_history":[` + media + `,"\"type\":\"event_msg\""]}}`,
		codexLeadKeys + `"type":"event_msg","payload":{"type":"context_compacted"}}`,
		codexLeadKeys + `"type":"compacted","payload":{}}`,
		strings.Replace(codexLeadKeys, "2026-10-02T12:32:57.061Z", "no time", 1) + `"type":"compacted","payload":{}}`,
		call("1"), output("other", "", text("Script completed")), output("1", "", text("Script completed")),
		call("2"), output("2", "", text("Script running")), done("make 2"),
		call("3"), output("3", `"name":"exec",`, `"Script running with cell ID 7"`), done("make 3"),
		call("4"), output("4", "", `"Script failed"`),
		call("5"), output("5", "", `[`+media+`]`),
		call("6"), output("6", "", `[]`),
		codexLeadKeys + `"type":"event_msg","payload":{"type":"agent_message","message":"answer"}}`,
		codexLeadKeys + `"type":"event_msg","payload":{"type":"task_complete"}}`,
	}
	whole := make([]string, len(lines))
	for i, l := range lines {
		whole[i] = `{"x":0,` + l[1:]
		if (&codexParser{}).enough([]byte(whole[i])) {
			t.Fatalf("line %d is not decoded whole", i)
		}
	}
	got, want := fullLoad(t, strings.Join(lines, "\n")+"\n").items, fullLoad(t, strings.Join(whole, "\n")+"\n").items
	if len(want) < 10 {
		t.Fatalf("fixture items = %+v", want)
	}
	for i := range got {
		got[i].RecordDigest = ""
	}
	for i := range want {
		want[i].RecordDigest = ""
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("by leading keys:\n%+v\nwhole:\n%+v", got, want)
	}
	for _, i := range []int{1, 7, 9, 10, 17} {
		if !(&codexParser{pending: []codexPendingExec{{callID: "c"}}}).enough([]byte(lines[i][:1<<20])) {
			t.Fatalf("line %d is assembled whole", i)
		}
	}
}

// A long record is applied once, when its newline appears, even though its leading bytes suffice.
func TestLongRecordIsNotReadBeforeItsEnd(t *testing.T) {
	compacted := codexLeadKeys + `"type":"compacted","payload":{"replacement_history":["` + strings.Repeat("x", 3<<20) + `"]}}`
	path := writeLines(t, codexFixture[1:3])
	before, err := loadTranscript("codex", "s", path)
	if err != nil {
		t.Fatal(err)
	}
	appendFile(t, path, compacted)
	snap, err := loadTranscript("codex", "s", path)
	if err != nil || len(snap.items) != len(before.items) || len(snap.ends) != len(before.ends) {
		t.Fatalf("unterminated record was read: %+v, %v", snap.items, err)
	}
	appendFile(t, path, "\n")
	snap, err = loadTranscript("codex", "s", path)
	if err != nil || len(snap.items) != len(before.items)+1 || snap.ends[len(snap.ends)-1] != before.ends[len(before.ends)-1]+int64(len(compacted))+1 {
		t.Fatalf("terminated record: %+v, %v, %v", snap.items, snap.ends, err)
	}
}

// Small transcripts are indexed while a large one still is.
func TestFullScansTakeTurns(t *testing.T) {
	big := filepath.Join(t.TempDir(), "big.jsonl")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for i := int64(1); i <= 4<<10; i++ { // a sparse file of 1 MiB lines
		if _, err := f.WriteAt([]byte{'\n'}, i<<20-1); err != nil {
			t.Fatal(err)
		}
	}
	started, done := make(chan struct{}), make(chan error, 1)
	go func() {
		close(started)
		_, err := loadTranscript("codex", "s", big)
		done <- err
	}()
	<-started
	for i := 0; i < 10; i++ {
		fullLoad(t, codexFixture[1]+"\n")
		select {
		case err := <-done:
			t.Fatalf("small transcript %d was indexed after the large one (%v)", i, err)
		default:
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
