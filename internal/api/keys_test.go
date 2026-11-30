// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/api/apitest"
	"jazo.ai/platform/internal/product"
)

// keyValue is a canary standing for the value of an API key.
const keyValue = "sk-CANARY-key-value-9d41"

// issuing makes the fake play the operator: the Secret of every key created
// appears, controlled by it, holding keyValue.
func issuing(e *env) *env {
	e.fake.OnCreateKey = func(f *apitest.FakeProduct, k *v1alpha1.ApiKey) {
		f.AddSecret(k.Namespace, product.KeySecretName(k.Name), keyValue, k.UID)
	}
	return e
}

func seedKey(e *env, tenant, name string, mutate ...func(*v1alpha1.ApiKey)) {
	k := &v1alpha1.ApiKey{ObjectMeta: metav1.ObjectMeta{Namespace: product.TenantNamespace(tenant), Name: name,
		CreationTimestamp: metav1.Date(2026, 11, 1, 8, 30, 0, 0, time.UTC)}, Spec: v1alpha1.ApiKeySpec{Name: name}}
	for _, m := range mutate {
		m(k)
	}
	e.fake.AddKey(k)
}

func TestKeys_createReturnsTheValueOfTheNewKey(t *testing.T) {
	e := issuing(newEnv(t))
	rec := e.call(t, "adminA", "POST", "/api/v1/tenants/a/keys", `{"name":"ci"}`)
	wantStatus(t, rec, 201, "")
	body := decode(t, rec)
	if body["name"] != "ci" || body["value"] != keyValue || len(body) != 3 {
		t.Fatalf("body = %v, want exactly name, value and equivalent", body)
	}
	eq, _ := body["equivalent"].(map[string]any)
	if eq["cli"] != "jazo key create 'ci' --tenant 'a'" {
		t.Errorf("equivalent = %v", eq)
	}
	if strings.Contains(fmt.Sprint(eq), keyValue) {
		t.Error("the value is in equivalent")
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Content-Type") != "application/json" {
		t.Errorf("headers = %v", rec.Header())
	}
	k, ok := e.fake.Key("tenant-a", "ci")
	if !ok || k.Spec.Name != "ci" || len(k.Spec.Models) != 0 || k.Spec.ExpiresAt != nil || len(k.Spec.ExportTo) != 0 {
		t.Errorf("created key = %+v", k)
	}
	if got, want := e.fake.Calls(), []string{"GetTenant(a)", "CreateKey(tenant-a/ci)", "WaitOwnedKeySecret(tenant-a/ci-apikey)"}; !slices.Equal(got, want) {
		t.Errorf("calls = %v, want %v", got, want)
	}
	if e.fake.LastKeyWait() != 30*time.Second {
		t.Errorf("wait = %s, want 30s", e.fake.LastKeyWait())
	}
	// A platform administrator may do the same in any tenant.
	wantStatus(t, e.call(t, "platformAdmin", "POST", "/api/v1/tenants/b/keys", `{"name":"ci"}`), 201, "")
}

// The Secret that is there belongs to an earlier key of the same name: it is
// never handed out. The key stays, with a French message telling to redo it.
func TestKeys_secretNotIssuedIs504WithoutValue(t *testing.T) {
	for name, setup := range map[string]func(*env){
		"stale secret of a deleted key": func(e *env) { e.fake.AddSecret("tenant-a", "ci-apikey", keyValue, "uid-of-a-deleted-key") },
		"no secret":                     func(*env) {},
		"service unavailable during the wait": func(e *env) {
			e.fake.Fail("WaitOwnedKeySecret", apierrors.NewServiceUnavailable("down"))
		},
		"too many requests during the wait": func(e *env) {
			e.fake.Fail("WaitOwnedKeySecret", apierrors.NewTooManyRequests("slow down", 1))
		},
		"network timeout during the wait": func(e *env) {
			e.fake.Fail("WaitOwnedKeySecret", &net.DNSError{IsTimeout: true, Err: "i/o timeout"})
		},
		"client cancelled": func(e *env) { e.fake.Fail("WaitOwnedKeySecret", context.Canceled) },
		"read forbidden until the deadline": func(e *env) {
			e.fake.Fail("WaitOwnedKeySecret", fmt.Errorf("%w: read of the Secret forbidden", product.ErrTimeout))
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			setup(e)
			rec := e.call(t, "adminA", "POST", "/api/v1/tenants/a/keys", `{"name":"ci"}`)
			wantStatus(t, rec, 504, "key_not_issued")
			if strings.Contains(rec.Body.String(), keyValue) || strings.Contains(rec.Body.String(), "value") {
				t.Errorf("body carries a value: %s", rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "supprimez") {
				t.Errorf("message does not tell to delete and recreate: %s", rec.Body.String())
			}
			if strings.Contains(e.logs.String(), keyValue) {
				t.Error("the value is in the log")
			}
			if _, ok := e.fake.Key("tenant-a", "ci"); !ok {
				t.Error("the key must stay")
			}
			list := e.call(t, "adminA", "GET", "/api/v1/tenants/a/keys", "")
			wantStatus(t, list, 200, "")
			if got := names(t, decode(t, list), "keys"); !slices.Equal(got, []string{"ci"}) {
				t.Errorf("keys = %v, want the key listed", got)
			}
		})
	}
}

