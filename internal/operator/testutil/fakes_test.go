// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package testutil_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"jazo.ai/platform/internal/keycloak"
	"jazo.ai/platform/internal/litellm"
	"jazo.ai/platform/internal/operator/testutil"
	"jazo.ai/platform/internal/promql"
)

var (
	_ litellm.AdminAPI  = (*testutil.FakeLiteLLM)(nil)
	_ keycloak.AdminAPI = (*testutil.FakeKeycloak)(nil)
	_ promql.API        = (*testutil.FakePrometheus)(nil)
)

func TestFakeLiteLLMRecordsTeamsKeysModels(t *testing.T) {
	ctx := context.Background()
	f := testutil.NewFakeLiteLLM()

	if _, err := f.TeamInfo(ctx, "acme"); !litellm.IsNotFound(err) {
		t.Fatalf("TeamInfo of a missing team: err = %v, want not found", err)
	}
	if err := f.UpsertTeam(ctx, litellm.Team{ID: "acme", Alias: "Acme", Models: []string{"m1"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.BlockTeam(ctx, "acme", true); err != nil {
		t.Fatal(err)
	}
	got, err := f.TeamInfo(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	want := litellm.Team{ID: "acme", Alias: "Acme", Models: []string{"m1"}, Blocked: true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("TeamInfo = %+v, want %+v", got, want)
	}

	secret, err := f.CreateKey(ctx, litellm.KeyRequest{TeamID: "acme", Alias: "acme-ci", Models: []string{"m1"}})
	if err != nil || secret == "" {
		t.Fatalf("CreateKey = %q, %v", secret, err)
	}
	info, err := f.KeyInfo(ctx, secret)
	if err != nil || info.Alias != "acme-ci" || info.TeamID != "acme" {
		t.Fatalf("KeyInfo = %+v, %v", info, err)
	}
	if err := f.UpsertModel(ctx, litellm.Model{ID: "acme-m1", Name: "m1", Provider: "openai"}); err != nil {
		t.Fatal(err)
	}
	if ms, err := f.ListModels(ctx); err != nil || len(ms) != 1 || ms[0].ID != "acme-m1" {
		t.Fatalf("ListModels = %+v, %v", ms, err)
	}

	f.SetDown(true)
	if err := f.UpsertTeam(ctx, litellm.Team{ID: "acme"}); !litellm.IsUnavailable(err) {
		t.Fatalf("UpsertTeam while down: err = %v, want unavailable", err)
	}
	var se *litellm.StatusError
	if _, err := f.TeamInfo(ctx, "acme"); !errors.As(err, &se) || se.Status != 503 {
		t.Fatalf("TeamInfo while down: err = %v, want status 503", err)
	}
	f.SetDown(false)

	if err := f.DeleteKeyByAlias(ctx, "acme-ci"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.KeyInfo(ctx, secret); !litellm.IsNotFound(err) {
		t.Fatalf("KeyInfo after delete: err = %v, want not found", err)
	}
	if err := f.DeleteModel(ctx, "acme-m1"); err != nil {
		t.Fatal(err)
	}
	if err := f.DeleteTeam(ctx, "acme"); err != nil {
		t.Fatal(err)
	}
	if err := f.DeleteTeam(ctx, "acme"); err != nil {
		t.Fatalf("DeleteTeam of a missing team: %v", err)
	}
	if len(f.Teams()) != 0 || len(f.Keys()) != 0 || len(f.Models()) != 0 {
		t.Fatalf("state not empty: %v %v %v", f.Teams(), f.Keys(), f.Models())
	}

	wantCalls := []string{
		"TeamInfo", "UpsertTeam", "BlockTeam", "TeamInfo", "CreateKey", "KeyInfo", "UpsertModel", "ListModels",
		"UpsertTeam", "TeamInfo", "DeleteKeyByAlias", "KeyInfo", "DeleteModel", "DeleteTeam", "DeleteTeam",
	}
	if c := f.Calls(); !reflect.DeepEqual(c, wantCalls) {
		t.Fatalf("Calls() = %v\nwant %v", c, wantCalls)
	}
}

func TestFakeLiteLLMKeyDurationAndForget(t *testing.T) {
	ctx := context.Background()
	f := testutil.NewFakeLiteLLM()
	clock := testutil.NewFakeClock(testutil.ClockStart)
	f.UseClock(clock.Now)

	req := litellm.KeyRequest{TeamID: "acme", Alias: "tenant-acme/ci", Models: []string{"m1"}, Duration: "90m"}
	secret, err := f.CreateKey(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	info, err := f.KeyInfo(ctx, secret)
	if want := testutil.ClockStart.Add(90 * time.Minute); err != nil || info.Expires == nil || !info.Expires.Equal(want) {
		t.Fatalf("KeyInfo = %+v, %v; want Expires %s", info, err, want)
	}
	if got := f.CreatedKeys(); len(got) != 1 || got[0].Secret != secret || !reflect.DeepEqual(got[0].Request, req) {
		t.Fatalf("CreatedKeys() = %+v, want one entry for %+v", got, req)
	}
	if _, err := f.CreateKey(ctx, litellm.KeyRequest{Alias: "bad", Duration: "soon"}); err == nil {
		t.Fatal("CreateKey accepted an invalid duration")
	}

	calls := len(f.Calls())
	f.ForgetKeys("tenant-acme/ci")
	if len(f.Calls()) != calls {
		t.Fatal("ForgetKeys was journaled as a call")
	}
	if _, err := f.KeyInfo(ctx, secret); !litellm.IsNotFound(err) {
		t.Fatalf("KeyInfo after ForgetKeys: err = %v, want not found", err)
	}
}

func TestFakeKeycloakGroups(t *testing.T) {
	ctx := context.Background()
	f := testutil.NewFakeKeycloak()

	id, err := f.EnsureGroup(ctx, "tenants/acme")
	if err != nil || id == "" {
		t.Fatalf("EnsureGroup = %q, %v", id, err)
	}
	again, err := f.EnsureGroup(ctx, "tenants/acme")
	if err != nil || again != id {
		t.Fatalf("EnsureGroup again = %q, %v; want %q", again, err, id)
	}
	if ok, err := f.GroupExists(ctx, "tenants"); err != nil || !ok {
		t.Fatalf("parent group not created: %v, %v", ok, err)
	}
	if _, err := f.EnsureGroup(ctx, "tenants//x"); err == nil {
		t.Fatal("EnsureGroup accepted an empty segment")
	}

	f.SetDown(true)
	if _, err := f.GroupExists(ctx, "tenants/acme"); !keycloak.IsUnavailable(err) {
		t.Fatalf("GroupExists while down: err = %v, want unavailable", err)
	}
	f.SetDown(false)

	if err := f.DeleteGroup(ctx, "tenants/acme"); err != nil {
		t.Fatal(err)
	}
	if err := f.DeleteGroup(ctx, "tenants/acme"); err != nil {
		t.Fatalf("DeleteGroup of a missing group: %v", err)
	}
	if ok, _ := f.GroupExists(ctx, "tenants/acme"); ok {
		t.Fatal("group still exists after delete")
	}
	if g := f.Groups(); !reflect.DeepEqual(g, []string{"tenants"}) {
		t.Fatalf("Groups() = %v, want [tenants]", g)
	}
	wantCalls := []string{
		"EnsureGroup", "EnsureGroup", "GroupExists", "EnsureGroup", "GroupExists", "DeleteGroup", "DeleteGroup", "GroupExists",
	}
	if c := f.Calls(); !reflect.DeepEqual(c, wantCalls) {
		t.Fatalf("Calls() = %v\nwant %v", c, wantCalls)
	}
}

func TestFakePrometheusScalars(t *testing.T) {
	ctx := context.Background()
	f := testutil.NewFakePrometheus()
	q := `sum(litellm_total_tokens{team="acme"})`

	if v, ok, err := f.Scalar(ctx, q, time.Now()); err != nil || ok || v != 0 {
		t.Fatalf("unset query = %v, %v, %v; want 0, false, nil", v, ok, err)
	}
	f.Set(q, 1234, true)
	if v, ok, err := f.Scalar(ctx, q, time.Now()); err != nil || !ok || v != 1234 {
		t.Fatalf("Scalar = %v, %v, %v; want 1234, true, nil", v, ok, err)
	}
	f.SetDown(true)
	if _, _, err := f.Scalar(ctx, q, time.Now()); !promql.IsUnavailable(err) {
		t.Fatalf("Scalar while down: err = %v, want unavailable", err)
	}
	if c := f.Calls(); !reflect.DeepEqual(c, []string{"Scalar", "Scalar", "Scalar"}) {
		t.Fatalf("Calls() = %v", c)
	}
}

func TestFakeClockAdvances(t *testing.T) {
	start := time.Date(2026, 11, 30, 23, 59, 0, 0, time.UTC)
	c := testutil.NewFakeClock(start)
	if !c.Now().Equal(start) {
		t.Fatalf("Now() = %v, want %v", c.Now(), start)
	}
	c.Advance(2 * time.Minute)
	if want := start.Add(2 * time.Minute); !c.Now().Equal(want) {
		t.Fatalf("after Advance, Now() = %v, want %v", c.Now(), want)
	}
}

func TestJournalOrdersCallsAcrossFakes(t *testing.T) {
	ctx := context.Background()
	j := testutil.NewJournal()
	lite, kc := testutil.NewFakeLiteLLM(), testutil.NewFakeKeycloak()
	lite.UseJournal(j)
	kc.UseJournal(j)
	var hooked []string
	j.OnRecord(func(e string) { hooked = append(hooked, e) })

	if err := lite.DeleteTeam(ctx, "acme"); err != nil {
		t.Fatal(err)
	}
	if err := kc.DeleteGroup(ctx, "tenants/acme"); err != nil {
		t.Fatal(err)
	}
	kc.SetDown(true)
	if _, err := kc.EnsureGroup(ctx, "tenants/acme"); err == nil {
		t.Fatal("EnsureGroup while down: want an error")
	}

	want := []string{"LiteLLM.DeleteTeam", "Keycloak.DeleteGroup", "Keycloak.EnsureGroup"}
	if got := j.Entries(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Entries() = %v, want %v", got, want)
	}
	if !reflect.DeepEqual(hooked, want) {
		t.Fatalf("hook saw %v, want %v", hooked, want)
	}
}

func TestFakeLiteLLMUpdateKeyModels(t *testing.T) {
	f := testutil.NewFakeLiteLLM()
	ctx := context.Background()
	secret, err := f.CreateKey(ctx, litellm.KeyRequest{TeamID: "acme", Alias: "a", Models: []string{"m1"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.UpdateKeyModels(ctx, secret, []string{"m1", "m2"}); err != nil {
		t.Fatal(err)
	}
	if keys := f.Keys(); len(keys) != 1 || !slices.Equal(keys[0].Models, []string{"m1", "m2"}) {
		t.Fatalf("keys = %+v", keys)
	}
	if err := f.UpdateKeyModels(ctx, "sk-unknown", []string{"m1"}); !litellm.IsNotFound(err) {
		t.Fatalf("unknown key: %v", err)
	}
}
