package history

import (
	"maps"
	"slices"
	"strconv"
	"strings"
)

// jsRun follows the tree of a wrapper without executing anything. It knows a value only when there can
// be no other: what may change unseen — in a part that may not run, at an unknown time, in code that is
// not followed — is unknown from there on, and unknown code is given whatever becomes unknown. Three
// things are taken for granted: errors come only from the wrapper's own `throw`, code that is not followed
// stores nothing, and a wrapper has stored its values by the time the next one starts.

const (
	maxJSSteps  = 1 << 17 // the work spent on one wrapper
	maxJSCalls  = 16      // functions called inside one another
	maxJSMemory = 1 << 20 // bytes known of the kernel's memory between wrappers
	jsNameCost  = 1 << 10 // of them for a name, as every wrapper goes through all names
)

// jsValue is what is known of a value, nil when nothing is.
type jsValue any

type (
	// jsText is a string. What is unknown in it stands as `${source}`.
	jsText struct {
		text   string
		exact  bool // nothing in it is unknown
		stated bool // something in it is known and not blank
	}
	jsNumber   string // as JavaScript prints it
	jsConstant string // undefined, null, true or false
	jsGlobal   string // whatever the kernel has under this path: `tools.exec_command`
	jsFunction struct {
		node  *jsNode
		scope *jsScope
		given bool // unknown code has it
	}
	// jsObject is an object or an array, one for all its names.
	jsObject struct {
		array  bool
		list   []jsValue
		fields map[string]jsValue
		open   bool // it may have more than these
		lost   bool // nothing is known of it any more
		task   int  // that made it
	}
)

const jsUndefined = jsConstant("undefined")

func jsString(s string) jsText { return jsText{s, true, strings.TrimSpace(s) != ""} }

type jsVariable struct {
	value    jsValue
	constant bool
	lost     bool // it is read or assigned at an unknown time
	task     int  // that made it
}

type jsScope struct {
	names map[string]*jsVariable
	outer *jsScope
}

type jsChange struct {
	variable *jsVariable
	value    jsValue
}

// jsLeave is a set of ways to leave a place before its end.
type jsLeave int

const (
	jsBreak jsLeave = 1 << iota
	jsContinue
	jsReturn
	jsThrow
	jsExit
)

type jsRun struct {
	store         codexStore
	actions       []codexAction
	loads, stores bool // it uses the kernel's memory
	opaque        bool // it runs code that is not followed

	globals *jsScope
	memory  *jsScope // the kernel's, by the names stored under
	steps   int
	shown   int // bytes of the rows' text
	calls   int
	maybe   int         // the parts around that may not run
	loops   int         // the loops around of an unknown length
	left    jsLeave     // the ways this place may have been left before
	gone    jsLeave     // the way it has been left
	result  jsValue     // that it returns
	log     *[]jsChange // of the variables assigned in the part around

	// An async function called without `await` is a task of its own: after its first `await` it is late
	// and runs at an unknown time among the others. So does whatever unknown code calls, and any pass of a
	// loop among the other passes.
	task, tasks int
	late        bool
	lates       map[int]bool // the tasks that are late
	awaits      int          // met so far
	fails       bool         // a task may have thrown, for an `await` to throw on
	ways        jsLeave      // a call of unknown code may leave by
	scattered   bool         // late code stores under names not known whole
}

func (r *jsRun) follow(src string) {
	r.steps, r.globals, r.memory = maxJSSteps, &jsScope{}, &jsScope{}
	body, ok := r.parse(src)
	if r.opaque = !ok; !ok && !strings.Contains(src, "store") {
		return
	}
	for name, v := range r.store {
		r.declare(r.memory, name, v).task = -1
	}
	clear(r.store)
	if !ok {
		return
	}
	r.body(body, r.globals)
	if r.steps < 0 || len(r.actions) >= maxExecCalls { // not to the end
		return
	}
	room := maxJSMemory
	for _, name := range slices.Sorted(maps.Keys(r.memory.names)) {
		if v := r.memory.names[name]; v.value != nil && !v.lost {
			if room -= jsNameCost + len(name) + jsSize(v.value); room < 0 {
				return
			}
			r.store[strings.Clone(name)] = jsKept(v.value)
		}
	}
}

// jsKept gives a value texts of its own: a piece of a source would keep the whole of it in memory.
func jsKept(v jsValue) jsValue {
	switch v := v.(type) {
	case jsText:
		v.text = strings.Clone(v.text)
		return v
	case jsNumber:
		return jsNumber(strings.Clone(string(v)))
	case jsConstant:
		return jsConstant(strings.Clone(string(v)))
	case *jsObject:
		for i, el := range v.list {
			v.list[i] = jsKept(el)
		}
		fields := make(map[string]jsValue, len(v.fields))
		for key, el := range v.fields {
			fields[strings.Clone(key)] = jsKept(el)
		}
		v.fields = fields
	}
	return v
}

// jsSize is about how much memory a value takes.
func jsSize(v jsValue) int {
	n := 64
	switch v := v.(type) {
	case jsText:
		n += len(v.text)
	case *jsObject:
		for _, el := range v.list {
			n += jsSize(el)
		}
		for key, el := range v.fields {
			n += len(key) + jsSize(el)
		}
	}
	return n
}

