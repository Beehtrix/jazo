// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// The console (ADR 0012) is read as files: test/policy imports nothing from
// the closed part.

// consolePackage is the part of console/package.json the policy reads.
type consolePackage struct {
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
	Engines         map[string]string `json:"engines"`
}

// refusedPackageKeys declare or rewrite dependencies outside dependencies and
// devDependencies: each would escape the exact versions and the closed list
// of D35 (npm installs an optional dependency, an override replaces a
// version of the lock).
var refusedPackageKeys = []string{
	"optionalDependencies", "peerDependencies", "peerDependenciesMeta",
	"bundleDependencies", "bundledDependencies", "overrides", "resolutions", "workspaces",
}

// runtimeDeps is the closed list of runtime dependencies (D35).
var runtimeDeps = []string{"next", "oidc-client-ts", "react", "react-dom"}

func readConsoleFile(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "console", name))
	if err != nil {
		t.Fatalf("read console/%s: %v", name, err)
	}
	return data
}

var semverExact = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// consolePackageProblems lists what the policy refuses in a package.json:
// a key that declares dependencies elsewhere than dependencies and
// devDependencies, a version that is not exact, a version without its row
// "| `name` | `version` |" in VERSIONS.md (doc), a runtime dependency
// outside the closed list of D35.
func consolePackageProblems(data []byte, doc string) []string {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return []string{"not a JSON object: " + err.Error()}
	}
	var out []string
	for _, k := range refusedPackageKeys {
		if _, ok := raw[k]; ok {
			out = append(out, fmt.Sprintf("key %q declares dependencies outside dependencies and devDependencies", k))
		}
	}
	var p consolePackage
	if err := json.Unmarshal(data, &p); err != nil {
		return append(out, "dependencies are not maps of strings: "+err.Error())
	}
	if len(p.Dependencies) == 0 || len(p.DevDependencies) == 0 {
		out = append(out, "no dependencies or devDependencies read")
	}
	for _, deps := range []map[string]string{p.Dependencies, p.DevDependencies} {
		for name, v := range deps {
			if !semverExact.MatchString(v) {
				out = append(out, fmt.Sprintf("%s %q is not an exact version", name, v))
			} else if row := "| `" + name + "` | `" + v + "` |"; !strings.Contains(doc, row) {
				out = append(out, fmt.Sprintf("VERSIONS.md has no row %q", row))
			}
		}
	}
	got := make([]string, 0, len(p.Dependencies))
	for name := range p.Dependencies {
		got = append(got, name)
	}
	sort.Strings(got)
	if !slices.Equal(got, runtimeDeps) {
		out = append(out, fmt.Sprintf("dependencies %v, want exactly %v (D35)", got, runtimeDeps))
	}
	sort.Strings(out)
	return out
}

// TestConsoleDeps_exactAndPinned: every version of console/package.json is
// exact (no range, no tag) and listed in platform-core/VERSIONS.md as
// "| `name` | `version` |", no other key declares dependencies, and the
// runtime list is closed (consolePackageProblems); so is the Node.js of
// console/.node-version, which scripts/node-toolchain.sh and the engines
// field repeat.
func TestConsoleDeps_exactAndPinned(t *testing.T) {
	data := readConsoleFile(t, "package.json")
	doc := versionsDoc(t)
	for _, p := range consolePackageProblems(data, doc) {
		t.Errorf("console/package.json: %s", p)
	}
	var p consolePackage
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatal(err)
	}
	node := strings.TrimSpace(string(readConsoleFile(t, ".node-version")))
	if !semverExact.MatchString(node) {
		t.Errorf("console/.node-version %q is not an exact version", node)
	}
	if row := "| `node` | `" + node + "` |"; !strings.Contains(doc, row) {
		t.Errorf("VERSIONS.md has no row %q", row)
	}
	if p.Engines["node"] != node {
		t.Errorf("console/package.json: engines.node %q, want %q (console/.node-version)", p.Engines["node"], node)
	}
	script, err := os.ReadFile(filepath.Join(repoRoot(t), "scripts", "node-toolchain.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), `version="`+node+`"`) {
		t.Errorf("scripts/node-toolchain.sh does not pin Node.js %s", node)
	}
}

// TestConsoleDeps_runtimeClosedList: the runtime dependencies of
// console/package.json are exactly the closed list of D35; anything else
// needs a decision.
func TestConsoleDeps_runtimeClosedList(t *testing.T) {
	var p consolePackage
	if err := json.Unmarshal(readConsoleFile(t, "package.json"), &p); err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(p.Dependencies))
	for name := range p.Dependencies {
		got = append(got, name)
	}
	sort.Strings(got)
	if !slices.Equal(got, runtimeDeps) {
		t.Errorf("console/package.json dependencies %v, want exactly %v (D35)", got, runtimeDeps)
	}
}

