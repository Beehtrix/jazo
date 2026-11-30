// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cost

import (
	"math"
	"testing"

	"jazo.ai/platform/internal/config"
)

func TestGPUHour(t *testing.T) {
	for _, tc := range []struct {
		name string
		c    config.Cost
		want float64
	}{
		{"hourly price given", config.Cost{GPUHour: 0.79}, 0.79},
		// 9000 / (3 × 8760) + 300 / 1000 × 0.20 = 0.34247 + 0.06.
		{"amortised purchase and power", config.Cost{GPU: config.GPUCost{PurchasePrice: 9000, AmortizationYears: 3, PowerWatts: 300, KWhPrice: 0.20}}, 0.4025},
		{"licence only", config.Cost{GPU: config.GPUCost{LicensePerYear: 8760}}, 1},
		{"hourly price wins over the breakdown", config.Cost{GPUHour: 2, GPU: config.GPUCost{PurchasePrice: 9000, AmortizationYears: 3}}, 2},
		{"no cost section", config.Cost{}, 0},
		// Rejected by config.Validate; never a division by zero here.
		{"purchase without amortisation", config.Cost{GPU: config.GPUCost{PurchasePrice: 9000}}, 0},
	} {
		if got := GPUHour(tc.c); math.Abs(got-tc.want) > 1e-4 || math.IsNaN(got) || math.IsInf(got, 0) {
			t.Errorf("%s: GPUHour = %v, want %v", tc.name, got, tc.want)
		}
	}
}