// A key that already exists is never read back: 409, and no Secret is read.
func TestKeys_existingKeyIs409AndItsSecretIsNeverRead(t *testing.T) {
	e := newEnv(t)
	seedKey(e, "a", "ci")
	e.fake.AddSecret("tenant-a", "ci-apikey", keyValue, "uid-1")
	rec := e.call(t, "adminA", "POST", "/api/v1/tenants/a/keys", `{"name":"ci"}`)
	wantStatus(t, rec, 409, "conflict")
	if strings.Contains(rec.Body.String(), keyValue) {
		t.Errorf("value in body: %s", rec.Body.String())
	}
	for _, c := range e.fake.Calls() {
		if strings.HasPrefix(c, "WaitOwnedKeySecret") {
			t.Errorf("a Secret was read: %v", e.fake.Calls())
		}
	}
}

func TestKeys_viewerMayListButNotWrite(t *testing.T) {
	e := newEnv(t)
	seedKey(e, "a", "ci")
	for _, r := range []resRoute{{"POST", "/api/v1/tenants/a/keys", `{"name":"x"}`}, {"DELETE", "/api/v1/tenants/a/keys/ci", ""}} {
		before := len(e.fake.Calls())
		wantStatus(t, e.call(t, "viewerA", r.method, r.path, r.body), 403, "forbidden")
		if len(e.fake.Calls()) != before {
			t.Errorf("%s %s as viewer: backend called: %v", r.method, r.path, e.fake.Calls())
		}
	}
	rec := e.call(t, "viewerA", "GET", "/api/v1/tenants/a/keys", "")
	wantStatus(t, rec, 200, "")
	wantStatus(t, e.call(t, "roleless", "GET", "/api/v1/tenants/a/keys", ""), 403, "forbidden")
	wantStatus(t, e.call(t, "", "GET", "/api/v1/tenants/a/keys", ""), 401, "unauthenticated")
}

// A tenant outside the caller's scope: the same 404 as an unknown route,
// before any backend call.
func TestKeys_outOfScopeIs404AndNoBackendCall(t *testing.T) {
	base := newEnv(t)
	want := notFoundBytes()
	for _, r := range keyRoutes {
		for _, caller := range []string{"adminB", "adminGhost"} {
			e := base.reset()
			if got := flat(e.call(t, caller, r.method, r.path, r.body)); got != want {
				t.Errorf("%s %s as %s: %s, want %s", r.method, r.path, caller, got, want)
			}
			if c := e.fake.Calls(); len(c) != 0 {
				t.Errorf("%s %s as %s: backend called: %v", r.method, r.path, caller, c)
			}
		}
	}
}

var keyRoutes = []resRoute{
	{"GET", "/api/v1/tenants/a/keys", ""},
	{"POST", "/api/v1/tenants/a/keys", `{"name":"ci"}`},
	{"DELETE", "/api/v1/tenants/a/keys/ci", ""},
}

func TestKeys_missingTenantIsTheSame404(t *testing.T) {
	base := newEnv(t)
	want := notFoundBytes()
	for _, r := range keyRoutes {
		e := issuing(base.reset())
		rr := swapTenant(r, "ghost")
		if got := flat(e.call(t, "platformAdmin", rr.method, rr.path, rr.body)); got != want {
			t.Errorf("%s %s: %s, want %s", rr.method, rr.path, got, want)
		}
		if w := e.fake.Writes(); len(w) != 0 {
			t.Errorf("%s %s: wrote %v", rr.method, rr.path, w)
		}
	}
}

