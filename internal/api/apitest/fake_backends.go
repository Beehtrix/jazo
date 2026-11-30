// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package apitest

import (
	"context"
	"sync"

	"jazo.ai/platform/internal/audit"
	"jazo.ai/platform/internal/promql"
)

// FakeAudit is an in-memory journal that records every call, so that a test
// can assert that a refused request never reached it.
type FakeAudit struct {
	mu sync.Mutex
	// Entries is what Query answers; Erased what Erasures answers; Err, when
	// set, is returned by both instead.
	Entries []audit.Entry
	Erased  []audit.Erasure
	Err     error

	filters []audit.Filter
	listed  int
}

// Query records f and answers Entries (or Err).
func (f *FakeAudit) Query(_ context.Context, flt audit.Filter) ([]audit.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.filters = append(f.filters, flt)
	if f.Err != nil {
		return nil, f.Err
	}
	return append([]audit.Entry{}, f.Entries...), nil
}

// Erasures counts the call and answers Erased (or Err).
func (f *FakeAudit) Erasures(context.Context) ([]audit.Erasure, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listed++
	if f.Err != nil {
		return nil, f.Err
	}
	return append([]audit.Erasure{}, f.Erased...), nil
}

// Filters returns the filters of the Query calls so far.
func (f *FakeAudit) Filters() []audit.Filter {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]audit.Filter{}, f.filters...)
}

// Calls is the number of calls of any method.
func (f *FakeAudit) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.filters) + f.listed
}

// FakeMetrics is a Prometheus that records the queries it receives and
// answers them with Answer (no series when nil) or Err.
type FakeMetrics struct {
	mu     sync.Mutex
	Answer func(query string) []promql.Sample
	Err    error

	queries []string
}

// Vector records query and answers it.
func (f *FakeMetrics) Vector(_ context.Context, query string) ([]promql.Sample, error) {
	f.mu.Lock()
	f.queries = append(f.queries, query)
	answer, err := f.Answer, f.Err
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if answer == nil {
		return []promql.Sample{}, nil
	}
	return answer(query), nil
}

// Queries returns the queries received so far.
func (f *FakeMetrics) Queries() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.queries...)
}
