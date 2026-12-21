package history

import (
	"maps"
	"slices"
	"strings"
)

// Codex's `custom_tool_call(name="exec")` wrapper carries a small JavaScript snippet in its
// `input` that orchestrates one or more `tools.<name>(...)` actions, e.g.
//
//	const r = await tools.exec_command({cmd:"..."}); text(r.output);
//
// klax NEVER executes that source. This is a deliberately small, best-effort decoder for the
// finite shapes Codex actually emits — NOT a general JavaScript parser. It does a
// string-literal-aware scan for `tools.<name>(...)` calls (a shell command or patch routinely
// contains text like "tools.exec_command", so string skipping is required to not match it) and
// maps each through the SAME codexResponseToolCall used for structured function calls. A command
// or patch the source states exactly shows at once; what it does not state shows from the
// completion item Codex writes when it ran, and only without such items as decoded, with an
// expression as written, or as the wrapper's own row / `🔧 <name>` — never an executed action,
// never a silent drop. We do not pre-harden against JavaScript
// constructs this format does not contain (comments, regex, …); if a genuinely new shape ever
// shows up in real transcripts, extend the decoder for that shape then.

const (
	maxExecInput = 128 * 1024 // cap the wrapper source we scan
	maxExecCalls = 32         // cap actions decoded from one wrapper
	maxExecDepth = 4          // cap nested helper and callback expansion
)

// codexStore follows the exec kernel's `store(name, value)` across a session's wrappers: the
// string values stored as literals. `load(name)` reads them, and a stored arrow function runs
// as `eval(load(name))(...)`.
type codexStore map[string]string

// codexEnv binds the parameters of an expanded arrow function to their arguments' source: a
// string literal or an object literal.
type codexEnv map[string]string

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

// decodeCodexExecTools decodes an exec wrapper's JS `input` into its actions, updating store,
// and returns the row standing for the wrapper itself when it has no action, and whether it calls
// evaluated code it could not expand, which may do anything. Unknown nested tools stay visible as
// `🔧 <name>`.
func decodeCodexExecTools(src string, store codexStore) ([]codexAction, ToolCall, bool) {
	if len(src) > maxExecInput {
		src = src[:maxExecInput]
	}
	s := codexScan{store: store}
	s.scan(src, nil, 0)
	return s.out, s.wrapperTool(), s.opaque
}

// wrapperTool labels a wrapper by the exec kernel's memory calls it makes: `store` saves a
// value in the kernel's memory, `load` reads one; neither touches files. A wrapper calling
// evaluated code it could not expand may do anything and keeps the generic row.
func (s *codexScan) wrapperTool() ToolCall {
	switch {
	case s.opaque:
	case s.stores:
		return ToolCall{Name: "exec", Label: "🧮 JS · store"}
	case s.loads:
		return ToolCall{Name: "exec", Label: "🧮 JS · load"}
	}
	return ToolCall{Name: "exec", Label: "🔧 exec"}
}

// codexPatchKey is the completion key of a patch: the file change item does not repeat the
// patch text, so any file change consumes any shown patch.
const codexPatchKey = "patch"

func codexCommandKey(cmd string) string { return "exec\x00" + cmd }

