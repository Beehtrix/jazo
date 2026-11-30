// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"jazo.ai/platform/internal/audit"
)

const emailCanary = "canary.person@example.com"

func fullEntry(tenant string) audit.Entry {
	return audit.Entry{
		Time: time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC), ID: "id-1", Tenant: tenant, Key: "chat",
		Model: "m", ServedModel: "sm", Backend: "b.example", CallType: "acompletion",
		PromptTokens: 3, CompletionTokens: 4, LatencyMS: 120, Status: audit.StatusFailure,
		ErrorCode: "429", ErrorClass: "RateLimitError", EndUser: emailCanary,
	}
}

// entryKeys returns the JSON keys of the first entry of an /audit answer.
func entryKeys(t *testing.T, body map[string]any) []string {
	t.Helper()
	list, ok := body["entries"].([]any)
	if !ok || len(list) == 0 {
		t.Fatalf("entries = %v", body["entries"])
	}
	var keys []string
	for k := range list[0].(map[string]any) {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func TestAudit_tenantAdminNeverSeesEndUser(t *testing.T) {
	e := newEnv(t)
	e.journal.Entries = []audit.Entry{fullEntry("a")}
	rec := e.call(t, "adminA", "GET", "/api/v1/audit?tenant=a", "")
	wantStatus(t, rec, 200, "")
	if strings.Contains(rec.Body.String(), "example.com") || strings.Contains(rec.Body.String(), "end_user") {
		t.Fatalf("end user in the body of a tenant administrator: %s", rec.Body.String())
	}
	body := decode(t, rec)
	if slices.Contains(entryKeys(t, body), "end_user") {
		t.Fatalf("key end_user present: %v", entryKeys(t, body))
	}
	if f := e.journal.Filters(); len(f) != 1 || f[0].Tenant != "a" || f[0].EndUser != "" {
		t.Errorf("filters = %+v", f)
	}
	// The platform administrator does see it, on the same data.
	rec = e.call(t, "platformAdmin", "GET", "/api/v1/audit?tenant=a", "")
	wantStatus(t, rec, 200, "")
	if got := decode(t, rec)["entries"].([]any)[0].(map[string]any)["end_user"]; got != emailCanary {
		t.Errorf("platform administrator: end_user = %v", got)
	}
	rec = e.call(t, "platformAdmin", "GET", "/api/v1/audit?tenant=a&end_user="+emailCanary, "")
	wantStatus(t, rec, 200, "")
	if f := e.journal.Filters(); f[len(f)-1].EndUser != emailCanary {
		t.Errorf("end_user filter not passed: %+v", f[len(f)-1])
	}
}

// The keys an entry has for a team administrator are the journal fields but
// end_user: a field added to audit.Entry reaches nobody until this list says so.
func TestAudit_entryKeysAreClosed(t *testing.T) {
	e := newEnv(t)
	e.journal.Entries = []audit.Entry{fullEntry("a")}
	want := slices.DeleteFunc(slices.Clone(audit.Fields), func(k string) bool { return k == "end_user" })
	sort.Strings(want)
	rec := e.call(t, "adminA", "GET", "/api/v1/audit?tenant=a", "")
	wantStatus(t, rec, 200, "")
	if got := entryKeys(t, decode(t, rec)); !slices.Equal(got, want) {
		t.Errorf("keys %v, want %v", got, want)
	}
	rec = e.call(t, "platformAdmin", "GET", "/api/v1/audit", "")
	wantStatus(t, rec, 200, "")
	wantAll := slices.Clone(audit.Fields)
	sort.Strings(wantAll)
	if got := entryKeys(t, decode(t, rec)); !slices.Equal(got, wantAll) {
		t.Errorf("platform keys %v, want %v", got, wantAll)
	}
}

func TestAudit_scope(t *testing.T) {
	e := newEnv(t)
	notFound := notFoundBytes()
	cases := []struct {
		name, caller, query string
		status              int
		code                string
	}{
		{"foreign tenant", "adminA", "tenant=b", 404, "not_found"},
		{"nonexistent tenant, no role", "adminA", "tenant=nobody", 404, "not_found"},
		{"role in a tenant whose object is gone", "adminGhost", "tenant=ghost", 404, "not_found"},
		{"the platform tenant is not a tenant", "adminA", "tenant=_platform", 404, "not_found"},
		{"without tenant", "adminA", "", 400, "invalid_request"},
		{"empty tenant", "adminA", "tenant=", 400, "invalid_request"},
		{"end user", "adminA", "tenant=a&end_user=x", 403, "forbidden"},
		{"empty end user", "adminA", "tenant=a&end_user=", 403, "forbidden"},
		{"end user before filter validation", "adminA", "tenant=a&end_user=x&limit=0&status=zzz", 403, "forbidden"},
		{"foreign tenant before end user", "adminA", "tenant=b&end_user=x", 404, "not_found"},
		{"viewer", "viewerA", "tenant=a", 403, "forbidden"},
		{"viewer without tenant", "viewerA", "", 403, "forbidden"},
		{"viewer, end user", "viewerA", "tenant=a&end_user=x", 403, "forbidden"},
		{"no role", "roleless", "tenant=a", 403, "forbidden"},
		{"no role, no tenant", "roleless", "", 403, "forbidden"},
		{"repeated tenant", "adminA", "tenant=a&tenant=b", 400, "invalid_request"},
		{"repeated tenant, platform", "platformAdmin", "tenant=a&tenant=b", 400, "invalid_request"},
		{"unknown parameter", "adminA", "tenant=a&foo=1", 400, "invalid_request"},
		{"own tenant", "adminA", "tenant=a", 200, ""},
		{"platform without tenant: every tenant", "platformAdmin", "", 200, ""},
		{"platform, any valid tenant", "platformAdmin", "tenant=b", 200, ""},
		{"platform, the platform tenant", "platformAdmin", "tenant=_platform", 200, ""},
		{"platform, a tenant that is gone", "platformAdmin", "tenant=old-team", 200, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e.reset()
			rec := e.call(t, tc.caller, "GET", "/api/v1/audit?"+tc.query, "")
			wantStatus(t, rec, tc.status, tc.code)
			if tc.status == 404 && flat(rec) != notFound {
				t.Errorf("404 differs from the usual one: %s", flat(rec))
			}
			if refused := tc.status != 200; refused && e.journal.Calls() != 0 {
				t.Errorf("a refused request reached the journal: %+v", e.journal.Filters())
			}
		})
	}
	// The tenant of the filter is the one asked, never widened.
	e.reset()
	e.call(t, "platformAdmin", "GET", "/api/v1/audit", "")
	e.call(t, "adminA", "GET", "/api/v1/audit?tenant=a", "")
	f := e.journal.Filters()
	if len(f) != 2 || f[0].Tenant != "" || f[1].Tenant != "a" {
		t.Errorf("filters %+v", f)
	}
}

func TestAudit_viewerForbidden(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/api/v1/audit?tenant=a", "/api/v1/audit", "/api/v1/audit/erasures", "/api/v1/metrics/overview"} {
		wantStatus(t, e.call(t, "viewerA", "GET", p, ""), 403, "forbidden")
	}
	wantStatus(t, e.call(t, "viewerA", "GET", "/api/v1/tenants/a/metrics", ""), 200, "")
	if e.journal.Calls() != 0 {
		t.Error("the journal was reached")
	}
}

