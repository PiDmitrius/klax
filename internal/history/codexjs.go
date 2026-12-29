package history

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The syntax of Codex's exec wrappers. parseJS builds a tree of the JavaScript they are written in, for
// codexrun.go to follow. It knows what real wrappers contain and fails on anything else. It does not
// report all errors: a wrapper that ran has none.

const (
	maxJSNesting = 200  // brackets, statements and operators inside one another
	maxJSDepth   = 1000 // of the tree, where a chain of calls or members nests too
)

// jsNode is a statement, an expression or a part of one. text is its name, operator or value.
type jsNode struct {
	op       string
	text     string
	kids     []*jsNode
	optional bool // it follows `?.`
	at       int
	src      string // it is written as, from at on
	depth    int
}

type jsToken struct {
	kind byte // 'a' a name or a keyword, '0' a number, '"' a string, '`' a template, '.' punctuation, 0 the end
	text string
	at   int
	nl   bool // it starts a line
}

type jsParser struct {
	src     string
	tok     jsToken
	end     int // of tok
	last    int // the end of the token before it
	nesting int
}

type jsSyntax struct{} // the panic of a parser that gives up

func parseJS(src string) (body []*jsNode, ok bool) {
	defer func() {
		if e := recover(); e != nil {
			if _, syntax := e.(jsSyntax); !syntax {
				panic(e)
			}
			body, ok = nil, false
		}
	}()
	p := jsParser{src: src}
	for p.next(); p.tok.kind != 0; {
		body = append(body, p.statement())
	}
	return body, true
}

func (p *jsParser) fail() { panic(jsSyntax{}) }

func (p *jsParser) enter() {
	if p.nesting++; p.nesting > maxJSNesting {
		p.fail()
	}
}

func (p *jsParser) leave() { p.nesting-- }

func (p *jsParser) node(op, text string, at int, kids ...*jsNode) *jsNode {
	n := &jsNode{op: op, text: text, kids: kids, at: at, src: p.src[at:max(at, p.last)]}
	for _, k := range kids {
		n.depth = max(n.depth, k.depth+1)
	}
	if n.depth > maxJSDepth {
		p.fail()
	}
	return n
}

// ---- Tokens ----

const jsLineEnds = "\r\n\u2028\u2029"

var jsPunctuation = strings.Fields(`>>> ... === !== **= => == != <= >= && || ?? ?. ++ -- += -= *= /= << >> ** ` +
	`{ } ( ) [ ] ; , < > + - * / % & | ^ ! ~ ? : = .`)

func (p *jsParser) next() {
	src := p.src
	p.last, p.tok = p.end, jsToken{at: p.end}
	for i := &p.tok.at; *i < len(src); {
		switch rest := src[*i:]; {
		case strings.HasPrefix(rest, "//"):
			if k := strings.IndexAny(rest, jsLineEnds); k >= 0 {
				*i += k
				continue
			}
			*i = len(src)
		case strings.HasPrefix(rest, "/*"):
			k := strings.Index(rest[2:], "*/")
			if k < 0 {
				p.fail()
			}
			p.tok.nl = p.tok.nl || strings.ContainsAny(rest[:k+2], jsLineEnds)
			*i += k + 4
			continue
		case strings.IndexByte(" \t\r\n", rest[0]) >= 0:
			p.tok.nl = p.tok.nl || rest[0] == '\n' || rest[0] == '\r'
			*i++
			continue
		}
		break
	}
	i := p.tok.at
	if p.end = i; i == len(src) {
		return
	}
	k, c := i, src[i]
	digit := func(k int) bool { return k < len(src) && src[k] >= '0' && src[k] <= '9' }
	switch {
	case digit(i) || c == '.' && digit(i+1):
		for p.tok.kind = '0'; k < len(src) && (isIdentByte(src[k]) || src[k] == '.'); k++ {
		}
	case isIdentByte(c):
		for p.tok.kind = 'a'; k < len(src) && isIdentByte(src[k]); k++ {
		}
	case c == '`':
		p.tok.kind, k = '`', i+1
	case c == '"' || c == '\'':
		p.tok.kind = '"'
		for k++; k < len(src) && src[k] != c; k++ {
			if src[k] == '\\' {
				k++
			} else if src[k] == '\n' || src[k] == '\r' {
				p.fail()
			}
		}
		if k++; k > len(src) {
			p.fail()
		}
	default:
		p.tok.kind = '.'
		j := slices.IndexFunc(jsPunctuation, func(s string) bool {
			return strings.HasPrefix(src[i:], s) && !(s == "?." && digit(i+2))
		})
		if j < 0 {
			p.fail()
		}
		k += len(jsPunctuation[j])
	}
	p.tok.text, p.end = src[i:k], k
}

