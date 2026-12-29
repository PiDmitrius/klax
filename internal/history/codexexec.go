package history

import (
	"crypto/sha256"
	"slices"
)

// Codex's `custom_tool_call(name="exec")` wrapper carries a JavaScript source in its `input` that runs
// `tools.<name>(...)` actions, e.g.
//
//	const r = await tools.exec_command({cmd:"..."}); text(r.output);
//
// klax NEVER executes that source: codexjs.go parses it and codexrun.go follows what it does. A command
// or a patch that is known exactly and surely runs shows at once. Any other shows from the completion
// item Codex writes when it ran, and only without such items as decoded, with an expression as written,
// as an unknown command when nothing of it is known, or as the wrapper's own row — never an executed
// action, never a silent drop.

const (
	maxExecInput = 128 * 1024 // cap a source and a text it makes
	maxExecCalls = 32         // cap actions decoded from one wrapper
	maxExecRows  = 32 * 1024  // cap the text of their rows, which can be much longer than the source
)

// codexStore is the exec kernel's memory across a session's wrappers: what is known of the values
// `store(name, value)` keeps.
type codexStore map[string]jsValue

// codexAction is one decoded `tools.<name>(...)` call. key names the completion event Codex
// writes for it; open marks a command or patch the source does not state exactly, or may not run,
// whose row comes from its completion event instead; proc marks an open command, whose process
// may outlive the wrapper, maybe one in a branch that may not run.
type codexAction struct {
	tool  ToolCall
	key   string
	open  bool
	proc  bool
	maybe bool
}

// decodeCodexExecTools decodes an exec wrapper's JS `input` into its actions, updating store. It returns
// the row standing for the wrapper itself when it has no action, and whether the wrapper runs code that
// is not followed, which may do anything.
func decodeCodexExecTools(src string, store codexStore) ([]codexAction, ToolCall, bool) {
	r := jsRun{store: store}
	r.follow(src)
	return r.actions, r.wrapperTool(), r.opaque
}

// wrapperTool labels a wrapper by the exec kernel's memory calls it makes: `store` saves a value in the
// kernel's memory, `load` reads one; neither touches files.
func (r *jsRun) wrapperTool() ToolCall {
	switch {
	case r.opaque:
	case r.stores:
		return ToolCall{Name: "exec", Label: "🧮 JS · store"}
	case r.loads:
		return ToolCall{Name: "exec", Label: "🧮 JS · load"}
	}
	return ToolCall{Name: "exec", Label: "🔧 exec"}
}

// tool adds the action a call of `tools.<name>` stands for. A command or a patch that is not known
// exactly or may not run waits for its completion item. A poll that may not run is no step of its own.
func (r *jsRun) tool(name string, arg jsValue) {
	if r.stopped() {
		return
	}
	field := func(names ...string) (v jsValue) {
		v = jsUndefined
		for _, name := range names {
			if v == jsUndefined {
				v = r.field(arg, name, true)
			}
		}
		return v
	}
	a, maybe := codexAction{tool: codexResponseToolCall("", name, "")}, !r.certain()
	switch name {
	case "exec_command":
		cmd, _ := field("cmd", "command").(jsText)
		a.tool = ToolCall{Name: "Exec", Label: "⚙️ Exec: команда не определена"}
		if cmd.stated {
			a.tool = toolCall("Exec", jsonObject("command", cmd.text))
		}
		if cmd.stated && cmd.exact {
			a.key = codexCommandKey(cmd.text)
		}
		a.open, a.maybe = a.key == "" || maybe, maybe
		a.proc = a.open
	case "apply_patch":
		patch, ok := arg.(jsText)
		if !ok {
			patch, _ = field("input", "patch").(jsText)
		}
		a = codexAction{tool: codexResponseToolCall("", name, patch.text), key: codexPatchKey, open: !patch.stated || !patch.exact || maybe, maybe: maybe}
	case "view_image":
		if path, _ := field("path").(jsText); path.stated && path.exact {
			a.tool = codexResponseToolCall("", name, jsonObject("path", path.text))
		} else if r.loops > 0 {
			a.tool = ToolCall{Name: "ViewImage", Label: "🖼️ Images"}
		}
	case "image_gen__imagegen":
		refs, last := field("referenced_image_paths"), field("num_last_images_to_include")
		list, ok := refs.(*jsObject)
		ok = ok && list.array && r.known(list)
		none := func(v jsValue) bool { yes, known := jsTruth(v); return known && !yes }
		if yes, known := jsTruth(last); ok && len(list.list) > 0 || known && yes {
			a.tool = codexImageGenTool(true)
		} else if !none(last) || !none(refs) && (!ok || list.open) {
			a.tool = toolCall("ImageGen", "")
		}
	case "write_stdin":
		chars, _ := field("chars").(jsText)
		if a.tool = codexWriteStdinTool(chars.text); chars.text == "" && maybe {
			return
		}
	}
	if r.shown += len(a.tool.Name) + len(a.tool.Label); r.shown > maxExecRows {
		r.stop()
		return
	}
	r.actions = append(r.actions, a)
}