func TestAudit_hostileFilter(t *testing.T) {
	e := newEnv(t)
	hostile := []string{
		`a"} or {tenant=~".+`, `x" | json | end_user=~".*`, `{`, `a|b`, "a\nb", `a\`, `a b`, strings.Repeat("a", 300),
	}
	for _, h := range hostile {
		for _, param := range []string{"tenant", "status", "model", "end_user", "since", "until", "limit"} {
			rec := e.call(t, "platformAdmin", "GET", "/api/v1/audit?"+param+"="+url.QueryEscape(h), "")
			if rec.Code != 400 {
				t.Errorf("%s=%q: status %d, want 400", param, h, rec.Code)
				continue
			}
			wantStatus(t, rec, 400, "invalid_request")
			if strings.Contains(rec.Body.String(), "tenant=~") {
				t.Errorf("hostile value echoed: %s", rec.Body.String())
			}
		}
		// A tenant administrator never gets past the scope check with it.
		rec := e.call(t, "adminA", "GET", "/api/v1/audit?tenant="+url.QueryEscape(h), "")
		if rec.Code != 404 && rec.Code != 400 {
			t.Errorf("adminA tenant=%q: status %d", h, rec.Code)
		}
	}
	if e.journal.Calls() != 0 {
		t.Errorf("a hostile value reached the journal: %+v", e.journal.Filters())
	}
}

func TestAudit_parameters(t *testing.T) {
	e := newEnv(t)
	now := time.Now()
	since := now.Add(-48 * time.Hour).UTC().Format(time.RFC3339)
	until := now.Add(-24 * time.Hour).UTC().Format(time.RFC3339)
	bad := []string{
		"limit=0", "limit=-1", "limit=abc", "limit=1001", "limit=+5", "limit=1.5", "limit=", "limit=00005",
		"status=ok", "status=", "model=", "model=a%20b", "end_user=",
		"since=yesterday", "since=1700000000", "since=2026-11-15", "until=nope",
		"since=" + until + "&until=" + since,
		"since=" + until + "&until=" + until,
		// One second over 30 days (720 h): Loki's own limit is 721 h.
		"since=" + now.UTC().Truncate(time.Second).Add(-30*24*time.Hour-time.Second).Format(time.RFC3339) + "&until=" + now.UTC().Truncate(time.Second).Format(time.RFC3339),
		"since=" + now.Add(-40*24*time.Hour).UTC().Format(time.RFC3339) + "&until=" + until,
		"since=" + now.Add(time.Hour).UTC().Format(time.RFC3339),
		"limit=5&limit=6", "status=success&status=failure", "model=a&model=b", "since=" + since + "&since=" + since,
		"until=" + until + "&until=" + until, "end_user=a&end_user=b",
	}
	for _, q := range bad {
		rec := e.call(t, "platformAdmin", "GET", "/api/v1/audit?"+q, "")
		if rec.Code != 400 {
			t.Errorf("%s: status %d, want 400", q, rec.Code)
		}
	}
	if e.journal.Calls() != 0 {
		t.Fatalf("an invalid request reached the journal: %+v", e.journal.Filters())
	}
	// Valid: the defaults, the maximum, the longest period.
	rec := e.call(t, "platformAdmin", "GET", "/api/v1/audit", "")
	wantStatus(t, rec, 200, "")
	f := e.journal.Filters()[0]
	if f.Limit != 100 || f.Until.IsZero() || f.Since.IsZero() || f.Until.Sub(f.Since) != time.Hour {
		t.Errorf("defaults: %+v", f)
	}
	end := now.UTC().Truncate(time.Second)
	long := end.Add(-30 * 24 * time.Hour).Format(time.RFC3339)
	rec = e.call(t, "platformAdmin", "GET", "/api/v1/audit?limit=1000&status=failure&model=qwen2.5:7b&until="+end.Format(time.RFC3339)+"&since="+long, "")
	wantStatus(t, rec, 200, "")
	f = e.journal.Filters()[1]
	if f.Limit != 1000 || f.Status != "failure" || f.Model != "qwen2.5:7b" || f.Since.IsZero() {
		t.Errorf("filter: %+v", f)
	}
	if body := decode(t, rec); body["entries"] == nil {
		t.Errorf("no entries list: %v", body)
	}
}

func TestAudit_backendDown(t *testing.T) {
	e := newEnv(t)
	secretURL := "http://loki.invalid:3100/loki/api/v1/query_range?query=%7Bend_user%3D%22" + emailCanary + "%22%7D"
	for name, err := range map[string]error{
		"unreachable": &url.Error{Op: "Get", URL: secretURL, Err: &net.OpError{Op: "dial", Err: errors.New("connection refused")}},
		"5xx":         &audit.StatusError{Status: 502, What: "x", Body: "bad gateway " + emailCanary},
		"timeout":     fmt.Errorf("wrapped: %w", &url.Error{Op: "Get", URL: secretURL, Err: timeoutErr{}}),
	} {
		t.Run(name, func(t *testing.T) {
			e.reset()
			e.journal.Err = err
			for _, p := range []string{"/api/v1/audit?end_user=" + emailCanary, "/api/v1/audit/erasures"} {
				rec := e.call(t, "platformAdmin", "GET", p, "")
				wantStatus(t, rec, 503, "backend_unavailable")
				if strings.Contains(rec.Body.String(), "loki") || strings.Contains(rec.Body.String(), "example.com") {
					t.Errorf("backend detail in the body: %s", rec.Body.String())
				}
			}
			if strings.Contains(e.logs.String(), "example.com") || strings.Contains(e.logs.String(), "query_range") {
				t.Errorf("caller value or query in the log: %s", e.logs.String())
			}
		})
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

// A 4xx of Loki to a query the API built is our bug: 500, the text in the log
// only, truncated.
func TestAudit_lokiRefusalIsInternal(t *testing.T) {
	e := newEnv(t)
	e.journal.Err = &audit.StatusError{Status: 400, What: "x", Body: "parse error " + strings.Repeat("z", 2000)}
	rec := e.call(t, "platformAdmin", "GET", "/api/v1/audit", "")
	wantStatus(t, rec, 500, "internal")
	if strings.Contains(rec.Body.String(), "parse error") {
		t.Errorf("Loki text in the body: %s", rec.Body.String())
	}
	if strings.Contains(e.logs.String(), "parse error") || strings.Contains(e.logs.String(), "zzz") || !strings.Contains(e.logs.String(), "status=400") {
		t.Errorf("log: %s", e.logs.String())
	}
}

func TestAudit_noInfoLogWithCallerValues(t *testing.T) {
	e := newEnv(t)
	e.journal.Entries = []audit.Entry{fullEntry("a")}
	e.call(t, "platformAdmin", "GET", "/api/v1/audit?tenant=a&end_user="+emailCanary+"&model=zz", "")
	e.call(t, "adminA", "GET", "/api/v1/audit?tenant=a", "")
	if strings.Contains(e.logs.String(), "example.com") || strings.Contains(e.logs.String(), "zz") {
		t.Errorf("caller value in the log: %s", e.logs.String())
	}
}

func TestErasures(t *testing.T) {
	e := newEnv(t)
	at := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	e.journal.Erased = []audit.Erasure{
		{Tenant: "a", From: time.Unix(0, 0), To: at, CreatedAt: at, Status: "processed"},
		{Tenant: "", From: time.Unix(0, 0), To: at, CreatedAt: at, Status: "received"},
	}
	for _, c := range []string{"adminA", "viewerA", "roleless"} {
		wantStatus(t, e.call(t, c, "GET", "/api/v1/audit/erasures", ""), 403, "forbidden")
	}
	if e.journal.Calls() != 0 {
		t.Fatal("a refused request reached the journal")
	}
	rec := e.call(t, "platformAdmin", "GET", "/api/v1/audit/erasures", "")
	wantStatus(t, rec, 200, "")
	list := decode(t, rec)["erasures"].([]any)
	if len(list) != 2 {
		t.Fatalf("erasures: %v", list)
	}
	first := list[0].(map[string]any)
	if first["tenant"] != "a" || first["status"] != "processed" || first["createdAt"] != "2026-11-15T10:00:00Z" || first["from"] != "1970-01-01T00:00:00Z" || first["to"] != "2026-11-15T10:00:00Z" {
		t.Errorf("first = %v", first)
	}
	if list[1].(map[string]any)["tenant"] != "" {
		t.Errorf("foreign request: %v", list[1])
	}
	e.journal.Erased = nil
	rec = e.call(t, "platformAdmin", "GET", "/api/v1/audit/erasures", "")
	if got := decode(t, rec)["erasures"]; got == nil {
		t.Errorf("empty list must be [], got %v", got)
	}
}

// A pair the query string parser refuses (a semicolon) is never dropped
// silently, which would widen the filter: 400 for every caller with a role,
// 403 first for one without; nothing reaches the journal or Kubernetes.
func TestAudit_malformedQueryString(t *testing.T) {
	e := newEnv(t)
	for _, tc := range []struct {
		caller, query string
		status        int
	}{
		{"adminA", "tenant=a&model=x;y", 400},
		{"platformAdmin", "tenant=a;x", 400},
		{"platformAdmin", "model=x;y", 400},
		{"viewerA", "tenant=a&model=x;y", 400},
		{"roleless", "tenant=a&model=x;y", 403},
		{"roleless", "tenant=a;x", 403},
	} {
		rec := e.call(t, tc.caller, "GET", "/api/v1/audit?"+tc.query, "")
		if rec.Code != tc.status {
			t.Errorf("%s ?%s: status %d, want %d", tc.caller, tc.query, rec.Code, tc.status)
		}
	}
	if e.journal.Calls() != 0 || len(e.fake.Calls()) != 0 {
		t.Errorf("journal calls %d, product calls %v", e.journal.Calls(), e.fake.Calls())
	}
}

// The period the API accepts stays under Loki's max_query_length (721h by
// default), or an accepted request would end as a 500.
func TestAudit_periodUnderLokiLimit(t *testing.T) {
	if maxAuditPeriod >= 721*time.Hour {
		t.Errorf("maxAuditPeriod = %s, want under 721h", maxAuditPeriod)
	}
}