func (p *jsParser) is(s string) bool {
	return p.tok.text == s && (p.tok.kind == '.' || p.tok.kind == 'a')
}

func (p *jsParser) eat(s string) bool {
	if !p.is(s) {
		return false
	}
	p.next()
	return true
}

func (p *jsParser) expect(s string) {
	if !p.eat(s) {
		p.fail()
	}
}

// follows reports whether s comes right after the current token, on its line.
func (p *jsParser) follows(s string) bool {
	ahead := *p
	ahead.next()
	return ahead.is(s) && !ahead.tok.nl
}

func (p *jsParser) name() string {
	if p.tok.kind != 'a' {
		p.fail()
	}
	name := p.tok.text
	p.next()
	return name
}

// ---- Statements ----

func (p *jsParser) semicolon() {
	if !p.eat(";") && !p.is("}") && p.tok.kind != 0 && !p.tok.nl {
		p.fail()
	}
}

func (p *jsParser) block() *jsNode {
	at := p.tok.at
	p.expect("{")
	var body []*jsNode
	for !p.eat("}") {
		if p.tok.kind == 0 {
			p.fail()
		}
		body = append(body, p.statement())
	}
	return p.node("block", "", at, body...)
}

func (p *jsParser) condition() *jsNode {
	p.expect("(")
	x := p.expression()
	p.expect(")")
	return x
}

func (p *jsParser) statement() *jsNode {
	p.enter()
	defer p.leave()
	at, word := p.tok.at, ""
	if p.tok.kind == 'a' {
		word = p.tok.text
	}
	none := func() *jsNode { return p.node("none", "", at) }
	switch word {
	case "const", "let", "var":
		p.next()
		n := p.declaration(at, word, p.target())
		p.semicolon()
		return n
	case "if":
		p.next()
		kids := []*jsNode{p.condition(), p.statement(), none()}
		if p.eat("else") {
			kids[2] = p.statement()
		}
		return p.node("if", "", at, kids...)
	case "for":
		return p.loop(at)
	case "while":
		p.next()
		return p.node("while", "", at, p.condition(), p.statement())
	case "do":
		p.next()
		body := p.statement()
		p.expect("while")
		x := p.condition()
		p.eat(";")
		return p.node("do", "", at, x, body)
	case "return", "throw":
		p.next()
		x := none()
		if !p.is(";") && !p.is("}") && p.tok.kind != 0 && !p.tok.nl {
			x = p.expression()
		}
		p.semicolon()
		return p.node(word, "", at, x)
	case "break", "continue":
		p.next()
		p.semicolon()
		return p.node(word, "", at)
	case "try":
		p.next()
		kids := []*jsNode{p.block(), none(), none(), none()}
		if p.eat("catch") {
			if p.eat("(") {
				kids[1] = p.target()
				p.expect(")")
			}
			kids[2] = p.block()
		}
		if p.eat("finally") {
			kids[3] = p.block()
		}
		return p.node("try", "", at, kids...)
	case "function", "async":
		if word == "function" || p.follows("function") {
			async := p.eat("async")
			p.next()
			name := p.name()
			return p.node("define", name, at, p.function(at, async, p.list("(", ")")))
		}
	}
	if p.is("{") {
		return p.block()
	} else if p.eat(";") {
		return none()
	}
	x := p.expression()
	p.semicolon()
	return p.node("expression", "", at, x)
}

// target parses what a declaration gives a value.
func (p *jsParser) target() *jsNode { return p.pattern(p.primary()) }

// pattern checks that an expression can stand on the left of `=`.
func (p *jsParser) pattern(x *jsNode) *jsNode {
	switch x.op {
	case "name", ".", "index", "none":
	case "array", "object":
		for _, k := range x.kids {
			p.pattern(k)
		}
	case "spread", "property":
		p.pattern(x.kids[0])
	case "assign":
		if x.text != "=" {
			p.fail()
		}
	default:
		p.fail()
	}
	return x
}

