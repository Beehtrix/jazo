// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package testutil

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"sync"
	"time"

	"jazo.ai/platform/internal/litellm"
)

// FakeLiteLLM is an in-memory litellm.AdminAPI. It journals every call and can
// simulate an outage of the proxy.
type FakeLiteLLM struct {
	mu      sync.Mutex
	down    bool
	failKey bool
	calls   []string
	journal *Journal
	clock   func() time.Time
	seq     int
	teams   map[string]litellm.Team
	keys    map[string]litellm.KeyInfo // by secret
	created []CreatedKey
	models  map[string]litellm.Model // by ID
}

// CreatedKey is a successful CreateKey call: the request and the secret returned.
type CreatedKey struct {
	Request litellm.KeyRequest
	Secret  string
}

var _ litellm.AdminAPI = (*FakeLiteLLM)(nil)

// NewFakeLiteLLM returns an empty, available fake.
func NewFakeLiteLLM() *FakeLiteLLM {
	return &FakeLiteLLM{
		teams:  map[string]litellm.Team{},
		keys:   map[string]litellm.KeyInfo{},
		models: map[string]litellm.Model{},
	}
}

// SetDown makes every call fail with a 503 answer (litellm.IsUnavailable) while down is true.
func (f *FakeLiteLLM) SetDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = down
}

// UseJournal also records every call in j as "LiteLLM.<method>".
func (f *FakeLiteLLM) UseJournal(j *Journal) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.journal = j
}

// FailCreateKey makes CreateKey fail with a 400 answer (not unavailable) while fail is true.
func (f *FakeLiteLLM) FailCreateKey(fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failKey = fail
}

// UseClock makes CreateKey derive the expiry of a key with a Duration from
// now; without a clock, Expires stays nil.
func (f *FakeLiteLLM) UseClock(now func() time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clock = now
}

// CreatedKeys returns the successful CreateKey calls, in order. It is not journaled.
func (f *FakeLiteLLM) CreatedKeys() []CreatedKey {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]CreatedKey, len(f.created))
	for i, c := range f.created {
		c.Request.Models = slices.Clone(c.Request.Models)
		out[i] = c
	}
	return out
}

// ForgetKeys drops the keys with alias without a call, as if the proxy had
// lost them (database reset). It is not journaled.
func (f *FakeLiteLLM) ForgetKeys(alias string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for secret, k := range f.keys {
		if k.Alias == alias {
			delete(f.keys, secret)
		}
	}
}

// Calls returns the names of the methods called so far, in order, failed calls included.
func (f *FakeLiteLLM) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Teams returns a snapshot of the teams, sorted by ID. It is not journaled.
func (f *FakeLiteLLM) Teams() []litellm.Team {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]litellm.Team, 0, len(f.teams))
	for _, t := range f.teams {
		out = append(out, cloneTeam(t))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Keys returns a snapshot of the keys, sorted by alias. It is not journaled.
func (f *FakeLiteLLM) Keys() []litellm.KeyInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]litellm.KeyInfo, 0, len(f.keys))
	for _, k := range f.keys {
		out = append(out, cloneKey(k))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Alias < out[j].Alias })
	return out
}

// Models returns a snapshot of the model deployments, sorted by ID. It is not journaled.
func (f *FakeLiteLLM) Models() []litellm.Model {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sortedModels()
}

// enter journals the call and returns the outage error, if any. f.mu must be held.
func (f *FakeLiteLLM) enter(name, method, path string) error {
	f.calls = append(f.calls, name)
	f.journal.Record("LiteLLM." + name)
	if f.down {
		return &litellm.StatusError{Method: method, Path: path, Status: http.StatusServiceUnavailable, Body: "fake LiteLLM is down"}
	}
	return nil
}

func notFound(method, path string) error {
	return &litellm.StatusError{Method: method, Path: path, Status: http.StatusNotFound, Body: "not found"}
}

// UpsertTeam implements litellm.AdminAPI.
func (f *FakeLiteLLM) UpsertTeam(_ context.Context, t litellm.Team) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("UpsertTeam", http.MethodPost, "/team/new"); err != nil {
		return err
	}
	f.teams[t.ID] = cloneTeam(t)
	return nil
}

// DeleteTeam implements litellm.AdminAPI; a missing team is not an error.
func (f *FakeLiteLLM) DeleteTeam(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("DeleteTeam", http.MethodPost, "/team/delete"); err != nil {
		return err
	}
	delete(f.teams, id)
	return nil
}

// TeamInfo implements litellm.AdminAPI.
func (f *FakeLiteLLM) TeamInfo(_ context.Context, id string) (litellm.Team, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("TeamInfo", http.MethodGet, "/team/info"); err != nil {
		return litellm.Team{}, err
	}
	t, ok := f.teams[id]
	if !ok {
		return litellm.Team{}, notFound(http.MethodGet, "/team/info")
	}
	return cloneTeam(t), nil
}

