// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/audit"
	"jazo.ai/platform/internal/product"
)

// jsonLogs gives the env a JSON log and returns the parsed records written so far.
func jsonLogs(e *env) func(t *testing.T) []map[string]any {
	buf := &bytes.Buffer{}
	e.logs = buf
	e.h = NewHandler(Options{Verifier: e.v, Product: e.fake, Audit: e.journal, Metrics: e.prom, Catalog: e.cat, Version: "v",
		Log: slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	return func(t *testing.T) []map[string]any {
		t.Helper()
		var out []map[string]any
		for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
			if line == "" {
				continue
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				t.Fatalf("log line %q: %v", line, err)
			}
			out = append(out, m)
		}
		return out
	}
}

// writeRecords are the records of the write log among all.
func writeRecords(all []map[string]any) []map[string]any {
	var out []map[string]any
	for _, m := range all {
		if m["action"] != nil {
			out = append(out, m)
		}
	}
	return out
}

// Each of the seven writes logs exactly one line on success, with who did
// what to which object, and nothing of the request or of a key value.
func TestWriteLog_oneLinePerSuccessfulWrite(t *testing.T) {
	const quota = "987654321"
	for _, c := range []struct {
		name, caller, method, path, body string
		seed                             func(*env)
		action, tenant, object           string
		status                           int
	}{
		{"tenant create", "platformAdmin", "POST", "/api/v1/tenants", `{"name":"new","displayName":"` + canary + `","tokenQuotaPerMonth":` + quota + `}`, nil, actionTenantCreate, "", "new", 201},
		{"tenant patch", "platformAdmin", "PATCH", "/api/v1/tenants/a", `{"tokenQuotaPerMonth":` + quota + `}`, nil, actionTenantPatch, "", "a", 200},
		{"tenant delete", "platformAdmin", "DELETE", "/api/v1/tenants/a", `{"confirm":"a"}`, nil, actionTenantDelete, "", "a", 200},
		{"shared model create", "platformAdmin", "POST", "/api/v1/models", `{"model":"` + smallModel + `","name":"newshared"}`, nil, actionModelCreate, "", "newshared", 201},
		{"dedicated model create", "platformAdmin", "POST", "/api/v1/tenants/a/models", `{"model":"` + smallModel + `","name":"newded"}`, nil, actionModelCreate, "a", "newded", 201},
		{"shared model delete", "platformAdmin", "DELETE", "/api/v1/models/shared-one", "", nil, actionModelDelete, "", "shared-one", 200},
		{"dedicated model delete", "platformAdmin", "DELETE", "/api/v1/tenants/a/models/m1", "", nil, actionModelDelete, "a", "m1", 200},
		{"key create", "adminA", "POST", "/api/v1/tenants/a/keys", `{"name":"ci"}`, func(e *env) { issuing(e) }, actionKeyCreate, "a", "ci", 201},
		{"key delete", "adminA", "DELETE", "/api/v1/tenants/a/keys/ci", "", func(e *env) { seedKey(e, "a", "ci") }, actionKeyDelete, "a", "ci", 200},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			if c.seed != nil {
				c.seed(e)
			}
			records := jsonLogs(e)
			wantStatus(t, e.call(t, c.caller, c.method, c.path, c.body), c.status, "")
			got := writeRecords(records(t))
			if len(got) != 1 {
				t.Fatalf("%d write lines, want 1: %s", len(got), e.logs.String())
			}
			m := got[0]
			if m["level"] != "INFO" || m["action"] != c.action || m["tenant"] != c.tenant || m["object"] != c.object ||
				m["subject"] != c.caller || m["username"] != "alice" {
				t.Errorf("record = %v, want action %s tenant %q object %q subject %s", m, c.action, c.tenant, c.object, c.caller)
			}
			for _, secret := range []string{quota, canary, keyValue} {
				if strings.Contains(e.logs.String(), secret) {
					t.Errorf("%q is in the log: %s", secret, e.logs.String())
				}
			}
		})
	}
}