func (p *jsParser) declaration(at int, word string, target *jsNode) *jsNode {
	var kids []*jsNode
	for {
		if p.eat("=") {
			target = p.node("value", "", target.at, target, p.expression())
		}
		kids = append(kids, target)
		if !p.eat(",") {
			return p.node("declare", word, at, kids...)
		}
		target = p.target()
	}
}

// loop parses a `for`. One over a list is `each`.
func (p *jsParser) loop(at int) *jsNode {
	p.next()
	p.expect("(")
	from, word := p.tok.at, p.tok.text
	none := func() *jsNode { return p.node("none", "", from) }
	kids := []*jsNode{none(), none(), none(), nil}
	if p.is("const") || p.is("let") || p.is("var") {
		p.next()
		target := p.target()
		if kind := p.tok.text; p.is("of") || p.is("in") {
			p.next()
			target = p.node("declare", word, from, target)
			list := p.expression()
			p.expect(")")
			return p.node("each", kind, at, target, list, p.statement())
		}
		kids[0] = p.declaration(from, word, target)
	} else if !p.is(";") {
		kids[0] = p.node("expression", "", from, p.expression())
	}
	p.expect(";")
	if !p.is(";") {
		kids[1] = p.expression()
	}
	p.expect(";")
	if !p.is(")") {
		kids[2] = p.expression()
	}
	p.expect(")")
	kids[3] = p.statement()
	return p.node("for", "", at, kids...)
}

// ---- Expressions ----

func (p *jsParser) expression() *jsNode {
	p.enter()
	defer p.leave()
	at := p.tok.at
	x := p.binary(1)
	switch {
	case p.is("=>") && !p.tok.nl && (x.op == "name" || x.op == "parameters"):
		p.next()
		if x.op == "name" {
			return p.function(at, false, []*jsNode{x})
		}
		return p.function(at, x.text == "async", x.kids)
	case x.op == "parameters":
		p.fail()
	case p.eat("?"):
		a := p.expression()
		p.expect(":")
		return p.node("?:", "", at, x, a, p.expression())
	case p.tok.kind == '.' && strings.HasSuffix(p.tok.text, "=") && jsPrecedence[p.tok.text] == 0:
		op := p.tok.text
		p.next()
		return p.node("assign", op, at, p.pattern(x), p.expression())
	}
	return x
}

// function parses a function from its body on. That of `x => value` returns the value.
func (p *jsParser) function(at int, async bool, params []*jsNode) *jsNode {
	for _, x := range params {
		p.pattern(x)
	}
	head, kind, from := p.node("parameters", "", at, params...), "", p.tok.at
	if async {
		kind = "async"
	}
	if p.is("{") {
		return p.node("function", kind, at, head, p.block())
	}
	x := p.expression()
	return p.node("function", kind, at, head, p.node("return", "", from, x))
}

// list parses what brackets hold: the elements of an array, parameters or arguments.
func (p *jsParser) list(open, close string) []*jsNode {
	p.expect(open)
	var kids []*jsNode
	for !p.is(close) {
		at := p.tok.at
		if p.is(",") {
			kids = append(kids, p.node("none", "", at))
		} else if p.eat("...") {
			x := p.expression()
			kids = append(kids, p.node("spread", "", at, x))
		} else {
			kids = append(kids, p.expression())
		}
		if !p.is(close) {
			p.expect(",")
		}
	}
	p.next()
	return kids
}

var jsPrecedence = map[string]int{"??": 1, "||": 1, "&&": 2, "|": 3, "^": 4, "&": 5, "==": 6, "!=": 6, "===": 6, "!==": 6,
	"<": 7, ">": 7, "<=": 7, ">=": 7, "in": 7, "instanceof": 7, "<<": 8, ">>": 8, ">>>": 8, "+": 9, "-": 9, "*": 10, "/": 10, "%": 10, "**": 11}

func (p *jsParser) binary(least int) *jsNode {
	at := p.tok.at
	x := p.unary()
	for {
		op := p.tok.text
		level := jsPrecedence[op]
		if level < least || !p.is(op) || x.op == "parameters" {
			return x
		}
		p.next()
		if op != "**" {
			level++
		}
		y := p.binary(level)
		switch {
		case op == "+" && x.op == "+": // one node however long the chain is
			x.kids, x.depth, x.at, x.src = append(x.kids, y), max(x.depth, y.depth+1), at, p.src[at:p.last]
		case op == "+" || op == "&&" || op == "||" || op == "??":
			x = p.node(op, "", at, x, y)
		default:
			x = p.node("binary", op, at, x, y)
		}
	}
}

