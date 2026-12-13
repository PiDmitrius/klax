package history

import "strings"

// Codex's `custom_tool_call(name="exec")` wrapper carries a small JavaScript snippet in its
// `input` that orchestrates one or more `tools.<name>(...)` actions, e.g.
//
//	const r = await tools.exec_command({cmd:"..."}); text(r.output);
//
// klax NEVER executes that source. This is a deliberately small, best-effort decoder for the
// finite shapes Codex actually emits — NOT a general JavaScript parser. It does a
// string-literal-aware scan for `tools.<name>(...)` calls (a shell command or patch routinely
// contains text like "tools.exec_command", so string skipping is required to not match it) and
// maps each through the SAME codexResponseToolCall used for structured function calls. A wrapper
// row is final once decoded: a command whose text is not a literal shows its expression as
// written. Anything it cannot decode falls back to a visible `🔧 exec` / `🔧 <name>` row —
// never an executed action, never a silent drop. We do not pre-harden against JavaScript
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

// decodeCodexExecTools decodes an exec wrapper's JS `input` into tool rows, updating store. It
// returns nil when no `tools.*` call is found, so the caller keeps the visible `🔧 exec`
// fallback rather than dropping the action. Unknown nested tools stay visible as `🔧 <name>`.
func decodeCodexExecTools(src string, store codexStore) []ToolCall {
	if len(src) > maxExecInput {
		src = src[:maxExecInput]
	}
	s := codexScan{store: store}
	s.scan(src, nil, 0)
	return s.out
}

// appendExec adds a wrapper as one item whose tools are its decoded actions.
func (c *codexParser) appendExec(src, ts string) {
	if c.store == nil {
		c.store = codexStore{}
	}
	tools := decodeCodexExecTools(src, c.store)
	if len(tools) == 0 {
		tools = []ToolCall{{Name: "exec", Label: "🔧 exec"}}
	}
	c.appendAssistant(Item{Role: "assistant", Tools: tools, Time: ts})
}

// codexExecChildTool maps one decoded `tools.<name>(<arg>)` of src to a ToolCall, extracting
// only the field each canonical action needs and delegating the labelling to
// codexResponseToolCall. Unresolved/unknown names route through with no args, so they show as a
// visible generic row.
func codexExecChildTool(src, name, arg string, env codexEnv, store codexStore) ToolCall {
	arg = env.source(arg)
	switch name {
	case "exec_command":
		if cmd, ok := jsObjectField(arg, "cmd", "command"); ok {
			if text := codexExprText(cmd, env, store); text != "" {
				return codexResponseToolCall("", "exec_command", jsonObject("cmd", text))
			}
		}
	case "view_image":
		if path := jsObjectString(arg, "path"); path != "" {
			return codexResponseToolCall("", "view_image", jsonObject("path", path))
		}
	case "apply_patch":
		if patch := resolveCodexPatch(src, arg); patch != "" {
			return codexResponseToolCall("", "apply_patch", patch)
		}
	case "write_stdin":
		// tools.write_stdin({session_id: …, chars: "…"}) — the session id is an internal handle we
		// don't surface; only `chars` distinguishes a poll-wait (empty) from real stdin input.
		return codexWriteStdinTool(jsObjectString(arg, "chars"))
	}
	return codexResponseToolCall("", name, "")
}

type codexScan struct {
	store codexStore
	out   []ToolCall
}

// scan finds `tools.<ident>(...)` calls, skipping string/template literals so an identifier
// inside a command or patch string is never matched. It follows `store(name, "<literal>")`,
// expands `eval(load(name))(args)` of a stored arrow function, and expands `<array>.map(<arrow>)`
// over an array literal, inline or bound by const/let/var, once per element.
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
			i = k
			m := skipSpaceIdx(src, k)
			switch {
			case word == "tools" && k < n && src[k] == '.':
				j := k + 1
				k = j
				for k < n && isIdentByte(src[k]) {
					k++
				}
				m := skipSpaceIdx(src, k)
				if k > j && m < n && src[m] == '(' {
					arg, end := balancedParens(src, m)
					s.out = append(s.out, codexExecChildTool(src, src[j:k], strings.TrimSpace(arg), env, s.store))
					i = end
				}
			case word == "store" && m < n && src[m] == '(':
				args, _ := balancedParens(src, m)
				if a := splitCodexTopLevel(args, ','); len(a) == 2 {
					if name, ok := codexLiteral(a[0]); ok {
						if v, ok := codexExprValue(a[1], env, s.store); ok {
							s.store[name] = v
						} else {
							delete(s.store, name)
						}
					}
				}
			case word == "eval" && m < n && src[m] == '(':
				fn, end := balancedParens(src, m)
				name, ok := codexLoadName(fn)
				if a := skipSpaceIdx(src, end); ok && a < n && src[a] == '(' {
					args, end := balancedParens(src, a)
					if stored, ok := s.store[name]; ok && s.apply(stored, splitCodexTopLevel(args, ','), env, depth) {
						i = end
					}
				}
			case strings.HasPrefix(src[m:], ".map"):
				if v := codexDeclValue(src, word); v >= 0 && src[v] == '[' && codexArrayEndsDecl(src, v) {
					inner, _ := balancedParens(src, v)
					if next, ok := s.mapBatch(src, inner, k, env, depth, false); ok {
						i = next
					}
				}
			}
		default:
			i++
		}
	}
}

