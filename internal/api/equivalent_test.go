// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"jazo.ai/platform/internal/cli"
)

// shellWords splits the equivalent (minus its leading `jazo`) the way a POSIX
// shell does, by letting /bin/sh print the argv it would have built, one
// NUL-terminated word each. Nothing is executed but printf.
func shellWords(t *testing.T, line string) []string {
	t.Helper()
	rest, ok := strings.CutPrefix(line, "jazo ")
	if !ok {
		t.Fatalf("equivalent %q does not start with `jazo `", line)
	}
	out, err := exec.Command("/bin/sh", "-c", `printf "%s\0" `+rest).Output()
	if err != nil {
		t.Fatalf("/bin/sh on %q: %v", rest, err)
	}
	words := strings.Split(string(out), "\x00")
	return words[:len(words)-1]
}

// parseWithCobra finds the command of argv in the real command tree and
// parses its flags, as `jazo` would; it fails on an unknown command, an
// unknown flag or a wrong number of arguments. It runs nothing.
func parseWithCobra(argv []string) (*cobra.Command, error) {
	root := cli.NewRootCmd("test")
	root.SetErr(io.Discard)
	root.SetOut(io.Discard)
	cmd, rest, err := root.Find(argv)
	if err != nil {
		return nil, err
	}
	if cmd == root || !cmd.Runnable() {
		return nil, os.ErrNotExist
	}
	cmd.SetErr(io.Discard)
	if err := cmd.ParseFlags(rest); err != nil {
		return nil, err
	}
	if cmd.Args != nil {
		if err := cmd.Args(cmd, cmd.Flags().Args()); err != nil {
			return nil, err
		}
	}
	return cmd, nil
}

type equivCase struct {
	name  string
	eq    Equivalent
	path  string            // the command path, e.g. "tenant create"
	args  []string          // positional arguments
	flags map[string]string // flag -> value (string form)
}

func equivCases() []equivCase {
	return []equivCase{
		{"tenant create", equivTenantCreate(tenantCreateBody{Name: "acme", DisplayName: "Acme Corp", GPUQuota: "0.5", TokenQuotaPerMonth: 5000, AllowedModels: []string{"m1", "acme/m2"}}),
			"tenant create", []string{"acme"}, map[string]string{"display-name": "Acme Corp", "gpu-quota": "0.5", "token-quota": "5000", "models": "[m1,acme/m2]"}},
		{"tenant create minimal", equivTenantCreate(tenantCreateBody{Name: "acme"}), "tenant create", []string{"acme"}, nil},
		{"tenant delete", equivTenantDelete("acme"), "tenant delete", []string{"acme"}, map[string]string{"yes": "true"}},
		{"model deploy shared", equivModelDeploy("bge-m3", "bge-m3", "", "", 0, 1, 1), "model deploy", []string{"bge-m3"},
			map[string]string{"name": "bge-m3", "shared": "true", "min": "1", "max": "1"}},
		{"model deploy dedicated fraction", equivModelDeploy("qwen2.5-7b-instruct-awq", "half", "acme", "0.5", 0, 1, 3), "model deploy", []string{"qwen2.5-7b-instruct-awq"},
			map[string]string{"name": "half", "tenant": "acme", "gpu-fraction": "0.5", "min": "1", "max": "3"}},
		{"model deploy count", equivModelDeploy("qwen2.5-7b-instruct-awq", "two", "acme", "", 2, 2, 2), "model deploy", []string{"qwen2.5-7b-instruct-awq"},
			map[string]string{"name": "two", "tenant": "acme", "gpu-count": "2", "min": "2", "max": "2"}},
		{"model delete shared", equivModelDelete("m", ""), "model delete", []string{"m"}, map[string]string{"shared": "true"}},
		{"key create", equivKeyCreate("ci", "acme"), "key create", []string{"ci"}, map[string]string{"tenant": "acme"}},
		{"key revoke", equivKeyRevoke("ci", "acme"), "key revoke", []string{"ci"}, map[string]string{"tenant": "acme"}},
		{"model delete dedicated", equivModelDelete("m", "acme"), "model delete", []string{"m"}, map[string]string{"tenant": "acme"}},
	}
}

