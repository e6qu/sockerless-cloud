//go:build ignore

// classify-sim-handlers reports, for every route a simulator registers, whether
// the handler behind it does real work. Run from the repository root:
//
//	go run scripts/classify-sim-handlers.go <dir>...
//
// A surface table that records only "a route is mounted" cannot tell an
// implemented operation from one that answers and does nothing: both look
// identical to a client that only checks the status code, and to the
// coverage probe. This reports the distinction the route alone cannot carry:
//
//	state  — the handler reaches simulator state: it reads or writes a store,
//	         directly or through a function in its own package. This is an
//	         operation that remembers what it did.
//	static — the handler answers without touching state. That is correct for a
//	         published catalog (machine types, region lists) or an echo the
//	         cloud itself computes without stored data, and it is the shape a
//	         stub also has — so the table shows it rather than hiding it inside
//	         a tick.
//	501    — the handler answers NotImplemented: a wire-visible gap.
//
// It also resolves the route each registration mounts, including one composed
// from a version prefix a caller passes or from a constant, which a regular
// expression over the source cannot read. Output is one tab-separated
// `file:line<TAB>class<TAB>route<TAB>handler` row per mounted route, which
// scripts/seed-surface-tables.sh turns into the table rows.
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// storeOps are the store methods that reach stored state: the sim.Store
// interface plus Upsert, which only the concrete MemoryStore and SQLiteStore
// carry and through which EnableEbsEncryptionByDefault records the account's
// default.
var storeOps = map[string]bool{
	"Get": true, "Put": true, "Update": true, "Delete": true, "Upsert": true,
	"List": true, "Filter": true, "Len": true, "Generation": true,
}

// registrars are the calls that mount a route.
var registrars = map[string]bool{
	"HandleFunc": true, "Register": true, "RegisterVersioned": true, "Handle": true,
}

type pkg struct {
	fset  *token.FileSet
	funcs map[string]*ast.FuncDecl
	files []*ast.File
	// consts holds package-level string constants that routes are built from.
	consts map[string]string
	// callSites maps a function name to the calls made to it, so a route
	// composed from a parameter resolves to what callers pass.
	callSites map[string][]callSite
}

// callSite is one call's arguments and the function that makes it, whose
// constants an argument may name.
type callSite struct {
	args   []ast.Expr
	caller *ast.FuncDecl
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: classify-sim-handlers <dir>...")
		os.Exit(2)
	}
	var rows []string
	for _, root := range os.Args[1:] {
		p, err := load(root)
		if err != nil {
			fmt.Fprintf(os.Stderr, "classify-sim-handlers: %v\n", err)
			os.Exit(1)
		}
		rows = append(rows, p.classify()...)
	}
	sort.Strings(rows)
	for _, row := range rows {
		fmt.Println(row)
	}
}

func load(root string) (*pkg, error) {
	p := &pkg{
		fset:      token.NewFileSet(),
		funcs:     map[string]*ast.FuncDecl{},
		consts:    map[string]string{},
		callSites: map[string][]callSite{},
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	packageConsts := map[string]ast.Expr{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(p.fset, filepath.Join(root, name), nil, 0)
		if err != nil {
			return nil, err
		}
		p.files = append(p.files, file)
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil && d.Body != nil {
					p.funcs[d.Name.Name] = d
				}
			case *ast.GenDecl:
				if d.Tok == token.CONST {
					collectConstExprs(d, func(name string, expr ast.Expr) { packageConsts[name] = expr })
				}
			}
		}
	}
	p.consts = p.resolveConsts(packageConsts, nil)
	// Index call sites once the package is parsed, so a registrar called from
	// another file resolves.
	for _, file := range p.files {
		for _, decl := range file.Decls {
			caller, _ := decl.(*ast.FuncDecl)
			ast.Inspect(decl, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					if ident, ok := call.Fun.(*ast.Ident); ok {
						p.callSites[ident.Name] = append(p.callSites[ident.Name], callSite{call.Args, caller})
					}
				}
				return true
			})
		}
	}
	return p, nil
}

