// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package testutil

import (
	"slices"
	"sync"
)

// Journal records the calls made to every fake of an Env in a single order, so
// a test can assert the order of calls across services ("LiteLLM.DeleteTeam"
// before "Keycloak.DeleteGroup").
type Journal struct {
	mu      sync.Mutex
	entries []string
	hook    func(entry string)
}

// NewJournal returns an empty journal.
func NewJournal() *Journal {
	return &Journal{}
}

// Record appends entry, then runs the hook set by OnRecord, if any. The hook
// runs synchronously in the caller of the fake, before the fake acts, with the
// fake locked: it must not call that fake.
func (j *Journal) Record(entry string) {
	if j == nil {
		return
	}
	j.mu.Lock()
	j.entries = append(j.entries, entry)
	hook := j.hook
	j.mu.Unlock()
	if hook != nil {
		hook(entry)
	}
}

// Entries returns the recorded entries, in order.
func (j *Journal) Entries() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.entries)
}

// OnRecord sets a hook called with every new entry; nil removes it. A test
// uses it to observe the cluster at the moment a call is made.
func (j *Journal) OnRecord(hook func(entry string)) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.hook = hook
}