func (r *jsRun) parse(src string) ([]*jsNode, bool) {
	if len(src) > maxExecInput || !r.spend(len(src)/8) {
		return nil, false
	}
	return parseJS(src)
}

// spend pays for work. A wrapper that takes too much of it is followed no further.
func (r *jsRun) spend(n int) bool {
	r.steps -= n
	r.opaque = r.opaque || r.steps < 0
	return r.steps >= 0
}

func (r *jsRun) stop() { r.steps, r.opaque = -1, true }

func (r *jsRun) stopped() bool {
	return r.gone != 0 || r.steps < 0 || len(r.actions) >= maxExecCalls
}

// certain reports whether the code running here surely runs. Late code may be too late.
func (r *jsRun) certain() bool { return r.maybe == 0 && r.left == 0 && !r.late }

func (r *jsRun) walk(n *jsNode, visit func(*jsNode) bool) {
	if r.spend(1) && visit(n) {
		for _, k := range n.kids {
			r.walk(k, visit)
		}
	}
}

// ---- Variables ----

func (r *jsRun) find(name string, sc *jsScope) *jsVariable {
	for ; sc != nil && r.spend(1); sc = sc.outer {
		if v := sc.names[name]; v != nil {
			return v
		}
	}
	return nil
}

func (r *jsRun) declare(sc *jsScope, name string, value jsValue) *jsVariable {
	if v := sc.names[name]; v != nil {
		return v
	}
	if sc.names == nil {
		sc.names = map[string]*jsVariable{}
	}
	v := &jsVariable{value: value, task: r.task}
	sc.names[name] = v
	return v
}

// hoist declares the names of a block. Its functions have their values from the start.
func (r *jsRun) hoist(list []*jsNode, sc *jsScope) {
	for _, n := range list {
		switch {
		case !r.spend(1):
			return
		case n.op == "declare" && n.text != "var":
			jsNames(n, func(name string) { r.declare(sc, name, nil).constant = n.text == "const" })
		case n.op == "define":
			r.set(r.declare(sc, n.text, nil), &jsFunction{node: n.kids[0], scope: sc})
		}
	}
}

// foreign reports whether what a task made may change at any time for the code that meets it here: they are
// of different tasks, and one of them is late.
func (r *jsRun) foreign(task int) bool { return task != r.task && (r.late || r.lates[task]) }

// apart follows code that runs at an unknown time as a task of its own.
func (r *jsRun) apart(run func()) {
	task, late := r.task, r.late
	r.tasks++
	r.task, r.late = r.tasks, true
	run()
	r.leaveTask(task, late)
}

// leaveTask goes back to the task that has started the current one.
func (r *jsRun) leaveTask(task int, late bool) {
	if r.late {
		if r.lates == nil {
			r.lates = map[int]bool{}
		}
		r.lates[r.task] = true
	}
	r.task, r.late = task, late
}

func (r *jsRun) get(v *jsVariable) jsValue {
	if !v.constant && r.foreign(v.task) {
		v.lost = true
		r.give(v.value)
	}
	if v.lost {
		return nil
	}
	return v.value
}

func (r *jsRun) set(v *jsVariable, value jsValue) {
	r.spend(1)
	old := v.value
	if r.log != nil {
		*r.log = append(*r.log, jsChange{v, old})
	}
	v.lost = v.lost || r.foreign(v.task)
	if v.value = value; v.lost {
		r.give(old)
		r.give(value)
	}
}

// jsNames calls found with the names a pattern or a declaration gives values to.
func jsNames(p *jsNode, found func(string)) {
	switch p.op {
	case "name":
		found(p.text)
	case "declare", "parameters", "array", "object":
		for _, k := range p.kids {
			jsNames(k, found)
		}
	case "value", "spread", "property", "assign":
		jsNames(p.kids[0], found)
	}
}

// bind gives the names of a pattern their values.
func (r *jsRun) bind(p *jsNode, value jsValue, sc *jsScope) {
	if !r.spend(1) {
		return
	}
	switch p.op {
	case "name":
		v := r.find(p.text, sc)
		if v == nil {
			v = r.declare(r.globals, p.text, nil)
		}
		r.set(v, value)
	case ".", "index":
		object, key, ok := r.member(p, sc)
		r.put(object, key, ok, value)
	case "assign": // a default
		if _, global := value.(jsGlobal); value == nil || global {
			value = r.either(func() jsValue { return r.eval(p.kids[1], sc) })
		} else if value == jsUndefined {
			value = r.eval(p.kids[1], sc)
		}
		r.bind(p.kids[0], value, sc)
	case "array", "parameters":
		o := r.array(value)
		for i, k := range p.kids {
			if !r.spend(1) {
				return
			}
			switch k.op {
			case "none":
			case "spread":
				r.bind(k.kids[0], r.rest(o, i), sc)
			default:
				r.bind(k, o.at(i), sc)
			}
		}
	case "object":
		for _, k := range p.kids {
			if k.op == "property" {
				r.bind(k.kids[0], r.field(value, k.text, true), sc)
			} else {
				r.give(value)
				r.bind(k.kids[0], nil, sc)
			}
		}
	}
}

// ---- Objects ----

