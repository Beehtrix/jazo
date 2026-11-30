// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package opimage

import "testing"

func TestBinaryMissingIsExplicit(t *testing.T) {
	// riscv64 is never embedded, whether or not make build-operator has run.
	_, err := Binary("riscv64")
	const want = "operator binary for linux/riscv64 is not embedded: run make build-operator"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}
