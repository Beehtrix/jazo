// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"errors"
	"net"
	"slices"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"jazo.ai/platform/api/v1alpha1"
)

func TestTenants_listIsFilteredToTheCallersTenants(t *testing.T) {
	e := newEnv(t)
	for caller, want := range map[string][]string{
		"platformAdmin": {"a", "b", "chat", "default"},
		"adminA":        {"a"},
		"viewerA":       {"a"},
		"adminB":        {"b"},
		"adminGhost":    {}, // its group exists, its Tenant object does not: absent
	} {
		rec := e.call(t, caller, "GET", "/api/v1/tenants", "")
		wantStatus(t, rec, 200, "")
		if got := names(t, decode(t, rec), "tenants"); !slices.Equal(got, want) {
			t.Errorf("%s: tenants %v, want %v", caller, got, want)
		}
	}
	wantStatus(t, e.call(t, "roleless", "GET", "/api/v1/tenants", ""), 403, "forbidden")
	wantStatus(t, e.call(t, "", "GET", "/api/v1/tenants", ""), 401, "unauthenticated")
	if !strings.Contains(e.call(t, "adminGhost", "GET", "/api/v1/tenants", "").Body.String(), `"tenants":[]`) {
		t.Error("an empty list must be [], never null")
	}
}

func TestTenants_getShowsExplicitFieldsOnly(t *testing.T) {
	e := newEnv(t)
	secret := tenantObj("a", "Équipe A", "a/m1")
	secret.Annotations = map[string]string{"note": canary}
	secret.ManagedFields = []metav1.ManagedFieldsEntry{{Manager: canary}}
	secret.Spec.OIDCGroups = []string{canary}
	secret.Status.Namespace = canary
	e.fake.AddTenant(secret)
	rec := e.call(t, "viewerA", "GET", "/api/v1/tenants/a", "")
	wantStatus(t, rec, 200, "")
	if strings.Contains(rec.Body.String(), canary) || strings.Contains(rec.Body.String(), "managedFields") {
		t.Fatalf("internals leak: %s", rec.Body.String())
	}
	tn := decode(t, rec)["tenant"].(map[string]any)
	if tn["name"] != "a" || tn["displayName"] != "Équipe A" {
		t.Errorf("tenant = %v", tn)
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers = %v", rec.Header())
	}
}

// Every route with {tenant}: a caller with no role in it gets the same 404 as
// an unknown route, and the backend is never called.
func TestTenantRoutes_outOfScopeIs404AndNoBackendCall(t *testing.T) {
	base := newEnv(t)
	want := notFoundBytes()
	for _, r := range tenantRoutes {
		e := base.reset()
		if got := flat(e.call(t, "adminB", r.method, r.path, r.body)); got != want {
			t.Errorf("%s %s as adminB: %s, want %s", r.method, r.path, got, want)
		}
		if got := flat(e.call(t, "adminGhost", r.method, r.path, r.body)); got != want {
			t.Errorf("%s %s as adminGhost: %s, want %s", r.method, r.path, got, want)
		}
		if calls := e.fake.Calls(); len(calls) != 0 {
			t.Errorf("%s %s: backend called: %v", r.method, r.path, calls)
		}
	}
}

// A tenant that does not exist (platform admin typo, group that outlived its
// tenant): the handler's 404 is byte-identical to the middleware's, and
// nothing is written.
func TestTenantRoutes_missingTenantIsTheSame404(t *testing.T) {
	base := newEnv(t)
	want := notFoundBytes()
	for _, r := range tenantRoutes {
		for _, caller := range []string{"platformAdmin", "adminGhost"} {
			if caller == "adminGhost" && isWrite(r) {
				continue // a write is for platform administrators only
			}
			e := base.reset()
			rr := swapTenant(r, "ghost")
			if r.method == "DELETE" && strings.HasSuffix(rr.path, "ghost") {
				rr.body = `{"confirm":"ghost"}`
			}
			if got := flat(e.call(t, caller, rr.method, rr.path, rr.body)); got != want {
				t.Errorf("%s %s as %s: %s, want %s", rr.method, rr.path, caller, got, want)
			}
			if w := e.fake.Writes(); len(w) != 0 {
				t.Errorf("%s %s: wrote %v", rr.method, rr.path, w)
			}
		}
	}
}

