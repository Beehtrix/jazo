// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// closedImports are the import paths of the API/console part (ADR 0011). Since
// ADR 0015 it is AGPL-3.0 like the rest, but it stays removable in one piece
// so that a separate edition remains possible: neither
// they nor anything below them may be imported from open code.
var closedImports = []string{
	"jazo.ai/platform/internal/api",
	"jazo.ai/platform/cmd/jazo-api",
	"jazo.ai/platform/cmd/jazo-api-dev",
}

// closedDirs are the repository directories of the closed part; the Go files
// below them may import each other and the open code.
var closedDirs = []string{"cmd/jazo-api", "cmd/jazo-api-dev", "internal/api", "console"}

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func inDir(rel, dir string) bool { return rel == dir || strings.HasPrefix(rel, dir+"/") }

func isClosed(importPath string) bool {
	for _, c := range closedImports {
		if importPath == c || strings.HasPrefix(importPath, c+"/") {
			return true
		}
	}
	return false
}

// TestBoundary_openCodeDoesNotImportClosed parses every Go file outside the
// closed directories and fails on any import of the closed part. The
// internal/apiimage package (the embedded binary, no Go import) stays allowed.
func TestBoundary_openCodeDoesNotImportClosed(t *testing.T) {
	root := repoRoot(t)
	fset := token.NewFileSet()
	checked := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".superpowers", "node_modules", "graphify-out":
				return filepath.SkipDir
			}
			for _, c := range closedDirs {
				if rel == c {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			t.Errorf("%s: %v", rel, err)
			return nil
		}
		checked++
		for _, imp := range f.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err == nil && isClosed(path) {
				t.Errorf("%s imports %s: open code must not import the closed part (ADR 0011)", rel, path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no Go file checked")
	}
}

// TestBoundary_apiImageReferencedOnlyByProductAPI checks that the name of the
// API image variable appears in platform-core only under product/api/: the
// closed part is one Kustomization that can be removed whole.
func TestBoundary_apiImageReferencedOnlyByProductAPI(t *testing.T) {
	root := repoRoot(t)
	err := filepath.WalkDir(filepath.Join(root, "platform-core"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if inDir(rel, "platform-core/product/api") {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), "JAZO_API_IMAGE") {
			t.Errorf("%s names JAZO_API_IMAGE: only platform-core/product/api/ may (ADR 0011)", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestBoundary_authtestOnlyImportedFromTests: internal/api/auth/authtest signs
// tokens that a verifier pointed at it accepts; no production file may import it.
func TestBoundary_authtestOnlyImportedFromTests(t *testing.T) {
	root := repoRoot(t)
	const authtest = "jazo.ai/platform/internal/api/auth/authtest"
	fset := token.NewFileSet()
	checked := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".superpowers", "node_modules", "graphify-out":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || inDir(rel, "internal/api/auth/authtest") {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			t.Errorf("%s: %v", rel, err)
			return nil
		}
		checked++
		for _, imp := range f.Imports {
			if path, err := strconv.Unquote(imp.Path.Value); err == nil && (path == authtest || strings.HasPrefix(path, authtest+"/")) {
				t.Errorf("%s imports %s: test support, only _test.go files may", rel, path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no Go file checked")
	}
}

// devOnly are the import paths of the development server and its fake issuer
// (D42): never shipped.
var devOnly = []string{
	"jazo.ai/platform/cmd/jazo-api-dev",
	"jazo.ai/platform/internal/api/auth/fakeissuer",
}

// devImporters are the directories whose non-test files may import devOnly.
var devImporters = []string{"cmd/jazo-api-dev", "internal/api/auth/fakeissuer", "internal/api/auth/authtest"}

func isDevOnly(importPath string) bool {
	for _, d := range devOnly {
		if importPath == d || strings.HasPrefix(importPath, d+"/") {
			return true
		}
	}
	return false
}

// TestBoundary_devServerNotShipped: cmd/jazo-api-dev and fakeissuer are
// imported only by themselves, authtest and _test.go files; the shipped
// binaries (jazo-api, the CLI that embeds it) do not depend on them nor on the
// test fakes; no Makefile recipe builds them into internal/apiimage, and the
// recipes that write there build ./cmd/jazo-api only.
func TestBoundary_devServerNotShipped(t *testing.T) {
	root := repoRoot(t)
	fset := token.NewFileSet()
	checked := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".superpowers", ".tools", "node_modules", "graphify-out":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		for _, dir := range devImporters {
			if inDir(rel, dir) {
				return nil
			}
		}
		f, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			t.Errorf("%s: %v", rel, err)
			return nil
		}
		checked++
		for _, imp := range f.Imports {
			if path, err := strconv.Unquote(imp.Path.Value); err == nil && isDevOnly(path) {
				t.Errorf("%s imports %s: development support (D42), only jazo-api-dev, authtest and _test.go files may", rel, path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no Go file checked")
	}

	// The dependencies of what is shipped, as the compiler sees them.
	cmd := exec.Command("go", "list", "-deps", "./cmd/jazo-api", "./cmd/jazo")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -deps: %v", err)
	}
	forbidden := append(slices.Clone(devOnly), "jazo.ai/platform/internal/api/apitest", "jazo.ai/platform/internal/api/auth/authtest")
	for _, dep := range strings.Fields(string(out)) {
		for _, f := range forbidden {
			if dep == f || strings.HasPrefix(dep, f+"/") {
				t.Errorf("a shipped binary (jazo-api or jazo) depends on %s", dep)
			}
		}
	}

	for _, line := range makeRecipes(t, root) {
		intoImage := strings.Contains(line, "$(API_BIN_DIR)") || strings.Contains(line, "internal/apiimage")
		dev := strings.Contains(line, "jazo-api-dev") || strings.Contains(line, "fakeissuer") || strings.Contains(line, "$(DEV_BIN)")
		if intoImage && dev {
			t.Errorf("Makefile recipe puts the development server under internal/apiimage: %s", line)
		}
		if intoImage && strings.Contains(line, "go build") && !regexp.MustCompile(`\./cmd/jazo-api(\s|;|$)`).MatchString(line) {
			t.Errorf("Makefile recipe builds into internal/apiimage something other than ./cmd/jazo-api: %s", line)
		}
	}
}

// makeRecipes returns the recipe lines of the Makefile, continuation lines
// joined.
func makeRecipes(t *testing.T, root string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	cur, inRecipe := "", false
	for _, l := range strings.Split(string(data), "\n") {
		switch {
		case inRecipe:
			cur += " " + strings.TrimSpace(l)
		case strings.HasPrefix(l, "\t"):
			cur = strings.TrimSpace(l)
		default:
			continue
		}
		inRecipe = strings.HasSuffix(l, "\\")
		if !inRecipe {
			out = append(out, cur)
		}
	}
	if len(out) == 0 {
		t.Fatal("no recipe found in the Makefile")
	}
	return out
}

// jazoAPIFlags is the closed list of the options of jazo-api: none of them
// disables or replaces the verification of tokens (D42).
var jazoAPIFlags = []string{
	"audience", "authorized-party", "bind-address", "catalog-file", "cost-currency",
	"grafana-url", "issuer-url", "jwks-url", "loki-url", "prometheus-url",
}

// TestJazoAPI_hasNoFakeFlag: the options declared by cmd/jazo-api are exactly
// jazoAPIFlags, it reads no environment variable (os or syscall) and imports
// flag, os and syscall under their own names (no hidden switch). The options
// really registered are compared too, by TestRegisterFlags_closedList in
// cmd/jazo-api (flag.CommandLine.VisitAll).
func TestJazoAPI_hasNoFakeFlag(t *testing.T) {
	root := repoRoot(t)
	dir := filepath.Join(root, "cmd", "jazo-api")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var got []string
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		// A renamed import would hide the calls from the checks below.
		for _, imp := range f.Imports {
			if path, _ := strconv.Unquote(imp.Path.Value); (path == "flag" || path == "os" || path == "syscall") && imp.Name != nil {
				t.Errorf("%s: import of %s renamed %s: import it under its own name", e.Name(), path, imp.Name.Name)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			switch {
			case (pkg.Name == "os" || pkg.Name == "syscall") && (sel.Sel.Name == "Getenv" || sel.Sel.Name == "LookupEnv" || sel.Sel.Name == "Environ"):
				t.Errorf("%s: %s.%s: jazo-api takes its configuration from its options only", e.Name(), pkg.Name, sel.Sel.Name)
			case pkg.Name == "flag" && (sel.Sel.Name == "Var" || sel.Sel.Name == "Func" || sel.Sel.Name == "BoolFunc" || sel.Sel.Name == "TextVar"):
				t.Errorf("%s: flag.%s: declare options with flag.<Type> so that this test sees them", e.Name(), sel.Sel.Name)
			case pkg.Name == "flag" && len(call.Args) >= 2:
				arg := call.Args[0]
				if strings.HasSuffix(sel.Sel.Name, "Var") {
					arg = call.Args[1]
				}
				lit, ok := arg.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Errorf("%s: flag.%s with a name that is not a literal", e.Name(), sel.Sel.Name)
					return true
				}
				name, _ := strconv.Unquote(lit.Value)
				got = append(got, name)
			}
			return true
		})
	}
	slices.Sort(got)
	if !slices.Equal(got, jazoAPIFlags) {
		t.Errorf("options of jazo-api: %v, want exactly %v (a new option needs this list, and never a fake or no-auth switch)", got, jazoAPIFlags)
	}
}
