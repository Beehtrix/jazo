// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package testutil

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"

	"jazo.ai/platform/internal/keycloak"
)

// FakeKeycloak is an in-memory keycloak.AdminAPI holding group paths. It
// journals every call and can simulate an outage.
type FakeKeycloak struct {
	mu      sync.Mutex
	down    bool
	calls   []string
	journal *Journal
	seq     int
	groups  map[string]string // path ("tenants/acme") -> id
}

var _ keycloak.AdminAPI = (*FakeKeycloak)(nil)

// NewFakeKeycloak returns an empty, available fake.
func NewFakeKeycloak() *FakeKeycloak {
	return &FakeKeycloak{groups: map[string]string{}}
}

// SetDown makes every call fail with a 503 answer (keycloak.IsUnavailable) while down is true.
func (f *FakeKeycloak) SetDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = down
}

// UseJournal also records every call in j as "Keycloak.<method>".
func (f *FakeKeycloak) UseJournal(j *Journal) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.journal = j
}

// Calls returns the names of the methods called so far, in order, failed calls included.
func (f *FakeKeycloak) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Groups returns the existing group paths, sorted. It is not journaled.
func (f *FakeKeycloak) Groups() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.groups))
	for p := range f.groups {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// enter journals the call, then returns the outage error or the normalised path. f.mu must be held.
func (f *FakeKeycloak) enter(name, method, path string) (string, error) {
	f.calls = append(f.calls, name)
	f.journal.Record("Keycloak." + name)
	if f.down {
		return "", &keycloak.StatusError{Method: method, Path: "/groups", Status: http.StatusServiceUnavailable, Body: "fake Keycloak is down"}
	}
	clean := strings.Trim(path, "/")
	for _, s := range strings.Split(clean, "/") {
		if s == "" {
			return "", fmt.Errorf("invalid group path %q", path)
		}
	}
	return clean, nil
}

// EnsureGroup implements keycloak.AdminAPI: it creates the group and its parents.
func (f *FakeKeycloak) EnsureGroup(_ context.Context, path string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	clean, err := f.enter("EnsureGroup", http.MethodPost, path)
	if err != nil {
		return "", err
	}
	segs := strings.Split(clean, "/")
	for i := range segs {
		p := strings.Join(segs[:i+1], "/")
		if _, ok := f.groups[p]; !ok {
			f.seq++
			f.groups[p] = fmt.Sprintf("group-%d", f.seq)
		}
	}
	return f.groups[clean], nil
}

// DeleteGroup implements keycloak.AdminAPI: it removes the group and its subgroups; a missing group is not an error.
func (f *FakeKeycloak) DeleteGroup(_ context.Context, path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	clean, err := f.enter("DeleteGroup", http.MethodDelete, path)
	if err != nil {
		return err
	}
	for p := range f.groups {
		if p == clean || strings.HasPrefix(p, clean+"/") {
			delete(f.groups, p)
		}
	}
	return nil
}

// GroupExists implements keycloak.AdminAPI.
func (f *FakeKeycloak) GroupExists(_ context.Context, path string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	clean, err := f.enter("GroupExists", http.MethodGet, path)
	if err != nil {
		return false, err
	}
	_, ok := f.groups[clean]
	return ok, nil
}
