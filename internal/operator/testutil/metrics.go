// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package testutil

import (
	"testing"

	crmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

// Series is one series of a gauge of the controller-runtime registry.
type Series struct {
	Labels map[string]string
	Value  float64
}

// Gauge returns the series of gauge name in the controller-runtime registry
// (where the operator publishes its metrics) whose labels include match.
func Gauge(t testing.TB, name string, match map[string]string) []Series {
	t.Helper()
	families, err := crmetrics.Registry.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	var out []Series
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
		for _, m := range f.GetMetric() {
			labels := map[string]string{}
			for _, l := range m.GetLabel() {
				labels[l.GetName()] = l.GetValue()
			}
			if matches(labels, match) {
				out = append(out, Series{Labels: labels, Value: m.GetGauge().GetValue()})
			}
		}
	}
	return out
}

func matches(labels, match map[string]string) bool {
	for k, v := range match {
		if labels[k] != v {
			return false
		}
	}
	return true
}