func TestKeys_tenantNotReadyIs409(t *testing.T) {
	e := issuing(newEnv(t))
	e.fake.AddTenant(notReady(tenantObj("a", "A")))
	wantStatus(t, e.call(t, "adminA", "POST", "/api/v1/tenants/a/keys", `{"name":"ci"}`), 409, "conflict")
	if w := e.fake.Writes(); len(w) != 0 {
		t.Errorf("wrote %v", w)
	}
}

func TestKeys_createValidatesTheBody(t *testing.T) {
	e := issuing(newEnv(t))
	for name, body := range map[string]string{
		"reserved suffix": `{"name":"ci-apikey"}`,
		"only the suffix": `{"name":"-apikey"}`,
		"empty":           `{"name":""}`,
		"missing":         `{}`,
		"capital":         `{"name":"Ci"}`,
		"underscore":      `{"name":"a_b"}`,
		"too long":        `{"name":"` + strings.Repeat("a", 57) + `"}`,
		"unknown field":   `{"name":"ci","models":["x"]}`,
		"two values":      `{"name":"ci"}{"name":"cj"}`,
		"not json":        `name=ci`,
		"wrong type":      `{"name":3}`,
	} {
		before := len(e.fake.Writes())
		rec := e.call(t, "adminA", "POST", "/api/v1/tenants/a/keys", body)
		wantStatus(t, rec, 400, "invalid_request")
		if strings.Contains(rec.Body.String(), "ci-apikey") {
			t.Errorf("%s: the name is echoed: %s", name, rec.Body.String())
		}
		if len(e.fake.Writes()) != before {
			t.Errorf("%s: wrote", name)
		}
	}
	wantStatus(t, e.callCT(t, "adminA", "POST", "/api/v1/tenants/a/keys", `{"name":"ci"}`, "text/plain"), 400, "invalid_request")
	if len(e.fake.Writes()) != 0 {
		t.Errorf("wrote %v", e.fake.Writes())
	}
}

func TestKeys_listShowsNamePhaseAndCreationOnly(t *testing.T) {
	e := newEnv(t)
	ready := func(k *v1alpha1.ApiKey) {
		k.Status.SecretRef = &corev1.LocalObjectReference{Name: "zz-apikey"}
		k.Status.KeyAlias = canary
		k.Annotations = map[string]string{"note": canary}
		k.Spec.Models = []string{canary}
		k.Status.Conditions = []metav1.Condition{{Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue}}
	}
	seedKey(e, "a", "zz", ready)
	seedKey(e, "a", "bb", func(k *v1alpha1.ApiKey) {
		k.Status.Conditions = []metav1.Condition{{Type: v1alpha1.ConditionReady, Status: metav1.ConditionFalse, Reason: "Expired", Message: canary}}
	})
	seedKey(e, "a", "aa")
	seedKey(e, "b", "other")
	rec := e.call(t, "viewerA", "GET", "/api/v1/tenants/a/keys", "")
	wantStatus(t, rec, 200, "")
	if strings.Contains(rec.Body.String(), canary) || strings.Contains(rec.Body.String(), "apikey") || strings.Contains(rec.Body.String(), "other") {
		t.Fatalf("internals leak: %s", rec.Body.String())
	}
	keys := decode(t, rec)["keys"].([]any)
	if len(keys) != 3 {
		t.Fatalf("keys = %v", keys)
	}
	want := []struct{ name, phase string }{{"aa", "Pending"}, {"bb", "NotReady"}, {"zz", "Ready"}}
	for i, w := range want {
		k := keys[i].(map[string]any)
		if k["name"] != w.name || k["phase"] != w.phase || k["createdAt"] != "2026-11-01T08:30:00Z" || len(k) != 3 {
			t.Errorf("key %d = %v, want name %s, phase %s, createdAt and nothing else", i, k, w.name, w.phase)
		}
	}
	e2 := newEnv(t)
	if !strings.Contains(e2.call(t, "adminA", "GET", "/api/v1/tenants/a/keys", "").Body.String(), `"keys":[]`) {
		t.Error("an empty list must be [], never null")
	}
}