func (r *jsRun) object(o *jsObject) *jsObject {
	r.spend(1 + len(o.list) + len(o.fields))
	o.task = r.task
	return o
}

// known reports whether what is in o is known.
func (r *jsRun) known(o *jsObject) bool {
	if r.foreign(o.task) {
		r.give(o)
	}
	return !o.lost
}

// array returns the array a value is, or one with nothing known of it.
func (r *jsRun) array(value jsValue) *jsObject {
	if o, ok := value.(*jsObject); ok && o.array && r.known(o) {
		return o
	}
	r.give(value)
	return &jsObject{array: true, open: true}
}

func (o *jsObject) at(i int) jsValue {
	switch {
	case i < len(o.list):
		return o.list[i]
	case o.open || o.lost:
		return nil
	}
	return jsUndefined
}

// rest returns the elements of an array from i on.
func (r *jsRun) rest(o *jsObject, i int) jsValue {
	list := o.list[min(i, len(o.list)):]
	if !r.spend(len(list)) {
		return nil
	}
	return r.object(&jsObject{array: true, list: slices.Clone(list), open: o.open || o.lost})
}

// give lets unknown code have a value: it may change an object and call a function at any time.
func (r *jsRun) give(value jsValue) {
	for list := []jsValue{value}; len(list) > 0; list = list[1:] {
		switch v := list[0].(type) {
		case *jsObject:
			if !v.lost && r.spend(1+len(v.list)+len(v.fields)) {
				list = append(list, v.list...)
				for _, key := range slices.Sorted(maps.Keys(v.fields)) {
					list = append(list, v.fields[key])
				}
				v.lost, v.list, v.fields = true, nil, nil
			}
		case *jsFunction:
			if !v.given {
				v.given = true
				r.called(v)
			}
		case jsGlobal:
			r.opaque = r.opaque || v == "tools" || v == "globalThis"
			r.called(v)
		}
	}
}

// called follows a function that unknown code may call at any time.
func (r *jsRun) called(f jsValue) {
	r.apart(func() {
		r.within(0, func() {
			r.branches(func() { r.apply(f, &jsObject{array: true, open: true}, false) })
			r.ways |= r.left
		})
	})
}

func (n *jsNode) member() bool { return n.op == "." || n.op == "index" }

// member follows a member expression to its object and the name of the property.
func (r *jsRun) member(n *jsNode, sc *jsScope) (object jsValue, key string, ok bool) {
	object = r.eval(n.kids[0], sc)
	key, ok = r.key(n, sc)
	return object, key, ok
}

func (r *jsRun) key(n *jsNode, sc *jsScope) (key string, ok bool) {
	if n.op == "." {
		return n.text, true
	}
	v := jsWritten(r.eval(n.kids[1], sc), "")
	return v.text, v.exact
}

func jsIndex(key string) (int, bool) {
	i, err := strconv.Atoi(key)
	return i, err == nil && i >= 0 && strconv.Itoa(i) == key
}

func (r *jsRun) field(value jsValue, key string, ok bool) jsValue {
	switch v := value.(type) {
	case jsGlobal:
		switch {
		case !ok || strings.Contains(string(v), ".") || jsActing[v] || !r.spend(len(key)/64):
			r.give(v)
		case v == "globalThis":
			return jsGlobal(key)
		default:
			return v + "." + jsGlobal(key)
		}
	case *jsObject:
		i, index := jsIndex(key)
		switch {
		case !r.known(v):
		case !ok: // any of them
			r.give(v)
		case v.array && index:
			return v.at(i)
		case v.array && key == "length" && !v.open:
			return jsNumber(strconv.Itoa(len(v.list)))
		default:
			if value, ok := v.fields[key]; ok || v.array || v.open || jsInherited[key] {
				return value
			}
			return jsUndefined
		}
	}
	return nil
}

var jsInherited = map[string]bool{"constructor": true, "hasOwnProperty": true, "isPrototypeOf": true, "propertyIsEnumerable": true,
	"toLocaleString": true, "toString": true, "valueOf": true, "__proto__": true, "__defineGetter__": true, "__defineSetter__": true,
	"__lookupGetter__": true, "__lookupSetter__": true}

// jsActing are the kernel's functions that change what is known. Their own members call them too.
var jsActing = map[jsGlobal]bool{"store": true, "exit": true, "eval": true, "Function": true}

// jsCalled are the functions of an object that JavaScript itself calls, to make a string of it or to wait
// for it.
var jsCalled = map[string]bool{"toString": true, "valueOf": true, "toJSON": true, "then": true}

func (r *jsRun) put(object jsValue, key string, ok bool, value jsValue) {
	switch o := object.(type) {
	case *jsObject:
		if ok && r.changeable(o) {
			i, index := jsIndex(key)
			switch {
			case !o.array && key != "__proto__" && !jsCalled[key]:
				o.fields[key] = value
				return
			case o.array && index && i < len(o.list):
				o.list[i] = value
				return
			}
		}
		r.give(o)
	case jsGlobal: // the kernel is no longer what it was
		r.stop()
	}
	r.give(value)
}

// changeable reports whether a change of o surely happens here and now.
func (r *jsRun) changeable(o *jsObject) bool {
	return r.known(o) && r.maybe == 0 && r.left == 0 && r.log == nil
}

// ---- Parts that may not run ----

