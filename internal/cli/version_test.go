// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"bytes"
	"testing"
)

func TestVersionCommand_printsVersion(t *testing.T) {
	var out bytes.Buffer
	cmd := NewRootCmd("1.2.3")
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"version"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if got, want := out.String(), "jazo 1.2.3\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}
