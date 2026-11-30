// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package common_test

import (
	"slices"
	"testing"

	"jazo.ai/platform/internal/operator/common"
)

func TestAliasConflictRoundTrip(t *testing.T) {
	msg := common.FormatAliasConflict(map[string]string{"chat-b": "tenant-a/x", `odd"name`: "jazo-models/y", "chat-a": "tenant-a/z"})
	want := `"chat-a" is owned by the older ModelDeployment tenant-a/z; "chat-b" is owned by the older ModelDeployment tenant-a/x; ` +
		`"odd\"name" is owned by the older ModelDeployment jazo-models/y; not served by this one`
	if msg != want {
		t.Errorf("message = %s\nwant %s", msg, want)
	}
	if got := common.ParseAliasConflict(msg); !slices.Equal(got, []string{"chat-a", "chat-b", `odd"name`}) {
		t.Errorf("ParseAliasConflict = %q", got)
	}
	if got := common.ParseAliasConflict("unrelated message"); len(got) != 0 {
		t.Errorf("ParseAliasConflict(unrelated) = %q, want none", got)
	}
	if got := common.FormatAliasConflict(nil); got != "" {
		t.Errorf("FormatAliasConflict(nil) = %q, want empty", got)
	}
}