// Writes are for platform administrators: 403 for everyone else, before any call.
func TestWrites_areForPlatformAdminsOnly(t *testing.T) {
	base := newEnv(t)
	var routes []resRoute
	for _, r := range append(append([]resRoute{}, tenantRoutes...), platformRoutes...) {
		if isWrite(r) {
			routes = append(routes, r)
		}
	}
	for _, caller := range []string{"adminA", "viewerA", "roleless"} {
		for _, r := range routes {
			e := base.reset()
			rec := e.call(t, caller, r.method, r.path, r.body)
			wantStatus(t, rec, 403, "forbidden")
			if c := e.fake.Calls(); len(c) != 0 {
				t.Errorf("%s %s as %s: backend called: %v", r.method, r.path, caller, c)
			}
		}
	}
	// adminB on a tenant it does not belong to: 404, not 403 (checked above too).
	for _, r := range routes {
		e := base.reset()
		for _, c := range []string{"adminB"} {
			rec := e.call(t, c, r.method, r.path, r.body)
			if strings.Contains(r.path, "/tenants/a") {
				wantStatus(t, rec, 404, "not_found")
			} else {
				wantStatus(t, rec, 403, "forbidden")
			}
		}
	}
}

func TestReads_viewerCanReadItsOwnTenantOnly(t *testing.T) {
	e := newEnv(t)
	wantStatus(t, e.call(t, "viewerA", "GET", "/api/v1/tenants/a", ""), 200, "")
	wantStatus(t, e.call(t, "viewerA", "GET", "/api/v1/tenants/b", ""), 404, "not_found")
	wantStatus(t, e.call(t, "viewerA", "GET", "/api/v1/tenants/a/models", ""), 200, "")
	wantStatus(t, e.call(t, "viewerA", "GET", "/api/v1/tenants/b/models", ""), 404, "not_found")
}

func TestTenants_invalidNamesNeverReachTheBackend(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"Bad_Name", "platform-admins", strings.Repeat("a", 57), "-x", "a.b"} {
		for _, r := range tenantRoutes {
			rr := swapTenant(r, p)
			rec := e.call(t, "platformAdmin", rr.method, rr.path, rr.body)
			wantStatus(t, rec, 404, "not_found")
		}
	}
	for _, name := range []string{"Bad_Name", "platform-admins", strings.Repeat("a", 57), "", "a b", "é"} {
		rec := e.call(t, "platformAdmin", "POST", "/api/v1/tenants", `{"name":"`+name+`"}`)
		wantStatus(t, rec, 400, "invalid_request")
	}
	if c := e.fake.Calls(); len(c) != 0 {
		t.Errorf("backend called: %v", c)
	}
}

func TestWrites_bodyRules(t *testing.T) {
	base := newEnv(t)
	long := strings.Repeat("é", 129)
	for name, c := range map[string]struct{ body, ct string }{
		"no content type":     {`{"name":"x"}`, ""},
		"text/plain":          {`{"name":"x"}`, "text/plain"},
		"unknown field":       {`{"name":"x","admin":true}`, jsonCT},
		"trailing data":       {`{"name":"x"} {"name":"y"}`, jsonCT},
		"trailing garbage":    {`{"name":"x"}x`, jsonCT},
		"not an object":       {`[1]`, jsonCT},
		"name is a number":    {`{"name":1}`, jsonCT},
		"quota is a string":   {`{"name":"x","tokenQuotaPerMonth":"5"}`, jsonCT},
		"quota is a float":    {`{"name":"x","tokenQuotaPerMonth":1.5}`, jsonCT},
		"quota negative":      {`{"name":"x","tokenQuotaPerMonth":-1}`, jsonCT},
		"gpu is a number":     {`{"name":"x","gpuQuota":1}`, jsonCT},
		"gpu garbage":         {`{"name":"x","gpuQuota":"lots"}`, jsonCT},
		"gpu negative":        {`{"name":"x","gpuQuota":"-1"}`, jsonCT},
		"models not list":     {`{"name":"x","allowedModels":"m"}`, jsonCT},
		"model invalid":       {`{"name":"x","allowedModels":["a b"]}`, jsonCT},
		"model duplicated":    {`{"name":"x","allowedModels":["m","m"]}`, jsonCT},
		"display too long":    {`{"name":"x","displayName":"` + long + `"}`, jsonCT},
		"display has newline": {`{"name":"x","displayName":"a\nb"}`, jsonCT},
		"display has escape":  {`{"name":"x","displayName":"a\u001bb"}`, jsonCT},
		"empty":               {``, jsonCT},
		"malformed":           {`{"name":`, jsonCT},
	} {
		e := base.reset()
		rec := e.callCT(t, "platformAdmin", "POST", "/api/v1/tenants", c.body, c.ct)
		if rec.Code != 400 || errorCode(t, rec) != "invalid_request" {
			t.Errorf("%s: got %d %s", name, rec.Code, rec.Body.String())
		}
		if calls := e.fake.Calls(); len(calls) != 0 {
			t.Errorf("%s: backend called: %v", name, calls)
		}
	}
}

