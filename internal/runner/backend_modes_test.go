package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestMain puts stub `claude` and `codex` executables at the head of PATH for this package.
//
// These tests assert the SHAPE of the command line BuildCmd constructs — flags, argument order,
// process-group attributes — and nothing about what the backend does when run. Resolving the real
// CLIs only decided which absolute path landed in argv[0], so requiring them made the package fail
// anywhere they are not installed, which is every clean CI runner. Stubs keep the assertions
// identical and the suite hermetic; installing the real backends in CI would be slow, external, and
// prove nothing these tests are about.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "klax-stub-bin")
	if err != nil {
		panic(err)
	}
	for _, name := range []string{"claude", "codex"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			panic(err)
		}
	}
	os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func assertSetpgid(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid {
		t.Fatalf("expected Setpgid to be set so /abort can signal grandchildren")
	}
}

func TestClaudeSandboxOffSetsBypassPermissions(t *testing.T) {
	cmd, err := (&ClaudeBackend{}).BuildCmd(RunOptions{Sandbox: "off"})
	if err != nil {
		t.Fatalf("BuildCmd: %v", err)
	}
	args := strings.Join(cmd.Args, " ")
	if !strings.Contains(args, "--permission-mode bypassPermissions") {
		t.Fatalf("expected bypass permissions, got %q", args)
	}
}

func TestClaudeSandboxOnOmitsPermissionMode(t *testing.T) {
	cmd, err := (&ClaudeBackend{}).BuildCmd(RunOptions{Sandbox: "on"})
	if err != nil {
		t.Fatalf("BuildCmd: %v", err)
	}
	args := strings.Join(cmd.Args, " ")
	if strings.Contains(args, "--permission-mode") {
		t.Fatalf("expected no explicit permission mode, got %q", args)
	}
}

func TestCodexSandboxOffSetsDangerFlags(t *testing.T) {
	cmd, err := (&CodexBackend{}).BuildCmd(RunOptions{Sandbox: "off"})
	if err != nil {
		t.Fatalf("BuildCmd: %v", err)
	}
	args := strings.Join(cmd.Args, " ")
	if !strings.Contains(args, "--sandbox danger-full-access") {
		t.Fatalf("expected danger sandbox on new exec, got %q", args)
	}
}

func TestCodexSandboxOffResumeSetsDangerBypass(t *testing.T) {
	cmd, err := (&CodexBackend{}).BuildCmd(RunOptions{Sandbox: "off", SessionID: "thread"})
	if err != nil {
		t.Fatalf("BuildCmd: %v", err)
	}
	args := strings.Join(cmd.Args, " ")
	if !strings.Contains(args, "--dangerously-bypass-approvals-and-sandbox") {
		t.Fatalf("expected danger bypass on resume, got %q", args)
	}
}

func TestCodexSandboxOnOmitsSandboxFlags(t *testing.T) {
	cmd, err := (&CodexBackend{}).BuildCmd(RunOptions{Sandbox: "on"})
	if err != nil {
		t.Fatalf("BuildCmd: %v", err)
	}
	args := strings.Join(cmd.Args, " ")
	if strings.Contains(args, "--sandbox") || strings.Contains(args, "--dangerously-bypass-approvals-and-sandbox") || strings.Contains(args, "--full-auto") {
		t.Fatalf("expected no sandbox flags in safe mode, got %q", args)
	}
}

func TestClaudeBuildsWithOwnProcessGroup(t *testing.T) {
	cmd, err := (&ClaudeBackend{}).BuildCmd(RunOptions{Sandbox: "off"})
	if err != nil {
		t.Fatalf("BuildCmd: %v", err)
	}
	assertSetpgid(t, cmd)
}

func TestClaudeTTYWrapsOriginalClaudeInvocation(t *testing.T) {
	cmd, err := (&ClaudeBackend{}).BuildCmd(RunOptions{Sandbox: "off", ClaudeTTY: true})
	if err != nil {
		t.Fatalf("BuildCmd: %v", err)
	}
	if len(cmd.Args) < 4 {
		t.Fatalf("args too short: %v", cmd.Args)
	}
	if cmd.Args[1] != "tty" {
		t.Fatalf("expected self subcommand tty, got args %v", cmd.Args)
	}
	if !strings.HasSuffix(cmd.Args[2], "claude") {
		t.Fatalf("expected original claude binary as wrapped command, got args %v", cmd.Args)
	}
	args := strings.Join(cmd.Args, " ")
	if !strings.Contains(args, "-p --output-format stream-json") {
		t.Fatalf("expected original claude -p args after wrapper, got %q", args)
	}
	assertSetpgid(t, cmd)
}

