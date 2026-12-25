package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

// ClaudeBackend implements Backend for Claude Code CLI.
//
// Per-run parser state (reset in BuildCmd; the text flags also on message_start):
//   - partialDeltaSeen: true once a text-delta has arrived. Used to skip
//     the assistant event's text blocks under --include-partial-messages
//     because they duplicate what was already streamed via deltas.
//   - inTextBlock: true while text deltas are arriving for the current
//     content block. Used to emit EventTextBoundary on the matching
//     content_block_stop so the runner separates back-to-back text
//     blocks with a paragraph break.
//   - initModel: the model the CLI announced for the run.
//   - model: the model of the main thread's latest reply.
//   - usage: the main thread's tokens; each result reports only its own iteration.
type ClaudeBackend struct {
	partialDeltaSeen bool
	inTextBlock      bool
	initModel        string
	model            string
	usage            claudeMessageUsage
}

func (b *ClaudeBackend) Name() string { return "claude" }

// BuildClaudeArgs assembles the claude CLI flag list for a run, independent of
// binary resolution and the klax-tty wrapping done in BuildCmd. Kept separate
// so the tty arg parser can be coupled to the real flag set in a test without
// the claude binary being installed.
func BuildClaudeArgs(opts RunOptions) []string {
	var mode string
	if opts.Sandbox == "" || opts.Sandbox == "off" {
		mode = "bypassPermissions"
	}
	args := []string{
		"-p",
		"--output-format", "stream-json",
		"--verbose",
		// Stream individual text deltas as `stream_event content_block_delta
		// text_delta` lines in addition to the final `assistant` event.
		// Without this flag claude buffers the whole assistant message until
		// the API call completes, so the runner sees zero output for the
		// entire turn and then the full reply in one chunk — defeating any
		// look-ahead streaming downstream. ParseEvent consumes the deltas and
		// skips the redundant text blocks in the assistant event to avoid
		// double-counting.
		"--include-partial-messages",
		// Agent: sub-agent spawn — klax tracks one process per session.
		// AskUserQuestion: needs a TTY to render its TUI; in `claude -p` it
		// silently fails, returns no answer, and the turn ends with an empty
		// "🔧 AskUserQuestion ✅ Готово" stub in chat.
		"--disallowed-tools", "Agent,AskUserQuestion",
	}
	if mode != "" {
		args = append(args, "--permission-mode", mode)
	}
	if opts.Model != "" {
		// The alias launches as-is; the CLI resolves it to the current model.
		args = append(args, "--model", opts.Model)
	}
	if opts.Effort != "" {
		args = append(args, "--effort", opts.Effort)
	}
	if opts.AppendSystemPrompt != "" {
		args = append(args, "--append-system-prompt", opts.AppendSystemPrompt)
	}
	if opts.SessionID != "" {
		args = append(args, "--resume", opts.SessionID)
	}
	return args
}

func (b *ClaudeBackend) BuildCmd(opts RunOptions) (*exec.Cmd, error) {
	// Reset per-run parser state on entry so a reused backend instance
	// doesn't carry block-tracking from a prior turn.
	*b = ClaudeBackend{}
	args := BuildClaudeArgs(opts)

	bin := FindBinary("claude")
	if bin == "" {
		return nil, errors.New("claude not found. Install: curl -fsSL https://claude.ai/install.sh | bash")
	}
	if opts.ClaudeTTY {
		self, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("locate klax executable: %w", err)
		}
		args = append([]string{"tty", bin}, args...)
		bin = self
	}

	cmd := exec.Command(bin, args...)
	if opts.CWD != "" {
		cmd.Dir = opts.CWD
	}
	cmd.Stdin = strings.NewReader(opts.Prompt)
	// Own process group so any grandchildren (plugins, subshells) can be
	// signalled together via syscall.Kill(-pgid, ...).
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd, nil
}

