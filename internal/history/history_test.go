package history

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTurnAuditSnapshotUsesBoundRecordAndExactBytes(t *testing.T) {
	lines := []string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":"previous"}]}}`,
		`{"type":"user","message":{"content":"current"}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"answer"}],"usage":{"input_tokens":7,"cache_read_input_tokens":3}}}`,
	}
	data := strings.Join(lines, "\r\n") + "\r\n"
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	session, err := readAuditSessionFile("claude", "session", path)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := session.Turn(1)
	if err != nil {
		t.Fatal(err)
	}
	wantBytes := []byte(strings.Join(lines[1:], "\r\n") + "\r\n")
	sum := sha256.Sum256(wantBytes)
	if snap.FromEvent != 1 || snap.ToEvent != 3 || snap.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("raw snapshot = %+v", snap)
	}
	if len(snap.Blocks) != 2 || snap.Blocks[0].Role != "user" || snap.Blocks[0].Text != "current" || snap.Blocks[1].Text != "answer" {
		t.Fatalf("blocks = %+v", snap.Blocks)
	}
	if snap.ContextUsed != 10 {
		t.Fatalf("context used = %d, want 10", snap.ContextUsed)
	}
}

func readCodex(path string) ([]Item, error) {
	snap, err := loadTranscript("codex", "", path)
	return snap.items, err
}

func readClaude(path string) ([]Item, error) {
	snap, err := loadTranscript("claude", "", path)
	return snap.items, err
}

func readAuditSessionFile(backend, sessionID, path string) (*AuditSession, error) {
	snap, err := loadTranscript(backend, sessionID, path)
	if err != nil {
		return nil, err
	}
	return newAuditSession(snap), nil
}