// codexPatchKey is the completion key of a patch: the file change item does not repeat the
// patch text, so any file change consumes any shown patch.
const codexPatchKey = "patch"

// codexCommandKey is the completion key of a command. A few bytes stand for a text of any length: a key is
// kept until the command completes.
func codexCommandKey(cmd string) string {
	sum := sha256.Sum256([]byte(cmd))
	return "exec\x00" + string(sum[:])
}

// appendExec shows a wrapper's exactly decoded actions at once. An open action waits, and so does the
// own row of a wrapper that runs code that is not followed: completion items show what ran, each
// standing for one waiting row, and only rows no item stood for show.
func (c *codexParser) appendExec(callID, src, ts string) {
	if c.store == nil {
		c.store = codexStore{}
	}
	acts, wrapper, opaque := decodeCodexExecTools(src, c.store)
	var shown []ToolCall
	var rest []codexOpenRow
	own := map[string]int{}
	for _, a := range acts {
		if a.open {
			rest = append(rest, codexOpenRow{tool: a.tool, key: a.key, proc: a.proc, patch: a.key == codexPatchKey, maybe: a.maybe})
			continue
		}
		shown = append(shown, a.tool)
		if a.key != "" {
			c.expectDone(a.key)
			own[a.key]++
		}
	}
	if opaque {
		rest = append(rest, codexOpenRow{tool: wrapper})
	} else if len(acts) == 0 {
		shown = []ToolCall{wrapper}
	}
	if len(shown) > 0 {
		c.appendAssistant(Item{Role: "assistant", Tools: shown, Time: ts})
	}
	if len(rest) > 0 {
		c.pending = append(c.pending, codexPendingExec{callID: callID, rows: rest, time: ts, own: own})
	}
}

// expectDone records that a shown row stands for the completion item key.
func (c *codexParser) expectDone(key string) {
	if key == "" {
		return
	}
	if c.expect == nil {
		c.expect = map[string]int{}
	}
	c.expect[key]++
}

// appendDone shows a completion item unless a shown row stands for it. An item a shown row
// stands for may still be a repeat run by a wrapper whose script runs, so it takes that wrapper's
// own row unless the wrapper showed the row itself. Any other item takes one waiting row (see
// takeRow). A completion item after the end of its turn and before the next one is not shown:
// the turn's rows have ended.
func (c *codexParser) appendDone(key string, tool ToolCall, ts string) {
	c.completions = true
	shown := c.expect[key] > 0
	if shown {
		if c.expect[key]--; c.expect[key] == 0 {
			delete(c.expect, key)
		}
		for i := range c.pending {
			if p := &c.pending[i]; !p.done && p.own[key] > 0 {
				p.own[key]--
			} else if !p.done {
				p.take(codexOpenRow.wrapperRow)
			}
		}
	} else {
		c.takeRow(key)
	}
	c.pending = slices.DeleteFunc(c.pending, func(p codexPendingExec) bool { return p.callID == "" && len(p.rows) == 0 })
	if !shown && !c.turnOver {
		c.appendTool(tool, ts)
	}
}