// claudeStreamEvent is the raw JSON from claude --output-format stream-json.
type claudeStreamEvent struct {
	Type            string                      `json:"type"`
	Subtype         string                      `json:"subtype,omitempty"`
	Name            string                      `json:"name,omitempty"`
	Input           json.RawMessage             `json:"input,omitempty"`
	Result          string                      `json:"result,omitempty"`
	IsError         bool                        `json:"is_error,omitempty"`
	SessionID       string                      `json:"session_id,omitempty"`
	ParentToolUseID string                      `json:"parent_tool_use_id,omitempty"` // set on subagent messages
	Model           string                      `json:"model,omitempty"`
	Usage           *claudeMessageUsage         `json:"usage,omitempty"`
	ModelUsage      map[string]claudeModelUsage `json:"modelUsage,omitempty"`
	Message         *claudeMessage              `json:"message,omitempty"`
	RateLimitInfo   *claudeRateLimitInfo        `json:"rate_limit_info,omitempty"`
	Event           *claudeNestedEvent          `json:"event,omitempty"`
	CompactMetadata *claudeCompactMetadata      `json:"compactMetadata,omitempty"`
}

// claudeModelUsage is one modelUsage entry of a result. Its token counters span the whole
// session, across resumes, so only the window is read.
type claudeModelUsage struct {
	ContextWindow int `json:"contextWindow"`
}

// claudeCompactMetadata is the token-delta payload of a compact_boundary line.
type claudeCompactMetadata struct {
	Trigger    string `json:"trigger"`
	PreTokens  int    `json:"preTokens"`
	PostTokens int    `json:"postTokens"`
}

// claudeNestedEvent is the inner payload of a `stream_event` outer envelope.
// We only need the text-delta path; the other variants (message_start,
// content_block_start, content_block_stop, message_delta, message_stop,
// input_json_delta) carry information we already derive from the higher-
// level assistant and result events.
type claudeNestedEvent struct {
	Type  string                   `json:"type"`
	Delta *claudeContentBlockDelta `json:"delta,omitempty"`
}