// branches follows parts any of which may run or not. What they assign is unknown afterwards.
func (r *jsRun) branches(parts ...func()) {
	r.maybe++
	r.parts(parts...)
	r.maybe--
}

// parts follows parts any of which may end before its end.
func (r *jsRun) parts(parts ...func()) {
	if r.stopped() {
		return
	}
	var changes []jsChange
	outer := r.log
	for _, run := range parts {
		var log []jsChange
		r.log = &log
		if run(); r.gone == jsReturn {
			r.give(r.result)
		}
		r.left |= r.gone
		r.gone = 0
		for i := len(log) - 1; i >= 0; i-- { // back to where they start
			c := &log[i]
			c.variable.value, c.value = c.value, c.variable.value
		}
		changes = append(changes, log...)
	}
	r.log = outer
	for _, c := range changes {
		if r.steps < 0 {
			return
		}
		r.forget(c.variable)
		r.give(c.value)
	}
}

func (r *jsRun) forget(v *jsVariable) {
	r.give(v.value)
	r.set(v, nil)
}

// either follows expressions one of which may give the value.
func (r *jsRun) either(parts ...func() jsValue) jsValue {
	for _, value := range parts {
		r.branches(func() { r.give(value()) })
	}
	return nil
}

// within follows code that the given ways of leaving only end.
func (r *jsRun) within(ways jsLeave, run func()) {
	left := r.left
	if left != 0 {
		r.maybe++
	}
	r.left = 0
	run()
	if left != 0 {
		r.maybe--
	}
	r.left = r.left&^ways | left
	r.gone &^= ways
}

// loop follows a body that runs an unknown number of times once, as any of its passes.
func (r *jsRun) loop(body func()) {
	awaits := r.awaits
	r.loops++
	r.apart(func() { r.within(jsBreak, func() { r.branches(body) }) })
	r.loops--
	if r.awaits == awaits {
		return
	}
	r.late = r.late || r.task != 0
	if r.fails { // for a task of the pass before
		r.left |= jsThrow
	}
}

// ---- Statements ----

// body follows the statements of a function or of a whole source. A `var` named as a parameter starts with
// its value.
func (r *jsRun) body(list []*jsNode, sc *jsScope) {
	for _, n := range list {
		r.walk(n, func(n *jsNode) bool {
			if n.op == "declare" && n.text == "var" {
				jsNames(n, func(name string) {
					value := jsValue(jsUndefined)
					if sc.outer != nil && sc.outer.names[name] != nil {
						value = r.get(sc.outer.names[name])
					}
					r.declare(sc, name, value)
				})
			}
			return n.op != "function"
		})
	}
	r.hoist(list, sc)
	r.run(list, sc)
}

func (r *jsRun) run(list []*jsNode, sc *jsScope) {
	for i, n := range list {
		left := r.left
		if r.exec(n, sc); r.stopped() {
			return
		}
		if r.left != left && i+1 < len(list) {
			r.branches(func() { r.run(list[i+1:], sc) })
			return
		}
	}
}

func (r *jsRun) exec(n *jsNode, sc *jsScope) {
	if r.stopped() || !r.spend(1) {
		return
	}
	inner := &jsScope{outer: sc}
	switch n.op {
	case "expression":
		r.eval(n.kids[0], sc)
	case "block":
		r.hoist(n.kids, inner)
		r.run(n.kids, inner)
	case "declare":
		for _, k := range n.kids {
			switch {
			case k.op == "value":
				r.bind(k.kids[0], r.eval(k.kids[1], sc), sc)
			case n.text != "var":
				r.bind(k, jsUndefined, sc)
			}
		}
	case "if":
		yes, known := jsTruth(r.eval(n.kids[0], sc))
		switch {
		case !known:
			r.branches(func() { r.exec(n.kids[1], sc) }, func() { r.exec(n.kids[2], sc) })
		case yes:
			r.exec(n.kids[1], sc)
		default:
			r.exec(n.kids[2], sc)
		}
	case "each":
		r.each(n, sc)
	case "for":
		r.hoist(n.kids[:1], inner)
		r.exec(n.kids[0], inner)
		r.eval(n.kids[1], inner)
		r.loop(func() {
			r.within(jsContinue, func() { r.exec(n.kids[3], inner) })
			r.eval(n.kids[2], inner)
			r.eval(n.kids[1], inner)
		})
	case "while", "do":
		pass := func() {
			r.within(jsContinue, func() { r.exec(n.kids[1], sc) })
			r.eval(n.kids[0], sc)
		}
		r.within(jsBreak, func() {
			if n.op == "while" {
				r.eval(n.kids[0], sc)
				r.loop(pass)
				return
			}
			from := len(r.actions)
			pass()
			again := len(r.actions)
			if r.loop(pass); !r.stopped() { // the first pass stands for what the others repeat
				first := r.actions[from:again]
				r.actions = append(r.actions[:again], slices.DeleteFunc(r.actions[again:], func(a codexAction) bool {
					return slices.ContainsFunc(first, func(b codexAction) bool { return a.tool == b.tool })
				})...)
			}
		})
	case "return":
		result := jsValue(jsUndefined)
		if n.kids[0].op != "none" {
			result = r.eval(n.kids[0], sc)
		}
		if r.gone == 0 {
			r.gone, r.result = jsReturn, result
		}
	case "throw":
		r.give(r.eval(n.kids[0], sc))
		r.leave(jsThrow)
	case "break":
		r.leave(jsBreak)
	case "continue":
		r.leave(jsContinue)
	case "try":
		if n.kids[2].op == "none" {
			r.exec(n.kids[0], sc)
		} else {
			r.within(jsThrow, func() { r.parts(func() { r.exec(n.kids[0], sc) }) })
			jsNames(n.kids[1], func(name string) { r.declare(inner, name, nil) })
			r.branches(func() {
				r.bind(n.kids[1], nil, inner)
				r.exec(n.kids[2], inner)
			})
		}
		if gone, result := r.gone, r.result; gone != jsExit {
			r.gone = 0
			if r.within(0, func() { r.exec(n.kids[3], sc) }); r.gone == 0 { // it may be left by itself
				r.gone, r.result = gone, result
			}
		}
	}
}

