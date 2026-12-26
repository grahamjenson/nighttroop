package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// goFile is a Go file of the server, parsed, with its package's import path
type goFile struct {
	path, pkg string
	file      *ast.File
	src       []byte
}

// wrapper is a method that asks a machine for the move or the trait (kind) that its argument at arg names, as
// controlmodels.Site.Can does
type wrapper struct {
	pkg, name, machine, kind string
	arg, args                int
}

var embedRe = regexp.MustCompile(`^//go:embed\s+(\S+_states\.yaml)`)

// goCalls finds each call in the server's Go, not its tests, that asks a machine for a move by its name: Can or Move
// of the machine's variable with the move's name as text, or a method that passes its argument to one. Each gives a
// link to the call, by machine (its YAML) and move, as "yaml move". A call that names a move that its machine does not
// have fails.
func goCalls(machines []machine, paths []string) map[string][]string {
	fset, files := token.NewFileSet(), []goFile{}
	for _, rel := range paths {
		src, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			log.Fatal(err)
		}
		f, err := parser.ParseFile(fset, rel, src, parser.ParseComments)
		if err != nil {
			log.Fatal(err)
		}
		files = append(files, goFile{rel, path.Join("nighttroop.t1d.nz", path.Dir(rel)), f, src})
	}
	// A machine's variable, by import path and name, is the one that MustLoad makes from the bytes that embed its YAML
	embeds, vars := map[string]string{}, map[string]string{}
	for pass := range 2 {
		for _, f := range files {
			ast.Inspect(f.file, func(n ast.Node) bool {
				d, ok := n.(*ast.GenDecl)
				for i := 0; ok && pass == 0 && d.Doc != nil && i < len(d.Doc.List); i++ { // Doc.Text drops //go: lines
					if m := embedRe.FindStringSubmatch(d.Doc.List[i].Text); m != nil {
						embeds[f.pkg+"."+d.Specs[0].(*ast.ValueSpec).Names[0].Name] = path.Join(path.Dir(f.path), m[1])
					}
				}
				if s, ok := n.(*ast.ValueSpec); ok && pass == 1 && len(s.Values) == len(s.Names) {
					for i, v := range s.Values {
						if call, ok := v.(*ast.CallExpr); ok && resolve(f, call.Fun) == "github.com/grahamjenson/nighttroop/modules/statemachine.MustLoad" {
							if yml, ok := embeds[resolve(f, call.Args[0])]; ok {
								vars[f.pkg+"."+s.Names[i].Name] = yml
							}
						}
					}
				}
				return true
			})
		}
	}
	// asked is the YAML of the machine that a call asks for a move (Can, Move) or a trait (Has, With), which of the two it
	// asks for, and the call's argument that names it
	asked := func(f goFile, call *ast.CallExpr) (string, string, ast.Expr) {
		sel, ok := call.Fun.(*ast.SelectorExpr)
		switch n := len(call.Args); {
		case ok && n == 2 && (sel.Sel.Name == "Can" || sel.Sel.Name == "Move"):
			return vars[resolve(f, sel.X)], "move", call.Args[1]
		case ok && n == 2 && sel.Sel.Name == "Has":
			return vars[resolve(f, sel.X)], "trait", call.Args[1]
		case ok && n == 1 && sel.Sel.Name == "With":
			return vars[resolve(f, sel.X)], "trait", call.Args[0]
		}
		return "", "", nil
	}
	var wrappers []wrapper
	for _, f := range files {
		for _, decl := range f.file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv != nil && fn.Body != nil {
				var params []string
				for _, field := range fn.Type.Params.List {
					for _, n := range field.Names {
						params = append(params, n.Name)
					}
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					if call, ok := n.(*ast.CallExpr); ok {
						if yml, kind, arg := asked(f, call); yml != "" && slices.Contains(params, name(arg)) {
							wrappers = append(wrappers, wrapper{f.pkg, fn.Name.Name, yml, kind, slices.Index(params, name(arg)), len(params)})
						}
					}
					return true
				})
			}
		}
	}
	found := map[string][]string{}
	for _, f := range files {
		ast.Inspect(f.file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			yml, kind, arg := asked(f, call)
			for _, w := range wrappers {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && yml == "" && sel.Sel.Name == w.name && len(call.Args) == w.args &&
					(f.pkg == w.pkg || slices.ContainsFunc(f.file.Imports, func(i *ast.ImportSpec) bool { return strings.Trim(i.Path.Value, `"`) == w.pkg })) {
					yml, kind, arg = w.machine, w.kind, call.Args[w.arg]
				}
			}
			lit, ok := arg.(*ast.BasicLit)
			if yml == "" || !ok || lit.Kind != token.STRING {
				return true
			}
			asks, _ := strconv.Unquote(lit.Value)
			line := fset.Position(call.Pos()).Line
			if i := slices.IndexFunc(machines, func(s machine) bool { return s.yaml == yml }); i < 0 || !machines[i].has(kind, asks) {
				log.Fatalf("%s:%d asks %s for the %s %q, which it does not have", f.path, line, yml, kind, asks)
			}
			file, lines := f.path, []int{line}
			if templ, ok := strings.CutSuffix(f.path, "_templ.go"); ok { // the call as its .templ has it, not the generated Go
				file, lines = templ+".templ", templLines(templ+".templ", string(f.src[fset.Position(call.Pos()).Offset:fset.Position(call.End()).Offset]))
			}
			for _, l := range lines {
				link := fmt.Sprintf("[%s/%s:%d](../%s#L%d)", path.Base(path.Dir(file)), path.Base(file), l, file, l)
				if !slices.Contains(found[yml+" "+kind+" "+asks], link) {
					found[yml+" "+kind+" "+asks] = append(found[yml+" "+kind+" "+asks], link)
				}
			}
			return true
		})
	}
	return found
}

// resolve is an identifier, or a package's identifier, as its import path and name
func resolve(f goFile, x ast.Expr) string {
	switch e := x.(type) {
	case *ast.Ident:
		return f.pkg + "." + e.Name
	case *ast.SelectorExpr:
		for _, i := range f.file.Imports {
			p := strings.Trim(i.Path.Value, `"`)
			if (i.Name != nil && i.Name.Name == name(e.X)) || (i.Name == nil && path.Base(p) == name(e.X)) {
				return p + "." + e.Sel.Name
			}
		}
	}
	return ""
}

func name(x ast.Expr) string {
	if id, ok := x.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

// templLines are the lines of a .templ file that have a call as its generated Go has it, as templ copies Go as it is
func templLines(rel, call string) []int {
	src, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		log.Fatal(err)
	}
	var lines []int
	for i, line := range strings.Split(string(src), "\n") {
		if strings.Contains(line, call) {
			lines = append(lines, i+1)
		}
	}
	if len(lines) == 0 {
		log.Fatalf("%s has no %s, which its generated Go has", rel, call)
	}
	return lines
}

// has is whether the machine has the move or the trait (kind) of the name
func (s machine) has(kind, name string) bool {
	if kind == "trait" {
		_, ok := s.m.Traits[name]
		return ok
	}
	return s.m.Moves[name].To != ""
}