// collectConstExprs reports the expression each constant in a declaration is
// bound to. A route constant is regularly written in terms of an earlier one —
// `const extPath = armBase + "/virtualMachines/{vmName}/extensions/{name}"` —
// so the value cannot be read as a literal and has to be evaluated.
func collectConstExprs(decl *ast.GenDecl, emit func(name string, expr ast.Expr)) {
	for _, spec := range decl.Specs {
		value, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for i, name := range value.Names {
			if i < len(value.Values) {
				emit(name.Name, value.Values[i])
			}
		}
	}
}

// resolveConsts evaluates constant expressions against each other until no
// more resolve, so a constant built from an earlier one settles whatever order
// they were collected in.
func (p *pkg) resolveConsts(exprs map[string]ast.Expr, seed map[string][]string) map[string]string {
	bindings := map[string][]string{}
	for name, values := range seed {
		bindings[name] = values
	}
	out := map[string]string{}
	for progress := true; progress; {
		progress = false
		for name, expr := range exprs {
			if _, done := out[name]; done {
				continue
			}
			values := p.evalString(expr, bindings)
			if len(values) != 1 {
				continue
			}
			out[name] = values[0]
			bindings[name] = values
			progress = true
		}
	}
	return out
}

// localClosures collects the function values a body binds to a name —
// `patchAutokey := func(…)`, `var load = func(…)`. A registrar's handler
// commonly reaches state only through one of these siblings, and without them
// the handler reads as answering with nothing behind it. They are collected per
// enclosing function rather than per package: two files each declaring a `load`
// mean different things, and resolving one against the other would report state
// a handler never reaches.
func localClosures(body *ast.BlockStmt) map[string]*ast.FuncLit {
	found := map[string]*ast.FuncLit{}
	if body == nil {
		return found
	}
	bind := func(names []ast.Expr, values []ast.Expr) {
		for i, name := range names {
			if i >= len(values) {
				break
			}
			ident, isIdent := name.(*ast.Ident)
			lit, isLit := values[i].(*ast.FuncLit)
			if isIdent && isLit {
				found[ident.Name] = lit
			}
		}
	}
	ast.Inspect(body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.AssignStmt:
			bind(node.Lhs, node.Rhs)
		case *ast.ValueSpec:
			names := make([]ast.Expr, 0, len(node.Names))
			for _, name := range node.Names {
				names = append(names, name)
			}
			bind(names, node.Values)
		}
		return true
	})
	return found
}

// classify walks every registration and reports the class of its handler.
func (p *pkg) classify() []string {
	var rows []string
	for _, file := range p.files {
		// The closures visible where a registration sits. A registration
		// outside any function sees none.
		scope := map[*ast.CallExpr]map[string]*ast.FuncLit{}
		for _, decl := range file.Decls {
			fn, isFunc := decl.(*ast.FuncDecl)
			if !isFunc || fn.Body == nil {
				continue
			}
			closures := localClosures(fn.Body)
			if len(closures) == 0 {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if call, isCall := n.(*ast.CallExpr); isCall {
					scope[call] = closures
				}
				return true
			})
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if loop, isRange := n.(*ast.RangeStmt); isRange {
				rows = append(rows, p.tableRows(loop, scope)...)
				return true
			}
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || !registrars[sel.Sel.Name] || len(call.Args) < 2 {
				return true
			}
			handler := call.Args[len(call.Args)-1]
			position := p.fset.Position(call.Pos())
			class := p.classifyHandler(handler, scope[call])
			name := handlerName(handler)
			for _, route := range p.routes(call, file) {
				rows = append(rows, fmt.Sprintf("%s:%d\t%s\t%s\t%s",
					filepath.ToSlash(position.Filename), position.Line, class, route, name))
			}
			return true
		})
	}
	return rows
}