// quietly follows code whose actions other rows stand for.
func (r *jsRun) quietly(run func()) {
	shown := r.actions
	if run(); len(r.actions) < maxExecCalls {
		r.actions = shown
	}
}

func (r *jsRun) leave(way jsLeave) {
	if r.gone == 0 {
		r.gone = way
	}
}

func (r *jsRun) each(n *jsNode, sc *jsScope) {
	value := r.eval(n.kids[1], sc)
	pass := func(value jsValue) {
		inner := &jsScope{outer: sc}
		r.hoist(n.kids[:1], inner)
		r.bind(n.kids[0].kids[0], value, inner)
		r.within(jsContinue, func() { r.exec(n.kids[2], inner) })
	}
	r.within(jsBreak, func() {
		if o, ok := value.(*jsObject); ok && o.array && n.text == "of" {
			for i := 0; !r.stopped() && r.known(o) && i < len(o.list); i++ {
				if el := o.list[i]; r.left == 0 {
					pass(el)
				} else {
					r.branches(func() { pass(el) })
				}
			}
			if !o.lost && !o.open {
				return
			}
		}
		r.give(value)
		r.loop(func() { pass(nil) })
	})
}

// ---- Expressions ----

// jsTruth reports what a value counts for as a condition.
func jsTruth(v jsValue) (yes, known bool) {
	switch v := v.(type) {
	case nil, jsGlobal:
		return false, false
	case jsText:
		return v.text != "", v.exact || v.stated
	case jsNumber:
		return v != "0", true
	case jsConstant:
		return v == "true", true
	}
	return true, true
}

// jsPresent reports whether a value is neither undefined nor null.
func jsPresent(v jsValue) (yes, known bool) {
	switch v := v.(type) {
	case nil, jsGlobal:
		return false, false
	case jsConstant:
		return v != jsUndefined && v != "null", true
	}
	return true, true
}

// jsWritten returns a value as it goes into a string. src is its source.
func jsWritten(v jsValue, src string) jsText {
	switch v := v.(type) {
	case jsText:
		return v
	case jsNumber:
		return jsString(string(v))
	case jsConstant:
		return jsString(string(v))
	}
	return jsText{text: "${" + src + "}"}
}

func (r *jsRun) concat(parts []jsText) jsValue {
	var b strings.Builder
	out := jsText{exact: true}
	for _, p := range parts {
		if b.Len()+len(p.text) > maxExecInput || !r.spend(1+len(p.text)/64) {
			return nil
		}
		b.WriteString(p.text)
		out.exact, out.stated = out.exact && p.exact, out.stated || p.stated
	}
	out.text = b.String()
	return out
}

func (r *jsRun) eval(n *jsNode, sc *jsScope) jsValue {
	if r.stopped() || !r.spend(1) {
		return nil
	}
	switch n.op {
	case "text":
		return jsString(n.text)
	case "number":
		return jsNumber(n.text)
	case "constant":
		return jsConstant(n.text)
	case "name":
		if v := r.find(n.text, sc); v != nil {
			return r.get(v)
		} else if n.text == "undefined" {
			return jsUndefined
		}
		return jsGlobal(n.text)
	case "template":
		return r.template(n, sc, false)
	case "array":
		return r.arguments(n.kids, sc)
	case "object":
		return r.literal(n, sc)
	case "function":
		return &jsFunction{node: n, scope: sc}
	case ".", "index", "call", "tagged":
		return r.chain(n, sc, false)
	case "new":
		r.give(r.eval(n.kids[0], sc))
		r.give(r.arguments(n.kids[1:], sc))
	case "await":
		v := r.chain(n.kids[0], sc, true)
		if o, _ := v.(*jsObject); o != nil && (o.lost || o.open && !o.array) { // its `then` may give another value
			r.give(o)
			v = nil
		}
		r.awaits++
		r.late = r.late || r.task != 0
		if r.fails {
			r.left |= jsThrow
		}
		return v
	case "+":
		return r.add(n, sc)
	case "binary":
		r.eval(n.kids[0], sc)
		r.eval(n.kids[1], sc)
	case "unary":
		if x := n.kids[0]; n.text == "delete" && x.member() {
			r.give(r.eval(x.kids[0], sc))
			if x.op == "index" {
				r.either(func() jsValue { return r.eval(x.kids[1], sc) })
			}
		} else if yes, known := jsTruth(r.eval(x, sc)); n.text == "!" && known {
			return jsConstant(strconv.FormatBool(!yes))
		}
	case "update":
		r.bind(n.kids[0], nil, sc)
	case "&&", "||", "??":
		v := r.eval(n.kids[0], sc)
		yes, known := jsTruth(v)
		if n.op == "??" {
			yes, known = jsPresent(v)
		}
		switch {
		case !known:
			r.give(v)
			return r.either(func() jsValue { return r.eval(n.kids[1], sc) })
		case yes == (n.op == "&&"):
			return r.eval(n.kids[1], sc)
		}
		return v
	case "?:":
		yes, known := jsTruth(r.eval(n.kids[0], sc))
		switch {
		case !known:
			return r.either(func() jsValue { return r.eval(n.kids[1], sc) }, func() jsValue { return r.eval(n.kids[2], sc) })
		case yes:
			return r.eval(n.kids[1], sc)
		}
		return r.eval(n.kids[2], sc)
	case "assign":
		return r.assignment(n, sc)
	}
	return nil
}

