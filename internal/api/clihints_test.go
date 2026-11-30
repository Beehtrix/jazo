// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"jazo.ai/platform/internal/audit"
)

// cliHintsFile holds the read command of each screen of the console; the
// console replaces {tenant} by the shell-quoted tenant.
var cliHintsFile = filepath.Join("..", "..", "console", "src", "cli-hints.json")

// Every read command the console shows is accepted by the real command tree
// (same check as the equivalents of the writes).
func TestCLIHints_parseWithCobra(t *testing.T) {
	data, err := os.ReadFile(cliHintsFile)
	if err != nil {
		t.Fatal(err)
	}
	var hints map[string]string
	if err := json.Unmarshal(data, &hints); err != nil {
		t.Fatalf("%s: %v", cliHintsFile, err)
	}
	if len(hints) == 0 {
		t.Fatalf("%s: no hint", cliHintsFile)
	}
	for key, line := range hints {
		t.Run(key, func(t *testing.T) {
			rest := strings.ReplaceAll(line, "{tenant}", shq("equipe-a"))
			if strings.ContainsAny(rest, "{}") {
				t.Fatalf("%q: placeholder other than {tenant}", line)
			}
			if _, err := parseWithCobra(shellWords(t, rest)); err != nil {
				t.Fatalf("%q: %v", line, err)
			}
		})
	}
}

// auditCLIFile describes the `jazo audit` command the screen « Journal
// d'audit » writes (console/src/features/audit/query.ts, auditCommand): the
// only options and values it emits.
var auditCLIFile = filepath.Join("..", "..", "console", "src", "audit-cli.json")

type auditCLI struct {
	Command      string            `json:"command"`
	Options      map[string]string `json:"options"`
	Status       []string          `json:"status"`
	Since        map[string]string `json:"since"`
	DefaultLimit int               `json:"defaultLimit"`
}

// The command of the journal is accepted by the real command tree with every
// option it may emit, each period of the screen gives its exact length,
// each status is one the journal accepts, and an option the console omits
// at its default has that default in the CLI.
func TestAuditCommand_parseWithCobra(t *testing.T) {
	data, err := os.ReadFile(auditCLIFile)
	if err != nil {
		t.Fatal(err)
	}
	var c auditCLI
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatalf("%s: %v", auditCLIFile, err)
	}
	wantOptions := []string{"tenant", "status", "model", "endUser", "since", "until", "limit"}
	if len(c.Options) != len(wantOptions) {
		t.Errorf("%s: options %v, want exactly %v (this test gives each a value)", auditCLIFile, c.Options, wantOptions)
	}
	values := map[string]string{
		"tenant": shq("_platform"), "model": shq("chat-default"), "endUser": shq("alice@equipe-a.example"),
		"until": "2026-11-15T10:00:00Z", "limit": "1000",
	}
	// The periods of console/src/features/audit/period.ts.
	periods := map[string]time.Duration{"1h": time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour}
	if len(c.Since) != len(periods) {
		t.Errorf("%s: since %v, want the four periods of the screen %v", auditCLIFile, c.Since, periods)
	}
	for _, status := range c.Status {
		if _, err := (audit.Filter{Status: status}).LogQL(); err != nil {
			t.Errorf("status %q refused by the journal: %v", status, err)
		}
		for period, since := range c.Since {
			line := c.Command
			for _, k := range wantOptions {
				opt, ok := c.Options[k]
				if !ok {
					t.Fatalf("%s: no option %s", auditCLIFile, k)
				}
				v := values[k]
				switch k {
				case "status":
					v = status
				case "since":
					v = since
				}
				line += " " + opt + " " + v
			}
			cmd, err := parseWithCobra(shellWords(t, line))
			if err != nil {
				t.Fatalf("%q: %v", line, err)
			}
			if got, err := cmd.Flags().GetDuration("since"); err != nil || got != periods[period] {
				t.Errorf("%q: --since %v (%v), want %v for the period %s of the screen", line, got, err, periods[period], period)
			}
		}
	}
	cmd, err := parseWithCobra([]string{"audit"})
	if err != nil {
		t.Fatal(err)
	}
	if got := cmd.Flags().Lookup("limit").DefValue; got != strconv.Itoa(c.DefaultLimit) {
		t.Errorf("jazo audit --limit defaults to %s, audit-cli.json says %d (the console omits it then)", got, c.DefaultLimit)
	}
}