// tableRows reports the registrations a loop makes from a map literal of
// literal routes to handlers — `for op, h := range map[string]http.HandlerFunc{
// "CreateX": handleCreateX, …} { r.Register(op, h) }` — one row per entry, at
// the entry's line.
func (p *pkg) tableRows(loop *ast.RangeStmt, scope map[*ast.CallExpr]map[string]*ast.FuncLit) []string {
	table, ok := loop.X.(*ast.CompositeLit)
	if !ok {
		return nil
	}
	if _, isMap := table.Type.(*ast.MapType); !isMap {
		return nil
	}
	key, keyOK := loop.Key.(*ast.Ident)
	value, valueOK := loop.Value.(*ast.Ident)
	if !keyOK || !valueOK {
		return nil
	}
	var rows []string
	ast.Inspect(loop.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || !registrars[sel.Sel.Name] || len(call.Args) < 2 {
			return true
		}
		at := 0
		if sel.Sel.Name == "RegisterVersioned" {
			at = 1
		}
		route, routeOK := call.Args[at].(*ast.Ident)
		handler, handlerOK := call.Args[len(call.Args)-1].(*ast.Ident)
		if !routeOK || !handlerOK || route.Name != key.Name || handler.Name != value.Name {
			return true
		}
		for _, elt := range table.Elts {
			entry, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			lit, ok := entry.Key.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				continue
			}
			name, err := strconv.Unquote(lit.Value)
			if err != nil {
				continue
			}
			position := p.fset.Position(entry.Pos())
			rows = append(rows, fmt.Sprintf("%s:%d\t%s\t%s\t%s",
				filepath.ToSlash(position.Filename), position.Line, p.classifyHandler(entry.Value, scope[call]), name, handlerName(entry.Value)))
		}
		return true
	})
	return rows
}

// classifyHandler resolves a handler expression to a body and reports its class.
func (p *pkg) classifyHandler(handler ast.Expr, closures map[string]*ast.FuncLit) string {
	var body *ast.BlockStmt
	switch h := handler.(type) {
	case *ast.FuncLit:
		body = h.Body
	case *ast.Ident:
		if lit, isClosure := closures[h.Name]; isClosure {
			body = lit.Body
			break
		}
		fn, ok := p.funcs[h.Name]
		if !ok {
			// A handler this package does not declare — a method value or an
			// import. Nothing to read, so nothing is claimed about it.
			return "unknown"
		}
		body = fn.Body
	case *ast.CallExpr:
		// A decorated handler: cloudTrailRecordedREST("CreateApp", …, handleX).
		// The wrapper and the handler it wraps both run, so the registration is
		// whatever the strongest of them is.
		touches, notImplemented, known := p.classifyWrapped(h, closures)
		switch {
		case touches:
			return "state"
		case notImplemented:
			return "501"
		case known:
			return "static"
		default:
			return "unknown"
		}
	default:
		return "unknown"
	}
	touches, notImplemented := p.walk(body, closures, map[string]bool{}, 0)
	switch {
	case touches:
		return "state"
	case notImplemented:
		return "501"
	default:
		return "static"
	}
}

// handlerName names the handler a registration mounts, for the table cell that
// points a reader at it. A decorated registration names the handler it wraps.
func handlerName(handler ast.Expr) string {
	switch h := handler.(type) {
	case *ast.Ident:
		return h.Name
	case *ast.CallExpr:
		// The handler is the last argument; a wrapper nested there, as in
		// cloudTrailRecordedREST(…, apigwValidated("Op", handleX)), wraps it.
		for i := len(h.Args) - 1; i >= 0; i-- {
			switch a := h.Args[i].(type) {
			case *ast.Ident:
				return a.Name
			case *ast.CallExpr:
				return handlerName(a)
			}
		}
		if ident, ok := h.Fun.(*ast.Ident); ok {
			return ident.Name
		}
	}
	return "func"
}