func (p *jsParser) unary() *jsNode {
	p.enter()
	defer p.leave()
	at, op := p.tok.at, p.tok.text
	if p.tok.kind == '.' || p.tok.kind == 'a' {
		switch op {
		case "await":
			p.next()
			return p.node("await", "", at, p.unary())
		case "!", "~", "+", "-", "typeof", "void", "delete":
			p.next()
			return p.node("unary", op, at, p.unary())
		case "++", "--":
			p.next()
			return p.node("update", "", at, p.pattern(p.unary()))
		}
	}
	x := p.access()
	if (p.is("++") || p.is("--")) && !p.tok.nl {
		p.next()
		x = p.node("update", "", at, p.pattern(x))
	}
	return x
}

// access parses a value with the members, calls and templates after it.
func (p *jsParser) access() *jsNode {
	at := p.tok.at
	x := p.primary()
	for x.op != "parameters" {
		optional := p.eat("?.")
		switch {
		case p.is("("):
			async := x.op == "name" && x.text == "async" && !p.tok.nl
			args := p.list("(", ")")
			if async && p.is("=>") && !p.tok.nl {
				return p.node("parameters", "async", at, args...)
			}
			x = p.node("call", "", at, append([]*jsNode{x}, args...)...)
		case p.eat("["):
			key := p.expression()
			p.expect("]")
			x = p.node("index", "", at, x, key)
		case optional || p.eat("."):
			name := p.name()
			x = p.node(".", name, at, x)
		case p.tok.kind == '`':
			text := p.template()
			x = p.node("tagged", "", at, x, text)
		default:
			return x
		}
		x.optional = optional
	}
	return x
}

// jsReserved are the words that cannot be names, and `arguments`: what changes through it is not followed.
var jsReserved = map[string]bool{"arguments": true, "break": true, "case": true, "catch": true, "class": true, "const": true, "continue": true, "debugger": true,
	"default": true, "delete": true, "do": true, "else": true, "enum": true, "export": true, "extends": true, "finally": true, "for": true, "if": true,
	"import": true, "in": true, "instanceof": true, "return": true, "super": true, "switch": true, "this": true, "throw": true, "try": true,
	"typeof": true, "var": true, "void": true, "while": true, "with": true, "yield": true}

func (p *jsParser) primary() *jsNode {
	tok, at := p.tok, p.tok.at
	switch tok.kind {
	case '0':
		p.next()
		if jsDecimal(tok.text) {
			return p.node("number", tok.text, at)
		}
		return p.node("unknown", "", at)
	case '"':
		p.next()
		if s, ok := jsUnescape(tok.text[1 : len(tok.text)-1]); ok {
			return p.node("text", s, at)
		}
		return p.node("unknown", "", at)
	case '`':
		return p.template()
	case 'a':
		function := tok.text == "function" || tok.text == "async" && p.follows("function")
		if jsReserved[tok.text] {
			p.fail()
		}
		p.next()
		switch {
		case function:
			async := tok.text == "async" && p.eat("function")
			return p.function(at, async, p.list("(", ")"))
		case tok.text == "true" || tok.text == "false" || tok.text == "null":
			return p.node("constant", tok.text, at)
		case tok.text == "async" && p.tok.kind == 'a' && !p.tok.nl && p.follows("=>"):
			from := p.tok.at
			name := p.name()
			return p.node("parameters", "async", at, p.node("name", name, from))
		case tok.text == "new":
			from := p.tok.at
			name := p.name()
			kids := []*jsNode{p.node("name", name, from)}
			if p.is("(") {
				kids = append(kids, p.list("(", ")")...)
			}
			return p.node("new", "", at, kids...)
		}
		return p.node("name", tok.text, at)
	}
	switch tok.text {
	case "(":
		kids := p.list("(", ")")
		if p.is("=>") && !p.tok.nl {
			return p.node("parameters", "", at, kids...)
		}
		if len(kids) == 1 && kids[0].op != "spread" && kids[0].op != "none" {
			return kids[0]
		}
	case "[":
		kids := p.list("[", "]")
		return p.node("array", "", at, kids...)
	case "{":
		return p.object()
	case "/", "/=":
		return p.regexp()
	}
	p.fail()
	return nil
}