// appendExec shows a wrapper's exactly decoded actions at once. A wrapper that may run tools but
// left an action open, or decoded none, waits: completion items show what ran, each standing for
// one waiting row, and only rows no item stood for show as decoded, or as the wrapper's own row.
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
	if len(acts) == 0 || opaque {
		rest = append(rest, codexOpenRow{tool: wrapper})
		if !strings.Contains(src, "tools.") && !strings.Contains(src, "eval(") {
			shown, rest = []ToolCall{wrapper}, nil
		}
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
		c.expect[key]--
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
// the item may have been theirs; a command with its text in a branch of a running script; a
// contested own row of an ended script; the own row of a wrapper whose script runs; a command in
// a branch that may not have run, with its text first.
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

// codexExecChildTool maps one decoded `tools.<name>(<arg>)` of src to an action, extracting
// only the field each canonical action needs and delegating the labelling to
// codexResponseToolCall. Unresolved/unknown names route through with no args, so they show as a
// visible generic row. loop marks a call in a loop the scan could not expand, cond a call that
// may not run: its command or patch waits for a completion item, and a poll there is no step of
// its own, so ok is false.
func codexExecChildTool(src, name, arg string, env codexEnv, store codexStore, loop, cond bool) (codexAction, bool) {
	a := codexExecChildAction(src, name, arg, env, store, loop)
	if cond && (name == "exec_command" || name == "apply_patch") {
		a.open, a.proc, a.maybe = true, name == "exec_command", true
	}
	return a, !cond || name != "write_stdin" || a.tool.Name != "Wait"
}

func codexExecChildAction(src, name, arg string, env codexEnv, store codexStore, loop bool) codexAction {
	arg = env.source(arg)
	switch name {
	case "exec_command":
		if cmd, ok := jsObjectField(arg, "cmd", "command"); ok {
			if text, exact := codexExprText(cmd, env, store); text != "" {
				a := codexAction{tool: codexResponseToolCall("", "exec_command", jsonObject("cmd", text)), open: !exact, proc: !exact}
				if exact {
					a.key = codexCommandKey(text)
				}
				return a
			}
		}
		return codexAction{tool: codexResponseToolCall("", name, ""), open: true, proc: true}
	case "view_image":
		v, _ := jsObjectField(arg, "path")
		if path, ok, exact := codexExprEval(v, env, store); ok && exact && path != "" {
			return codexAction{tool: codexResponseToolCall("", "view_image", jsonObject("path", path))}
		}
		if loop {
			return codexAction{tool: ToolCall{Name: "ViewImage", Label: "🖼️ Images"}}
		}
		return codexAction{tool: codexResponseToolCall("", "view_image", "")}
	case "image_gen__imagegen":
		refs, ok := jsObjectField(arg, "referenced_image_paths")
		last, lastOK := jsObjectField(arg, "num_last_images_to_include")
		switch refs, last = strings.Join(strings.Fields(refs), ""), strings.TrimSpace(last); {
		case ok && strings.HasPrefix(refs, "[") && refs != "[]" || lastOK && codexNumber(last) && strings.Trim(last, "0.") != "":
			return codexAction{tool: codexImageGenTool(true)}
		case (!ok || refs == "[]" || refs == "null") && (!lastOK || last == "0" || last == "null"):
			return codexAction{tool: codexImageGenTool(false)}
		}
		return codexAction{tool: ToolCall{Name: "ImageGen", Label: "🎨 Image"}}
	case "apply_patch":
		patch, exact := resolveCodexPatch(src, arg, env, store)
		if patch != "" && exact {
			return codexAction{tool: codexResponseToolCall("", "apply_patch", patch), key: codexPatchKey}
		}
		return codexAction{tool: codexResponseToolCall("", name, patch), key: codexPatchKey, open: true}
	case "write_stdin":
		// tools.write_stdin({session_id: …, chars: "…"}) — the session id is an internal handle we
		// don't surface; only `chars` distinguishes a poll-wait (empty) from real stdin input.
		return codexAction{tool: codexWriteStdinTool(jsObjectString(arg, "chars"))}
	}
	return codexAction{tool: codexResponseToolCall("", name, "")}
}

type codexScan struct {
	store         codexStore
	out           []codexAction
	loads, stores bool // the scanned source calls the kernel's load / store
	opaque        bool // it calls evaluated code it could not expand
	loop          int  // depth of loops over arrays the scan could not expand
	cond          int  // depth of `if`, `else` and `while` bodies, which may not run
}

// scan finds `tools.<ident>(...)` calls, skipping string/template literals so an identifier
// inside a command or patch string is never matched. It follows `store(name, "<literal>")`,
// expands `eval(load(name))(args)` of a stored arrow function, and expands `<array>.map(<arrow>)`
// over an array literal, inline, bound by const/let/var or bound to a parameter, once per element.
func (s *codexScan) scan(src string, env codexEnv, depth int) {
	i, n := 0, len(src)
	for i < n && len(s.out) < maxExecCalls {
		if end, ok := skipCodexLiteral(src, i); ok {
			i = end
			continue
		}
		c := src[i]
		switch {
		case c == '[':
			inner, end := balancedParens(src, i)
			if next, ok := s.mapBatch(src, inner, end, env, depth, true); ok {
				i = next
			} else {
				i++
			}
		case isIdentByte(c):
			k := i
			for k < n && isIdentByte(src[k]) {
				k++
			}
			word := src[i:k]
			m := skipSpaceIdx(src, k)
			call := m < n && src[m] == '(' && !codexMember(src, i)
			i = k
			switch {
			case word == "load" && call:
				s.loads = true
			case word == "for" && call:
				if next, ok := s.forOf(src, m, env, depth); ok {
					i = next
				}
			case (word == "if" || word == "while") && call:
				head, end := balancedParens(src, m)
				s.scan(head, env, depth)
				i = s.condBody(src, end, env, depth)
			case word == "else":
				// `else if (…) body`: the head and the body both may not run.
				if w := skipSpaceIdx(src, k); cutCodexWord(src[w:], "if") != src[w:] {
					if h := skipSpaceIdx(src, w+len("if")); h < n && src[h] == '(' {
						head, end := balancedParens(src, h)
						s.cond++
						s.scan(head, env, depth)
						i = s.condBody(src, end, env, depth)
						s.cond--
						break
					}
				}
				i = s.condBody(src, k, env, depth)
			case word == "do" && m < n && src[m] == '{':
				body, end := balancedParens(src, m)
				s.scan(body, env, depth)
				i = end
				// The `while` closing a `do` block has a head and no body.
				if w := skipSpaceIdx(src, end); cutCodexWord(src[w:], "while") != src[w:] {
					if h := skipSpaceIdx(src, w+len("while")); h < n && src[h] == '(' {
						head, end := balancedParens(src, h)
						s.scan(head, env, depth)
						i = end
					}
				}
			case word == "tools" && k < n && src[k] == '.':
				j := k + 1
				k = j
				for k < n && isIdentByte(src[k]) {
					k++
				}
				m := skipSpaceIdx(src, k)
				if k > j && m < n && src[m] == '(' {
					arg, end := balancedParens(src, m)
					if a, ok := codexExecChildTool(src, src[j:k], strings.TrimSpace(arg), env, s.store, s.loop > 0, s.cond > 0); ok {
						s.out = append(s.out, a)
					}
					i = end
				}
			case word == "store" && call:
				s.stores = true
				args, _ := balancedParens(src, m)
				if a := splitCodexTopLevel(args, ','); len(a) == 2 {
					if name, ok := codexLiteral(a[0]); ok {
						// A store in a branch that may not run leaves the value unknown.
						if v, ok, exact, str := codexExprTyped(a[1], env, s.store); ok && exact && str && s.cond == 0 {
							s.store[name] = v
						} else {
							delete(s.store, name)
						}
					}
				}
			case word == "eval" && m < n && src[m] == '(':
				fn, end := balancedParens(src, m)
				name, ok := codexLoadName(fn)
				s.loads = s.loads || ok
				// Evaluated code is opaque unless it is called right here and expanded.
				expanded := false
				if a := skipSpaceIdx(src, end); a < n && src[a] == '(' {
					args, end := balancedParens(src, a)
					if stored, found := s.store[name]; ok && found && s.apply(stored, splitCodexTopLevel(args, ','), env, depth) {
						i, expanded = end, true
					}
				}
				s.opaque = s.opaque || !expanded
			case strings.HasPrefix(src[m:], ".map"):
				if arr, ok := env[word]; ok && strings.HasPrefix(arr, "[") {
					inner, _ := balancedParens(arr, 0)
					if next, ok := s.mapBatch(src, inner, k, env, depth, false); ok {
						i = next
					}
				} else if v := codexDeclArray(src, word); v >= 0 {
					inner, _ := balancedParens(src, v)
					if next, ok := s.mapBatch(src, inner, k, env, depth, false); ok {
						i = next
					}
				}
			}
		case c == '.' && (strings.HasPrefix(src[i:], ".map") || strings.HasPrefix(src[i:], ".forEach")):
			k := i + 1
			for k < n && isIdentByte(src[k]) {
				k++
			}
			m := skipSpaceIdx(src, k)
			if word := src[i+1 : k]; (word == "map" || word == "forEach") && m < n && src[m] == '(' {
				fn, end := balancedParens(src, m)
				s.loop++
				s.scan(fn, env, depth)
				s.loop--
				i = end
			} else {
				i = k
			}
		default:
			i++
		}
	}
}

// condBody scans the statement or block starting after at as a body that may not run and
// returns the index past it.
func (s *codexScan) condBody(src string, at int, env codexEnv, depth int) int {
	body, end := codexBody(src, at)
	s.cond++
	s.scan(body, env, depth)
	s.cond--
	return end
}

// codexBody returns the block or single statement starting after at and the index past it.
func codexBody(src string, at int) (string, int) {
	b := skipSpaceIdx(src, at)
	if b < len(src) && src[b] == '{' {
		return balancedParens(src, b)
	}
	body := codexDeclExpr(src, b)
	return body, b + len(body)
}

// forOf scans `for (const|let|var <name> of <array>) <body>` whose head opens at open: once per
// element of an array literal, inline or bound, and otherwise once as a loop it could not
// expand. It reports false for another `for`.
func (s *codexScan) forOf(src string, open int, env codexEnv, depth int) (int, bool) {
	head, end := balancedParens(src, open)
	decl := strings.TrimSpace(head)
	for _, w := range []string{"const", "let", "var"} {
		decl = cutCodexWord(decl, w)
	}
	k := 0
	for k < len(decl) && isIdentByte(decl[k]) {
		k++
	}
	name, rest := decl[:k], strings.TrimSpace(decl[k:])
	expr := cutCodexWord(rest, "of")
	if !isIdentifier(name) || expr == rest || depth >= maxExecDepth {
		return 0, false
	}
	body, end := codexBody(src, end)
	bound := codexEnv{}
	maps.Copy(bound, env)
	delete(bound, name)
	var inner string
	resolved := false
	switch arr := strings.TrimSpace(env.source(expr)); {
	case strings.HasPrefix(arr, "["):
		var close int
		inner, close = balancedParens(arr, 0)
		resolved = close == len(arr)
	case isIdentifier(arr):
		if v := codexDeclArray(src, arr); v >= 0 {
			inner, _ = balancedParens(src, v)
			resolved = true
		}
	}
	if !isIdentifier(strings.TrimSpace(expr)) {
		s.scan(expr, env, depth)
	}
	if resolved {
		for _, el := range splitCodexTopLevel(inner, ',') {
			if v, ok := env.bind(el, s.store); ok {
				bound[name] = v
			} else {
				delete(bound, name)
			}
			s.scan(body, bound, depth+1)
		}
		return end, true
	}
	s.loop++
	s.scan(body, bound, depth+1)
	s.loop--
	return end, true
}

// apply scans an arrow function's body with its parameters bound to args; a rest parameter
// binds the remaining args as an array literal. It reports whether fn is an arrow function.
func (s *codexScan) apply(fn string, args []string, env codexEnv, depth int) bool {
	params, body, ok := parseCodexArrow(fn)
	if !ok || depth >= maxExecDepth {
		return false
	}
	bound := codexEnv{}
	maps.Copy(bound, env)
	for i, p := range params {
		if rest, ok := strings.CutPrefix(p, "..."); ok {
			var els []string
			for _, a := range args[min(i, len(args)):] {
				if v, ok := env.bind(a, s.store); ok {
					a = v
				}
				els = append(els, a)
			}
			bound[rest] = "[" + strings.Join(els, ",") + "]"
		} else {
			delete(bound, p) // an unbound parameter still shadows the outer name
			if i < len(args) {
				if v, ok := env.bind(args[i], s.store); ok {
					bound[p] = v
				}
			}
		}
	}
	s.scan(body, bound, depth+1)
	return true
}

// mapBatch applies `.map(<arrow>)` right after an array literal whose body is arr and whose end is
// at after to every element. An inline array's elements are scanned first.
func (s *codexScan) mapBatch(src, arr string, after int, env codexEnv, depth int, inline bool) (int, bool) {
	m := skipSpaceIdx(src, after)
	if !strings.HasPrefix(src[m:], ".map") {
		return 0, false
	}
	m = skipSpaceIdx(src, m+len(".map"))
	if m >= len(src) || src[m] != '(' {
		return 0, false
	}
	fn, end := balancedParens(src, m)
	if _, _, ok := parseCodexArrow(fn); !ok || depth >= maxExecDepth {
		return 0, false
	}
	if inline {
		s.scan(arr, env, depth)
	}
	for _, el := range splitCodexTopLevel(arr, ',') {
		s.apply(fn, []string{el}, env, depth)
	}
	return end, true
}

// parseCodexArrow splits `[async] (a, b, ...c) => body` or `[async] a => body`.
func parseCodexArrow(fn string) (params []string, body string, ok bool) {
	s := cutCodexWord(strings.TrimSpace(fn), "async")
	if rest, found := strings.CutPrefix(s, "("); found {
		var list string
		if list, s, found = strings.Cut(rest, ")"); !found {
			return nil, "", false
		}
		for _, p := range splitCodexTopLevel(list, ',') {
			name, _, _ := strings.Cut(p, "=")
			params = append(params, strings.TrimSpace(name))
		}
	} else {
		k := 0
		for k < len(s) && isIdentByte(s[k]) {
			k++
		}
		params, s = []string{s[:k]}, s[k:]
	}
	for i, p := range params {
		if rest, ok := strings.CutPrefix(p, "..."); !isIdentifier(rest) || ok && i < len(params)-1 {
			return nil, "", false
		}
	}
	body, ok = strings.CutPrefix(strings.TrimSpace(s), "=>")
	return params, body, ok
}

// codexLoadName returns name of `load(<string literal>)`.
func codexLoadName(expr string) (string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(expr), "load")
	if rest = strings.TrimSpace(rest); !ok || !strings.HasPrefix(rest, "(") {
		return "", false
	}
	inner, end := balancedParens(rest, 0)
	if end != len(rest) {
		return "", false
	}
	return codexLiteral(inner)
}

