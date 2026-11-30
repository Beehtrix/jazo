// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"regexp"
	"sort"
	"testing"

	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/secrets"
)

// fluxVar matches a Flux post-build substitution ${NAME} or ${NAME:=default};
// the first group is the preceding character, so the escaped form $${NAME}
// can be skipped.
var fluxVar = regexp.MustCompile(`(^|[^$])\$\{([A-Za-z0-9_]+)(?::=[^}]*)?\}`)

// TestSubstitution_namesClusterVars checks that every ${NAME} Flux
// substitutes in platform-core is a key of the jazo-cluster-vars ConfigMap
// (secrets.Vars). Comments are not rendered by Flux and are not checked;
// $${NAME} is an escape left for the application.
func TestSubstitution_namesClusterVars(t *testing.T) {
	for _, p := range []config.Profile{config.ProfileLocal, config.ProfileCloud} {
		testNamesClusterVars(t, p)
	}
}

func testNamesClusterVars(t *testing.T, p config.Profile) {
	vars := secrets.Vars(config.Default(p), "registry/jazo/operator:test", "registry/jazo/api:test")
	known := make([]string, 0, len(vars))
	for k := range vars {
		known = append(known, k)
	}
	sort.Strings(known)
	seen := 0
	for _, d := range loadDocs(t) {
		walkStrings(d.obj, func(s string) {
			for _, m := range fluxVar.FindAllStringSubmatch(s, -1) {
				seen++
				if _, ok := vars[m[2]]; !ok {
					t.Errorf("%s: %s: ${%s} is not a jazo-cluster-vars key (known: %v)", p, d.file, m[2], known)
				}
			}
		})
	}
	if seen == 0 {
		t.Fatal("no ${NAME} substitution found in platform-core: embed is empty or broken")
	}
}

// walkStrings calls fn on every string value and map key under v.
func walkStrings(v any, fn func(string)) {
	switch x := v.(type) {
	case string:
		fn(x)
	case map[string]any:
		for k, e := range x {
			fn(k)
			walkStrings(e, fn)
		}
	case []any:
		for _, e := range x {
			walkStrings(e, fn)
		}
	}
}