// routes reports every route string a registration mounts.
//
// Most are one literal. A registrar serving a surface under several version
// prefixes takes the prefix as a parameter and concatenates it —
// `srv.HandleFunc("GET "+prefix+"/projects/{project}/instances", …)` — and its
// callers pass literals, so the prefix resolves through the callers.
func (p *pkg) routes(call *ast.CallExpr, file *ast.File) []string {
	// RegisterVersioned("2014-11-13", "Action", handler) names the action
	// second; every other registrar names the route first.
	at := 0
	if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "RegisterVersioned" {
		at = 1
	}
	if at >= len(call.Args) {
		return nil
	}
	enclosing := p.enclosingFunc(call, file)
	bindings := p.paramLiterals(enclosing)
	for name, value := range p.localConsts(enclosing, bindings) {
		if _, taken := bindings[name]; !taken {
			bindings[name] = []string{value}
		}
	}
	resolved := p.evalString(call.Args[at], bindings)
	sort.Strings(resolved)
	return resolved
}

// evalString evaluates a string expression to every value it can take. An
// operand it cannot read collapses the expression to nothing, so an
// unresolvable route is reported as absent rather than as a wrong string.
func (p *pkg) evalString(expr ast.Expr, bindings map[string][]string) []string {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return nil
		}
		value, err := strconv.Unquote(e.Value)
		if err != nil {
			return nil
		}
		return []string{value}
	case *ast.Ident:
		if values, ok := bindings[e.Name]; ok {
			return values
		}
		if value, ok := p.consts[e.Name]; ok {
			return []string{value}
		}
		return nil
	case *ast.ParenExpr:
		return p.evalString(e.X, bindings)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return nil
		}
		left, right := p.evalString(e.X, bindings), p.evalString(e.Y, bindings)
		if len(left) == 0 || len(right) == 0 {
			return nil
		}
		var out []string
		for _, l := range left {
			for _, r := range right {
				out = append(out, l+r)
			}
		}
		return out
	}
	return nil
}

// paramLiterals maps each string parameter of a function to the values its
// callers pass: a literal, or a constant of the caller or the package, which a
// registrar that hands one path prefix to several topic registrars names.
func (p *pkg) paramLiterals(fn *ast.FuncDecl) map[string][]string {
	bindings := map[string][]string{}
	if fn == nil || fn.Type.Params == nil {
		return bindings
	}
	index, position := map[string]int{}, 0
	for _, field := range fn.Type.Params.List {
		for _, name := range field.Names {
			if ident, ok := field.Type.(*ast.Ident); ok && ident.Name == "string" {
				index[name.Name] = position
			}
			position++
		}
	}
	for name, at := range index {
		seen := map[string]bool{}
		for _, site := range p.callSites[fn.Name.Name] {
			if at >= len(site.args) {
				continue
			}
			var callerConsts map[string][]string
			if _, isIdent := site.args[at].(*ast.Ident); isIdent {
				callerConsts = map[string][]string{}
				for constName, value := range p.localConsts(site.caller, nil) {
					callerConsts[constName] = []string{value}
				}
			} else if lit, ok := site.args[at].(*ast.BasicLit); !ok || lit.Kind != token.STRING {
				continue
			}
			values := p.evalString(site.args[at], callerConsts)
			if len(values) != 1 || seen[values[0]] {
				continue
			}
			seen[values[0]] = true
			bindings[name] = append(bindings[name], values[0])
		}
	}
	return bindings
}

// localConsts resolves the string constants declared inside a function, which
// a registrar uses to name one long path it mounts under several methods. They
// are commonly written in terms of each other, so they resolve together.
func (p *pkg) localConsts(fn *ast.FuncDecl, seed map[string][]string) map[string]string {
	if fn == nil || fn.Body == nil {
		return map[string]string{}
	}
	exprs := map[string]ast.Expr{}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if decl, ok := n.(*ast.GenDecl); ok && decl.Tok == token.CONST {
			collectConstExprs(decl, func(name string, expr ast.Expr) { exprs[name] = expr })
		}
		return true
	})
	return p.resolveConsts(exprs, seed)
}

