package runner

import "testing"

func TestClaudeParseCompactBoundary(t *testing.T) {
	b := &ClaudeBackend{}
	evs, ok := b.ParseEvent([]byte(`{"type":"system","subtype":"compact_boundary","compactMetadata":{"trigger":"auto","preTokens":1002497,"postTokens":8037}}`))
	if !ok || len(evs) != 1 {
		t.Fatalf("parse: ok=%v evs=%#v", ok, evs)
	}
	e := evs[0]
	if e.Type != EventCompact || e.Compact == nil {
		t.Fatalf("type=%v compact=%v", e.Type, e.Compact)
	}
	if e.Compact.Trigger != "auto" || e.Compact.PreTokens != 1002497 || e.Compact.PostTokens != 8037 {
		t.Fatalf("compact=%#v", e.Compact)
	}

	// A non-compact system line still parses as EventSystem, not EventCompact.
	evs2, ok2 := b.ParseEvent([]byte(`{"type":"system","subtype":"init","session_id":"s1","model":"m"}`))
	if !ok2 || len(evs2) != 1 || evs2[0].Type != EventSystem {
		t.Fatalf("init parse: ok=%v evs=%#v", ok2, evs2)
	}
}

// TestClaudeParseToolProgress guards that Claude's periodic tool_progress
// heartbeat frames are swallowed (like codex's in-flight item.updated), not
// rendered as "❓ tool_progress" via the EventUnknown fallthrough.
func TestClaudeParseToolProgress(t *testing.T) {
	b := &ClaudeBackend{}
	evs, ok := b.ParseEvent([]byte(`{"type":"tool_progress","tool_use_id":"toolu_1","tool_name":"Bash","parent_tool_use_id":"toolu_1","elapsed_time_seconds":12,"task_id":"t1"}`))
	if ok || evs != nil {
		t.Fatalf("tool_progress must be ignored: ok=%v evs=%#v", ok, evs)
	}
}

func claudeResultUsage(t *testing.T, b *ClaudeBackend, lines ...string) ModelUsageInfo {
	t.Helper()
	var usage ModelUsageInfo
	for _, line := range lines {
		evs, _ := b.ParseEvent([]byte(line))
		for _, ev := range evs {
			if ev.Type == EventResult {
				usage = ev.Usage
			}
		}
	}
	return usage
}

// After a model change modelUsage still lists the earlier model with the session's
// accumulated counters: the result carries the replying model, its window and the run's tokens.
func TestClaudeResultReportsReplyingModel(t *testing.T) {
	init := `{"type":"system","subtype":"init","session_id":"s1","model":"new"}`
	reply := `{"type":"assistant","message":{"model":"new","content":[{"type":"text","text":"ok"}]}}`
	result := `{"type":"result","result":"ok","usage":{"input_tokens":2,"output_tokens":4,"cache_read_input_tokens":30,"cache_creation_input_tokens":5},` +
		`"modelUsage":{"old":{"inputTokens":17,"outputTokens":487,"contextWindow":200000},"new":{"inputTokens":90,"outputTokens":80,"contextWindow":1000000}}}`
	want := ModelUsageInfo{Model: "new", ContextWindow: 1000000, InputTokens: 2, OutputTokens: 4, CacheRead: 30, CacheCreation: 5}

	for name, lines := range map[string][]string{
		"reply":     {init, reply, result},
		"init only": {init, result},
		"subagent":  {init, reply, `{"type":"assistant","parent_tool_use_id":"toolu_1","message":{"model":"old","content":[]}}`, result},
		"synthetic": {init, reply, `{"type":"assistant","message":{"model":"<synthetic>","content":[]}}`, result},
		"fallback":  {`{"type":"system","subtype":"init","model":"old"}`, reply, result},
	} {
		if got := claudeResultUsage(t, &ClaudeBackend{}, lines...); got != want {
			t.Errorf("%s: usage = %+v, want %+v", name, got, want)
		}
	}

	twice := want
	twice.InputTokens, twice.OutputTokens, twice.CacheRead, twice.CacheCreation = 4, 8, 60, 10
	if got := claudeResultUsage(t, &ClaudeBackend{}, init, reply, result, init, reply, result); got != twice {
		t.Errorf("two iterations: usage = %+v, want %+v", got, twice)
	}
}

func TestClaudeResultWindowOfDatedModel(t *testing.T) {
	got := claudeResultUsage(t, &ClaudeBackend{},
		`{"type":"system","subtype":"init","model":"m-4-5"}`,
		`{"type":"assistant","message":{"model":"m-4-5-20251001","content":[]}}`,
		`{"type":"result","result":"ok","modelUsage":{"m-4-5":{"outputTokens":1,"contextWindow":200000}}}`)
	if got.Model != "m-4-5-20251001" || got.ContextWindow != 200000 {
		t.Fatalf("usage = %+v", got)
	}
}
