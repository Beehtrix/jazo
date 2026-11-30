// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jazo.ai/platform/internal/cli"
	"jazo.ai/platform/internal/config"
)

// What a client receives (ADR 0014, D56): the installation guide, the release
// notes and two sample configurations, copied into every archive by
// scripts/release.sh. The client has the archive and nothing else: no
// repository, no make, no lab.

const (
	clientGuide = "docs/client/guide-installation.md"
	clientNotes = "docs/client/notes-de-version.md"
)

// archiveFiles are the names a client document may link to: the files that
// sit beside it in the archive.
var archiveFiles = []string{
	"LISEZMOI.md", "NOTES-DE-VERSION.md", "VERSIONS.md",
	"exemples/jazo.cloud.yaml", "exemples/jazo.local.yaml", "jazo-release.pub",
	"openapi.yaml", "LICENSE", "NOTICE",
}

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// documentationNets are the address ranges reserved for documentation
// (RFC 5737): a sample configuration names no real address.
var documentationNets = []string{"192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24"}

var ipv4Re = regexp.MustCompile(`\b[0-9]{1,3}(?:\.[0-9]{1,3}){3}\b`)

// TestClientDocs_examplesLoad loads both sample configurations with the
// loader of the CLI, and keeps every value of the lab out of the cloud one.
func TestClientDocs_examplesLoad(t *testing.T) {
	root := repoRoot(t)
	for file, profile := range map[string]config.Profile{
		"docs/client/exemples/jazo.cloud.yaml": config.ProfileCloud,
		"docs/client/exemples/jazo.local.yaml": config.ProfileLocal,
	} {
		cfg, err := config.Load(filepath.Join(root, file))
		if err != nil {
			t.Errorf("%s: %v", file, err)
			continue
		}
		if cfg.Profile != profile {
			t.Errorf("%s: profile %q, want %q", file, cfg.Profile, profile)
		}
		if cfg.Name != "jazo" {
			// The guide's commands rely on the default of --cluster.
			t.Errorf("%s: name %q, want jazo (the default of --cluster)", file, cfg.Name)
		}
	}

	cloud := readRepoFile(t, "docs/client/exemples/jazo.cloud.yaml")
	for _, lab := range []string{"jazo-lab", "jazo-groupe", ".jazo/lab", "lab/out", "lab.", "make "} {
		if strings.Contains(cloud, lab) {
			t.Errorf("jazo.cloud.yaml: contains %q, a value of the lab", lab)
		}
	}
	var nets []*net.IPNet
	for _, cidr := range documentationNets {
		_, n, err := net.ParseCIDR(cidr)
		if err != nil {
			t.Fatal(err)
		}
		nets = append(nets, n)
	}
	for _, found := range ipv4Re.FindAllString(cloud, -1) {
		ip := net.ParseIP(found)
		if ip == nil || found == "0.0.0.0" {
			continue
		}
		if !slices.ContainsFunc(nets, func(n *net.IPNet) bool { return n.Contains(ip) }) {
			t.Errorf("jazo.cloud.yaml: address %s is outside the documentation ranges %v", found, documentationNets)
		}
	}
}

var fenceRe = regexp.MustCompile("(?ms)^```[a-z]*\n(.*?)^```")

// codeLines returns the lines of the fenced code blocks of a Markdown text.
func codeLines(markdown string) []string {
	var lines []string
	for _, m := range fenceRe.FindAllStringSubmatch(markdown, -1) {
		lines = append(lines, strings.Split(m[1], "\n")...)
	}
	return lines
}

// shellFields splits a command line the way a shell would for the simple
// lines of the guide: blanks separate, single and double quotes group, an
// unquoted # starts a comment.
func shellFields(line string) []string {
	var fields []string
	var cur strings.Builder
	var quote rune
	started := false
	flush := func() {
		if started {
			fields = append(fields, cur.String())
			cur.Reset()
			started = false
		}
	}
	for _, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, started = r, true
		case r == ' ' || r == '\t':
			flush()
		case r == '#' && !started:
			return fields
		default:
			cur.WriteRune(r)
			started = true
		}
	}
	flush()
	return fields
}