// enclosingFunc returns the function declaration a node sits inside.
func (p *pkg) enclosingFunc(target ast.Node, file *ast.File) *ast.FuncDecl {
	var found *ast.FuncDecl
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		if fn.Pos() <= target.Pos() && target.Pos() <= fn.End() {
			found = fn
		}
	}
	return found
}

// classifyWrapped reads a decorated registration: the wrapper's own body plus
// every argument that resolves to a handler this package declares. known is
// false when neither could be read, so the row stays honest about that.
func (p *pkg) classifyWrapped(call *ast.CallExpr, closures map[string]*ast.FuncLit) (touches, notImplemented, known bool) {
	consider := func(body *ast.BlockStmt) {
		if body == nil {
			return
		}
		known = true
		bodyTouches, bodyNotImplemented := p.walk(body, closures, map[string]bool{}, 0)
		touches = touches || bodyTouches
		notImplemented = notImplemented || bodyNotImplemented
	}
	if ident, ok := call.Fun.(*ast.Ident); ok {
		if lit, isClosure := closures[ident.Name]; isClosure {
			consider(lit.Body)
		} else if fn, declared := p.funcs[ident.Name]; declared {
			consider(fn.Body)
		}
	}
	for _, arg := range call.Args {
		switch a := arg.(type) {
		case *ast.Ident:
			if lit, isClosure := closures[a.Name]; isClosure {
				consider(lit.Body)
			} else if fn, declared := p.funcs[a.Name]; declared {
				consider(fn.Body)
			}
		case *ast.FuncLit:
			consider(a.Body)
		case *ast.CallExpr:
			innerTouches, innerNotImplemented, innerKnown := p.classifyWrapped(a, closures)
			touches = touches || innerTouches
			notImplemented = notImplemented || innerNotImplemented
			known = known || innerKnown
		}
	}
	return touches, notImplemented, known
}

// walk reports whether a body reaches stored state, and whether it answers
// NotImplemented, following calls to functions the package declares and to the
// closures its enclosing function binds. The depth bound keeps a cycle or a
// deep helper chain from running away; state reached deeper than that reads as
// static, which understates rather than overstates.
//
// One shape it still cannot follow is a closure held in a struct field —
// `disks.setField(key, …)`, where the field was filled by a composite literal
// elsewhere. Resolving those needs dataflow this deliberately does not do.
func (p *pkg) walk(body *ast.BlockStmt, closures map[string]*ast.FuncLit, seen map[string]bool, depth int) (touches, notImplemented bool) {
	if body == nil || depth > 6 {
		return false, false
	}
	ast.Inspect(body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.SelectorExpr:
			if storeOps[node.Sel.Name] {
				// A store operation is a selector on a store value, so the
				// method name alone is the signal available without types.
				if _, isCall := node.X.(*ast.Ident); isCall {
					touches = true
				}
			}
		case *ast.Ident:
			if node.Name == "StatusNotImplemented" {
				notImplemented = true
			}
		case *ast.BasicLit:
			if node.Value == `"NotImplemented"` {
				notImplemented = true
			}
		case *ast.CallExpr:
			if ident, ok := node.Fun.(*ast.Ident); ok && !seen[ident.Name] {
				// A sibling closure first: a name bound in the enclosing
				// function shadows a package function of the same name, and it
				// is the one the handler actually calls.
				if lit, isClosure := closures[ident.Name]; isClosure {
					seen[ident.Name] = true
					innerTouches, innerNotImplemented := p.walk(lit.Body, closures, seen, depth+1)
					touches = touches || innerTouches
					notImplemented = notImplemented || innerNotImplemented
				} else if fn, declared := p.funcs[ident.Name]; declared {
					seen[ident.Name] = true
					innerTouches, innerNotImplemented := p.walk(fn.Body, closures, seen, depth+1)
					touches = touches || innerTouches
					notImplemented = notImplemented || innerNotImplemented
				}
			}
		}
		return true
	})
	return touches, notImplemented
}
