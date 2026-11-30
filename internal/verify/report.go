// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package verify

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// Report is the outcome of one acceptance run. It names the platform and
// lists the results; it never holds a key, a password or a user address.
type Report struct {
	Started             time.Time `json:"started"`
	Seconds             float64   `json:"seconds"`
	Cluster             string    `json:"cluster"`
	Profile             string    `json:"profile"`
	Domain              string    `json:"domain"`
	JazoVersion         string    `json:"jazo_version"`
	PlatformCoreVersion string    `json:"platform_core_version"`
	KubernetesVersion   string    `json:"kubernetes_version"`
	// Interrupted is set when the run ended before its last check: the
	// checks left are skipped, and the platform is not acceptable.
	Interrupted bool     `json:"interrupted"`
	Results     []Result `json:"results"`
}

// OK reports whether the platform is acceptable: the run reached its end and
// no check failed. Warnings and skipped checks do not refuse it.
func (r Report) OK() bool { return !r.Interrupted && r.count(LevelFail) == 0 }

// Failed is the number of failed checks.
func (r Report) Failed() int { return r.count(LevelFail) }

func (r Report) count(l Level) int {
	n := 0
	for _, res := range r.Results {
		if res.Level == l {
			n++
		}
	}
	return n
}

// WriteJSON writes the report to path with mode 0600, replacing a previous
// file in one rename: a reader never sees half a report. The directory of
// path must exist. The document carries the fields of Report plus "ok".
func (r Report) WriteJSON(path string) error {
	type plain Report
	if r.Results == nil {
		r.Results = []Result{}
	}
	raw, err := json.MarshalIndent(struct {
		plain
		OK bool `json:"ok"`
	}{plain(r), r.OK()}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".jazo-verify-*")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // no-op once renamed
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// labels are the French words of the levels, as printed.
var labels = map[Level]string{LevelOK: "OK", LevelWarn: "AVERT", LevelFail: "ÉCHEC", LevelSkip: "IGNORÉ"}

// labelWidth is the width of the level column: the longest label and two spaces.
const labelWidth = 8

// PrintResult writes one result: level, name padded to nameWidth, detail,
// then the correction on its own line when there is one.
func PrintResult(w io.Writer, res Result, nameWidth int) {
	line := pad(labels[res.Level], labelWidth) + pad(res.Name, nameWidth+2) + res.Detail
	if res.Seconds >= 1 {
		line += " (" + strings.Replace(fmt.Sprintf("%.1f", res.Seconds), ".", ",", 1) + " s)"
	}
	_, _ = fmt.Fprintln(w, strings.TrimRight(line, " "))
	if res.Fix != "" && res.Level != LevelOK {
		_, _ = fmt.Fprintln(w, strings.Repeat(" ", labelWidth)+"correction : "+res.Fix)
	}
}

// NameWidth is the width of the longest name among checks.
func NameWidth(names []string) int {
	width := 0
	for _, n := range names {
		width = max(width, utf8.RuneCountInString(n))
	}
	return width
}

// Print writes one line per result, then the counts.
func (r Report) Print(w io.Writer) {
	names := make([]string, len(r.Results))
	for i, res := range r.Results {
		names[i] = res.Name
	}
	width := NameWidth(names)
	for _, res := range r.Results {
		PrintResult(w, res, width)
	}
	_, _ = fmt.Fprintln(w, r.Summary())
}

// Summary is the count line: « 4 contrôles, 1 avertissement, 1 échec, 1 ignoré ».
func (r Report) Summary() string {
	s := plural(len(r.Results), "contrôle") + ", " + plural(r.count(LevelWarn), "avertissement") + ", " + plural(r.count(LevelFail), "échec")
	if n := r.count(LevelSkip); n > 0 {
		s += ", " + plural(n, "ignoré")
	}
	return s
}

// plural renders « n word », the word taking an s from two on (French rule).
func plural(n int, word string) string {
	if n > 1 {
		word += "s"
	}
	return fmt.Sprintf("%d %s", n, word)
}

// pad right-pads s with spaces to width characters.
func pad(s string, width int) string {
	if n := utf8.RuneCountInString(s); n < width {
		return s + strings.Repeat(" ", width-n)
	}
	return s
}