// TestConsolePackageProblems_refuses proves the package.json check on
// in-memory files: each refused key, a range, a tag and an extra runtime
// dependency are reported; the accepted file is not.
func TestConsolePackageProblems_refuses(t *testing.T) {
	const doc = "| `next` | `16.4.6` |\n| `react` | `19.3.1` |\n| `react-dom` | `19.3.1` |\n| `oidc-client-ts` | `3.5.0` |\n| `vitest` | `5.1.0` |\n| `left-pad` | `1.3.0` |\n"
	const deps = `"dependencies":{"next":"16.4.6","oidc-client-ts":"3.5.0","react":"19.3.1","react-dom":"19.3.1"}`
	const dev = `"devDependencies":{"vitest":"5.1.0"}`
	if p := consolePackageProblems([]byte("{"+deps+","+dev+"}"), doc); len(p) != 0 {
		t.Fatalf("accepted package.json reported: %v", p)
	}
	cases := map[string]string{
		"caret range":   `{"dependencies":{"next":"^16.4.6","oidc-client-ts":"3.5.0","react":"19.3.1","react-dom":"19.3.1"},` + dev + `}`,
		"tilde range":   `{` + deps + `,"devDependencies":{"vitest":"~5.1.0"}}`,
		"latest tag":    `{` + deps + `,"devDependencies":{"vitest":"latest"}}`,
		"extra runtime": `{"dependencies":{"next":"16.4.6","oidc-client-ts":"3.5.0","react":"19.3.1","react-dom":"19.3.1","left-pad":"1.3.0"},` + dev + `}`,
		"missing row":   `{` + deps + `,"devDependencies":{"vitest":"5.1.1"}}`,
	}
	for _, k := range refusedPackageKeys {
		cases[k] = `{` + deps + `,` + dev + `,"` + k + `":{"left-pad":"1.3.0"}}`
	}
	for name, data := range cases {
		if p := consolePackageProblems([]byte(data), doc); len(p) == 0 {
			t.Errorf("%s: no problem reported for %s", name, data)
		}
	}
}

// lockEntry is the part of a package-lock.json entry the policy reads.
type lockEntry struct {
	Resolved  string `json:"resolved"`
	Integrity string `json:"integrity"`
	Link      bool   `json:"link"`
	InBundle  bool   `json:"inBundle"`
}

// consoleLockProblems lists the entries of a package-lock.json that do not
// come from the public npm registry with a sha512 integrity sum, and returns
// the number of entries checked. A bundled entry has neither: it comes inside
// the tarball of its parent, so it is accepted only below a parent
// (node_modules/<parent>/node_modules/…) that is itself a checked entry, not
// bundled.
func consoleLockProblems(data []byte) (problems []string, checked int) {
	var lock struct {
		LockfileVersion int                  `json:"lockfileVersion"`
		Packages        map[string]lockEntry `json:"packages"`
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		return []string{"not a lock file: " + err.Error()}, 0
	}
	if lock.LockfileVersion != 3 {
		problems = append(problems, fmt.Sprintf("lockfileVersion %d, want 3", lock.LockfileVersion))
	}
	for key, pkg := range lock.Packages {
		if key == "" {
			continue
		}
		if pkg.InBundle {
			i := strings.LastIndex(key, "/node_modules/")
			parent, ok := lock.Packages[key[:max(i, 0)]]
			if !strings.HasPrefix(key, "node_modules/") || i <= 0 || !ok || parent.InBundle || parent.Link {
				problems = append(problems, key+": bundled entry without a checked, unbundled parent")
			}
			continue
		}
		checked++
		if pkg.Link {
			problems = append(problems, key+": linked package, want a registry package")
			continue
		}
		if !strings.HasPrefix(pkg.Resolved, "https://registry.npmjs.org/") {
			problems = append(problems, fmt.Sprintf("%s: resolved %q, want https://registry.npmjs.org/…", key, pkg.Resolved))
		}
		if !strings.HasPrefix(pkg.Integrity, "sha512-") {
			problems = append(problems, fmt.Sprintf("%s: integrity %q, want a sha512 sum", key, pkg.Integrity))
		}
	}
	sort.Strings(problems)
	return problems, checked
}

