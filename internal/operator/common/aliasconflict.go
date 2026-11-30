// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package common

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// aliasOwnedFormat is one entry of the AliasConflict condition message: the
// quoted served name and the namespace/name of the older ModelDeployment
// owning it. ParseAliasConflict reads it back.
const aliasOwnedFormat = "%q is owned by the older ModelDeployment %s"

// aliasOwnedRe matches an entry of aliasOwnedFormat and captures the quoted name.
var aliasOwnedRe = regexp.MustCompile(`("(?:[^"\\]|\\.)*") is owned by the older ModelDeployment `)

// FormatAliasConflict returns the message of the AliasConflict condition for
// conflicts (served name → owner namespace/name), names sorted; empty when
// there is none.
func FormatAliasConflict(conflicts map[string]string) string {
	if len(conflicts) == 0 {
		return ""
	}
	names := make([]string, 0, len(conflicts))
	for n := range conflicts {
		names = append(names, n)
	}
	slices.Sort(names)
	parts := make([]string, len(names))
	for i, n := range names {
		parts[i] = fmt.Sprintf(aliasOwnedFormat, n, conflicts[n])
	}
	return strings.Join(parts, "; ") + "; not served by this one"
}

// ParseAliasConflict returns the served names an AliasConflict message
// (FormatAliasConflict) reports as owned by another ModelDeployment.
func ParseAliasConflict(msg string) []string {
	var names []string
	for _, m := range aliasOwnedRe.FindAllStringSubmatch(msg, -1) {
		if n, err := strconv.Unquote(m[1]); err == nil {
			names = append(names, n)
		}
	}
	return names
}