func TestKeys_deleteRevokes(t *testing.T) {
	e := newEnv(t)
	seedKey(e, "a", "ci")
	rec := e.call(t, "adminA", "DELETE", "/api/v1/tenants/a/keys/ci", "")
	wantStatus(t, rec, 200, "")
	body := decode(t, rec)
	eq, _ := body["equivalent"].(map[string]any)
	if body["name"] != "ci" || eq["cli"] != "jazo key revoke 'ci' --tenant 'a'" {
		t.Errorf("body = %v", body)
	}
	if _, ok := e.fake.Key("tenant-a", "ci"); ok {
		t.Error("the key is still there")
	}
	wantStatus(t, e.call(t, "adminA", "DELETE", "/api/v1/tenants/a/keys/ci", ""), 404, "not_found")
	// Another tenant's key of the same name is not reachable through this one.
	seedKey(e, "b", "theirs")
	wantStatus(t, e.call(t, "adminA", "DELETE", "/api/v1/tenants/a/keys/theirs", ""), 404, "not_found")
	if _, ok := e.fake.Key("tenant-b", "theirs"); !ok {
		t.Error("a key of another tenant was deleted")
	}
}

func TestKeys_deleteRefusesWhatThePlatformManages(t *testing.T) {
	e := newEnv(t)
	yes := true
	seedKey(e, "a", "flux", func(k *v1alpha1.ApiKey) { k.Labels = map[string]string{product.FluxKustomizationLabel: "x"} })
	seedKey(e, "a", "chat", func(k *v1alpha1.ApiKey) {
		k.OwnerReferences = []metav1.OwnerReference{{APIVersion: "jazo.ai/v1alpha1", Kind: "Tenant", Name: "a", UID: "t", Controller: &yes}}
	})
	for _, name := range []string{"flux", "chat"} {
		wantStatus(t, e.call(t, "adminA", "DELETE", "/api/v1/tenants/a/keys/"+name, ""), 409, "conflict")
	}
	if w := e.fake.Writes(); len(w) != 0 {
		t.Errorf("wrote %v", w)
	}
}

func TestKeys_invalidKeyInPathIs404WithoutBackendCall(t *testing.T) {
	e := newEnv(t)
	for _, k := range []string{"Bad", "a_b", strings.Repeat("a", 60)} {
		if got := flat(e.call(t, "adminA", "DELETE", "/api/v1/tenants/a/keys/"+k, "")); got != notFoundBytes() {
			t.Errorf("key %q: %s", k, got)
		}
	}
	if c := e.fake.Calls(); len(c) != 0 {
		t.Errorf("backend called: %v", c)
	}
}

func TestKeys_backendFailuresUseTheFixedMessages(t *testing.T) {
	e := issuing(newEnv(t))
	e.fake.Fail("CreateKey", errors.New(canary))
	rec := e.call(t, "adminA", "POST", "/api/v1/tenants/a/keys", `{"name":"ci"}`)
	wantStatus(t, rec, 500, "internal")
	if strings.Contains(rec.Body.String(), canary) {
		t.Errorf("backend text in the body: %s", rec.Body.String())
	}
}

// The value appears in the answer to the creation and nowhere else: not in
// the log (any level), not in the list, not in any error, not in equivalent.
func TestKeyValue_neverLeaks(t *testing.T) {
	e := issuing(newEnv(t))
	var others []*httptest.ResponseRecorder
	add := func(rec *httptest.ResponseRecorder) { others = append(others, rec) }

	created := e.call(t, "adminA", "POST", "/api/v1/tenants/a/keys", `{"name":"ci"}`)
	wantStatus(t, created, 201, "")
	if strings.Count(created.Body.String(), keyValue) != 1 {
		t.Fatalf("the value must be in the creation answer exactly once: %s", created.Body.String())
	}
	add(e.call(t, "adminA", "GET", "/api/v1/tenants/a/keys", ""))
	add(e.call(t, "viewerA", "GET", "/api/v1/tenants/a/keys", ""))
	add(e.call(t, "adminA", "POST", "/api/v1/tenants/a/keys", `{"name":"ci"}`))       // 409
	add(e.call(t, "adminA", "POST", "/api/v1/tenants/a/keys", `{"name":"x-apikey"}`)) // 400
	add(e.call(t, "viewerA", "POST", "/api/v1/tenants/a/keys", `{"name":"z"}`))       // 403
	add(e.call(t, "adminB", "GET", "/api/v1/tenants/a/keys", ""))                     // 404
	add(e.call(t, "adminA", "DELETE", "/api/v1/tenants/a/keys/missing", ""))          // 404
	e.fake.OnCreateKey = nil
	add(e.call(t, "adminA", "POST", "/api/v1/tenants/a/keys", `{"name":"late"}`)) // 504
	// A second key whose Secret is the first's, under another owner.
	e.fake.AddSecret("tenant-a", "stale-apikey", keyValue, "uid-gone")
	add(e.call(t, "adminA", "POST", "/api/v1/tenants/a/keys", `{"name":"stale"}`)) // 504
	// A backend that fails with text.
	e.fake.Fail("WaitOwnedKeySecret", fmt.Errorf("boom %w", product.ErrTimeout))
	add(e.call(t, "adminA", "POST", "/api/v1/tenants/a/keys", `{"name":"boom"}`))
	add(e.call(t, "adminA", "DELETE", "/api/v1/tenants/a/keys/ci", ""))

	for i, rec := range others {
		if strings.Contains(rec.Body.String(), keyValue) {
			t.Errorf("response %d (%d) carries the value: %s", i, rec.Code, rec.Body.String())
		}
		for h, v := range rec.Header() {
			if strings.Contains(strings.Join(v, ","), keyValue) {
				t.Errorf("response %d: header %s carries the value", i, h)
			}
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("response %d: Cache-Control = %q", i, rec.Header().Get("Cache-Control"))
		}
	}
	if strings.Contains(e.logs.String(), keyValue) {
		t.Errorf("the value is in the log:\n%s", e.logs.String())
	}
	for _, c := range e.fake.Calls() {
		if strings.Contains(c, keyValue) {
			t.Errorf("the value is in a backend call: %s", c)
		}
	}
}

