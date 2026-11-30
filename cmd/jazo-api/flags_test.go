// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package main

import (
	"flag"
	"slices"
	"testing"
)

// TestRegisterFlags_closedList compares the options jazo-api really
// registers with the closed list (also in test/policy): none disables or
// replaces the verification of tokens (D42).
func TestRegisterFlags_closedList(t *testing.T) {
	before := map[string]bool{}
	flag.CommandLine.VisitAll(func(f *flag.Flag) { before[f.Name] = true }) // the testing package's
	registerFlags()
	var got []string
	flag.CommandLine.VisitAll(func(f *flag.Flag) {
		if !before[f.Name] {
			got = append(got, f.Name)
		}
	})
	want := []string{
		"audience", "authorized-party", "bind-address", "catalog-file", "cost-currency",
		"grafana-url", "issuer-url", "jwks-url", "loki-url", "prometheus-url",
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("options of jazo-api: %v, want exactly %v", got, want)
	}
}