func (r *jsRun) template(n *jsNode, sc *jsScope, raw bool) jsValue {
	var parts []jsText
	for i, k := range n.kids {
		switch {
		case i%2 == 1:
			parts = append(parts, jsWritten(r.eval(k, sc), k.src))
		case raw && !strings.Contains(k.src, "\r"):
			parts = append(parts, jsString(k.src))
		case k.op == "text":
			parts = append(parts, jsString(k.text))
		default:
			parts = append(parts, jsText{text: k.src})
		}
	}
	return r.concat(parts)
}

// add follows a chain of `+`, which makes a string from the first string on.
func (r *jsRun) add(n *jsNode, sc *jsScope) jsValue {
	sum := r.eval(n.kids[0], sc)
	var parts []jsText
	for i, k := range n.kids[1:] {
		v := r.eval(k, sc)
		if parts != nil {
			parts = append(parts, jsWritten(v, k.src))
			continue
		}
		from, to := n.kids[0].at-n.at, n.kids[i].at+len(n.kids[i].src)-n.at
		parts = jsJoined(sum, v, n.src[from:to], k.src)
		sum = nil
	}
	if parts == nil {
		return nil
	}
	return r.concat(parts)
}

// jsJoined returns the parts of the string `+` makes of two values, none when neither is a string.
func jsJoined(a, b jsValue, first, second string) []jsText {
	_, left := a.(jsText)
	_, right := b.(jsText)
	if !left && !right {
		return nil
	}
	return []jsText{jsWritten(a, first), jsWritten(b, second)}
}

func (r *jsRun) assignment(n *jsNode, sc *jsScope) jsValue {
	target := n.kids[0]
	var object, old jsValue
	var key string
	var ok bool
	if target.member() {
		object, key, ok = r.member(target, sc)
		old = r.field(object, key, ok)
	} else if n.text != "=" {
		old = r.eval(target, sc)
	}
	value := r.eval(n.kids[1], sc)
	if n.text != "=" {
		parts := jsJoined(old, value, target.src, n.kids[1].src)
		if value = nil; n.text == "+=" && parts != nil {
			value = r.concat(parts)
		}
	}
	if r.stopped() {
		return nil
	}
	if target.member() {
		r.put(object, key, ok, value)
	} else {
		r.bind(target, value, sc)
	}
	return value
}

func (r *jsRun) literal(n *jsNode, sc *jsScope) jsValue {
	o, called := &jsObject{fields: map[string]jsValue{}}, false
	unknown := func() { // anything may stand under any name now
		r.give(r.object(o))
		o = &jsObject{fields: map[string]jsValue{}, open: true}
	}
	for _, k := range n.kids {
		v := r.eval(k.kids[0], sc)
		if k.op == "property" && k.text != "__proto__" {
			o.fields[k.text] = v
			called = called || jsCalled[k.text]
			continue
		}
		switch from := v.(type) {
		case jsNumber, jsConstant:
			continue
		case *jsObject:
			if !from.array && r.known(from) && k.op == "spread" {
				if from.open {
					unknown()
				}
				maps.Copy(o.fields, from.fields)
				r.spend(len(from.fields))
				continue
			}
		}
		r.give(v)
		unknown()
	}
	if r.object(o); called {
		r.give(o)
	}
	return o
}

// ---- Calls ----

// arguments follows what stands between brackets into an array. No place is known after a spread of an
// unknown length.
func (r *jsRun) arguments(list []*jsNode, sc *jsScope) *jsObject {
	out := &jsObject{array: true}
	for _, k := range list {
		if !r.spend(1) {
			break
		}
		values, open := []jsValue(nil), k.op == "none"
		if k.op == "spread" {
			o := r.array(r.eval(k.kids[0], sc))
			values, open = o.list, o.open
		} else if !open {
			values = []jsValue{r.eval(k, sc)}
		}
		if !r.spend(len(values)) {
			break
		}
		if out.open {
			for _, v := range values {
				r.give(v)
			}
		} else {
			out.list = append(out.list, values...)
		}
		out.open = out.open || open
	}
	return r.object(out)
}

