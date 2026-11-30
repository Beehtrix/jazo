// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package testutil

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"time"

	"jazo.ai/platform/internal/promql"
)

// FakePrometheus is an in-memory promql.API answering a settable scalar per
// query string. It journals every call and can simulate an outage.
type FakePrometheus struct {
	mu      sync.Mutex
	down    bool
	calls   []string
	results map[string]sample
}

type sample struct {
	value   float64
	present bool
}

var _ promql.API = (*FakePrometheus)(nil)

// NewFakePrometheus returns a fake where every query yields an empty result.
func NewFakePrometheus() *FakePrometheus {
	return &FakePrometheus{results: map[string]sample{}}
}

// Set fixes the answer to query; present=false means an empty vector.
func (f *FakePrometheus) Set(query string, value float64, present bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.results[query] = sample{value: value, present: present}
}

// SetDown makes every call fail with a 503 answer (promql.IsUnavailable) while down is true.
func (f *FakePrometheus) SetDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = down
}

// Calls returns the names of the methods called so far, in order, failed calls included.
func (f *FakePrometheus) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Scalar implements promql.API. Queries never Set yield an empty result.
func (f *FakePrometheus) Scalar(_ context.Context, query string, _ time.Time) (float64, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "Scalar")
	if f.down {
		return 0, false, &promql.StatusError{Status: http.StatusServiceUnavailable, Body: "fake Prometheus is down"}
	}
	s := f.results[query]
	if !s.present {
		return 0, false, nil
	}
	return s.value, true, nil
}