func writeLines(t *testing.T, lines []string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "t.jsonl")
	var data string
	for _, l := range lines {
		data += l + "\n"
	}
	if err := os.WriteFile(p, []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadClaude(t *testing.T) {
	path := writeLines(t, []string{
		`{"type":"mode","mode":"x"}`, // internal noise, ignored
		`{"type":"user","message":{"content":"hello"},"timestamp":"2026-06-15T10:00:00Z"}`,
		`{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"hmm"},{"type":"text","text":"hi there"},{"type":"tool_use","name":"Read","input":{"file_path":"/x"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"x","content":"out"}]}}`, // tool output fed back — no user text
		`{"type":"assistant","message":{"model":"alpha","content":[{"type":"text","text":"done"}],"usage":{"input_tokens":12000}}}`,
		`{"type":"system","subtype":"compact_boundary","compactMetadata":{"trigger":"auto","preTokens":100,"postTokens":10}}`,
		`{"type":"user","isSidechain":true,"message":{"content":"subagent"}}`, // sidechain — dropped by Parse
	})
	items, err := readClaude(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 {
		t.Fatalf("want 4 items, got %d: %+v", len(items), items)
	}
	if items[0].Role != "user" || items[0].Text != "hello" {
		t.Fatalf("item0 = %+v", items[0])
	}
	if items[1].Role != "assistant" || items[1].Text != "hi there" || len(items[1].Tools) != 1 || items[1].Tools[0].Name != "Read" {
		t.Fatalf("item1 = %+v", items[1])
	}
	// Tool carries the rich label (matches live/Telegram), not just the bare name.
	if tc := items[1].Tools[0]; !strings.Contains(tc.Label, "Read") {
		t.Fatalf("tool label not enriched: %+v", tc)
	}
	if items[2].Role != "assistant" || items[2].Text != "done" || items[2].CtxUsed != 12000 || items[2].ModelUsed != "alpha" {
		t.Fatalf("item2 = %+v", items[2])
	}
	if items[3].Role != "tool" || !strings.Contains(items[3].Text, "🗜 Compaction: 100→10 tokens · auto") {
		t.Fatalf("item3 = %+v", items[3])
	}
}

func TestLatestContextUsesLastAssistantUsage(t *testing.T) {
	// The one canonical context source: the transcript's LAST assistant message that
	// reported usage (input+cache_read+cache_creation). Earlier messages must not win.
	home := t.TempDir()
	t.Setenv("HOME", home)
	cwd := "/tmp/proj"
	dir := filepath.Join(home, ".claude", "projects", encodeProjectDir(cwd))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data := `{"type":"assistant","message":{"content":[{"type":"text","text":"a1"}],"usage":{"input_tokens":10,"cache_read_input_tokens":100,"cache_creation_input_tokens":5}}}` + "\n" +
		`{"type":"assistant","message":{"content":[{"type":"text","text":"a2"}],"usage":{"input_tokens":20,"cache_read_input_tokens":180,"cache_creation_input_tokens":8}}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "sess-1.jsonl"), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	used, window := LatestContext("claude", "sess-1", cwd)
	if used != 208 || window != 0 { // 20+180+8; Claude transcript carries no window
		t.Fatalf("LatestContext = %d/%d, want 208/0", used, window)
	}
}

func TestReadClaudeNormalizesToolsLikeLive(t *testing.T) {
	// Reload must canonicalize Claude tools identically to the live stream (one
	// NormalizeClaudeToolUse): Bash→Exec, TodoWrite→Plan with the plan-progress preview.
	path := writeLines(t, []string{
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"ls /tmp"}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"TodoWrite","input":{"todos":[{"content":"first","status":"completed","activeForm":"Firsting"},{"content":"second","status":"in_progress","activeForm":"Doing second"}]}}]}}`,
	})
	items, err := readClaude(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("want 2 items, got %d: %+v", len(items), items)
	}
	if tc := items[0].Tools[0]; tc.Name != "Exec" || !strings.Contains(tc.Label, "⚙️ Exec") {
		t.Fatalf("Bash not normalized to Exec: %+v", tc)
	}
	if tc := items[1].Tools[0]; tc.Name != "Plan" || !strings.Contains(tc.Label, "Doing second") || !strings.Contains(tc.Label, "1/2") {
		t.Fatalf("TodoWrite not normalized to Plan on reload: %+v", tc)
	}
}

func TestReadClaudeSkipsMetaRows(t *testing.T) {
	// The SDK writes the image-view annotation as a role=user row flagged isMeta:true.
	// It is internal, not human input, and must never render as a user message.
	path := writeLines(t, []string{
		`{"type":"user","message":{"content":"real message"},"timestamp":"2026-07-10T10:00:00Z"}`,
		`{"type":"user","isMeta":true,"message":{"role":"user","content":"[Image: original 2150x1204, displayed at 2000x1120. Multiply coordinates by 1.07 to map to original image.]"}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"ok"}]}}`,
	})
	items, err := readClaude(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("want 2 items (meta row dropped), got %d: %+v", len(items), items)
	}
	for _, it := range items {
		if strings.Contains(it.Text, "Multiply coordinates") {
			t.Fatalf("meta image annotation leaked as a message: %+v", it)
		}
	}
	if items[0].Role != "user" || items[0].Text != "real message" {
		t.Fatalf("item0 = %+v", items[0])
	}
}