// source resolves an argument that is a bound parameter to its source.
func (e codexEnv) source(expr string) string {
	if v, ok := e[strings.TrimSpace(expr)]; ok {
		return v
	}
	return expr
}

// bind returns the source a parameter binds to: an object or array literal or a number as
// written, a string expression as its literal.
func (e codexEnv) bind(expr string, store codexStore) (string, bool) {
	expr = strings.TrimSpace(e.source(expr))
	if strings.HasPrefix(expr, "{") || strings.HasPrefix(expr, "[") || codexNumber(expr) {
		return expr, true
	}
	if v, ok, exact := codexExprEval(expr, e, store); ok && exact {
		return codexQuote(v), true
	} else if ok {
		return expr, true
	}
	return "", false
}

// codexExprText renders a JS string expression as a template would: the `+` terms
// codexExprValue resolves as their text, any other term as `${term}`. exact reports that every
// term resolved.
func codexExprText(expr string, env codexEnv, store codexStore) (text string, exact bool) {
	var b strings.Builder
	exact = true
	str := false
	for i, term := range splitCodexTopLevel(expr, '+') {
		if v, ok, ex, isStr := codexExprTyped(term, env, store); ok && (i == 0 || str || isStr) {
			b.WriteString(v)
			exact = exact && ex
			str = str || isStr
		} else {
			b.WriteString("${" + strings.TrimSpace(term) + "}")
			exact = false
		}
	}
	return b.String(), exact
}

