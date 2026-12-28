package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"regexp"
	"strconv"
)

// errorFieldName matches lowercase snake_case error parameter field names,
// optionally with dotted paths or array indices (e.g. "nodes[0].uuid").
// Go embedded struct prefixes like "CreateRequest.Name" or PascalCase names
// like "ModelID" are refused.
var errorFieldName = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+|\[[0-9]+\])*$`)

var queryParsers = map[string]map[string]bool{
	"strconv": {
		"Atoi":       true,
		"ParseBool":  true,
		"ParseFloat": true,
		"ParseInt":   true,
		"ParseUint":  true,
	},
	"time": {
		"ParseDuration": true,
	},
}

// localErrorParamSinks maps same-package error helper names in
// internal/server/api (and fixtures) to the argument index of their params map.
var localErrorParamSinks = map[string]int{
	"writeProductError":       4,
	"productError":            2,
	"wrapProductError":        2,
	"writeUnavailable":        3,
	"noteProductError":        2,
	"storageFilesRefusal":     3,
	"storageFilesUnavailable": 2,
}

// messagesErrorParamSinks maps internal/server/messages constructors to the
// argument index of their params map.
var messagesErrorParamSinks = map[string]int{
	"NewProductError":  2,
	"WrapProductError": 2,
	"Retryable":        2,
	"Persistent":       1,
	"NewWarning":       1,
}

const messagesPkg = "gpuworks.ai/gpuworks/internal/server/messages"

// checkBoundary enforces HTTP API boundary conventions that can be read off
// the AST and type information:
//
//   - query_parse_error: non-empty HTTP query values (url.Values.Get) must
//     never discard strconv.Parse*/Atoi or time.ParseDuration errors, nor
//     flow into error-discarding helpers like parseUint.
//   - error_field_name: literal "field" entries in error-parameter maps passed
//     to product-error / refusal helpers must use lowercase snake_case or
//     dotted JSON field paths, never Go struct names or PascalCase identifiers.
func (c *checker) checkBoundary(file *ast.File, pkgPath string) {
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Body != nil {
				c.checkFuncBoundary(d.Body, pkgPath)
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, val := range vs.Values {
					ast.Inspect(val, func(n ast.Node) bool {
						if fl, ok := n.(*ast.FuncLit); ok && fl.Body != nil {
							c.checkFuncBoundary(fl.Body, pkgPath)
							return false
						}
						return true
					})
				}
			}
		}
	}
}

func (c *checker) checkFuncBoundary(body *ast.BlockStmt, pkgPath string) {
	// queryVars tracks local variables whose value came from url.Values.Get
	// (directly or after strings.TrimSpace / ToLower / ToUpper).
	queryVars := map[*types.Var]bool{}
	// mapVars tracks local map[string]any variables' literal "field" entries
	// so `params := map[string]any{"field": "Bad"}; writeProductError(..., params)`
	// is checked only when passed to an error sink.
	mapVars := map[*types.Var][]*ast.BasicLit{}

	ast.Inspect(body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.AssignStmt:
			c.recordQueryVars(node, queryVars)
			c.recordErrorParamMapAssign(node, mapVars)
			c.checkIgnoredQueryParseAssign(node, queryVars)
		case *ast.ValueSpec:
			c.recordValueSpecQueryVars(node, queryVars)
			c.recordValueSpecMapVars(node, mapVars)
			c.checkIgnoredQueryParseValueSpec(node, queryVars)
		case *ast.CallExpr:
			// Flag error-discarding helper parseUint(queryExpr).
			if id, ok := node.Fun.(*ast.Ident); ok && id.Name == "parseUint" && len(node.Args) == 1 {
				if fn, ok := c.info.Uses[id].(*types.Func); ok && fn.Pkg() != nil && fn.Pkg().Path() == pkgPath {
					if c.isQueryExpr(node.Args[0], queryVars) {
						c.report(node.Pos(), "query_parse_error", "query parameter passed to error-discarding parseUint; validate and return 400 FIELD_INVALID")
					}
				}
			}
			// Check error-parameter maps passed to error helpers.
			if paramIdx, ok := c.errorParamSinkIndex(node, pkgPath); ok && len(node.Args) > paramIdx {
				c.checkErrorParamArg(node.Args[paramIdx], mapVars)
			}
		}
		return true
	})
}

func (c *checker) errorParamSinkIndex(call *ast.CallExpr, pkgPath string) (int, bool) {
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		idx, ok := localErrorParamSinks[fun.Name]
		if !ok {
			return 0, false
		}
		fn, ok := c.info.Uses[fun].(*types.Func)
		return idx, ok && fn.Pkg() != nil && fn.Pkg().Path() == pkgPath
	case *ast.SelectorExpr:
		fn, ok := c.info.Uses[fun.Sel].(*types.Func)
		if !ok || fn.Pkg() == nil {
			return 0, false
		}
		if fn.Pkg().Path() == messagesPkg {
			idx, ok := messagesErrorParamSinks[fun.Sel.Name]
			return idx, ok
		}
	}
	return 0, false
}

func (c *checker) checkErrorParamArg(arg ast.Expr, mapVars map[*types.Var][]*ast.BasicLit) {
	switch e := ast.Unparen(arg).(type) {
	case *ast.CompositeLit:
		for _, vLit := range c.fieldLiteralsInAnyMap(e) {
			c.checkFieldLiteral(vLit)
		}
	case *ast.Ident:
		if v, ok := c.info.Uses[e].(*types.Var); ok {
			for _, vLit := range mapVars[v] {
				c.checkFieldLiteral(vLit)
			}
		}
	}
}

func (c *checker) checkFieldLiteral(vLit *ast.BasicLit) {
	val, err := strconv.Unquote(vLit.Value)
	if err != nil || val == "" {
		return
	}
	if !errorFieldName.MatchString(val) {
		c.report(vLit.Pos(), "error_field_name", fmt.Sprintf(`error params "field" value %q must be lowercase snake_case (no Go struct prefix)`, val))
	}
}

func (c *checker) isMapStringAny(t types.Type) bool {
	if t == nil {
		return false
	}
	m, ok := types.Unalias(t).Underlying().(*types.Map)
	if !ok {
		return false
	}
	k, ok := types.Unalias(m.Key()).Underlying().(*types.Basic)
	if !ok || k.Kind() != types.String {
		return false
	}
	iface, ok := types.Unalias(m.Elem()).Underlying().(*types.Interface)
	return ok && iface.Empty()
}

func (c *checker) fieldLiteralsInAnyMap(lit *ast.CompositeLit) []*ast.BasicLit {
	if !c.isMapStringAny(c.info.TypeOf(lit)) {
		return nil
	}
	var out []*ast.BasicLit
	for _, el := range lit.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		kLit, ok := kv.Key.(*ast.BasicLit)
		if !ok || kLit.Kind != token.STRING {
			continue
		}
		key, err := strconv.Unquote(kLit.Value)
		if err != nil || key != "field" {
			continue
		}
		if vLit, ok := kv.Value.(*ast.BasicLit); ok && vLit.Kind == token.STRING {
			out = append(out, vLit)
		}
	}
	return out
}

func (c *checker) recordErrorParamMapAssign(stmt *ast.AssignStmt, mapVars map[*types.Var][]*ast.BasicLit) {
	if len(stmt.Lhs) != len(stmt.Rhs) {
		return
	}
	for i, lhs := range stmt.Lhs {
		switch target := lhs.(type) {
		case *ast.Ident:
			lit, ok := ast.Unparen(stmt.Rhs[i]).(*ast.CompositeLit)
			if !ok {
				continue
			}
			lits := c.fieldLiteralsInAnyMap(lit)
			if len(lits) == 0 {
				continue
			}
			if v, ok := c.info.Defs[target].(*types.Var); ok {
				mapVars[v] = append(mapVars[v], lits...)
			} else if v, ok := c.info.Uses[target].(*types.Var); ok {
				mapVars[v] = append(mapVars[v], lits...)
			}
		case *ast.IndexExpr:
			id, ok := target.X.(*ast.Ident)
			if !ok {
				continue
			}
			v, ok := c.info.Uses[id].(*types.Var)
			if !ok || !c.isMapStringAny(v.Type()) {
				continue
			}
			kLit, ok := target.Index.(*ast.BasicLit)
			if !ok || kLit.Kind != token.STRING {
				continue
			}
			if key, err := strconv.Unquote(kLit.Value); err != nil || key != "field" {
				continue
			}
			if vLit, ok := stmt.Rhs[i].(*ast.BasicLit); ok && vLit.Kind == token.STRING {
				mapVars[v] = append(mapVars[v], vLit)
			}
		}
	}
}

func (c *checker) recordValueSpecMapVars(spec *ast.ValueSpec, mapVars map[*types.Var][]*ast.BasicLit) {
	if len(spec.Names) != len(spec.Values) {
		return
	}
	for i, name := range spec.Names {
		lit, ok := ast.Unparen(spec.Values[i]).(*ast.CompositeLit)
		if !ok {
			continue
		}
		lits := c.fieldLiteralsInAnyMap(lit)
		if len(lits) == 0 {
			continue
		}
		if v, ok := c.info.Defs[name].(*types.Var); ok {
			mapVars[v] = append(mapVars[v], lits...)
		}
	}
}

func (c *checker) recordValueSpecQueryVars(spec *ast.ValueSpec, queryVars map[*types.Var]bool) {
	if len(spec.Names) != len(spec.Values) {
		return
	}
	for i, name := range spec.Names {
		if c.isQueryExpr(spec.Values[i], queryVars) {
			if v, ok := c.info.Defs[name].(*types.Var); ok {
				queryVars[v] = true
			}
		}
	}
}

func (c *checker) recordQueryVars(stmt *ast.AssignStmt, queryVars map[*types.Var]bool) {
	if len(stmt.Lhs) != len(stmt.Rhs) {
		return
	}
	for i, lhs := range stmt.Lhs {
		id, ok := lhs.(*ast.Ident)
		if !ok || id.Name == "_" {
			continue
		}
		if !c.isQueryExpr(stmt.Rhs[i], queryVars) {
			continue
		}
		if v, ok := c.info.Defs[id].(*types.Var); ok {
			queryVars[v] = true
		} else if v, ok := c.info.Uses[id].(*types.Var); ok {
			queryVars[v] = true
		}
	}
}

func (c *checker) checkIgnoredQueryParseAssign(stmt *ast.AssignStmt, queryVars map[*types.Var]bool) {
	if len(stmt.Rhs) != 1 || len(stmt.Lhs) < 2 {
		return
	}
	errLhs, ok := stmt.Lhs[len(stmt.Lhs)-1].(*ast.Ident)
	if !ok || errLhs.Name != "_" {
		return
	}
	c.checkQueryParserCall(stmt.Rhs[0], queryVars)
}

func (c *checker) checkIgnoredQueryParseValueSpec(spec *ast.ValueSpec, queryVars map[*types.Var]bool) {
	if len(spec.Values) != 1 || len(spec.Names) < 2 {
		return
	}
	if spec.Names[len(spec.Names)-1].Name != "_" {
		return
	}
	c.checkQueryParserCall(spec.Values[0], queryVars)
}

func (c *checker) checkQueryParserCall(rhs ast.Expr, queryVars map[*types.Var]bool) {
	call, ok := ast.Unparen(rhs).(*ast.CallExpr)
	if !ok || len(call.Args) == 0 {
		return
	}
	pkgPath, fnName := c.calledPkgFunc(call)
	funcs, ok := queryParsers[pkgPath]
	if !ok || !funcs[fnName] {
		return
	}
	if !c.isQueryExpr(call.Args[0], queryVars) {
		return
	}
	c.report(call.Pos(), "query_parse_error", fmt.Sprintf("ignored %s.%s error on HTTP query parameter; validate and return 400", pkgPath, fnName))
}

func (c *checker) isQueryExpr(expr ast.Expr, queryVars map[*types.Var]bool) bool {
	switch e := ast.Unparen(expr).(type) {
	case *ast.Ident:
		if v, ok := c.info.Uses[e].(*types.Var); ok {
			return queryVars[v]
		}
		return false
	case *ast.CallExpr:
		pkgPath, fnName := c.calledPkgFunc(e)
		if pkgPath == "strings" && (fnName == "TrimSpace" || fnName == "ToLower" || fnName == "ToUpper") && len(e.Args) == 1 {
			return c.isQueryExpr(e.Args[0], queryVars)
		}
		// url.Values.Get(...) or (*url.Values).Get(...)
		sel, ok := e.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Get" {
			return false
		}
		recvType := c.info.TypeOf(sel.X)
		if recvType == nil {
			return false
		}
		recvType = types.Unalias(recvType)
		if ptr, ok := recvType.(*types.Pointer); ok {
			recvType = types.Unalias(ptr.Elem())
		}
		if named, ok := recvType.(*types.Named); ok && named.Obj().Pkg() != nil {
			return named.Obj().Pkg().Path() == "net/url" && named.Obj().Name() == "Values"
		}
		return false
	default:
		return false
	}
}

func (c *checker) calledPkgFunc(call *ast.CallExpr) (string, string) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", ""
	}
	fn, ok := c.info.Uses[sel.Sel].(*types.Func)
	if !ok || fn.Pkg() == nil {
		return "", ""
	}
	return fn.Pkg().Path(), fn.Name()
}