// apply scans an arrow function's body with its parameters bound to args. It reports whether fn
// is an arrow function.
func (s *codexScan) apply(fn string, args []string, env codexEnv, depth int) bool {
	params, body, ok := parseCodexArrow(fn)
	if !ok || depth >= maxExecDepth {
		return false
	}
	bound := codexEnv{}
	for i, p := range params {
		if i < len(args) {
			if v, ok := env.bind(args[i], s.store); ok {
				bound[p] = v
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

// parseCodexArrow splits `[async] (a, b) => body` or `[async] a => body`.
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
	for _, p := range params {
		if !isIdentifier(p) {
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

// bind returns the source a parameter binds to: an object literal as written, a string
// expression as its literal.
func (e codexEnv) bind(expr string, store codexStore) (string, bool) {
	expr = strings.TrimSpace(e.source(expr))
	if strings.HasPrefix(expr, "{") {
		return expr, true
	}
	if v, ok := codexExprValue(expr, e, store); ok {
		return codexQuote(v), true
	}
	return "", false
}

// codexExprText renders a JS string expression as a template would: the `+` terms
// codexExprValue resolves as their text, any other term as `${term}`.
func codexExprText(expr string, env codexEnv, store codexStore) string {
	var b strings.Builder
	for _, term := range splitCodexTopLevel(expr, '+') {
		if v, ok := codexExprValue(term, env, store); ok {
			b.WriteString(v)
		} else {
			b.WriteString("${" + strings.TrimSpace(term) + "}")
		}
	}
	return b.String()
}

// codexExprValue resolves `+` of string literals, bound parameters and `load(<name>)` of stored
// values. A template literal keeps a `${...}` it cannot resolve as written.
func codexExprValue(expr string, env codexEnv, store codexStore) (string, bool) {
	terms := splitCodexTopLevel(expr, '+')
	if len(terms) == 0 {
		return "", false
	}
	var b strings.Builder
	for _, term := range terms {
		term = strings.TrimSpace(term)
		switch {
		case term == "":
			return "", false
		case term[0] == '`':
			s, end := readCodexString(term, 0)
			if end != len(term) {
				return "", false
			}
			b.WriteString(codexTemplate(s, env, store))
		case term[0] == '"' || term[0] == '\'':
			s, ok := codexLiteral(term)
			if !ok {
				return "", false
			}
			b.WriteString(s)
		case isIdentifier(term):
			v, ok := env[term]
			if !ok {
				return "", false
			}
			s, ok := codexLiteral(v)
			if !ok {
				return "", false
			}
			b.WriteString(s)
		default:
			name, ok := codexLoadName(term)
			v, stored := store[name]
			if !ok || !stored {
				return "", false
			}
			b.WriteString(v)
		}
	}
	return b.String(), true
}

func codexTemplate(s string, env codexEnv, store codexStore) string {
	var b strings.Builder
	for {
		i := strings.Index(s, "${")
		j := strings.IndexByte(s[max(i, 0):], '}')
		if i < 0 || j < 0 {
			b.WriteString(s)
			return b.String()
		}
		j += i
		b.WriteString(s[:i])
		if v, ok := codexExprValue(s[i+2:j], env, store); ok {
			b.WriteString(v)
		} else {
			b.WriteString(s[i : j+1])
		}
		s = s[j+1:]
	}
}

// codexLiteral returns the value of an expression that is exactly one '…' or "…" literal.
func codexLiteral(expr string) (string, bool) {
	expr = strings.TrimSpace(expr)
	if expr == "" || expr[0] != '"' && expr[0] != '\'' {
		return "", false
	}
	s, end := readCodexString(expr, 0)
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
			s, end := readCodexString(field, 0)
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

// readStringValue skips whitespace then reads a following string literal (unescaped); "" if the
// value is not a string.
func readStringValue(src string, i int) string {
	i = skipSpaceIdx(src, i)
	if i >= len(src) || src[i] != '"' && src[i] != '\'' && src[i] != '`' {
		return ""
	}
	s, _ := readCodexString(src, i)
	return s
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

// resolveCodexPatch recovers apply_patch's patch text from its argument: an inline string, an
// object `{input|patch: "..."}`, or a bare identifier assigned earlier via `const/let/var name
// = "..."` (the observed form: `const patch = "*** Begin Patch..."`).
func resolveCodexPatch(src, arg string) string {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return ""
	}
	switch arg[0] {
	case '"', '\'', '`':
		s, _ := readCodexString(arg, 0)
		return s
	case '{':
		return jsObjectString(arg, "input", "patch")
	}
	if isIdentifier(arg) {
		return resolveCodexConst(src, arg)
	}
	return ""
}

// resolveCodexConst finds `const|let|var <name> = "<string>"` in src and returns the string.
func resolveCodexConst(src, name string) string {
	if v := codexDeclValue(src, name); v >= 0 {
		return readStringValue(src, v)
	}
	return ""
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
// unescaped content plus the index just past the close.
func readCodexString(src string, i int) (string, int) {
	q := src[i]
	i++
	var b strings.Builder
	for i < len(src) {
		c := src[i]
		if c == '\\' && i+1 < len(src) {
			b.WriteByte(unescapeCodexByte(src[i+1]))
			i += 2
			continue
		}
		if c == q {
			return b.String(), i + 1
		}
		b.WriteByte(c)
		i++
	}
	return b.String(), len(src)
}

func unescapeCodexByte(c byte) byte {
	switch c {
	case 'n':
		return '\n'
	case 't':
		return '\t'
	case 'r':
		return '\r'
	}
	return c // \" \' \` \\ \/ and anything else → the literal char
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