func TestReadClaudeRendersCompactContinuationAsTool(t *testing.T) {
	path := writeLines(t, []string{
		`{"type":"user","message":{"content":"before <!-- klax-turn:1111111111111111 -->"}}`,
		`{"type":"system","subtype":"compact_boundary","compactMetadata":{"trigger":"manual","preTokens":200000,"postTokens":8000}}`,
		`{"type":"user","message":{"role":"user","content":"This session is being continued from a previous conversation that ran out of context. The summary below covers the earlier portion of the conversation.\n\nSummary:\nEarlier context."}}`,
		`{"type":"user","message":{"role":"user","content":"<local-command-caveat>Caveat: The messages below were generated by the user while running local commands. DO NOT respond to these messages or otherwise consider them in your response unless the user explicitly asks you to.</local-command-caveat>"}}`,
		`{"type":"user","message":{"role":"user","content":"<command-name>/compact</command-name>\n            <command-message>compact</command-message>\n            <command-args></command-args>"}}`,
		`{"type":"user","message":{"role":"user","content":"<local-command-stdout>\u001b[2mCompacted (ctrl+o to see full summary)\u001b[22m</local-command-stdout>"}}`,
		`{"type":"user","message":{"content":"after <!-- klax-turn:2222222222222222 -->"}}`,
	})
	items, err := readClaude(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 {
		t.Fatalf("want 4 items, got %d: %+v", len(items), items)
	}
	if items[0].Role != "user" || items[0].Text != "before" || items[0].Marker != "1111111111111111" {
		t.Fatalf("item0 = %+v", items[0])
	}
	if items[1].Role != "tool" || !strings.Contains(items[1].Text, "🗜 Compaction: 200k→8k tokens · manual") {
		t.Fatalf("item1 = %+v", items[1])
	}
	if items[2].Role != "tool" || !strings.HasPrefix(items[2].Text, "🗜 Compaction: ") || !strings.Contains(items[2].Text, "Earlier context.") {
		t.Fatalf("item2 = %+v", items[2])
	}
	if items[3].Role != "user" || items[3].Text != "after" || items[3].Marker != "2222222222222222" {
		t.Fatalf("item3 = %+v", items[3])
	}
}

func TestReadCodex(t *testing.T) {
	path := writeLines(t, []string{
		`{"type":"session_meta","payload":{"id":"x"}}`,
		`{"type":"event_msg","payload":{"type":"user_message","message":"do X"}}`,
		`{"type":"response_item","payload":{"type":"reasoning","summary":[]}}`, // internal, ignored
		`{"type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"echo hello\",\"yield_time_ms\":1000}"}}`,
		`{"type":"event_msg","payload":{"type":"agent_message","message":"doing X"}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":144000},"model_context_window":258400}}}`,
	})
	items, err := readCodex(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("want 3 items, got %d: %+v", len(items), items)
	}
	if items[0].Role != "user" || items[0].Text != "do X" {
		t.Fatalf("item0 = %+v", items[0])
	}
	if items[1].Role != "assistant" || len(items[1].Tools) != 1 || items[1].Tools[0].Name != "Exec" {
		t.Fatalf("item1 = %+v", items[1])
	}
	if tc := items[1].Tools[0]; !strings.Contains(tc.Label, "Exec") || !strings.Contains(tc.Label, "echo hello") {
		t.Fatalf("codex tool label not enriched: %+v", tc)
	}
	if items[2].Role != "assistant" || items[2].Text != "doing X" {
		t.Fatalf("item2 = %+v", items[2])
	}
	if items[2].CtxUsed != 144000 || items[2].CtxWindow != 258400 {
		t.Fatalf("item2 context = %d/%d, want 144000/258400", items[2].CtxUsed, items[2].CtxWindow)
	}
}

func TestReadCodexCompletedItems(t *testing.T) {
	path := writeLines(t, []string{
		`{"type":"session_meta","payload":{"id":"x"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<recommended_plugins>injected</recommended_plugins>"}]}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"u1","content":[{"type":"text","text":"do X <!-- klax-turn:4444444444444444 -->"}]}}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"echo hello\",\"yield_time_ms\":1000}"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","id":"c1","command":["/bin/bash","-lc","echo hello"]}}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","id":"a1","content":[{"type":"Text","text":"doing X"}],"phase":"final_answer"}}}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"doing X"}]}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":144000},"model_context_window":258400}}}`,
	})
	items, err := readCodex(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("want 3 items, got %d: %+v", len(items), items)
	}
	if items[0].Role != "user" || items[0].Text != "do X" || items[0].Marker != "4444444444444444" || items[0].Event != 2 {
		t.Fatalf("item0 = %+v", items[0])
	}
	if items[1].Role != "assistant" || len(items[1].Tools) != 1 || items[1].Tools[0].Name != "Exec" {
		t.Fatalf("item1 = %+v", items[1])
	}
	if items[2].Role != "assistant" || items[2].Text != "doing X" {
		t.Fatalf("item2 = %+v", items[2])
	}
	if items[2].CtxUsed != 144000 || items[2].CtxWindow != 258400 {
		t.Fatalf("item2 context = %d/%d, want 144000/258400", items[2].CtxUsed, items[2].CtxWindow)
	}
}

func TestCodexContextModelBelongsToItsTurn(t *testing.T) {
	const tokens = `{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":144000}}}}`
	const user = `{"type":"event_msg","payload":{"type":"user_message","message":"next"}}`
	const reply = `{"type":"event_msg","payload":{"type":"agent_message","message":"answer"}}`
	const start = `{"type":"event_msg","payload":{"type":"task_started"}}`
	items, err := readCodex(writeLines(t, []string{
		`{"type":"turn_context","payload":{"model":"alpha"}}`, user, reply, tokens,
		`{"type":"event_msg","payload":{"type":"task_complete"}}`,
		user, `{"type":"turn_context","payload":{"model":"beta"}}`, reply, tokens,
		user, reply, tokens, // no terminal record or model
		user, `{"type":"turn_context","payload":{"model":"gamma"}}`,
		`{"type":"event_msg","payload":{"type":"turn_aborted"}}`,
		user, reply, tokens,
		start, `{"type":"turn_context","payload":{"model":"delta"}}`, user,
		`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c","input":"await eval(code)()"}}`,
		start, tokens, `{"type":"turn_context","payload":{"model":"epsilon"}}`, user, reply, tokens, // cut off while its command waits
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 13 || items[1].ModelUsed != "alpha" || items[3].ModelUsed != "beta" || items[5].ModelUsed != "" || items[8].ModelUsed != "" ||
		items[10].ModelUsed != "delta" || items[10].CtxUsed != 0 || items[12].ModelUsed != "epsilon" {
		t.Fatalf("turn models = %+v", items)
	}
}

func TestReadCodexTerminalError(t *testing.T) {
	path := writeLines(t, []string{
		`{"type":"event_msg","payload":{"type":"user_message","message":"do X"}}`,
		`{"type":"event_msg","timestamp":"2026-08-27T07:39:51Z","payload":{"type":"task_complete","error":{"message":"Selected model is at capacity. Please try a different model.","codex_error_info":"server_overloaded"}}}`,
	})
	items, err := readCodex(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[1].Role != "system" || items[1].Kind != "error" {
		t.Fatalf("terminal error item missing: %+v", items)
	}
	want := "Selected model is at capacity. Please try a different model. (server_overloaded)"
	if items[1].Text != want {
		t.Fatalf("terminal error = %q, want %q", items[1].Text, want)
	}
}

func TestReadCodexCompactEvent(t *testing.T) {
	path := writeLines(t, []string{
		`{"type":"event_msg","timestamp":"2026-06-15T10:00:00Z","payload":{"type":"agent_message","message":"before"}}`,
		`{"type":"event_msg","timestamp":"2026-06-15T10:00:01Z","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":144000},"model_context_window":258400}}}`,
		`{"type":"compacted","payload":{"replacement_history":[{"type":"message","role":"user","content":[{"type":"input_text","text":"old"}]}]}}`,
		`{"type":"event_msg","timestamp":"2026-06-15T10:00:02Z","payload":{"type":"context_compacted"}}`,
		`{"type":"event_msg","timestamp":"2026-06-15T10:00:03Z","payload":{"type":"user_message","message":"after <!-- klax-turn:3333333333333333 -->"}}`,
	})
	items, err := readCodex(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("want 3 items, got %d: %+v", len(items), items)
	}
	if items[0].Role != "assistant" || items[0].Text != "before" || items[0].CtxUsed != 144000 {
		t.Fatalf("item0 = %+v", items[0])
	}
	if items[1].Role != "tool" || items[1].Text != "🗜 Compaction: context compacted" || items[1].Time != "" {
		t.Fatalf("item1 = %+v", items[1])
	}
	if items[2].Role != "user" || items[2].Text != "after" || items[2].Marker != "3333333333333333" {
		t.Fatalf("item2 = %+v", items[2])
	}
}

func TestReadCodexCompactedEventWithoutContextMessage(t *testing.T) {
	path := writeLines(t, []string{
		`{"timestamp":"2026-06-15T10:00:02Z","type":"compacted","payload":{"replacement_history":[{"type":"message","role":"user","content":[{"type":"input_text","text":"old"}]}]}}`,
		`{"type":"event_msg","payload":{"type":"user_message","message":"after <!-- klax-turn:3333333333333333 -->"}}`,
	})
	items, err := readCodex(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("want 2 items, got %d: %+v", len(items), items)
	}
	if items[0].Role != "tool" || items[0].Text != "🗜 Compaction: context compacted" || items[0].Time != "2026-06-15T10:00:02Z" {
		t.Fatalf("item0 = %+v", items[0])
	}
	if items[1].Role != "user" || items[1].Text != "after" || items[1].Marker != "3333333333333333" {
		t.Fatalf("item1 = %+v", items[1])
	}
}

func TestReadCodexHistoryToolLabels(t *testing.T) {
	path := writeLines(t, []string{
		`{"type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","input":"*** Begin Patch\n*** Update File: /tmp/x.txt\n@@\n-old\n+new\n*** End Patch\n"}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"update_plan","arguments":"{\"plan\":[{\"step\":\"one\",\"status\":\"completed\"},{\"step\":\"two\",\"status\":\"in_progress\"}]}"}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"view_image","arguments":"{\"path\":\"/tmp/screen.png\",\"detail\":\"high\"}"}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"_create_issue","namespace":"mcp__codex_apps__github","arguments":"{}"}}`,
		`{"type":"response_item","payload":{"type":"tool_search_call","arguments":{"query":"GitHub create issue repository","limit":5}}}`,
		`{"type":"response_item","payload":{"type":"web_search_call","action":{"type":"search","query":"Codex history tool labels"}}}`,
		`{"type":"response_item","payload":{"type":"web_search_call","action":{"type":"find_in_page","url":"https://example.com/docs","pattern":"needle"}}}`,
		`{"type":"response_item","payload":{"type":"web_search_call","action":{"type":"search","queries":["fallback query"]}}}`,
		`{"type":"item.started","item":{"type":"command_execution","command":"pwd"}}`,
		`{"type":"item.started","item":{"type":"mcp_tool_call","server":"codex_apps","tool":"github_get_profile"}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"wait","arguments":"{\"cell_id\":\"5\"}"}}`,
	})
	items, err := readCodex(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 11 {
		t.Fatalf("want 11 items, got %d: %+v", len(items), items)
	}
	if tc := items[0].Tools[0]; tc.Name != "Edit" || !strings.Contains(tc.Label, "/tmp/x.txt") {
		t.Fatalf("patch tool label = %+v", tc)
	}
	if tc := items[1].Tools[0]; tc.Name != "Plan" || !strings.Contains(tc.Label, "two") || !strings.Contains(tc.Label, "1/2") {
		t.Fatalf("plan tool label = %+v", tc)
	}
	if tc := items[2].Tools[0]; tc.Name != "ViewImage" || !strings.Contains(tc.Label, "/tmp/screen.png") {
		t.Fatalf("image tool label = %+v", tc)
	}
	if tc := items[3].Tools[0]; tc.Name != "MCP" || !strings.Contains(tc.Label, "codex_apps.github._create_issue") {
		t.Fatalf("mcp tool label = %+v", tc)
	}
	if tc := items[4].Tools[0]; tc.Name != "ToolSearch" || !strings.Contains(tc.Label, "GitHub create issue") {
		t.Fatalf("tool search label = %+v", tc)
	}
	if tc := items[5].Tools[0]; tc.Name != "WebSearch" || !strings.Contains(tc.Label, "Codex history tool labels") {
		t.Fatalf("web search label = %+v", tc)
	}
	if tc := items[6].Tools[0]; tc.Name != "WebFind" || !strings.Contains(tc.Label, "needle") || !strings.Contains(tc.Label, "https://example.com/docs") {
		t.Fatalf("web find label = %+v", tc)
	}
	if tc := items[7].Tools[0]; tc.Name != "WebSearch" || !strings.Contains(tc.Label, "fallback query") {
		t.Fatalf("web search queries fallback label = %+v", tc)
	}
	if tc := items[8].Tools[0]; tc.Name != "Exec" || !strings.Contains(tc.Label, "pwd") {
		t.Fatalf("item.started command label = %+v", tc)
	}
	if tc := items[9].Tools[0]; tc.Name != "MCP" || !strings.Contains(tc.Label, "codex_apps.github_get_profile") {
		t.Fatalf("item.started mcp label = %+v", tc)
	}
	if tc := items[10].Tools[0]; tc.Name != "Wait" || tc.Label != "⏳ Wait" {
		t.Fatalf("wait tool label = %+v", tc)
	}
}

func TestEncodeProjectDir(t *testing.T) {
	if got := encodeProjectDir("/home/alice"); got != "-home-alice" {
		t.Fatalf("encodeProjectDir = %q, want -home-alice", got)
	}
}

func TestReadCodexTimestamp(t *testing.T) {
	path := writeLines(t, []string{
		`{"type":"event_msg","timestamp":"2026-06-15T10:00:00.5Z","payload":{"type":"user_message","message":"hi"}}`,
	})
	items, err := readCodex(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Time != "2026-06-15T10:00:00.5Z" {
		t.Fatalf("codex item time = %q (want 2026-06-15T10:00:00.5Z)", items[0].Time)
	}
}

func TestReadClaudeAPIErrorShowsMessageNotBareCode(t *testing.T) {
	// A refusal arrives as an assistant row whose `error` field is only a code
	// ("invalid_request"); the sentence naming the cause and the request id
	// live in the message text. Rendering the code alone hides both, which
	// reads as a transport glitch rather than the model's own answer.
	path := writeLines(t, []string{
		`{"type":"assistant","isApiErrorMessage":true,"error":"invalid_request","message":{"model":"<synthetic>","content":[{"type":"text","text":"API Error: refused.\n\nDetails: ` + "`[bio]`" + `\n\nRequest ID: req_abc"}]},"timestamp":"2026-08-31T11:50:14Z"}`,
		`{"type":"assistant","isApiErrorMessage":true,"error":"API Error: Overloaded","message":{"model":"m","content":[{"type":"text","text":""}]},"timestamp":"2026-08-31T11:51:14Z"}`,
	})
	items, err := readClaude(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("want 2 items, got %d: %+v", len(items), items)
	}
	if items[0].Kind != "error" || items[0].Role != "system" {
		t.Fatalf("item0 = %+v", items[0])
	}
	if !strings.Contains(items[0].Text, "req_abc") || !strings.Contains(items[0].Text, "[bio]") {
		t.Fatalf("refusal text lost the cause or the request id: %q", items[0].Text)
	}
	// A line carrying no message text still reports the code it does have.
	if items[1].Text != "API Error: Overloaded" {
		t.Fatalf("item1 = %q, want the error field as fallback", items[1].Text)
	}
}

func TestReadClaudeRendersTaskNotificationsAsTool(t *testing.T) {
	path := writeLines(t, []string{
		`{"type":"user","message":{"role":"user","content":"Ты закончил? Даблвью на diff пожалуйста тогда"},"promptSource":"sdk","turnOrigin":"sdk","version":"2.1.288"}`,
		`{"type":"user","message":{"role":"user","content":"<task-notification>\n<task-id>b68qsb3zg</task-id>\n<summary>Monitor event: \"проверка исправлений обоими бэкендами\"</summary>\n<event>reviewer-a: проверка исправлений закончена (CLAUDE EXIT 0, 42 строк)</event>\n</task-notification>"},"origin":{"kind":"task-notification","producer":"session-task"},"promptSource":"system","turnOrigin":"task_notification","version":"2.1.288"}`,
		`{"type":"user","message":{"role":"user","content":"<task-notification>\n<task-id>b68qsb3zg</task-id>\n<tool-use-id>toolu_012DqmhmiVxSCYJj9LLvfVBk</tool-use-id>\n<output-file>/tmp/tasks/b68qsb3zg.output</output-file>\n<status>completed</status>\n<summary>Monitor \"проверка исправлений обоими бэкендами\" stream ended</summary>\n<event>reviewer-b: проверка исправлений закончена (CODEX EXIT 0, 14 строк)</event>\n</task-notification>"},"origin":{"kind":"task-notification","producer":"session-task"},"promptSource":"system","turnOrigin":"task_notification","version":"2.1.288"}`,
		`{"type":"user","message":{"role":"user","content":"<task-notification>\n<task-id>bi66hj5rv</task-id>\n<summary>Monitor event: \"reviewer-b / reviewer-a review completion\"</summary>\n<event>reviewer-b finished: CODEX EXIT 0, 14 lines in /tmp/review-codex.log</event>\n</task-notification>"},"origin":{"kind":"task-notification"},"promptSource":"sdk","version":"2.1.261"}`,
		`{"type":"user","message":{"role":"user","content":"<task-notification>\n<task-id>biwn0o3i3</task-id>\n<status>failed</status>\n<summary>Background command \"make &amp;&amp; ./run 2&gt;&amp;1\" failed with exit code 1</summary>\n</task-notification>"},"version":"2.1.267"}`,
		`{"type":"user","message":{"role":"user","content":"<task-notification>\n<task-id>x</task-id>\n</task-notification>"},"origin":{"kind":"task-notification"}}`,
	})
	items, err := readClaude(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []Item{
		{Role: "user", Text: "Ты закончил? Даблвью на diff пожалуйста тогда"},
		{Role: "tool", Text: `🔔 Monitor event: "проверка исправлений обоими бэкендами": reviewer-a: проверка исправлений закончена (CLAUDE EXIT 0, 42 строк)`},
		{Role: "tool", Text: `✓ Monitor "проверка исправлений обоими бэкендами" stream ended (completed): reviewer-b: проверка исправлений закончена (CODEX EXIT 0, 14 строк)`},
		{Role: "tool", Text: `🔔 Monitor event: "reviewer-b / reviewer-a review completion": reviewer-b finished: CODEX EXIT 0, 14 lines in /tmp/review-codex.log`},
		{Role: "tool", Text: `✗ Background command "make && ./run 2>&1" failed with exit code 1 (failed)`},
		{Role: "tool", Text: "<task-notification>\n<task-id>x</task-id>\n</task-notification>"},
	}
	if len(items) != len(want) {
		t.Fatalf("want %d items, got %d: %+v", len(want), len(items), items)
	}
	for i, w := range want {
		if items[i].Role != w.Role || items[i].Text != w.Text {
			t.Fatalf("item%d = %q %q, want %q %q", i, items[i].Role, items[i].Text, w.Role, w.Text)
		}
	}
}