func TestTenants_create(t *testing.T) {
	e := newEnv(t)
	rec := e.call(t, "platformAdmin", "POST", "/api/v1/tenants",
		`{"name":"new","displayName":"Nouveau","gpuQuota":"0.5","tokenQuotaPerMonth":1000,"allowedModels":["m1","new/m2"]}`)
	wantStatus(t, rec, 201, "")
	got, ok := e.fake.Tenant("new")
	if !ok || got.Spec.DisplayName != "Nouveau" || got.Spec.GPUQuota.String() != "500m" || got.Spec.TokenQuotaPerMonth != 1000 || len(got.Spec.AllowedModels) != 2 {
		t.Fatalf("stored = %+v", got)
	}
	body := decode(t, rec)
	cli := body["equivalent"].(map[string]any)["cli"].(string)
	if want := `jazo tenant create 'new' --display-name 'Nouveau' --token-quota '1000' --gpu-quota '0.5' --models 'm1,new/m2'`; cli != want {
		t.Errorf("equivalent = %q, want %q", cli, want)
	}
	if tn := body["tenant"].(map[string]any); tn["name"] != "new" || tn["gpuQuota"] != "500m" {
		t.Errorf("tenant = %v", tn)
	}
	wantStatus(t, e.call(t, "platformAdmin", "POST", "/api/v1/tenants", `{"name":"new","displayName":"Autre"}`), 409, "conflict")
	if got, _ := e.fake.Tenant("new"); got.Spec.DisplayName != "Nouveau" {
		t.Errorf("the second create overwrote the first: %+v", got.Spec)
	}
	// Create semantics: the name is never applied over an existing tenant.
	if c := e.fake.Writes(); !slices.Equal(c, []string{"CreateTenant(new)", "CreateTenant(new)"}) {
		t.Errorf("writes = %v", c)
	}
}

// Creating a tenant that already exists is a 409 even when it appears between
// two calls (no read-then-write race).
func TestTenants_createRaceIs409(t *testing.T) {
	e := newEnv(t)
	wantStatus(t, e.call(t, "platformAdmin", "POST", "/api/v1/tenants", `{"name":"a"}`), 409, "conflict")
}

func TestTenants_displayNameRefusesFormatCharacters(t *testing.T) {
	base := newEnv(t)
	for _, r := range []string{"\u202e", "\u200b", "\u2066", "\ufeff"} {
		for _, c := range []struct{ method, path, body string }{
			{"POST", "/api/v1/tenants", `{"name":"x","displayName":"a` + r + `b"}`},
			{"PATCH", "/api/v1/tenants/a", `{"displayName":"a` + r + `b"}`},
		} {
			e := base.reset()
			wantStatus(t, e.call(t, "platformAdmin", c.method, c.path, c.body), 400, "invalid_request")
			if w := e.fake.Writes(); len(w) != 0 {
				t.Errorf("%s %s %s: wrote %v", c.method, c.path, r, w)
			}
		}
	}
}

