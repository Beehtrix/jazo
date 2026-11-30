// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package preflight

import "testing"

func TestDiskResult(t *testing.T) {
	const gib = uint64(1) << 30
	cases := []struct {
		name        string
		free        uint64
		ok, rerunOK bool
		message     string
	}{
		{"enough for a first install", 25 * gib, true, false, "25.0 Gio libres"},
		{"at the first install minimum", 20 * gib, true, false, "20.0 Gio libres"},
		{"below the first install minimum", 19*gib + 820<<20, false, true, "19.8 Gio libres (20 Gio requis)"},
		{"at the re-run minimum", 5 * gib, false, true, "5.0 Gio libres (20 Gio requis)"},
		{"below the re-run minimum", 5*gib - 1<<20, false, false, "5.0 Gio libres (20 Gio requis)"},
		{"full disk", 0, false, false, "0.0 Gio libres (20 Gio requis)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := diskResult(tc.free)
			if res.Name != "disk-free" {
				t.Errorf("Name = %q, want disk-free", res.Name)
			}
			if res.OK != tc.ok || res.RerunOK != tc.rerunOK {
				t.Errorf("OK, RerunOK = %v, %v, want %v, %v", res.OK, res.RerunOK, tc.ok, tc.rerunOK)
			}
			if res.Message != tc.message {
				t.Errorf("Message = %q, want %q", res.Message, tc.message)
			}
			if !tc.ok && res.Fix == "" {
				t.Error("a failed disk check gives no fix")
			}
		})
	}
}