// codexExprValue resolves `+` of string literals, bound parameters and `load(<name>)` of stored
// values. A template literal keeps a `${...}` it cannot resolve as written.
func codexExprValue(expr string, env codexEnv, store codexStore) (string, bool) {
	v, ok, _ := codexExprEval(expr, env, store)
	return v, ok
}

// codexExprEval is codexExprValue that also reports whether no `${...}` was kept as written.
func codexExprEval(expr string, env codexEnv, store codexStore) (value string, ok, exact bool) {
	value, ok, exact, _ = codexExprTyped(expr, env, store)
	return value, ok, exact
}

// codexExprTyped is codexExprEval that also reports whether the value is a string rather than a
// number. A number joins by `+` only after a string; `+` of two leading numbers is arithmetic
// and does not resolve.
func codexExprTyped(expr string, env codexEnv, store codexStore) (value string, ok, exact, str bool) {
	terms := splitCodexTopLevel(expr, '+')
	if len(terms) == 0 {
		return "", false, false, false
	}
	var b strings.Builder
	exact = true
	for i, term := range terms {
		term = strings.TrimSpace(term)
		if i > 0 && !str && !codexStringTerm(term, env) {
			return "", false, false, false
		}
		switch {
		case term == "":
			return "", false, false, false
		case codexNumber(term):
			b.WriteString(term)
			continue
		case term[0] == '`':
			if skipCodexString(term, 0) != len(term) || len(term) < 2 {
				return "", false, false, false
			}
			t, ex := codexTemplate(term[1:len(term)-1], env, store)
			b.WriteString(t)
			exact = exact && ex
		case term[0] == '"' || term[0] == '\'':
			s, end, ex := readCodexString(term, 0)
			if end != len(term) {
				return "", false, false, false
			}
			b.WriteString(s)
			exact = exact && ex
		case isIdentifier(term):
			v, ok := env[term]
			if !ok {
				return "", false, false, false
			}
			s, ok, ex, isStr := codexExprTyped(v, nil, store)
			if !ok {
				return "", false, false, false
			}
			b.WriteString(s)
			exact = exact && ex
			str = str || isStr
			continue
		default:
			name, ok := codexLoadName(term)
			v, stored := store[name]
			if !ok || !stored {
				return "", false, false, false
			}
			b.WriteString(v)
		}
		str = true
	}
	return b.String(), true, exact, str
}