func TestTenants_patch(t *testing.T) {
	e := newEnv(t)
	rec := e.call(t, "platformAdmin", "PATCH", "/api/v1/tenants/a", `{"displayName":"Neuf","tokenQuotaPerMonth":50,"gpuQuota":"2","allowedModels":["z","a/m1"]}`)
	wantStatus(t, rec, 200, "")
	got, _ := e.fake.Tenant("a")
	if got.Spec.DisplayName != "Neuf" || got.Spec.TokenQuotaPerMonth != 50 || got.Spec.GPUQuota.String() != "2" || len(got.Spec.AllowedModels) != 2 {
		t.Errorf("stored = %+v", got.Spec)
	}
	if _, has := decode(t, rec)["equivalent"]; !has {
		t.Error("a write answers with the key equivalent")
	}
	// A partial change leaves the other fields alone.
	wantStatus(t, e.call(t, "platformAdmin", "PATCH", "/api/v1/tenants/a", `{"displayName":"Autre"}`), 200, "")
	got, _ = e.fake.Tenant("a")
	if got.Spec.DisplayName != "Autre" || got.Spec.TokenQuotaPerMonth != 50 || len(got.Spec.AllowedModels) != 2 {
		t.Errorf("stored = %+v", got.Spec)
	}
	// I1: an empty list would revoke every key of the tenant; absent means unchanged.
	rec = e.call(t, "platformAdmin", "PATCH", "/api/v1/tenants/a", `{"allowedModels":[]}`)
	wantStatus(t, rec, 400, "invalid_request")
	if !strings.Contains(rec.Body.String(), "au moins un modèle autorisé") {
		t.Errorf("message = %s", rec.Body.String())
	}
	if got, _ = e.fake.Tenant("a"); len(got.Spec.AllowedModels) != 2 {
		t.Errorf("allowedModels = %v after the refusal", got.Spec.AllowedModels)
	}
	for _, body := range []string{`{}`, `{"displayName":null}`, `{"tokenQuotaPerMonth":-1}`, `{"gpuQuota":"x"}`, `{"allowedModels":["a b"]}`, `{"name":"b"}`} {
		wantStatus(t, e.call(t, "platformAdmin", "PATCH", "/api/v1/tenants/a", body), 400, "invalid_request")
	}
}

func TestTenants_patchRetriesOnConflict(t *testing.T) {
	conflict := apierrors.NewConflict(schema.GroupResource{Resource: "tenants"}, "a", errors.New(canary))
	e := newEnv(t)
	e.fake.Fail("ApplyTenant", conflict, conflict)
	wantStatus(t, e.call(t, "platformAdmin", "PATCH", "/api/v1/tenants/a", `{"displayName":"Retry"}`), 200, "")
	if got, _ := e.fake.Tenant("a"); got.Spec.DisplayName != "Retry" {
		t.Errorf("not written after the retries: %+v", got.Spec)
	}
	e = newEnv(t)
	for range 20 {
		e.fake.Fail("ApplyTenant", conflict)
	}
	rec := e.call(t, "platformAdmin", "PATCH", "/api/v1/tenants/a", `{"displayName":"Never"}`)
	wantStatus(t, rec, 409, "conflict")
	if strings.Contains(rec.Body.String(), canary) {
		t.Error("error text in the body")
	}
}

// The write carries the resourceVersion that was read: a change in between is
// refused by the server and the step is retried on the fresh object; a
// conflict that persists is a 409, never an overwrite.
func TestTenants_patchIsGuardedByResourceVersion(t *testing.T) {
	e := newEnv(t)
	cur, _ := e.fake.Tenant("a")
	changed := false
	e.fake.OnApplyTenant = func(*v1alpha1.Tenant) {
		if !changed {
			changed = true
			other, _ := e.fake.Tenant("a")
			other.Spec.TokenQuotaPerMonth = 777 // someone else writes first
			e.fake.AddTenant(other)
		}
	}
	wantStatus(t, e.call(t, "platformAdmin", "PATCH", "/api/v1/tenants/a", `{"displayName":"Mine"}`), 200, "")
	vs := e.fake.AppliedVersions()
	if len(vs) != 2 || vs[0] != cur.ResourceVersion || vs[1] == vs[0] || vs[1] == "" {
		t.Errorf("resourceVersions sent = %v: want the one read, then the fresh one", vs)
	}
	got, _ := e.fake.Tenant("a")
	if got.Spec.DisplayName != "Mine" || got.Spec.TokenQuotaPerMonth != 777 {
		t.Errorf("stored = %+v: the concurrent change must survive the retry", got.Spec)
	}

	e = newEnv(t)
	e.fake.OnApplyTenant = func(*v1alpha1.Tenant) {
		other, _ := e.fake.Tenant("a")
		e.fake.AddTenant(other) // a new resourceVersion on every attempt
	}
	wantStatus(t, e.call(t, "platformAdmin", "PATCH", "/api/v1/tenants/a", `{"displayName":"Lost"}`), 409, "conflict")
	if got, _ := e.fake.Tenant("a"); got.Spec.DisplayName == "Lost" {
		t.Error("a persistent conflict overwrote the tenant")
	}
}