// BlockTeam implements litellm.AdminAPI.
func (f *FakeLiteLLM) BlockTeam(_ context.Context, id string, blocked bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := "/team/unblock"
	if blocked {
		path = "/team/block"
	}
	if err := f.enter("BlockTeam", http.MethodPost, path); err != nil {
		return err
	}
	t, ok := f.teams[id]
	if !ok {
		return notFound(http.MethodPost, path)
	}
	t.Blocked = blocked
	f.teams[id] = t
	return nil
}

// CreateKey implements litellm.AdminAPI. The secret is "sk-fake-<n>". With a
// clock (UseClock) and a Duration (Go syntax, such as "90m"), Expires is now +
// Duration; otherwise it is nil. A Duration that does not parse is a 400 answer.
func (f *FakeLiteLLM) CreateKey(_ context.Context, r litellm.KeyRequest) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("CreateKey", http.MethodPost, "/key/generate"); err != nil {
		return "", err
	}
	if f.failKey {
		return "", &litellm.StatusError{Method: http.MethodPost, Path: "/key/generate", Status: http.StatusBadRequest, Body: "fake CreateKey failure"}
	}
	var expires *time.Time
	if r.Duration != "" {
		d, err := time.ParseDuration(r.Duration)
		if err != nil {
			return "", &litellm.StatusError{Method: http.MethodPost, Path: "/key/generate", Status: http.StatusBadRequest, Body: "invalid duration"}
		}
		if f.clock != nil {
			e := f.clock().Add(d)
			expires = &e
		}
	}
	f.seq++
	secret := fmt.Sprintf("sk-fake-%d", f.seq)
	f.keys[secret] = litellm.KeyInfo{Alias: r.Alias, TeamID: r.TeamID, Models: slices.Clone(r.Models), Expires: expires}
	r.Models = slices.Clone(r.Models)
	f.created = append(f.created, CreatedKey{Request: r, Secret: secret})
	return secret, nil
}

// KeyInfo implements litellm.AdminAPI.
func (f *FakeLiteLLM) KeyInfo(_ context.Context, secret string) (litellm.KeyInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("KeyInfo", http.MethodGet, "/key/info"); err != nil {
		return litellm.KeyInfo{}, err
	}
	k, ok := f.keys[secret]
	if !ok {
		return litellm.KeyInfo{}, notFound(http.MethodGet, "/key/info")
	}
	return cloneKey(k), nil
}

// UpdateKeyModels implements litellm.AdminAPI; an unknown key is a 404 answer.
func (f *FakeLiteLLM) UpdateKeyModels(_ context.Context, secret string, models []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("UpdateKeyModels", http.MethodPost, "/key/update"); err != nil {
		return err
	}
	k, ok := f.keys[secret]
	if !ok {
		return notFound(http.MethodPost, "/key/update")
	}
	k.Models = slices.Clone(models)
	f.keys[secret] = k
	return nil
}

// DeleteKeyByAlias implements litellm.AdminAPI; a missing key is not an error.
func (f *FakeLiteLLM) DeleteKeyByAlias(_ context.Context, alias string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("DeleteKeyByAlias", http.MethodPost, "/key/delete"); err != nil {
		return err
	}
	for secret, k := range f.keys {
		if k.Alias == alias {
			delete(f.keys, secret)
		}
	}
	return nil
}

// UpsertModel implements litellm.AdminAPI.
func (f *FakeLiteLLM) UpsertModel(_ context.Context, m litellm.Model) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("UpsertModel", http.MethodPost, "/model/new"); err != nil {
		return err
	}
	f.models[m.ID] = cloneModel(m)
	return nil
}

// DeleteModel implements litellm.AdminAPI; a missing model is not an error.
func (f *FakeLiteLLM) DeleteModel(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("DeleteModel", http.MethodPost, "/model/delete"); err != nil {
		return err
	}
	delete(f.models, id)
	return nil
}

// ListModels implements litellm.AdminAPI.
func (f *FakeLiteLLM) ListModels(_ context.Context) ([]litellm.Model, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("ListModels", http.MethodGet, "/model/info"); err != nil {
		return nil, err
	}
	return f.sortedModels(), nil
}

// sortedModels copies the models sorted by ID. f.mu must be held.
func (f *FakeLiteLLM) sortedModels() []litellm.Model {
	out := make([]litellm.Model, 0, len(f.models))
	for _, m := range f.models {
		out = append(out, cloneModel(m))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func cloneTeam(t litellm.Team) litellm.Team {
	t.Models = slices.Clone(t.Models)
	return t
}

func cloneKey(k litellm.KeyInfo) litellm.KeyInfo {
	k.Models = slices.Clone(k.Models)
	if k.Expires != nil {
		e := *k.Expires
		k.Expires = &e
	}
	return k
}

func cloneModel(m litellm.Model) litellm.Model {
	if m.Params != nil {
		p := make(map[string]string, len(m.Params))
		for k, v := range m.Params {
			p[k] = v
		}
		m.Params = p
	}
	return m
}
