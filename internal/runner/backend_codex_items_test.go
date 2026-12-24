package runner

import (
	"context"
	"os/exec"
	"slices"
	"testing"
)

func runCodexStream(t *testing.T, opts RunOptions, lines ...string) ([]string, RunResult) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	t.Setenv("HOME", t.TempDir())
	rec := &progressRecorder{}
	res := New().Run(context.Background(), &codexStreamBackend{script: "printf '%s\\n' " + shQuote(lines...)}, opts, rec.callback())
	var got []string
	for _, ev := range rec.events {
		got = append(got, ev.Text)
	}
	return got, res
}

func TestCodexStreamToolItems(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lines []string
		want  []string
		text  string
	}{
		{"commands in an exec wrapper", []string{
			`{"type":"item.completed","item":{"id":"item_3","type":"agent_message","text":"Запускаю обе.","phase":"commentary"}}`,
			`{"type":"item.started","item":{"id":"item_4","type":"tool_call","tool":"exec"}}`,
			`{"type":"item.started","item":{"id":"item_5","type":"command_execution","command":"/bin/bash -lc 'echo two'","aggregated_output":"","exit_code":null,"status":"in_progress"}}`,
			`{"type":"item.completed","item":{"id":"item_5","type":"command_execution","command":"/bin/bash -lc 'echo two'","aggregated_output":"two\n","exit_code":0,"status":"completed"}}`,
			`{"type":"item.started","item":{"id":"item_6","type":"command_execution","command":"/bin/bash -lc pwd","aggregated_output":"","exit_code":null,"status":"in_progress"}}`,
			`{"type":"item.completed","item":{"id":"item_6","type":"command_execution","command":"/bin/bash -lc pwd","aggregated_output":"/w\n","exit_code":0,"status":"completed"}}`,
			`{"type":"item.completed","item":{"id":"item_4","type":"tool_call","tool":"exec"}}`,
			`{"type":"item.completed","item":{"id":"item_7","type":"agent_message","text":"готово","phase":"final_answer"}}`,
		}, []string{"Запускаю обе.", "⚙️ Exec: `echo two`", "⚙️ Exec: `pwd`"}, "готово"},
		{"exec wrapper without visible actions splits text", []string{
			`{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"Проверю."}}`,
			`{"type":"item.started","item":{"id":"item_1","type":"tool_call","tool":"exec"}}`,
			`{"type":"item.completed","item":{"id":"item_1","type":"tool_call","tool":"exec"}}`,
			`{"type":"item.completed","item":{"id":"item_2","type":"agent_message","text":"готово"}}`,
		}, []string{"Проверю."}, "готово"},
		{"exec wrapper completed after the answer keeps it", []string{
			`{"type":"item.started","item":{"id":"item_1","type":"tool_call","tool":"exec"}}`,
			`{"type":"item.completed","item":{"id":"item_2","type":"agent_message","text":"готово"}}`,
			`{"type":"item.completed","item":{"id":"item_1","type":"tool_call","tool":"exec"}}`,
		}, nil, "готово"},
		{"files and an image", []string{
			`{"type":"item.started","item":{"id":"item_7","type":"file_change","changes":[{"path":"/w/a.txt","kind":"update"},{"path":"/w/b.txt","kind":"add"}],"status":"in_progress"}}`,
			`{"type":"item.completed","item":{"id":"item_7","type":"file_change","changes":[{"path":"/w/a.txt","kind":"update"},{"path":"/w/b.txt","kind":"add"}],"status":"completed"}}`,
			`{"type":"item.started","item":{"id":"item_12","type":"tool_call","tool":"exec"}}`,
			`{"type":"item.started","item":{"id":"item_13","type":"tool_call","tool":"view_image"}}`,
			`{"type":"item.completed","item":{"id":"item_13","type":"tool_call","tool":"view_image"}}`,
			`{"type":"item.completed","item":{"id":"item_12","type":"tool_call","tool":"exec"}}`,
			`{"type":"item.completed","item":{"id":"item_15","type":"agent_message","text":"готово"}}`,
		}, []string{"✏️ Edit: /w/a.txt, /w/b.txt", "🖼️ Image"}, "готово"},
		{"web search", []string{
			`{"type":"item.started","item":{"id":"item_1","type":"tool_call","tool":"exec"}}`,
			`{"type":"item.started","item":{"id":"item_2","type":"web_search","call_id":"exec-1","query":"","action":{"type":"other"}}}`,
			`{"type":"item.completed","item":{"id":"item_2","type":"web_search","call_id":"exec-1","query":"Go 1.25 release notes","action":{"type":"search","query":"Go 1.25 release notes"},"results":[]}}`,
			`{"type":"item.completed","item":{"id":"item_1","type":"tool_call","tool":"exec"}}`,
			`{"type":"item.completed","item":{"id":"item_3","type":"agent_message","text":"готово"}}`,
		}, []string{"🔎 Search...", "🔎 Search: Go 1.25 release notes"}, "готово"},
		{"one row with a start, a completion or both missing", []string{
			`{"type":"item.completed","item":{"id":"item_1","type":"tool_call","tool":"tool_search"}}`,
			`{"type":"item.completed","item":{"id":"item_2","type":"tool_call","tool":"local_shell"}}`,
			`{"type":"item.started","item":{"id":"item_3","type":"tool_call","tool":"sleep"}}`,
			`{"type":"item.started","item":{"id":"item_4","type":"tool_call","tool":"image_generation"}}`,
			`{"type":"item.completed","item":{"id":"item_3","type":"tool_call","tool":"sleep"}}`,
			`{"type":"item.completed","item":{"id":"item_4","type":"tool_call","tool":"image_generation"}}`,
			`{"type":"item.completed","item":{"id":"item_7","type":"tool_call","tool":"send_message_to_user_async"}}`,
			`{"type":"item.started","item":{"id":"item_9","type":"tool_call","tool":"first"}}`,
		}, []string{"🔎 Tool search", "🔧 local_shell", "🔧 sleep", "🎨 Image", "🔧 send_message_to_user_async", "🔧 first"}, ""},
		{"sub-agents", []string{
			`{"type":"item.started","item":{"id":"item_1","type":"collab_tool_call","tool":"spawn_agent","status":"in_progress"}}`,
			`{"type":"item.completed","item":{"id":"item_1","type":"collab_tool_call","tool":"spawn_agent","status":"completed"}}`,
			`{"type":"item.completed","item":{"id":"item_2","type":"collab_tool_call","tool":"wait","status":"failed"}}`,
			`{"type":"item.completed","item":{"id":"item_4","type":"sub_agent_activity","kind":"interacted"}}`,
			`{"type":"item.completed","item":{"id":"item_5","type":"sub_agent_activity","kind":"completed"}}`,
		}, []string{"🔧 spawn_agent", "⏳ Wait", "🤖 Subagent: interacted", "🤖 Subagent: completed"}, ""},
		{"silent items", []string{
			`{"type":"item.completed","item":{"id":"item_1","type":"agent_message","text":"готово"}}`,
			`{"type":"item.completed","item":{"id":"item_2","type":"function_call_output","name":"lookup"}}`,
			`{"type":"item.completed","item":{"id":"item_3","type":"hook_prompt"}}`,
		}, nil, "готово"},
		{"unknown items stay visible", []string{
			`{"type":"item.started","item":{"id":"item_1","type":"brand_new"}}`,
			`{"type":"item.completed","item":{"id":"item_1","type":"brand_new"}}`,
		}, []string{"❓ item.started:brand_new", "❓ item.completed:brand_new"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, res := runCodexStream(t, RunOptions{}, tc.lines...)
			if !slices.Equal(got, tc.want) || res.Text != tc.text || res.Error != nil {
				t.Errorf("progress %q, text %q, error %v; want %q, %q", got, res.Text, res.Error, tc.want, tc.text)
			}
		})
	}
}