func TestTenants_delete(t *testing.T) {
	e := newEnv(t)
	for _, body := range []string{``, `{}`, `{"confirm":""}`, `{"confirm":"b"}`, `{"confirm":"A"}`, `{"confirm":"a "}`, `{"confirm":"a","force":true}`} {
		wantStatus(t, e.call(t, "platformAdmin", "DELETE", "/api/v1/tenants/a", body), 400, "invalid_request")
	}
	for _, p := range []string{"default", "chat"} {
		wantStatus(t, e.call(t, "platformAdmin", "DELETE", "/api/v1/tenants/"+p, `{"confirm":"`+p+`"}`), 409, "conflict")
		if _, ok := e.fake.Tenant(p); !ok {
			t.Errorf("%s was deleted", p)
		}
	}
	if c := e.fake.Calls(); len(c) != 0 {
		t.Errorf("backend called before the checks passed: %v", c)
	}
	rec := e.call(t, "platformAdmin", "DELETE", "/api/v1/tenants/a", `{"confirm":"a"}`)
	wantStatus(t, rec, 200, "")
	if _, ok := e.fake.Tenant("a"); ok {
		t.Error("tenant a still exists")
	}
	if want := `jazo tenant delete 'a' --yes`; decode(t, rec)["equivalent"].(map[string]any)["cli"] != want {
		t.Errorf("equivalent = %v", decode(t, rec)["equivalent"])
	}
	// Only the Tenant is deleted: the operator's finalizer does the rest.
	if w := e.fake.Writes(); len(w) != 1 || w[0] != "DeleteTenant(a)" {
		t.Errorf("writes = %v", w)
	}
}

// The text of a backend failure goes to the log, never to the response.
func TestBackendErrors_mappingAndNoLeak(t *testing.T) {
	base := newEnv(t)
	gr := schema.GroupResource{Group: "jazo.ai", Resource: "tenants"}
	timeout := &net.DNSError{Err: canary, IsTimeout: true}
	for name, c := range map[string]struct {
		err    error
		status int
		code   string
	}{
		"not found":        {apierrors.NewNotFound(gr, canary), 404, "not_found"},
		"already exists":   {apierrors.NewAlreadyExists(gr, canary), 409, "conflict"},
		"conflict":         {apierrors.NewConflict(gr, "a", errors.New(canary)), 409, "conflict"},
		"invalid":          {apierrors.NewBadRequest(canary), 400, "invalid_request"},
		"forbidden (RBAC)": {apierrors.NewForbidden(gr, canary, errors.New(canary)), 503, "backend_unavailable"},
		"unavailable":      {apierrors.NewServiceUnavailable(canary), 503, "backend_unavailable"},
		"network":          {timeout, 503, "backend_unavailable"},
		"other":            {errors.New(canary), 500, "internal"},
	} {
		for _, r := range []struct{ method, path, body, call, caller string }{
			{"GET", "/api/v1/tenants", "", "ListTenants", "platformAdmin"},
			{"GET", "/api/v1/tenants/a", "", "GetTenant", "viewerA"},
			{"GET", "/api/v1/models", "", "ListModelDeployments", "viewerA"},
			{"DELETE", "/api/v1/tenants/a", `{"confirm":"a"}`, "DeleteTenant", "platformAdmin"},
			{"POST", "/api/v1/models", `{"model":"` + smallModel + `","name":"n"}`, "ApplyModelDeployment", "platformAdmin"},
		} {
			e := base.reset()
			e.fake.Fail(r.call, c.err)
			rec := e.call(t, r.caller, r.method, r.path, r.body)
			want, wantCode := c.status, c.code
			if r.call == "GetTenant" && c.status == 404 {
				want, wantCode = 404, "not_found"
			}
			if rec.Code != want || errorCode(t, rec) != wantCode {
				t.Errorf("%s on %s %s: got %d %s, want %d %s", name, r.method, r.path, rec.Code, rec.Body.String(), want, wantCode)
			}
			if strings.Contains(rec.Body.String(), canary) {
				t.Errorf("%s on %s %s: the error text reached the body: %s", name, r.method, r.path, rec.Body.String())
			}
			if c.status >= 500 || c.status == 409 || c.status == 400 {
				if !strings.Contains(e.logs.String(), canary) {
					t.Errorf("%s on %s %s: the error text is not in the log", name, r.method, r.path)
				}
			}
		}
	}
}