// The equivalent of each write is accepted by the real command tree: the
// command exists, every flag is known, the values are the ones of the request.
func TestEquivalent_parsesWithCobra(t *testing.T) {
	for _, c := range equivCases() {
		t.Run(c.name, func(t *testing.T) {
			argv := shellWords(t, c.eq.CLI)
			cmd, err := parseWithCobra(argv)
			if err != nil {
				t.Fatalf("%q: %v", c.eq.CLI, err)
			}
			if got := cmd.CommandPath(); got != "jazo "+c.path {
				t.Errorf("command %q, want %q", got, "jazo "+c.path)
			}
			if got := cmd.Flags().Args(); !slices.Equal(got, c.args) {
				t.Errorf("arguments %v, want %v", got, c.args)
			}
			changed := map[string]string{}
			cmd.Flags().Visit(func(f *pflag.Flag) { changed[f.Name] = f.Value.String() })
			if len(changed) != len(c.flags) {
				t.Errorf("flags %v, want %v", changed, c.flags)
			}
			for name, want := range c.flags {
				if changed[name] != want {
					t.Errorf("--%s = %q, want %q (flags %v)", name, changed[name], want, changed)
				}
			}
		})
	}
}

// The checker itself must fail on what it is meant to catch.
func TestEquivalent_cobraCheckRefusesWhatTheCLIDoesNot(t *testing.T) {
	for _, line := range []string{
		"tenant create 'a' --no-such-flag 'x'",
		"tenant create",
		"tenant update 'a'",
		"tenant create 'a' 'b'",
		"model deploy 'm' --gpu-fractions '0.5'",
	} {
		if _, err := parseWithCobra(shellWords(t, "jazo "+line)); err == nil {
			t.Errorf("%q was accepted", line)
		}
	}
}

var hostile = []string{
	`x'; touch PWNED; '`,
	`$(touch PWNED)`,
	"`touch PWNED`",
	"line one\nline two; touch PWNED",
	"-rf",
	"--yes",
	`"; touch PWNED; "`,
	`a'b'c`,
	`\`,
	`'`,
	"  spaces  ",
	"tab\there",
	`${HOME}`,
	`*`,
	`~`,
	`é ü 日本`,
}

// Whatever a value contains, the shell hands the CLI exactly that value, and
// runs nothing.
func TestEquivalent_hostileValuesStayValues(t *testing.T) {
	dir := t.TempDir()
	for _, h := range hostile {
		v := strings.ReplaceAll(h, "PWNED", filepath.Join(dir, "pwned"))
		for name, c := range map[string]struct {
			eq   Equivalent
			want []string
		}{
			"tenant create": {equivTenantCreate(tenantCreateBody{Name: v, DisplayName: v, GPUQuota: v, TokenQuotaPerMonth: 3, AllowedModels: []string{v, "b"}}),
				[]string{"tenant", "create", v, "--display-name", v, "--token-quota", "3", "--gpu-quota", v, "--models", v + ",b"}},
			"tenant delete":       {equivTenantDelete(v), []string{"tenant", "delete", v, "--yes"}},
			"model deploy":        {equivModelDeploy(v, v, v, v, 2, 1, 4), []string{"model", "deploy", v, "--name", v, "--tenant", v, "--gpu-fraction", v, "--gpu-count", "2", "--min", "1", "--max", "4"}},
			"model deploy shared": {equivModelDeploy(v, v, "", "", 0, 1, 1), []string{"model", "deploy", v, "--name", v, "--shared", "--min", "1", "--max", "1"}},
			"key create":          {equivKeyCreate(v, v), []string{"key", "create", v, "--tenant", v}},
			"key revoke":          {equivKeyRevoke(v, v), []string{"key", "revoke", v, "--tenant", v}},
			"model delete":        {equivModelDelete(v, v), []string{"model", "delete", v, "--tenant", v}},
		} {
			if got := shellWords(t, c.eq.CLI); !slices.Equal(got, c.want) {
				t.Errorf("%s with %q:\n got %q\nwant %q\nline %s", name, v, got, c.want, c.eq.CLI)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
		t.Fatal("a hostile value ran a command")
	}
	// Cobra reads back the same values, a leading dash included.
	for _, v := range []string{"-rf", "--yes", "a'b", "line one\nline two"} {
		cmd, err := parseWithCobra(shellWords(t, equivTenantCreate(tenantCreateBody{Name: "acme", DisplayName: v}).CLI))
		if err != nil {
			t.Fatalf("%q: %v", v, err)
		}
		if got, _ := cmd.Flags().GetString("display-name"); got != v {
			t.Errorf("display-name %q read back as %q", v, got)
		}
	}
}

func TestShq(t *testing.T) {
	for in, want := range map[string]string{"": `''`, "a": `'a'`, `a'b`: `'a'\''b'`, `'`: `''\'''`, "a b": `'a b'`} {
		if got := shq(in); got != want {
			t.Errorf("shq(%q) = %s, want %s", in, got, want)
		}
	}
	var b bytes.Buffer
	b.WriteString(shq("$(id)"))
	if b.String() != "'$(id)'" {
		t.Error("shq expands")
	}
}