func (p *jsParser) object() *jsNode {
	at := p.tok.at
	p.next()
	var kids []*jsNode
	for !p.is("}") {
		from := p.tok.at
		if p.eat("...") {
			x := p.expression()
			kids = append(kids, p.node("spread", "", from, x))
		} else {
			var key *jsNode
			if tok := p.tok; tok.kind == 'a' {
				p.next()
				key = p.node("name", tok.text, from)
			} else if key = p.primary(); key.op != "text" && key.op != "number" {
				p.fail()
			}
			value := key
			if p.eat(":") {
				value = p.expression()
			} else if key.op != "name" || jsReserved[key.text] {
				p.fail()
			} else if p.eat("=") {
				x := p.expression()
				value = p.node("assign", "=", from, key, x)
			}
			kids = append(kids, p.node("property", key.text, from, value))
		}
		if !p.is("}") {
			p.expect(",")
		}
	}
	p.next()
	return p.node("object", "", at, kids...)
}

// template parses a template as its pieces of text with the expressions between them.
func (p *jsParser) template() *jsNode {
	at, from := p.tok.at, p.end
	var kids []*jsNode
	for i := from; ; i++ {
		if i >= len(p.src) {
			p.fail()
		}
		if p.src[i] == '\\' {
			i++
			continue
		}
		end := p.src[i] == '`'
		if !end && !strings.HasPrefix(p.src[i:], "${") {
			continue
		}
		piece := &jsNode{op: "unknown", src: p.src[from:i]}
		if s, ok := jsUnescape(piece.src); ok && !strings.Contains(piece.src, "\r") {
			piece.op, piece.text = "text", s
		}
		kids = append(kids, piece)
		if end {
			p.end = i + 1
			p.next()
			return p.node("template", "", at, kids...)
		}
		p.end = i + 2
		p.next()
		kids = append(kids, p.expression())
		if !p.is("}") {
			p.fail()
		}
		from = p.end
		i = from - 1
	}
}

func (p *jsParser) regexp() *jsNode {
	at, class := p.tok.at, false
	for i := at + 1; i < len(p.src) && p.src[i] != '\n' && p.src[i] != '\r'; i++ {
		switch c := p.src[i]; {
		case c == '\\':
			i++
		case c == '[':
			class = true
		case c == ']':
			class = false
		case c == '/' && !class:
			for i++; i < len(p.src) && isIdentByte(p.src[i]); i++ {
			}
			p.end = i
			p.next()
			return p.node("unknown", "", at)
		}
	}
	p.fail()
	return nil
}

// jsUnescape returns the text a string or a template is written for.
func jsUnescape(s string) (string, bool) {
	if !strings.Contains(s, `\`) {
		return s, true
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch c := s[i]; {
		case strings.IndexByte("ntrbfv", c) >= 0:
			b.WriteByte("\n\t\r\b\f\v"[strings.IndexByte("ntrbfv", c)])
		case c == '\n':
		case c == 'x' || c == 'u':
			n := 2
			if c == 'u' {
				n = 4
			}
			code, err := strconv.ParseUint(s[i+1:min(i+1+n, len(s))], 16, 32)
			if err != nil || i+n >= len(s) || code >= 0xD800 && code < 0xE000 { // maybe a half of a pair
				return "", false
			}
			b.WriteRune(rune(code))
			i += n
		case c >= '0' && c <= '9' || c == '\r' || c >= utf8.RuneSelf:
			return "", false
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), true
}

// jsDecimal reports a decimal number JavaScript prints as written: no leading zero of the integer part,
// no trailing zero of the fraction, at most 15 digits, not below 1e-6.
func jsDecimal(s string) bool {
	whole, frac, dot := strings.Cut(s, ".")
	digits := func(d string) bool { return d != "" && strings.Trim(d, "0123456789") == "" }
	return digits(whole) && (whole == "0" || whole[0] != '0') && len(whole)+len(frac) <= 15 &&
		(!dot || digits(frac) && frac[len(frac)-1] != '0' && (whole != "0" || !strings.HasPrefix(frac, "000000")))
}

func isIdentByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '$'
}