// A refused or failed write is not an action: no line.
func TestWriteLog_noneOnRefusals(t *testing.T) {
	e := newEnv(t)
	seedKey(e, "a", "flux", func(k *v1alpha1.ApiKey) { k.Labels = map[string]string{product.FluxKustomizationLabel: "x"} })
	records := jsonLogs(e)
	for _, r := range []struct{ caller, method, path, body string }{
		{"viewerA", "PATCH", "/api/v1/tenants/a", `{"displayName":"X"}`},                // 403
		{"adminA", "POST", "/api/v1/tenants", `{"name":"new"}`},                         // 403
		{"platformAdmin", "POST", "/api/v1/tenants", `{"name":"a"}`},                    // 409
		{"platformAdmin", "POST", "/api/v1/tenants", `{"name":"Bad_Name"}`},             // 400
		{"platformAdmin", "PATCH", "/api/v1/tenants/a", `{}`},                           // 400
		{"platformAdmin", "DELETE", "/api/v1/tenants/default", `{"confirm":"default"}`}, // 409
		{"platformAdmin", "DELETE", "/api/v1/tenants/ghost", `{"confirm":"ghost"}`},     // 404
		{"adminA", "DELETE", "/api/v1/tenants/a/keys/flux", ""},                         // 409
		{"adminA", "DELETE", "/api/v1/tenants/a/keys/missing", ""},                      // 404
		{"adminB", "POST", "/api/v1/tenants/a/keys", `{"name":"x"}`},                    // 404
		{"adminA", "POST", "/api/v1/tenants/a/models", `{"model":"nope"}`},              // 400
		{"platformAdmin", "DELETE", "/api/v1/models/missing", ""},                       // 404
		{"platformAdmin", "POST", "/api/v1/models", `{"model":"` + gatedModel + `"}`},   // 400
	} {
		e.call(t, r.caller, r.method, r.path, r.body)
	}
	if got := writeRecords(records(t)); len(got) != 0 {
		t.Errorf("write lines on refusals: %v", got)
	}
	// A backend that fails is no action either.
	e.fake.Fail("DeleteTenant", errors.New("boom"))
	e.call(t, "platformAdmin", "DELETE", "/api/v1/tenants/a", `{"confirm":"a"}`)
	if got := writeRecords(records(t)); len(got) != 0 {
		t.Errorf("write line on a failed delete: %v", got)
	}
}

func TestKeys_deleteRefusesTheInstallersAdminKeyForEveryRole(t *testing.T) {
	e := newEnv(t)
	seedKey(e, "default", product.AdminKeyName)
	for _, caller := range []string{"platformAdmin", "adminDefault"} {
		wantStatus(t, e.call(t, caller, "DELETE", "/api/v1/tenants/default/keys/"+product.AdminKeyName, ""), 409, "conflict")
		if _, ok := e.fake.Key("tenant-default", product.AdminKeyName); !ok {
			t.Errorf("%s: the admin key was deleted", caller)
		}
	}
	if w := e.fake.Writes(); len(w) != 0 {
		t.Errorf("wrote %v", w)
	}
	// A key of the same name in another tenant is an ordinary key.
	seedKey(e, "a", product.AdminKeyName)
	wantStatus(t, e.call(t, "adminA", "DELETE", "/api/v1/tenants/a/keys/"+product.AdminKeyName, ""), 200, "")
}

// The key of the chat interface (<tenant>-chat-key) is controlled by its
// Tenant: refused already.
func TestKeys_deleteRefusesTheChatCopyKey(t *testing.T) {
	e := newEnv(t)
	yes := true
	seedKey(e, "a", "a-chat-key", func(k *v1alpha1.ApiKey) {
		k.OwnerReferences = []metav1.OwnerReference{{APIVersion: "jazo.ai/v1alpha1", Kind: "Tenant", Name: "a", UID: "t", Controller: &yes}}
	})
	wantStatus(t, e.call(t, "adminA", "DELETE", "/api/v1/tenants/a/keys/a-chat-key", ""), 409, "conflict")
	if _, ok := e.fake.Key("tenant-a", "a-chat-key"); !ok {
		t.Error("the chat key was deleted")
	}
}