// takeRow removes the waiting row a completion item key stands for. A file change stands for a
// patch, else for the own row of a wrapper whose script runs. A command stands for, in order: an
// open command of a wrapper whose script runs, as Codex runs scripts one at a time; the earliest
// of a wrapper whose script ended, which leaves the own rows of running wrappers contested, as
// the item may have been theirs; a command in a branch of a running script, with its text first,
// then with an unknown one; a contested own row of an ended script; the own row of a wrapper whose
// script runs; a command in a branch that may not have run, with its text first.
func (c *codexParser) takeRow(key string) {
	running := func(p *codexPendingExec) bool { return !p.done }
	any := func(*codexPendingExec) bool { return true }
	ended := func(p *codexPendingExec) bool { return p.done }
	type rule struct {
		entry func(*codexPendingExec) bool
		row   func(codexOpenRow) bool
	}
	rules := []rule{
		{running, func(r codexOpenRow) bool { return r.patch && !r.maybe }},
		{running, func(r codexOpenRow) bool { return r.patch }},
		{running, codexOpenRow.wrapperRow},
	}
	if key != codexPatchKey {
		rules = []rule{
			{running, func(r codexOpenRow) bool { return r.proc && !r.maybe }},
			{ended, func(r codexOpenRow) bool { return r.proc && !r.maybe }},
			{running, func(r codexOpenRow) bool { return r.proc && r.key == key }},
			{running, func(r codexOpenRow) bool { return r.proc && r.key == "" }},
			{ended, codexOpenRow.wrapperRow},
			{running, codexOpenRow.wrapperRow},
			{any, func(r codexOpenRow) bool { return r.proc && r.key == key }},
			{any, func(r codexOpenRow) bool { return r.proc }},
		}
	}
	for k, r := range rules {
		for i := range c.pending {
			if p := &c.pending[i]; r.entry(p) && p.take(r.row) {
				if key != codexPatchKey && k == 1 {
					c.contest()
				}
				return
			}
		}
	}
}

// contest marks the own rows of wrappers whose script runs as contested: they wait for a
// completion item after the script ends, like an open command.
func (c *codexParser) contest() {
	for i := range c.pending {
		if p := &c.pending[i]; !p.done {
			for j := range p.rows {
				if p.rows[j].wrapperRow() {
					p.rows[j].contested = true
				}
			}
		}
	}
}

// take removes the first row matching m and reports whether there was one.
func (p *codexPendingExec) take(m func(codexOpenRow) bool) bool {
	j := slices.IndexFunc(p.rows, m)
	if j >= 0 {
		p.rows = slices.Delete(p.rows, j, j+1)
	}
	return j >= 0
}

// wrapperRow reports the row standing for a wrapper's unknown work.
func (r codexOpenRow) wrapperRow() bool { return !r.proc && !r.patch }

// execOutput settles the waiting wrapper callID at its output, which ends the wrapper's script
// unless it reports the script still running. A running script keeps waiting as before. An
// ended one shows its rows without completion items now, except open commands, whose processes
// may run on, and contested own rows: each waits for a completion item until the end of the turn.
func (c *codexParser) execOutput(callID string, running bool) {
	i := slices.IndexFunc(c.pending, func(p codexPendingExec) bool { return p.callID == callID && callID != "" })
	if i < 0 {
		return
	}
	p := &c.pending[i]
	if running {
		p.callID = ""
		return
	}
	var now, procs []codexOpenRow
	for _, r := range p.rows {
		if r.proc || r.contested {
			procs = append(procs, r)
		} else {
			now = append(now, r)
		}
	}
	c.showOpen(now, p.time)
	if len(procs) > 0 {
		p.callID, p.done, p.rows = "", true, procs
		return
	}
	c.pending = slices.Delete(c.pending, i, i+1)
}

// showOpen shows rows no completion item stood for. An action that may not have run shows only
// in a rollout without completion items, where its row is all there is.
func (c *codexParser) showOpen(rows []codexOpenRow, ts string) {
	var tools []ToolCall
	for _, r := range rows {
		if !r.maybe || !c.completions {
			tools = append(tools, r.tool)
		}
	}
	if len(tools) > 0 {
		c.appendAssistant(Item{Role: "assistant", Tools: tools, Time: ts})
	}
}

// endTurn settles wrappers left waiting. A command may complete in a later turn, so expect is
// kept. The exec kernel's memory ends with the Codex process, and klax runs each turn in its
// own process: a later turn's `load` of an earlier value is unknown.
func (c *codexParser) endTurn() {
	for _, p := range c.pending {
		c.showOpen(p.rows, p.time)
	}
	c.pending = nil
	c.store = nil
}