// TestClientDocs_commandsExist resolves every `jazo …` line of the guide's
// code blocks against the real command tree: the command exists, its options
// exist, its arguments are accepted.
func TestClientDocs_commandsExist(t *testing.T) {
	guide := readRepoFile(t, clientGuide)
	seen := map[string]bool{}
	for _, line := range codeLines(guide) {
		fields := shellFields(line)
		if len(fields) == 0 || fields[0] != "jazo" {
			continue
		}
		root := cli.NewRootCmd("test")
		cmd, rest, err := root.Find(fields[1:])
		if err != nil {
			t.Errorf("%q: %v", line, err)
			continue
		}
		if cmd == root || !cmd.Runnable() {
			t.Errorf("%q: %q is not a command that runs", line, cmd.CommandPath())
			continue
		}
		if err := cmd.ParseFlags(rest); err != nil {
			t.Errorf("%q: %v", line, err)
			continue
		}
		if err := cmd.ValidateArgs(cmd.Flags().Args()); err != nil {
			t.Errorf("%q: %v", line, err)
			continue
		}
		seen[cmd.CommandPath()] = true
	}
	// The journey of the guide; also proves that the parser found the lines.
	for _, want := range []string{
		"jazo version", "jazo preflight", "jazo install", "jazo verify", "jazo status",
		"jazo tenant create", "jazo key create", "jazo model list", "jazo audit", "jazo upgrade",
	} {
		if !seen[want] {
			t.Errorf("%s: no code block runs %q", clientGuide, want)
		}
	}
}

var (
	repoOnlyRe = regexp.MustCompile(`\bmake\b|\./bin/|\bscripts/|\blab/|\.jazo/lab\b|\bgo (build|test|run)\b`)
	mdLinkRe   = regexp.MustCompile(`\]\(([^)\s]+)\)`)
)

// TestClientDocs_noRepoOnlyCommands keeps the client documents usable with
// the archive alone: no make, no path of the repository, no link to a file
// the archive does not hold.
func TestClientDocs_noRepoOnlyCommands(t *testing.T) {
	for _, file := range []string{clientGuide, clientNotes} {
		text := readRepoFile(t, file)
		for i, line := range strings.Split(text, "\n") {
			if m := repoOnlyRe.FindString(line); m != "" {
				t.Errorf("%s:%d: %q only exists in the repository: %s", file, i+1, m, strings.TrimSpace(line))
			}
			for _, m := range mdLinkRe.FindAllStringSubmatch(line, -1) {
				target := m[1]
				if strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "#") {
					continue
				}
				if !slices.Contains(archiveFiles, target) {
					t.Errorf("%s:%d: link to %q, which is not a file of the archive %v", file, i+1, target, archiveFiles)
				}
			}
		}
		if strings.Contains(text, "à rédiger") {
			t.Errorf("%s: still a placeholder", file)
		}
	}
}

var (
	sourceURLRe = regexp.MustCompile(`(?m)^\s*url:\s*((?:https|oci)://[^\s$]+)\s*$`)
	imageHostRe = regexp.MustCompile("`([a-z0-9-]+(?:\\.[a-z0-9-]+)+)/[A-Za-z0-9._/-]+[:@][A-Za-z0-9]")
)

// TestClientDocs_egressHosts requires the guide to name every host the
// platform pulls from at installation: chart repositories and model files
// (platform-core), image registries (VERSIONS.md). A client opens its egress
// from this list.
func TestClientDocs_egressHosts(t *testing.T) {
	root := repoRoot(t)
	hosts := map[string]string{}
	err := filepath.WalkDir(filepath.Join(root, "platform-core"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(p) != ".yaml" {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, m := range sourceURLRe.FindAllStringSubmatch(string(data), -1) {
			u, err := url.Parse(m[1])
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			hosts[u.Hostname()] = rel
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range imageHostRe.FindAllStringSubmatch(readRepoFile(t, "platform-core/VERSIONS.md"), -1) {
		hosts[m[1]] = "platform-core/VERSIONS.md"
	}
	if len(hosts) < 10 {
		t.Fatalf("only %d hosts found (%v): the patterns no longer match the sources", len(hosts), hosts)
	}
	guide := readRepoFile(t, clientGuide)
	for host, source := range hosts {
		if !strings.Contains(guide, "`"+host+"`") {
			t.Errorf("%s: host `%s` (from %s) is missing from the list of hosts reached at installation", clientGuide, host, source)
		}
	}
}

// clientMessageDirs hold the packages whose messages a client reads on its
// terminal.
var clientMessageDirs = []string{"internal/cli", "internal/config", "internal/installer", "internal/preflight", "internal/verify"}

// TestClientDocs_cliMessagesNameNoRepoCommand keeps repository-only hints
// (make targets, lab paths) out of the messages of the delivered binary.
func TestClientDocs_cliMessagesNameNoRepoCommand(t *testing.T) {
	root := repoRoot(t)
	fset := token.NewFileSet()
	checked := 0
	for _, dir := range clientMessageDirs {
		entries, err := os.ReadDir(filepath.Join(root, dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			rel := filepath.Join(dir, name)
			file, err := parser.ParseFile(fset, filepath.Join(root, rel), nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(file, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				checked++
				text, err := strconv.Unquote(lit.Value)
				if err != nil {
					return true
				}
				if m := repoOnlyRe.FindString(text); m != "" {
					t.Errorf("%s: message cites %q, which a client does not have: %q", fset.Position(lit.Pos()), m, text)
				}
				return true
			})
		}
	}
	if checked < 500 {
		t.Fatalf("only %d string literals read: the directories no longer match", checked)
	}
}