// jsPlace is a value with the object and the name it is taken from.
type jsPlace struct {
	value, object jsValue
	name          string
	ok            bool // the name is known
}

// chain follows members and calls that stand one after another.
func (r *jsRun) chain(n *jsNode, sc *jsScope, awaited bool) jsValue {
	var links []*jsNode
	for ; n.member() || n.op == "call" || n.op == "tagged"; n = n.kids[0] {
		links = append(links, n)
	}
	slices.Reverse(links)
	return r.links(links, jsPlace{value: r.eval(n, sc)}, sc, awaited)
}

// links follows a chain from where it has come to. `?.` ends it where there is nothing to go on from.
func (r *jsRun) links(links []*jsNode, at jsPlace, sc *jsScope, awaited bool) jsValue {
	if len(links) == 0 {
		return at.value
	}
	if r.stopped() || !r.spend(1) {
		return nil
	}
	n, rest := links[0], links[1:]
	follow := func() jsValue {
		var next jsPlace
		if n.member() {
			next = jsPlace{object: at.value}
			next.name, next.ok = r.key(n, sc)
			next.value = r.field(at.value, next.name, next.ok)
		} else {
			next.value = r.call(n, at, sc, awaited && len(rest) == 0)
		}
		return r.links(rest, next, sc, awaited)
	}
	if yes, known := jsPresent(at.value); n.optional && !known {
		return r.either(follow)
	} else if n.optional && !yes {
		return jsUndefined
	}
	return follow()
}

func (r *jsRun) call(n *jsNode, f jsPlace, sc *jsScope, awaited bool) jsValue {
	var args *jsObject
	switch callee := n.kids[0]; {
	case n.op == "call":
		args = r.arguments(n.kids[1:], sc)
		if callee.op == "name" && callee.text == "eval" && f.value == jsGlobal("eval") && !r.stopped() {
			return r.evaluate(args.at(0), sc)
		}
	case f.value == jsGlobal("String.raw"):
		return r.template(n.kids[1], sc, true)
	default: // the pieces of the text and the values between them
		args = &jsObject{array: true, list: []jsValue{nil}}
		for i, k := range n.kids[1].kids {
			if i%2 == 1 {
				args.list = append(args.list, r.eval(k, sc))
			}
		}
		r.object(args)
	}
	if r.stopped() {
		return nil
	}
	if f.value == nil {
		if o, _ := f.object.(*jsObject); o != nil && o.array && f.ok && r.known(o) {
			if v, ok := r.method(o, f.name, args); ok {
				return v
			}
		}
		r.give(f.object)
		if f.name == "map" || f.name == "forEach" {
			r.loops++
			defer func() { r.loops-- }()
		}
	}
	return r.apply(f.value, args, awaited)
}

// apply follows a call of f.
func (r *jsRun) apply(f jsValue, args *jsObject, awaited bool) jsValue {
	switch f := f.(type) {
	case *jsFunction:
		return r.enter(f, args, awaited)
	case jsGlobal:
		return r.provided(string(f), args)
	}
	r.unknown(args)
	return nil
}

// unknown follows a call of unknown code. It may call whatever it has been given.
func (r *jsRun) unknown(args *jsObject) {
	r.give(args)
	r.left |= r.ways
}

func (r *jsRun) enter(f *jsFunction, args *jsObject, awaited bool) (value jsValue) {
	if r.calls++; r.calls > maxJSCalls {
		r.stop()
	}
	task, late, result := r.task, r.late, r.result
	apart := f.node.text == "async" && !awaited
	if apart {
		r.tasks++
		r.task = r.tasks
	}
	args.task = r.task
	params, body, sc := f.node.kids[0], f.node.kids[1], &jsScope{outer: f.scope}
	jsNames(params, func(name string) { r.declare(sc, name, nil) })
	r.within(jsReturn, func() {
		r.bind(params, args, sc)
		if body.op == "block" { // what the parameters start with does not see its names
			r.body(body.kids, &jsScope{outer: sc})
		} else {
			r.exec(body, sc)
		}
		if r.gone == jsReturn {
			value = r.result
		} else if r.left&jsReturn == 0 {
			value = jsUndefined
		}
		if apart {
			r.left |= r.gone
			r.gone = 0
			r.fails = r.fails || r.left&jsThrow != 0
			r.left &^= jsThrow
		}
	})
	if r.calls--; apart {
		r.leaveTask(task, late)
		r.give(value)
		value = nil
	}
	r.result = result
	return value
}

