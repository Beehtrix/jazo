// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package cost computes the hourly price of a reserved GPU from the cost
// section of jazo.yaml (ADR 0010). The recording rules jazo-cost multiply the
// GPUs each tenant holds by this price.
package cost

import "jazo.ai/platform/internal/config"

// hoursPerYear counts a year as 365 days of 24 hours.
const hoursPerYear = 8760

// GPUHour returns the price of one GPU for one hour: cost.gpuHour when
// positive, else the amortised purchase price plus the power draw plus the
// licence, per hour; 0 when nothing is set. A purchase price without its
// amortisation period (refused by config.Validate) counts for nothing.
func GPUHour(c config.Cost) float64 {
	if c.GPUHour > 0 {
		return c.GPUHour
	}
	g := c.GPU
	h := g.PowerWatts/1000*g.KWhPrice + g.LicensePerYear/hoursPerYear
	if g.AmortizationYears > 0 {
		h += g.PurchasePrice / (g.AmortizationYears * hoursPerYear)
	}
	return h
}