func TestCodexBuildsWithOwnProcessGroup(t *testing.T) {
	cmd, err := (&CodexBackend{}).BuildCmd(RunOptions{Sandbox: "off"})
	if err != nil {
		t.Fatalf("BuildCmd: %v", err)
	}
	assertSetpgid(t, cmd)
}

func TestCodexParsesMcpToolCallAsTool(t *testing.T) {
	b := &CodexBackend{}
	line := []byte(`{"type":"item.started","item":{"id":"item_0","type":"mcp_tool_call","server":"codex_apps","tool":"github_get_profile","arguments":{},"status":"in_progress"}}`)

	events, ok := b.ParseEvent(line)
	if !ok {
		t.Fatalf("ParseEvent returned ok=false")
	}
	if len(events) != 1 {
		t.Fatalf("expected exactly one event, got %d", len(events))
	}
	ev := events[0]
	if ev.Type != EventTool {
		t.Fatalf("expected tool event, got %q (text=%q)", ev.Type, ev.Text)
	}
	if ev.Tool.Name != "MCP" {
		t.Fatalf("expected Tool.Name=MCP, got %q", ev.Tool.Name)
	}
	got := ev.Tool.String()
	if !strings.Contains(got, "codex_apps.github_get_profile") {
		t.Fatalf("expected server.tool in preview, got %q", got)
	}
}

func TestCodexParsesErrorItemAsVisibleError(t *testing.T) {
	b := &CodexBackend{}
	for _, tc := range []struct {
		line string
		want string
	}{
		{
			line: `{"type":"item.started","item":{"id":"item_0","type":"error","status":"in_progress"}}`,
			want: "id=item_0 status=in_progress",
		},
		{
			line: `{"type":"item.completed","item":{"id":"item_1","type":"error","message":"tool output exceeded limit","status":"failed"}}`,
			want: "tool output exceeded limit",
		},
		{
			line: `{"type":"error","message":"Reconnecting... 1/5 (Selected model is at capacity. Please try a different model.)"}`,
			want: "Codex error: Reconnecting... 1/5 (Selected model is at capacity. Please try a different model.)",
		},
		{
			line: `{"type":"error","code":"overloaded","request":{"prompt":"secret"}}`,
			want: "Codex error: code=overloaded",
		},
		{
			line: `{"type":"error","code":429,"message":""}`,
			want: "Codex error: code=429",
		},
		{
			line: `{"type":"error","message":{"prompt":"secret"}}`,
			want: "Codex error",
		},
	} {
		events, ok := b.ParseEvent([]byte(tc.line))
		if !ok {
			t.Fatalf("ParseEvent returned ok=false for %s", tc.line)
		}
		if len(events) != 1 {
			t.Fatalf("expected exactly one event for %s, got %d", tc.line, len(events))
		}
		if events[0].Type != EventError {
			t.Fatalf("expected error event, got %+v", events[0])
		}
		if !strings.Contains(events[0].Text, tc.want) {
			t.Fatalf("expected error text to contain %q, got %q", tc.want, events[0].Text)
		}
		if strings.Contains(events[0].Text, "secret") {
			t.Fatalf("error text leaks unrelated fields: %q", events[0].Text)
		}
	}
}

func TestCodexEffortUsesModelReasoningEffort(t *testing.T) {
	cmd, err := (&CodexBackend{}).BuildCmd(RunOptions{Effort: "xhigh"})
	if err != nil {
		t.Fatalf("BuildCmd: %v", err)
	}
	if args := strings.Join(cmd.Args, " "); !strings.Contains(args, `-c model_reasoning_effort="xhigh"`) {
		t.Fatalf("expected codex model_reasoning_effort override, got %q", args)
	}
}