// codexStringTerm reports whether a `+` term is a string, not a number: a number literal or a
// parameter bound to one is not.
func codexStringTerm(term string, env codexEnv) bool {
	if v, ok := env[term]; ok {
		term = strings.TrimSpace(v)
	}
	return !codexNumber(term)
}

// codexNumber reports a decimal number literal JavaScript prints as written: no leading zero of
// the integer part, no trailing zero of the fraction, at most 15 digits, not below 1e-6.
func codexNumber(s string) bool {
	whole, frac, dot := strings.Cut(s, ".")
	digits := func(d string) bool {
		return d != "" && strings.Trim(d, "0123456789") == ""
	}
	return digits(whole) && (whole == "0" || whole[0] != '0') && len(whole)+len(frac) <= 15 &&
		(!dot || digits(frac) && frac[len(frac)-1] != '0' && (whole != "0" || !strings.HasPrefix(frac, "000000")))
}

// codexTemplate renders the source between a template's backticks: escapes as written, each
// `${...}` it resolves as its value, any other kept as written.
func codexTemplate(src string, env codexEnv, store codexStore) (string, bool) {
	var b strings.Builder
	exact := true
	for i := 0; i < len(src); i++ {
		switch {
		case src[i] == '\\' && i+1 < len(src):
			i++
			u, ex := unescapeCodexByte(src[i])
			b.WriteString(u)
			exact = exact && ex
		case strings.HasPrefix(src[i:], "${"):
			j := strings.IndexByte(src[i:], '}')
			if j < 0 {
				b.WriteString(src[i:])
				return b.String(), false
			}
			if v, ok, ex := codexExprEval(src[i+2:i+j], env, store); ok {
				b.WriteString(v)
				exact = exact && ex
			} else {
				b.WriteString(src[i : i+j+1])
				exact = false
			}
			i += j
		default:
			b.WriteByte(src[i])
		}
	}
	return b.String(), exact
}