func TestTenants_fluxManagedTenantIsRefused(t *testing.T) {
	e := newEnv(t)
	managed := tenantObj("flux", "Géré", "m")
	managed.Labels = map[string]string{product.FluxKustomizationLabel: "tenants"}
	e.fake.AddTenant(managed)
	rec := e.call(t, "platformAdmin", "PATCH", "/api/v1/tenants/flux", `{"displayName":"X"}`)
	wantStatus(t, rec, 409, "conflict")
	if !strings.Contains(rec.Body.String(), "géré par la plateforme") {
		t.Errorf("message = %s", rec.Body.String())
	}
	wantStatus(t, e.call(t, "platformAdmin", "DELETE", "/api/v1/tenants/flux", `{"confirm":"flux"}`), 409, "conflict")
	if got, ok := e.fake.Tenant("flux"); !ok || got.Spec.DisplayName != "Géré" {
		t.Errorf("tenant = %v, %v", got, ok)
	}
	if w := e.fake.Writes(); len(w) != 0 {
		t.Errorf("wrote %v", w)
	}
}

// Loki echoes the query in its 4xx: the address of an end user must not reach
// the log, through the body or through the cause.
func TestUpstreamError_4xxBodyIsNotLogged(t *testing.T) {
	for name, err := range map[string]error{
		"loki":      &audit.StatusError{Status: 400, What: "x", Body: "parse error at {end_user=\"" + emailCanary + "\"}"},
		"wrapped":   errors.Join(errors.New("ctx"), &audit.StatusError{Status: 400, What: "x", Body: emailCanary}),
		"url wraps": &urlWrap{inner: &audit.StatusError{Status: 400, What: "x", Body: emailCanary}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.journal.Err = err
			rec := e.call(t, "platformAdmin", "GET", "/api/v1/audit?end_user="+emailCanary, "")
			wantStatus(t, rec, 500, "internal")
			l := e.logs.String()
			if strings.Contains(l, emailCanary) || strings.Contains(l, "example.com") || strings.Contains(l, "parse error") {
				t.Errorf("the text of the backend is in the log: %s", l)
			}
			for _, want := range []string{"backend=loki", "method=GET", "path=/api/v1/audit", "status=400"} {
				if !strings.Contains(l, want) {
					t.Errorf("log lacks %s: %s", want, l)
				}
			}
		})
	}
}

// urlWrap is a url.Error whose cause is err: safeCause must not print it.
type urlWrap struct{ inner error }

func (u *urlWrap) Error() string { return "Get \"http://loki\": " + u.inner.Error() }
func (u *urlWrap) Unwrap() error { return u.inner }

func TestBackendError_forbiddenIs503AndLoggedAtError(t *testing.T) {
	e := newEnv(t)
	records := jsonLogs(e)
	gr := schema.GroupResource{Group: "jazo.ai", Resource: "apikeys"}
	e.fake.Fail("ListKeys", apierrors.NewForbidden(gr, canary, errors.New(canary)))
	rec := e.call(t, "adminA", "GET", "/api/v1/tenants/a/keys", "")
	wantStatus(t, rec, 503, "backend_unavailable")
	if strings.Contains(rec.Body.String(), canary) || !strings.Contains(rec.Body.String(), "droits nécessaires") {
		t.Errorf("body = %s", rec.Body.String())
	}
	var errs int
	for _, m := range records(t) {
		if m["level"] == "ERROR" && strings.Contains(m["error"].(string), canary) {
			errs++
		}
	}
	if errs != 1 {
		t.Errorf("%d error lines carrying the cause, want 1: %s", errs, e.logs.String())
	}
}