// A read that hangs is cut at the deadline of the wait, and the answer is the
// same 504 with the duration in its message.
func TestKeys_theWholeWaitIsBounded(t *testing.T) {
	e := newEnv(t)
	e.fake.BlockWait = true
	e.h = NewHandler(Options{Verifier: e.v, Product: e.fake, Catalog: e.cat, Version: "v", KeyWait: 50 * time.Millisecond,
		Log: slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	start := time.Now()
	rec := e.call(t, "adminA", "POST", "/api/v1/tenants/a/keys", `{"name":"ci"}`)
	wantStatus(t, rec, 504, "key_not_issued")
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("answered after %s", d)
	}
	if _, ok := e.fake.Key("tenant-a", "ci"); !ok {
		t.Error("the key must stay")
	}
}

// Whatever the list shows can be revoked, a name ending in -apikey included
// (the CLI accepts one); an invalid label is still refused before any call.
func TestKeys_listedKeyIsAlwaysRevocable(t *testing.T) {
	e := newEnv(t)
	seedKey(e, "a", "ci-apikey")
	rec := e.call(t, "adminA", "GET", "/api/v1/tenants/a/keys", "")
	if got := names(t, decode(t, rec), "keys"); !slices.Equal(got, []string{"ci-apikey"}) {
		t.Fatalf("keys = %v", got)
	}
	wantStatus(t, e.call(t, "adminA", "DELETE", "/api/v1/tenants/a/keys/ci-apikey", ""), 200, "")
	if _, ok := e.fake.Key("tenant-a", "ci-apikey"); ok {
		t.Error("the key is still there")
	}
	before := len(e.fake.Calls())
	for _, k := range []string{"Bad", "a_b", strings.Repeat("a", 57)} {
		if got := flat(e.call(t, "adminA", "DELETE", "/api/v1/tenants/a/keys/"+k, "")); got != notFoundBytes() {
			t.Errorf("key %q: %s", k, got)
		}
	}
	if len(e.fake.Calls()) != before {
		t.Errorf("backend called for an invalid name: %v", e.fake.Calls())
	}
}

func TestKeys_aKeyBeingDeletedSaysSoAndStaysDeletable(t *testing.T) {
	e := newEnv(t)
	now := metav1.Now()
	seedKey(e, "a", "going", func(k *v1alpha1.ApiKey) {
		k.DeletionTimestamp = &now
		k.Status.Conditions = []metav1.Condition{{Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue}}
	})
	rec := e.call(t, "adminA", "GET", "/api/v1/tenants/a/keys", "")
	if k := decode(t, rec)["keys"].([]any)[0].(map[string]any); k["phase"] != "Deleting" {
		t.Errorf("key = %v, want phase Deleting", k)
	}
	wantStatus(t, e.call(t, "adminA", "DELETE", "/api/v1/tenants/a/keys/going", ""), 200, "")
}