type claudeContentBlockDelta struct {
	// Type is "text_delta" for assistant text or "input_json_delta" for the
	// partial JSON of a tool input. We only surface text_delta — tool inputs
	// are read off the completed `assistant` event so we never have to glue
	// a partial JSON fragment back together.
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

type claudeRateLimitInfo struct {
	Status         string  `json:"status"`        // "allowed" | "allowed_warning" | "throttled" | "rejected"
	ResetsAt       int64   `json:"resetsAt"`      // unix timestamp
	RateLimitType  string  `json:"rateLimitType"` // "five_hour" | "seven_day"
	Utilization    float64 `json:"utilization"`   // 0.0–1.0
	OverageStatus  string  `json:"overageStatus"` // "allowed" | ...
	IsUsingOverage bool    `json:"isUsingOverage"`
}

type claudeMessage struct {
	Model   string               `json:"model,omitempty"`
	Content []claudeContentBlock `json:"content"`
}

// claudeSyntheticModel marks messages the CLI wrote itself, without a model.
const claudeSyntheticModel = "<synthetic>"

type claudeMessageUsage struct {
	InputTokens   int `json:"input_tokens"`
	OutputTokens  int `json:"output_tokens"`
	CacheRead     int `json:"cache_read_input_tokens"`
	CacheCreation int `json:"cache_creation_input_tokens"`
}

type claudeContentBlock struct {
	Type  string          `json:"type"`
	Text  string          `json:"text,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`
}

func (b *ClaudeBackend) ParseEvent(line []byte) ([]Event, bool) {
	var ev claudeStreamEvent
	if err := json.Unmarshal(line, &ev); err != nil {
		return nil, false
	}

	switch ev.Type {
	case "system":
		if ev.Subtype == "compact_boundary" && ev.CompactMetadata != nil {
			return []Event{{
				Type: EventCompact,
				Compact: &CompactInfo{
					Trigger:    ev.CompactMetadata.Trigger,
					PreTokens:  ev.CompactMetadata.PreTokens,
					PostTokens: ev.CompactMetadata.PostTokens,
				},
			}}, true
		}
		if ev.Subtype == "init" {
			b.initModel = ev.Model
		}
		return []Event{{
			Type:      EventSystem,
			SessionID: ev.SessionID,
			Model:     ev.Model,
		}}, true

	case "user":
		return nil, false

	case "tool_progress":
		// Periodic heartbeat frame Claude streams for a long-running tool
		// (Bash/PowerShell/REPL): tool_use_id, tool_name, elapsed_time_seconds,
		// throttled per parent tool-use id. It carries no new user-visible
		// signal — the `tool_use` block already surfaced the tool — so we
		// swallow it, mirroring how the codex backend ignores in-flight
		// `item.updated` progress (see backend_codex.go). Without this it
		// would fall through to EventUnknown and render as "❓ tool_progress".
		return nil, false

	case "rate_limit_event":
		if ev.RateLimitInfo != nil {
			return []Event{{
				Type: EventSystem,
				RateLimit: &RateLimitInfo{
					Status:         ev.RateLimitInfo.Status,
					ResetsAt:       ev.RateLimitInfo.ResetsAt,
					RateLimitType:  ev.RateLimitInfo.RateLimitType,
					Utilization:    ev.RateLimitInfo.Utilization,
					IsUsingOverage: ev.RateLimitInfo.IsUsingOverage,
				},
			}}, true
		}
		return nil, false

	case "stream_event":
		// We consume three inner events:
		//   - content_block_delta with text_delta is the streaming surface.
		//   - message_start resets per-turn parser state. claude -p
		//     produces multiple assistant messages in one Run; resetting
		//     protects a turn that genuinely lacks deltas from being
		//     treated as partial-mode by stale state from a prior turn.
		//   - content_block_stop on a text block emits a boundary so the
		//     runner inserts a paragraph break between adjacent blocks.
		//
		// Other inner events (content_block_start, input_json_delta,
		// message_delta, message_stop) are no-ops — usage and tool calls
		// come from the higher-level assistant and result events.
		if ev.Event == nil {
			return nil, false
		}
		switch ev.Event.Type {
		case "message_start":
			b.partialDeltaSeen = false
			b.inTextBlock = false
			return nil, false
		case "content_block_delta":
			d := ev.Event.Delta
			if d == nil || d.Type != "text_delta" || d.Text == "" {
				return nil, false
			}
			b.partialDeltaSeen = true
			b.inTextBlock = true
			return []Event{{Type: EventTextDelta, Text: d.Text}}, true
		case "content_block_stop":
			// End of a text block: emit a boundary so the runner inserts
			// the paragraph break the legacy paragraph-join would have
			// produced. Skip if the block was not text.
			if !b.inTextBlock {
				return nil, false
			}
			b.inTextBlock = false
			return []Event{{Type: EventTextBoundary}}, true
		}
		return nil, false

	case "assistant":
		if ev.Message == nil {
			return nil, false
		}
		var out []Event
		if m := ev.Message.Model; m != "" && m != claudeSyntheticModel && m != b.model && ev.ParentToolUseID == "" {
			b.model = m
			out = append(out, Event{Type: EventSystem, Model: m})
		}
		for _, block := range ev.Message.Content {
			switch block.Type {
			case "tool_use":
				name, input := NormalizeClaudeToolUse(block.Name, block.Input)
				out = append(out, Event{Type: EventTool, Tool: ToolUse{Name: name, Input: input}})
			case "text":
				// Under --include-partial-messages this block mirrors the
				// text we already streamed via deltas; skip it. Without
				// the flag, partialDeltaSeen stays false and we emit
				// normally.
				if b.partialDeltaSeen {
					continue
				}
				out = append(out, Event{Type: EventText, Text: block.Text})
			}
			// Other block types (`thinking`, `redacted_thinking`, `image`) are
			// intentionally dropped — extended-thinking blocks would flood the
			// chat with raw chain-of-thought, and we already surface tool calls
			// + final text. Promote here if a future product decision wants to
			// expose them.
		}
		if len(out) == 0 {
			return nil, false
		}
		return out, true

	case "result":
		var e Event
		e.Type = EventResult
		if ev.IsError && ev.Result != "" {
			e.Error = ev.Result
		} else if ev.Result != "" {
			e.Text = ev.Result
		}
		if u := ev.Usage; u != nil {
			b.usage.InputTokens += u.InputTokens
			b.usage.OutputTokens += u.OutputTokens
			b.usage.CacheRead += u.CacheRead
			b.usage.CacheCreation += u.CacheCreation
		}
		e.Usage = ModelUsageInfo{
			Model:         b.model,
			InputTokens:   b.usage.InputTokens,
			OutputTokens:  b.usage.OutputTokens,
			CacheRead:     b.usage.CacheRead,
			CacheCreation: b.usage.CacheCreation,
		}
		if e.Usage.Model == "" {
			e.Usage.Model = b.initModel
		}
		e.Usage.ContextWindow = ev.ModelUsage[b.usageKey(e.Usage.Model, ev.ModelUsage)].ContextWindow
		return []Event{e}, true
	}

	return []Event{{Type: EventUnknown, Text: ev.Type}}, true
}

var claudeModelDateRe = regexp.MustCompile(`-\d{8}$`)

// usageKey returns the modelUsage key of a replying model. The keys are launch names: a reply
// may add a date to one and drops its [1m] tag, which has an entry and a window of its own.
func (b *ClaudeBackend) usageKey(model string, usage map[string]claudeModelUsage) string {
	undated := claudeModelDateRe.ReplaceAllString(model, "")
	if undated == claudeModelDateRe.ReplaceAllString(strings.TrimSuffix(b.initModel, "[1m]"), "") {
		return b.initModel
	}
	if _, ok := usage[model]; ok {
		return model
	}
	return undated
}

// claudePlanInput normalizes Claude's TodoWrite tool_use input
// ({"todos":[{"content","status","activeForm"}]}) into the canonical
// PlanProgress JSON. "current" prefers the activeForm of the in_progress
// item, falling back to the content of the first pending one.
// NormalizeClaudeToolUse canonicalizes a Claude tool_use (raw name + raw JSON input) to
// klax's display form. It is the SINGLE place both the live stream and transcript reload
// call, so the two can never diverge: Bash→Exec (command execution) and TodoWrite→Plan with
// its input rewritten to the plan-progress preview shape. Every other tool passes through.
func NormalizeClaudeToolUse(name string, input json.RawMessage) (string, string) {
	name = NormalizeToolName(name)
	if name == "TodoWrite" {
		return "Plan", claudePlanInput(input)
	}
	return name, string(input)
}

func claudePlanInput(raw json.RawMessage) string {
	var parsed struct {
		Todos []struct {
			Content    string `json:"content"`
			Status     string `json:"status"` // pending | in_progress | completed
			ActiveForm string `json:"activeForm"`
		} `json:"todos"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Todos) == 0 {
		return string(raw)
	}
	done := 0
	current := ""
	for _, td := range parsed.Todos {
		if td.Status == "completed" {
			done++
		}
	}
	for _, td := range parsed.Todos {
		if td.Status == "in_progress" {
			if td.ActiveForm != "" {
				current = td.ActiveForm
			} else {
				current = td.Content
			}
			break
		}
	}
	if current == "" {
		for _, td := range parsed.Todos {
			if td.Status == "pending" {
				current = td.Content
				break
			}
		}
	}
	return MarshalPlanProgress(done, len(parsed.Todos), current)
}

// FindBinary locates a backend CLI in PATH or its standard install directories.
func FindBinary(name string) string {
	var homePaths []string
	switch name {
	case "claude":
		homePaths = []string{".local/bin/claude"}
	case "codex":
		homePaths = []string{".local/bin/codex", ".npm-global/bin/codex"}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		for _, rel := range homePaths {
			candidate := filepath.Join(home, rel)
			if _, err := os.Stat(candidate); err == nil {
				return candidate
			}
		}
	}
	// Also check /usr/local/bin.
	candidate := fmt.Sprintf("/usr/local/bin/%s", name)
	if _, err := os.Stat(candidate); err == nil {
		return candidate
	}
	return ""
}
