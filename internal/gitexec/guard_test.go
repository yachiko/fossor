package gitexec

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// variablePrograms are the functions that may start a program whose name is not
// a literal, by file.
var variablePrograms = map[string]string{
	"internal/git/git.go":              "RunShellCommand", // uses Environ
	"internal/ui/mainscreen/update.go": "openSelected",    // the user's --open-cmd
}

// Git started any other way would inherit GIT_DIR and act on the repository it
// names, whatever -C says.
func TestOnlyThisPackageStartsGit(t *testing.T) {
	root := filepath.Join("..", "..")
	scanned := 0
	err := filepath.WalkDir(root, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if file != root && (strings.HasPrefix(entry.Name(), ".") || entry.Name() == "testdata" || entry.Name() == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(file) != ".go" {
			return nil
		}
		rel, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		scanned++
		if rel == "internal/gitexec/gitexec.go" {
			return nil
		}
		found, err := unsafeStarts(file, nil, variablePrograms[rel])
		for _, problem := range found {
			t.Errorf("%s:%s; use gitexec.Command, or gittest in tests", rel, problem)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned < 20 {
		t.Errorf("scanned only %d Go files; is the module root wrong?", scanned)
	}
}

// unsafeStarts lists the places in a Go file that start Git, or a program that
// may be Git, or that build a full environment themselves. The function named
// exempt may start a program whose name is not a literal.
func unsafeStarts(filename string, src any, exempt string) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	imports := make(map[string]string) // local name to import path
	for _, spec := range file.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, err
		}
		name := path.Base(importPath)
		if spec.Name != nil {
			name = spec.Name.Name
		}
		imports[name] = importPath
	}

	var problems []string
	for _, decl := range file.Decls {
		fn, _ := decl.(*ast.FuncDecl)
		exempted := fn != nil && exempt != "" && fn.Name.Name == exempt
		allowed := make(map[ast.Node]bool) // exec.Command selectors already judged
		ast.Inspect(decl, func(node ast.Node) bool {
			report := func(problem string) {
				problems = append(problems, strconv.Itoa(fset.Position(node.Pos()).Line)+": "+problem)
			}
			switch node := node.(type) {
			case *ast.CallExpr:
				program := -1
				switch qualified(node.Fun, imports) {
				case "os/exec.Command":
					program = 0
				case "os/exec.CommandContext":
					program = 1
				}
				if program < 0 || program >= len(node.Args) {
					return true
				}
				allowed[node.Fun] = true
				literal, ok := node.Args[program].(*ast.BasicLit)
				if !ok {
					if !exempted {
						report("starts a program that may be git")
					}
					return true
				}
				name, err := strconv.Unquote(literal.Value)
				if err != nil || strings.TrimSuffix(path.Base(filepath.ToSlash(name)), ".exe") == "git" {
					report("starts git")
				}
			case *ast.SelectorExpr:
				switch name := qualified(node, imports); name {
				case "os/exec.Command", "os/exec.CommandContext":
					if !allowed[node] {
						report("uses " + name + " as a value")
					}
				case "os.StartProcess", "syscall.Exec", "syscall.ForkExec", "syscall.StartProcess", "os.Environ":
					report("uses " + name)
				}
			case *ast.CompositeLit:
				if qualified(node.Type, imports) == "os/exec.Cmd" {
					report("builds an exec.Cmd")
				}
			}
			return true
		})
	}
	return problems, nil
}

// qualified returns "import/path.Name" for a selector on an imported package.
func qualified(expr ast.Expr, imports map[string]string) string {
	selector, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	pkg, ok := selector.X.(*ast.Ident)
	if !ok || imports[pkg.Name] == "" {
		return ""
	}
	return imports[pkg.Name] + "." + selector.Sel.Name
}

func TestUnsafeStartsAreDetected(t *testing.T) {
	for body, want := range map[string][]string{
		`exec.Command("git", "status")`:                 {"5: starts git"},
		`exec.CommandContext(ctx, "git")`:               {"5: starts git"},
		`exec.Command("/usr/bin/git")`:                  {"5: starts git"},
		`exec.Command(args[0], args[1:]...)`:            {"5: starts a program that may be git"},
		`start := exec.Command; start("git")`:           {"5: uses os/exec.Command as a value"},
		`_ = &exec.Cmd{Path: "/usr/bin/git"}`:           {"5: builds an exec.Cmd"},
		`cmd.Env = append(os.Environ(), "A=b")`:         {"5: uses os.Environ"},
		`exec.Command("lsof"); exec.LookPath("git")`:    nil,
		`gitexec.Command(ctx, "status"); os.Getenv("")`: nil,
	} {
		src := "package p\nimport \"os\"\nimport \"os/exec\"\nfunc f() {\n" + body + "\n}\n"
		got, err := unsafeStarts("p.go", src, "")
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: problems = %q, %v; want %q", body, got, err, want)
		}
	}
	aliased := "package p\nimport run \"os/exec\"\nfunc f() { run.Command(\"git\") }\nfunc g() { run.Command(name) }\n"
	if got, err := unsafeStarts("p.go", aliased, "g"); err != nil || !slices.Equal(got, []string{"3: starts git"}) {
		t.Errorf("aliased import: problems = %q, %v", got, err)
	}
}