// method follows a call of a method of a known array. ok is false for one it does not know.
func (r *jsRun) method(o *jsObject, name string, args *jsObject) (value jsValue, ok bool) {
	switch name {
	case "map", "forEach":
		size, out := len(o.list), &jsObject{array: true, open: o.open}
		r.within(0, func() {
			for i := 0; i < size && !r.stopped(); i++ {
				if !r.known(o) { // it may have got shorter
					out.open = true
					break
				}
				pass := func() jsValue {
					return r.apply(args.at(0), r.object(&jsObject{array: true, list: []jsValue{o.list[i], jsNumber(strconv.Itoa(i)), o}}), false)
				}
				if r.left == 0 {
					out.list = append(out.list, pass())
				} else {
					out.list = append(out.list, r.either(pass))
				}
			}
			if out.open {
				r.loop(func() { r.give(r.apply(args.at(0), &jsObject{array: true, open: true}, false)) })
			}
		})
		if name == "forEach" {
			return jsUndefined, true
		}
		return r.object(out), true
	case "flat":
		if args.at(0) != jsUndefined {
			return nil, false
		}
		out := &jsObject{array: true, open: o.open}
		for _, el := range o.list {
			values := []jsValue{el}
			switch v := el.(type) {
			case nil, jsGlobal:
				return nil, false
			case *jsObject:
				if v.array && (!r.known(v) || v.open) {
					return nil, false
				} else if v.array {
					values = v.list
				}
			}
			if !r.spend(1 + len(values)) {
				return nil, true
			}
			out.list = append(out.list, values...)
		}
		return r.object(out), true
	case "join":
		if o.open {
			return nil, false
		}
		sep := jsText{text: ",", exact: true}
		if v := args.at(0); v != jsUndefined {
			sep = jsWritten(v, "…")
		}
		var parts []jsText
		for i, v := range o.list {
			if i > 0 {
				parts = append(parts, sep)
			}
			if v != jsUndefined && v != jsConstant("null") {
				parts = append(parts, jsWritten(v, "…"))
			}
		}
		return r.concat(parts), true
	case "push":
		if args.open || o.open || !r.changeable(o) {
			return nil, false
		}
		o.list = append(o.list, args.list...)
		return nil, true
	}
	return nil, false
}

// provided follows a call of what the kernel provides.
func (r *jsRun) provided(name string, args *jsObject) jsValue {
	tool, ok := strings.CutPrefix(name, "tools.")
	switch {
	case ok:
		r.tool(tool, args.at(0))
	case name == "load":
		r.loads = true
		if key := jsWritten(args.at(0), ""); key.exact && !r.late {
			if v := r.memory.names[key.text]; v != nil && !v.lost {
				return r.copy(v.value, 0)
			}
		}
	case name == "store":
		r.stores = true
		r.save(args)
	case name == "exit":
		r.leave(jsExit)
	default:
		if name == "eval" || name == "Function" { // its code stands outside of any function
			r.evaluate(nil, r.globals)
		}
		r.unknown(args)
	}
	return nil
}

// save follows a call of `store`. Where the name is not known whole, any with its beginning may be meant.
func (r *jsRun) save(args *jsObject) {
	key := jsWritten(args.at(0), "")
	if !key.exact {
		beginning, _, _ := strings.Cut(key.text, "${")
		for name, v := range r.memory.names {
			if r.spend(1) && strings.HasPrefix(name, beginning) {
				r.set(v, nil)
			}
		}
		r.scattered = r.scattered || r.late
		return
	}
	v, value := r.declare(r.memory, key.text, nil), r.copy(args.at(1), 0)
	if r.scattered || r.log == nil && !r.certain() { // the wrapper may have ended before
		value = nil
	}
	v.task = -1
	r.set(v, value)
}

// copy returns a value as the kernel's memory keeps it and gives it back.
func (r *jsRun) copy(value jsValue, depth int) jsValue {
	if !r.spend(1) || depth > maxJSNesting {
		return nil
	}
	switch v := value.(type) {
	case jsText:
		if v.exact {
			return v
		}
	case jsNumber:
		return v
	case jsConstant:
		if v != jsUndefined {
			return v
		}
	case *jsObject:
		if !r.known(v) || !r.spend(len(v.list)+len(v.fields)) {
			return nil
		}
		out := &jsObject{array: v.array, open: v.open, fields: map[string]jsValue{}, task: r.task}
		for _, el := range v.list {
			out.list = append(out.list, r.copy(el, depth+1))
		}
		for _, key := range slices.Sorted(maps.Keys(v.fields)) {
			out.fields[key] = r.copy(v.fields[key], depth+1)
		}
		return out
	}
	return nil
}

// evaluate follows a call of `eval` in its scope.
func (r *jsRun) evaluate(source jsValue, sc *jsScope) jsValue {
	text, _ := source.(jsText)
	body, ok := []*jsNode(nil), text.exact
	if ok {
		body, ok = r.parse(text.text)
		ok = ok && !slices.ContainsFunc(body, func(n *jsNode) bool { return n.op == "define" || n.op == "declare" && n.text == "var" })
	}
	if !ok { // it may do anything here
		r.give(source)
		r.opaque = true
		r.left |= jsThrow | jsExit
		r.quietly(func() {
			for ; sc != nil && r.spend(len(sc.names)); sc = sc.outer {
				for _, name := range slices.Sorted(maps.Keys(sc.names)) {
					v := sc.names[name]
					v.lost = v.lost || !v.constant || v.value == nil
					if _, global := v.value.(jsGlobal); !global { // it has those by itself
						r.give(v.value)
					}
				}
			}
		})
		return nil
	}
	inner, last := &jsScope{outer: sc}, len(body)-1
	r.hoist(body, inner)
	if last < 0 || body[last].op != "expression" {
		r.run(body, inner)
		return nil
	}
	left := r.left
	if r.run(body[:last], inner); r.left != left {
		return r.either(func() jsValue { return r.eval(body[last].kids[0], inner) })
	}
	return r.eval(body[last].kids[0], inner)
}