func TestCodexWarningKeepsTheOutcome(t *testing.T) {
	answer := `{"type":"item.completed","item":{"id":"item_1","type":"agent_message","text":"готово"}}`
	warning := `{"type":"item.completed","item":{"id":"item_0","type":"error","message":"invalid global instructions","severity":"warning"}}`
	for _, suppress := range []bool{false, true} {
		for _, lines := range [][]string{{warning, answer}, {answer, warning}} {
			got, res := runCodexStream(t, RunOptions{SuppressNarrationProgress: suppress}, lines...)
			if !slices.Equal(got, []string{"⚠️ Codex warning: invalid global instructions"}) || res.Text != "готово" || res.Error != nil {
				t.Errorf("suppress=%v: progress %q, text %q, error %v", suppress, got, res.Text, res.Error)
			}
		}
	}
}

// A tool item reported only at its completion is over: it must not stay the current tool.
func TestCodexCompletedOnlyToolEndsAtOnce(t *testing.T) {
	events, ok := (&CodexBackend{}).ParseEvent([]byte(`{"type":"item.completed","item":{"id":"item_1","type":"tool_call","tool":"tool_search"}}`))
	if !ok || len(events) != 2 || events[0].Type != EventTool || events[1].Type != EventText || events[1].Text != "" {
		t.Fatalf("events = %+v", events)
	}
}

func TestCodexCommandScript(t *testing.T) {
	for line, want := range map[string]string{
		`/bin/bash -lc pwd`:                  `pwd`,
		`/bin/bash -lc 'ls /nonexistent-zz'`: `ls /nonexistent-zz`,
		`/usr/bin/zsh -c 'a "b" $c'`:         `a "b" $c`,
		`/bin/bash -lc "echo \$HOME 'x'"`:    `echo $HOME 'x'`,
		`/bin/bash -lc "it's "'$x ^ !'`:      `it's $x ^ !`,
		`/bin/bash -lc 'a'\''b'`:             `a'b`,
		"/bin/bash -lc 'a\nb'":               "a\nb",
		`/bin/bash -lc "printf '%s\\n' \"it's a \\\"test\\\"\" | sed -n '1,2p'"`: `printf '%s\n' "it's a \"test\"" | sed -n '1,2p'`,

		// Anything else stays as reported.
		`rg huge`:                        `rg huge`,
		`/bin/bash -lc`:                  `/bin/bash -lc`,
		`/bin/bash -lc ''`:               `/bin/bash -lc ''`,
		`/bin/bash -lc 'a' b`:            `/bin/bash -lc 'a' b`,
		`/bin/bash -lc 'open`:            `/bin/bash -lc 'open`,
		`/bin/bash -lc "open`:            `/bin/bash -lc "open`,
		`/bin/bash -lc "$x"`:             `/bin/bash -lc "$x"`,
		`/bin/bash -lc a|b`:              `/bin/bash -lc a|b`,
		`/bin/bash -lc a\`:               `/bin/bash -lc a\`,
		`/usr/bin/python3 -c 'print(1)'`: `/usr/bin/python3 -c 'print(1)'`,
	} {
		if got := codexCommandScript(line); got != want {
			t.Errorf("codexCommandScript(%s) = %s, want %s", line, got, want)
		}
	}
}