// codexLiteral returns the value of an expression that is exactly one '…' or "…" literal.
func codexLiteral(expr string) (string, bool) {
	expr = strings.TrimSpace(expr)
	if expr == "" || expr[0] != '"' && expr[0] != '\'' {
		return "", false
	}
	s, end, _ := readCodexString(expr, 0)
	return s, end == len(expr)
}

// codexQuote writes s as a literal readCodexString reads back.
func codexQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`, "\r", `\r`)
	return `"` + r.Replace(s) + `"`
}

// splitCodexTopLevel splits s at sep outside literals and brackets; it drops a trailing empty
// part.
func splitCodexTopLevel(s string, sep byte) []string {
	var out []string
	depth, start, i := 0, 0, 0
	for i < len(s) {
		if end, ok := skipCodexLiteral(s, i); ok {
			i = end
			continue
		}
		switch c := s[i]; {
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			depth--
		case c == sep && depth == 0:
			out = append(out, s[start:i])
			start = i + 1
		}
		i++
	}
	if strings.TrimSpace(s[start:]) != "" || len(out) > 0 && sep == '+' {
		out = append(out, s[start:])
	}
	return out
}

// codexArrayEndsDecl reports whether the array literal at v is the whole initializer: what
// follows its close is `;`, `}`, a statement's first word or the end of src.
func codexArrayEndsDecl(src string, v int) bool {
	_, end := balancedParens(src, v)
	end = skipSpaceIdx(src, end)
	return end == len(src) || src[end] == ';' || src[end] == '}' || isIdentByte(src[end])
}

// codexMember reports whether the identifier at i is a property, as in `obj.load`, not spread.
func codexMember(src string, i int) bool {
	k := i - 1
	for k >= 0 && isSpaceByte(src[k]) {
		k--
	}
	return k >= 0 && src[k] == '.' && (k == 0 || src[k-1] != '.')
}

// codexDeclArray returns the index of the array literal name is declared with when that literal
// is the whole initializer and src never changes the array, or -1.
func codexDeclArray(src, name string) int {
	v := codexDeclValue(src, name)
	if v < 0 || src[v] != '[' || !codexArrayEndsDecl(src, v) {
		return -1
	}
	decls := 0
	for i := 0; i < len(src); {
		if end, ok := skipCodexLiteral(src, i); ok {
			i = end
			continue
		}
		if !isIdentByte(src[i]) {
			i++
			continue
		}
		k := i
		for k < len(src) && isIdentByte(src[k]) {
			k++
		}
		if src[i:k] == name && !codexMember(src, i) {
			rest := src[skipSpaceIdx(src, k):]
			before := strings.TrimRight(src[:i], " \t\r\n")
			switch {
			case strings.HasSuffix(before, "++") || strings.HasSuffix(before, "--"):
				return -1
			case strings.HasPrefix(rest, "=") && !strings.HasPrefix(rest, "==") && !strings.HasPrefix(rest, "=>"):
				if decls++; decls > 1 {
					return -1
				}
			case strings.HasPrefix(rest, "["):
				if _, end := balancedParens(rest, 0); codexAssigns(rest[end:]) {
					return -1
				}
			case strings.HasPrefix(rest, "."):
				m := strings.TrimSpace(rest[1:])
				if w := cutCodexWord(m, "length"); w != m && codexAssigns(w) {
					return -1
				}
				for _, w := range []string{"push", "pop", "shift", "unshift", "splice", "sort", "reverse", "fill", "copyWithin"} {
					if cutCodexWord(m, w) != m {
						return -1
					}
				}
			}
		}
		i = k
	}
	return v
}

// cutCodexWord removes a leading keyword followed by a non-identifier byte.
func cutCodexWord(s, word string) string {
	if rest, ok := strings.CutPrefix(s, word); ok && rest != "" && !isIdentByte(rest[0]) {
		return strings.TrimSpace(rest)
	}
	return s
}

// jsObjectString extracts a string-literal field at the TOP level of a JS object literal,
// accepting quoted or bare keys (`{"cmd":"x"}` and `{cmd:"x"}`). Other values yield "".
func jsObjectString(obj string, keys ...string) string {
	v, _ := jsObjectField(obj, keys...)
	s, _ := codexExprValue(v, nil, nil)
	return s
}

// jsObjectField returns the source of a field's value at the TOP level of a JS object literal;
// a shorthand field `{cmd}` yields its name.
func jsObjectField(obj string, keys ...string) (string, bool) {
	obj = strings.TrimSpace(obj)
	if !strings.HasPrefix(obj, "{") {
		return "", false
	}
	inner, _ := balancedParens(obj, 0)
	for _, field := range splitCodexTopLevel(inner, ',') {
		field = strings.TrimSpace(field)
		key, value := field, field
		if field != "" && (field[0] == '"' || field[0] == '\'') {
			s, end, _ := readCodexString(field, 0)
			key, value = s, field[end:]
		} else {
			k := 0
			for k < len(field) && isIdentByte(field[k]) {
				k++
			}
			key, value = field[:k], field[k:]
		}
		value = strings.TrimSpace(value)
		if !matchKey(key, keys) {
			continue
		}
		if v, found := strings.CutPrefix(value, ":"); found {
			return strings.TrimSpace(v), true
		}
		if value == "" && isIdentifier(key) {
			return key, true
		}
	}
	return "", false
}

// balancedParens returns the text inside the parenthesis group opened at `open` and the index
// just past its close, balancing nested (){}[] and skipping string literals.
func balancedParens(src string, open int) (string, int) {
	depth, i, n := 0, open, len(src)
	start := open + 1
	for i < n {
		if end, ok := skipCodexLiteral(src, i); ok {
			i = end
			continue
		}
		switch c := src[i]; {
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			depth--
			if depth == 0 {
				return src[start:i], i + 1
			}
		}
		i++
	}
	return src[start:], n
}

// resolveCodexPatch recovers apply_patch's patch text from its argument: a string expression,
// an object `{input|patch: …}`, or a bare identifier bound as a parameter or assigned earlier
// via `const/let/var name = …` (the observed form: `const patch = "*** Begin Patch..."`). exact
// reports that the whole expression resolved.
func resolveCodexPatch(src, arg string, env codexEnv, store codexStore) (string, bool) {
	arg = strings.TrimSpace(arg)
	if strings.HasPrefix(arg, "{") {
		arg, _ = jsObjectField(arg, "input", "patch")
	} else if _, bound := env[arg]; !bound && isIdentifier(arg) {
		if v := codexDeclValue(src, arg); v >= 0 {
			arg = codexDeclExpr(src, v)
		}
	}
	v, ok, exact := codexExprEval(arg, env, store)
	return v, ok && exact
}

// codexDeclExpr returns the initializer starting at v: up to the first `;`, unmatched close or
// line end not followed by a `+` or `.` continuation, outside literals and brackets.
func codexDeclExpr(src string, v int) string {
	depth := 0
	for i := v; i < len(src); {
		if end, ok := skipCodexLiteral(src, i); ok {
			i = end
			continue
		}
		switch c := src[i]; {
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			if depth--; depth < 0 {
				return src[v:i]
			}
		case c == ';' && depth == 0:
			return src[v:i]
		case c == '\n' && depth == 0:
			if j := skipSpaceIdx(src, i); (j == len(src) || src[j] != '+' && src[j] != '.') && !codexContinues(src[v:i]) {
				return src[v:i]
			}
		}
		i++
	}
	return src[v:]
}

// codexAssigns reports whether rest starts with an assignment or an increment.
func codexAssigns(rest string) bool {
	rest = strings.TrimSpace(rest)
	for _, op := range []string{"++", "--", "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "**=", "<<=", ">>=", "&&=", "||=", "??="} {
		if strings.HasPrefix(rest, op) {
			return true
		}
	}
	return strings.HasPrefix(rest, "=") && !strings.HasPrefix(rest, "==") && !strings.HasPrefix(rest, "=>")
}

// codexContinues reports a line that cannot end a statement: it ends in a binary operator,
// a comma or `await`.
func codexContinues(line string) bool {
	line = strings.TrimRight(line, " \t\r")
	if line == "" || strings.HasSuffix(line, "++") || strings.HasSuffix(line, "--") {
		return false
	}
	if strings.ContainsRune("=+-*/%&|^?:,(", rune(line[len(line)-1])) {
		return true
	}
	k := len(line)
	for k > 0 && isIdentByte(line[k-1]) {
		k--
	}
	return line[k:] == "await"
}

// codexDeclValue returns the index of the value in the first `const|let|var <name> = <value>`
// of src, or -1.
func codexDeclValue(src, name string) int {
	i, n := 0, len(src)
	for i < n {
		if end, ok := skipCodexLiteral(src, i); ok {
			i = end
			continue
		}
		c := src[i]
		if isIdentByte(c) {
			k := i
			for k < n && isIdentByte(src[k]) {
				k++
			}
			if w := src[i:k]; w == "const" || w == "let" || w == "var" {
				m := skipSpaceIdx(src, k)
				ns := m
				for m < n && isIdentByte(src[m]) {
					m++
				}
				decl := src[ns:m]
				if m2 := skipSpaceIdx(src, m); decl == name && m2 < n && src[m2] == '=' {
					if v := skipSpaceIdx(src, m2+1); v < n {
						return v
					}
					return -1
				}
			}
			i = k
			continue
		}
		i++
	}
	return -1
}

// readCodexString reads the string literal opened at i (src[i] is the quote) and returns its
// unescaped content, the index just past the close and whether every escape was decoded.
func readCodexString(src string, i int) (string, int, bool) {
	q := src[i]
	i++
	var b strings.Builder
	exact := true
	for i < len(src) {
		c := src[i]
		if c == '\\' && i+1 < len(src) {
			u, ex := unescapeCodexByte(src[i+1])
			b.WriteString(u)
			exact = exact && ex
			i += 2
			continue
		}
		if c == q {
			return b.String(), i + 1, exact
		}
		b.WriteByte(c)
		i++
	}
	return b.String(), len(src), exact
}

// unescapeCodexByte decodes the escape `\c`. A line continuation is empty; an escape with
// digits (\u, \x, \0…) or a control letter (\b, \f, \v) is kept as its letter and reported
// as not decoded.
func unescapeCodexByte(c byte) (string, bool) {
	switch c {
	case 'n':
		return "\n", true
	case 't':
		return "\t", true
	case 'r':
		return "\r", true
	case '\n':
		return "", true
	case 'u', 'x', 'b', 'f', 'v':
		return string(c), false
	}
	if c >= '0' && c <= '9' {
		return string(c), false
	}
	return string(c), true // \" \' \` \\ \/ \$ and other identity escapes
}

// skipCodexLiteral returns the index just past a string or regular expression literal opened at
// i. A `/` opens a regular expression where an operand is expected: at the start or after one of
// `(,=:[!&|?{};`.
func skipCodexLiteral(src string, i int) (int, bool) {
	switch src[i] {
	case '"', '\'', '`':
		return skipCodexString(src, i), true
	case '/':
		k := i - 1
		for k >= 0 && isSpaceByte(src[k]) {
			k--
		}
		if k >= 0 && !strings.ContainsRune("(,=:[!&|?{};", rune(src[k])) {
			return 0, false
		}
		class := false
		for j := i + 1; j < len(src) && src[j] != '\n'; j++ {
			switch c := src[j]; {
			case c == '\\':
				j++
			case c == '[':
				class = true
			case c == ']':
				class = false
			case c == '/' && !class:
				for j++; j < len(src) && isIdentByte(src[j]); j++ {
				}
				return j, true
			}
		}
	}
	return 0, false
}

// skipCodexString returns the index just past the string literal opened at i.
func skipCodexString(src string, i int) int {
	q := src[i]
	i++
	for i < len(src) {
		if src[i] == '\\' {
			i += 2
			continue
		}
		if src[i] == q {
			return i + 1
		}
		i++
	}
	return len(src)
}

func skipSpaceIdx(src string, i int) int {
	for i < len(src) && isSpaceByte(src[i]) {
		i++
	}
	return i
}

func isSpaceByte(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

func isIdentByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '$'
}

func isIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isIdentByte(s[i]) {
			return false
		}
	}
	return true
}

func matchKey(k string, keys []string) bool {
	for _, want := range keys {
		if k == want {
			return true
		}
	}
	return false
}