// TestConsoleLock_registryAndIntegrity: package-lock.json only references the
// public npm registry, each package with an integrity sum (npm ci checks it).
func TestConsoleLock_registryAndIntegrity(t *testing.T) {
	problems, n := consoleLockProblems(readConsoleFile(t, "package-lock.json"))
	for _, p := range problems {
		t.Errorf("console/package-lock.json: %s", p)
	}
	if n == 0 {
		t.Fatal("console/package-lock.json lists no package")
	}
}

// TestConsoleLockProblems_bundled proves the bundled-entry rule on in-memory
// locks.
func TestConsoleLockProblems_bundled(t *testing.T) {
	const ok = `"node_modules/p":{"resolved":"https://registry.npmjs.org/p/-/p-1.0.0.tgz","integrity":"sha512-x"}`
	for name, c := range map[string]struct {
		lock string
		bad  bool
	}{
		"bundled below a checked parent": {`{"lockfileVersion":3,"packages":{"":{},` + ok + `,"node_modules/p/node_modules/b":{"inBundle":true}}}`, false},
		"top-level bundled":              {`{"lockfileVersion":3,"packages":{"":{},` + ok + `,"node_modules/b":{"inBundle":true}}}`, true},
		"bundled without its parent":     {`{"lockfileVersion":3,"packages":{"":{},` + ok + `,"node_modules/q/node_modules/b":{"inBundle":true}}}`, true},
		"bundled below a bundled parent": {`{"lockfileVersion":3,"packages":{"":{},` + ok + `,"node_modules/p/node_modules/b":{"inBundle":true},"node_modules/p/node_modules/b/node_modules/c":{"inBundle":true}}}`, true},
		"outside node_modules":           {`{"lockfileVersion":3,"packages":{"":{},` + ok + `,"x/node_modules/b":{"inBundle":true}}}`, true},
		"other registry":                 {`{"lockfileVersion":3,"packages":{"":{},"node_modules/p":{"resolved":"https://evil.test/p.tgz","integrity":"sha512-x"}}}`, true},
		"no integrity":                   {`{"lockfileVersion":3,"packages":{"":{},"node_modules/p":{"resolved":"https://registry.npmjs.org/p/-/p-1.0.0.tgz"}}}`, true},
	} {
		problems, _ := consoleLockProblems([]byte(c.lock))
		if c.bad != (len(problems) > 0) {
			t.Errorf("%s: problems %v, want refused=%v", name, problems, c.bad)
		}
	}
}

// forbiddenInConsole are the APIs the console code never uses (Global
// Constraints of J3c): the browser storage, HTML built from strings, a remote
// font and any literal address (the console only talks to the addresses of
// /console-config.json).
var forbiddenInConsole = []*regexp.Regexp{
	regexp.MustCompile(`dangerouslySetInnerHTML`),
	regexp.MustCompile(`innerHTML`),
	regexp.MustCompile(`localStorage`),
	regexp.MustCompile(`indexedDB`),
	regexp.MustCompile(`document\.cookie`),
	regexp.MustCompile(`next/font/google`),
	regexp.MustCompile(`https?://`),
}

func isConsoleTestFile(name string) bool {
	for _, suffix := range []string{".test.ts", ".test.tsx", ".spec.ts", ".spec.tsx"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// TestConsoleSource_noForbiddenAPI scans console/src, test files aside.
func TestConsoleSource_noForbiddenAPI(t *testing.T) {
	root := filepath.Join(repoRoot(t), "console", "src")
	checked := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || isConsoleTestFile(d.Name()) {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		checked++
		rel, _ := filepath.Rel(repoRoot(t), p)
		for i, line := range strings.Split(string(data), "\n") {
			for _, re := range forbiddenInConsole {
				if re.MatchString(line) {
					t.Errorf("%s:%d: %q is forbidden in the console code (ADR 0012)", filepath.ToSlash(rel), i+1, re.String())
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no file checked under console/src")
	}
}

// storageRules are the ESLint rules of console/eslint.config.mjs that guard
// the browser storage (their entries carry `message: storage`).
var storageRules = []string{"no-restricted-globals", "no-restricted-properties"}

// eslintDirectiveRE finds an ESLint directive comment: a disable (whole file,
// line or next line) or an inline configuration (`/* eslint rule: off */`),
// with its rule list (empty for a bare disable, which turns every rule off).
var eslintDirectiveRE = regexp.MustCompile(`(?://|/\*)\s*(eslint-disable(?:-next-line|-line)?|eslint)(?:\s+([^*\n]*?))?\s*(?:\*/|$)`)

// storageDirective reports whether line holds an ESLint directive that would
// turn off a storage rule: a bare disable, or a disable or inline
// configuration naming one of storageRules.
func storageDirective(line string) bool {
	for _, m := range eslintDirectiveRE.FindAllStringSubmatch(line, -1) {
		kind, rules := m[1], m[2]
		// The text after "--" is a description, not a rule.
		if i := strings.Index(rules, "--"); i >= 0 {
			rules = rules[:i]
		}
		rules = strings.TrimSpace(rules)
		if kind != "eslint" && rules == "" {
			return true
		}
		for _, r := range storageRules {
			if regexp.MustCompile(`(?:^|[\s,])` + regexp.QuoteMeta(r) + `(?:$|[\s,:])`).MatchString(rules) {
				return true
			}
		}
	}
	return false
}

// commentRE finds the comments of a source file: line comments and whole
// block comments, over several lines (a "//" inside a string may be taken
// for a comment: it never starts with eslint).
var commentRE = regexp.MustCompile(`//[^\n]*|/\*[\s\S]*?\*/`)

var spacesRE = regexp.MustCompile(`\s+`)

// storageDirectiveLines gives the lines (from 1) where a comment of src
// starts that turns off a storage rule (storageDirective), a block comment
// being read whole.
func storageDirectiveLines(src string) []int {
	var lines []int
	for _, m := range commentRE.FindAllStringIndex(src, -1) {
		if storageDirective(spacesRE.ReplaceAllString(src[m[0]:m[1]], " ")) {
			lines = append(lines, strings.Count(src[:m[0]], "\n")+1)
		}
	}
	return lines
}

func TestStorageDirective_matches(t *testing.T) {
	refused := []string{
		"// eslint-disable-next-line no-restricted-globals -- PKCE",
		"// eslint-disable-next-line no-restricted-properties",
		"window.sessionStorage; // eslint-disable-line no-restricted-properties",
		"/* eslint-disable no-restricted-properties */",
		"/* eslint-disable react/no-danger, no-restricted-globals */",
		"// eslint-disable-next-line",
		"/* eslint-disable */",
		"// eslint-disable-line -- why",
		"/* eslint no-restricted-globals: off */",
		"/* eslint no-restricted-properties: 0 */",
		"/* eslint react/no-danger: off, no-restricted-properties: [\"off\"] */",
	}
	for _, l := range refused {
		if !storageDirective(l) {
			t.Errorf("not refused: %q", l)
		}
	}
	allowed := []string{
		"// eslint-disable-next-line react/no-danger",
		"/* eslint-disable @typescript-eslint/no-explicit-any */",
		"/* eslint react/no-danger: off */",
		"// no-restricted-properties is a rule name in a comment",
		"const s = \"eslint\";",
	}
	for _, l := range allowed {
		if storageDirective(l) {
			t.Errorf("refused: %q", l)
		}
	}
}

func TestStorageDirectiveLines_blockComments(t *testing.T) {
	src := "const a = 1;\n/* eslint\n   no-restricted-globals: off */\nconst b = \"https://x/y\";\n/*\n * eslint-disable no-restricted-properties\n */\n// eslint-disable-next-line react/no-danger\n/* an ordinary\n   comment */\n"
	got := storageDirectiveLines(src)
	// The block of line 5 is not a directive for ESLint either: its text
	// starts with "*", not with "eslint".
	if want := []int{2}; !slices.Equal(got, want) {
		t.Fatalf("storageDirectiveLines = %v, want %v", got, want)
	}
}

// TestStorageRules_matchConfig: storageRules lists exactly the rules of the
// ESLint configuration that guard the storage, so a new one is not missed.
func TestStorageRules_matchConfig(t *testing.T) {
	cfg := string(readConsoleFile(t, "eslint.config.mjs"))
	ruleRE := regexp.MustCompile(`(?m)^\s*"([a-z@/-]+)":\s*\[`)
	idx := ruleRE.FindAllStringSubmatchIndex(cfg, -1)
	var guarding []string
	for i, m := range idx {
		end := len(cfg)
		if i+1 < len(idx) {
			end = idx[i+1][0]
		}
		if strings.Contains(cfg[m[0]:end], "message: storage") {
			guarding = append(guarding, cfg[m[2]:m[3]])
		}
	}
	sort.Strings(guarding)
	want := slices.Clone(storageRules)
	sort.Strings(want)
	if !slices.Equal(guarding, want) {
		t.Fatalf("rules guarding the storage in eslint.config.mjs = %v, storageRules = %v", guarding, want)
	}
}

// TestConsoleSource_storageDisableOnlyInAuth: the only door to the session
// storage (PKCE state and redirect timestamps, D36) is in console/src/auth;
// no other file of console/src or console/e2e may switch a storage rule off.
func TestConsoleSource_storageDisableOnlyInAuth(t *testing.T) {
	root := repoRoot(t)
	allowed := filepath.Join(root, "console", "src", "auth") + string(filepath.Separator)
	checked := 0
	for _, dir := range []string{filepath.Join(root, "console", "src"), filepath.Join(root, "console", "e2e")} {
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			checked++
			if strings.HasPrefix(p, allowed) {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			for _, n := range storageDirectiveLines(string(data)) {
				t.Errorf("%s:%d: ESLint directive turning off a storage rule (%s) outside console/src/auth (D36)", filepath.ToSlash(rel), n, strings.Join(storageRules, ", "))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if checked == 0 {
		t.Fatal("no file checked under console/src and console/e2e")
	}
}

// makeRule returns the prerequisites and the recipe lines of the Makefile
// target name.
func makeRule(t *testing.T, name string) (prereqs []string, recipe []string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	for i, l := range lines {
		if p, ok := strings.CutPrefix(l, name+":"); ok && !strings.HasPrefix(p, "=") {
			for _, r := range lines[i+1:] {
				if !strings.HasPrefix(r, "\t") {
					break
				}
				recipe = append(recipe, strings.TrimSpace(r))
			}
			return strings.Fields(p), recipe
		}
	}
	t.Fatalf("Makefile: no target %s", name)
	return nil, nil
}

// TestConsoleBrowserConfigs_apart: make test-console (D41, against
// jazo-api-dev) runs console/e2e only, never the journey of make e2e
// (console/e2e-cluster, its own configuration), which runs against the
// cluster with the passwords of real users in its environment: no trace,
// video or screenshot, the list reporter, and no snapshot of the page when a
// failed test closes its context (PLAYWRIGHT_NO_COPY_PROMPT). That setting
// does not cover the ARIA snapshot a failed assertion on a locator writes
// into error-context.md: the journey avoids such assertions while a page
// holds a secret (console/e2e-cluster/fixtures.ts), and c10_console_browser
// removes the results folder before and after the run. make e2e has
// Chromium (console-browsers) before it starts.
func TestConsoleBrowserConfigs_apart(t *testing.T) {
	local := string(readConsoleFile(t, "playwright.config.ts"))
	if !strings.Contains(local, `testDir: "e2e",`) || strings.Contains(local, "e2e-cluster") {
		t.Errorf("console/playwright.config.ts: want testDir \"e2e\" and nothing of e2e-cluster")
	}
	cluster := string(readConsoleFile(t, "playwright.cluster.config.ts"))
	for _, want := range []string{
		`testDir: "e2e-cluster",`, `reporter: "list",`, `trace: "off",`, `video: "off",`, `screenshot: "off",`,
		`process.env.PLAYWRIGHT_NO_COPY_PROMPT = "1";`, `outputDir: "test-results-cluster",`,
	} {
		if !strings.Contains(cluster, want) {
			t.Errorf("console/playwright.cluster.config.ts: want %s", want)
		}
	}
	if strings.Contains(cluster, "webServer") {
		t.Error("console/playwright.cluster.config.ts: no webServer (the console is the one of the cluster)")
	}
	_, recipe := makeRule(t, "test-console")
	if len(recipe) != 1 || !strings.HasSuffix(recipe[0], "npx --no-install playwright test") {
		t.Errorf("Makefile test-console: want the one recipe line ending in `npx --no-install playwright test` (playwright.config.ts, console/e2e); got %q", recipe)
	}
	prereqs, _ := makeRule(t, "e2e")
	if !slices.Contains(prereqs, "console-browsers") {
		t.Errorf("Makefile e2e: prerequisites %q, want console-browsers (Chromium of the journey c10)", prereqs)
	}
	vitest := string(readConsoleFile(t, "vitest.config.ts"))
	if !strings.Contains(vitest, `include: ["src/**/*.test.{ts,tsx}"]`) {
		t.Error("console/vitest.config.ts: want the tests of src only")
	}
	ignore, err := os.ReadFile(filepath.Join(repoRoot(t), ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ignore), "console/test-results-cluster/") {
		t.Error(".gitignore: want console/test-results-cluster/ (results of the journey of make e2e)")
	}
}
