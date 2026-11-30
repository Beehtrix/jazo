// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package audit

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeLoki records the requests it receives and answers with status and body.
type fakeLoki struct {
	mu     sync.Mutex
	reqs   []*http.Request
	status int
	body   string
}

func newFakeLoki(t *testing.T, status int, body string) (*fakeLoki, *Client) {
	t.Helper()
	f := &fakeLoki{status: status, body: body}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.reqs = append(f.reqs, r)
		f.mu.Unlock()
		w.WriteHeader(f.status)
		_, _ = w.Write([]byte(f.body))
	}))
	t.Cleanup(srv.Close)
	return f, &Client{BaseURL: srv.URL, HTTP: srv.Client()}
}

func (f *fakeLoki) requests() []*http.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reqs
}

// streams renders a query_range answer: one stream per element, each value
// a [nanoseconds, line] pair.
func streams(t *testing.T, s ...[][2]string) string {
	t.Helper()
	type stream struct {
		Stream map[string]string `json:"stream"`
		Values [][2]string       `json:"values"`
	}
	var res []stream
	for i, v := range s {
		res = append(res, stream{Stream: map[string]string{"service_name": "jazo-audit", "n": strconv.Itoa(i)}, Values: v})
	}
	raw, err := json.Marshal(map[string]any{"status": "success", "data": map[string]any{"resultType": "streams", "result": res}})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func line(id string, sec int) [2]string {
	ts := time.Unix(1_800_000_000+int64(sec), 0).UTC()
	return [2]string{strconv.FormatInt(ts.UnixNano(), 10),
		fmt.Sprintf(`{"time":%q,"id":%q,"tenant":"a","key":"k","model":"m","status":"success","prompt_tokens":%d}`, ts.Format(time.RFC3339), id, sec)}
}

func TestQuery_requestAndOrder(t *testing.T) {
	// Two streams, interleaved in time: the result is newest first.
	f, c := newFakeLoki(t, http.StatusOK, streams(t,
		[][2]string{line("c3", 3), line("c1", 1)},
		[][2]string{line("c4", 4), line("c2", 2)},
	))
	since, until := time.Unix(1_800_000_000, 0), time.Unix(1_800_003_600, 0)
	got, err := c.Query(t.Context(), Filter{Tenant: "a", Since: since, Until: until, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, e := range got {
		ids = append(ids, e.ID)
	}
	if strings.Join(ids, ",") != "c4,c3,c2,c1" {
		t.Errorf("ids = %v, want newest first c4,c3,c2,c1", ids)
	}
	if got[0].PromptTokens != 4 || got[0].Tenant != "a" || !got[0].Time.Equal(time.Unix(1_800_000_004, 0)) {
		t.Errorf("first entry = %+v", got[0])
	}
	reqs := f.requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests, want 1", len(reqs))
	}
	r := reqs[0]
	q := r.URL.Query()
	want := url.Values{
		"query":     {`{service_name="jazo-audit",tenant="a"}`},
		"direction": {"backward"},
		"start":     {strconv.FormatInt(since.UnixNano(), 10)},
		"end":       {strconv.FormatInt(until.UnixNano(), 10)},
		"limit":     {"20"},
	}
	if r.Method != http.MethodGet || r.URL.Path != "/loki/api/v1/query_range" || q.Encode() != want.Encode() {
		t.Errorf("request %s %s?%s, want GET /loki/api/v1/query_range?%s", r.Method, r.URL.Path, q.Encode(), want.Encode())
	}
}

// TestQuery_deduplicatesOnID: delivery is at least once (LiteLLM retries a
// batch); the most recent copy of an entry is kept, and the limit counts
// distinct entries.
func TestQuery_deduplicatesOnID(t *testing.T) {
	_, c := newFakeLoki(t, http.StatusOK, streams(t,
		[][2]string{line("c3", 5), line("c3", 3), line("c2", 2)},
		[][2]string{line("c3", 4), line("c1", 1)},
	))
	got, err := c.Query(t.Context(), Filter{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "c3" || got[1].ID != "c2" {
		t.Fatalf("entries = %+v, want c3 then c2", got)
	}
	if got[0].PromptTokens != 5 {
		t.Errorf("kept copy of c3 has prompt_tokens %d, want 5 (the most recent)", got[0].PromptTokens)
	}
}

func TestQuery_defaultWindowAndLimit(t *testing.T) {
	f, c := newFakeLoki(t, http.StatusOK, streams(t))
	before := time.Now()
	got, err := c.Query(t.Context(), Filter{})
	if err != nil || len(got) != 0 {
		t.Fatalf("Query = %v, %v; want no entry", got, err)
	}
	q := f.requests()[0].URL.Query()
	start, _ := strconv.ParseInt(q.Get("start"), 10, 64)
	end, _ := strconv.ParseInt(q.Get("end"), 10, 64)
	if end < before.UnixNano() || end-start != int64(time.Hour) {
		t.Errorf("window [%d, %d], want the last hour up to now", start, end)
	}
	if q.Get("limit") != "200" {
		t.Errorf("limit = %s, want 200 (twice the default, for duplicates)", q.Get("limit"))
	}
}

func TestQuery_countsUndecodableLines(t *testing.T) {
	_, c := newFakeLoki(t, http.StatusOK, streams(t,
		[][2]string{line("c2", 2), {"1800000001000000000", "not json"}, line("c1", 1)},
	))
	var skipped int
	c.OnUndecodable = func(n int) { skipped += n }
	got, err := c.Query(t.Context(), Filter{})
	if err != nil || len(got) != 2 {
		t.Fatalf("Query = %v, %v; want the 2 decodable entries", got, err)
	}
	if skipped != 1 {
		t.Errorf("undecodable lines = %d, want 1", skipped)
	}
}

func TestQuery_invalidFilterSendsNothing(t *testing.T) {
	f, c := newFakeLoki(t, http.StatusOK, streams(t))
	_, err := c.Query(t.Context(), Filter{Tenant: `a"} or {tenant=~".+`})
	if err == nil || !strings.HasPrefix(err.Error(), "valeur de --tenant invalide") {
		t.Errorf("err = %v", err)
	}
	if n := len(f.requests()); n != 0 {
		t.Errorf("%d requests sent, want none", n)
	}
}

func TestQuery_errorStatus(t *testing.T) {
	_, c := newFakeLoki(t, http.StatusBadRequest, "secret-ish body")
	_, err := c.Query(t.Context(), Filter{})
	if err == nil || !strings.Contains(err.Error(), "400") || strings.Contains(err.Error(), "secret-ish") {
		t.Errorf("err = %v, want the status and not the body", err)
	}
}

func TestErase_request(t *testing.T) {
	f, c := newFakeLoki(t, http.StatusNoContent, "")
	from, to := time.Unix(0, 0), time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	if err := c.Erase(t.Context(), "equipe-a", from, to); err != nil {
		t.Fatal(err)
	}
	reqs := f.requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests, want 1", len(reqs))
	}
	r := reqs[0]
	want := url.Values{
		"query": {`{service_name="jazo-audit",tenant="equipe-a"}`},
		"start": {"1970-01-01T00:00:00Z"},
		"end":   {"2026-11-12T10:00:00Z"},
	}
	if r.Method != http.MethodPost || r.URL.Path != "/loki/api/v1/delete" || r.URL.Query().Encode() != want.Encode() {
		t.Errorf("request %s %s?%s, want POST /loki/api/v1/delete?%s", r.Method, r.URL.Path, r.URL.Query().Encode(), want.Encode())
	}
	if h := r.Header.Get("X-Scope-OrgID"); h != "" {
		t.Errorf("X-Scope-OrgID = %q, want none (auth_enabled: false)", h)
	}
}

// TestErase_tenantWithoutEntries: Loki accepts a delete request that matches
// nothing (204), and so does Erase.
func TestErase_tenantWithoutEntries(t *testing.T) {
	_, c := newFakeLoki(t, http.StatusNoContent, "")
	if err := c.Erase(t.Context(), "sans-entree", time.Unix(0, 0), time.Time{}); err != nil {
		t.Errorf("Erase = %v, want nil", err)
	}
}

func TestErase_zeroEndLetsLokiUseItsNow(t *testing.T) {
	f, c := newFakeLoki(t, http.StatusNoContent, "")
	if err := c.Erase(t.Context(), PlatformTenant, time.Unix(0, 0), time.Time{}); err != nil {
		t.Fatal(err)
	}
	q := f.requests()[0].URL.Query()
	if _, ok := q["end"]; ok || q.Get("query") != `{service_name="jazo-audit",tenant="_platform"}` {
		t.Errorf("query %s, want the _platform selector and no end", q.Encode())
	}
}

func TestErase_invalidTenantSendsNothing(t *testing.T) {
	f, c := newFakeLoki(t, http.StatusNoContent, "")
	for _, tn := range []string{"", `a"} or {tenant=~".+`, ".+", "A"} {
		if err := c.Erase(t.Context(), tn, time.Unix(0, 0), time.Time{}); err == nil || !strings.HasPrefix(err.Error(), "valeur de --tenant invalide") {
			t.Errorf("Erase(%q) = %v, want a refusal", tn, err)
		}
	}
	if n := len(f.requests()); n != 0 {
		t.Errorf("%d requests sent, want none", n)
	}
}

func TestErase_errorStatus(t *testing.T) {
	_, c := newFakeLoki(t, http.StatusBadRequest, "deletes in the future are not allowed")
	err := c.Erase(t.Context(), "a", time.Unix(0, 0), time.Time{})
	if err == nil || !strings.Contains(err.Error(), "400") || strings.Contains(err.Error(), "future") {
		t.Errorf("err = %v, want the status and not the body", err)
	}
}

func TestQuery_keepsEntriesWithoutID(t *testing.T) {
	_, c := newFakeLoki(t, http.StatusOK, streams(t,
		[][2]string{line("", 3), line("", 2), line("c1", 1), line("c1", 0)},
	))
	got, err := c.Query(t.Context(), Filter{})
	if err != nil || len(got) != 3 || got[0].ID != "" || got[1].ID != "" || got[2].ID != "c1" {
		t.Errorf("entries = %+v, %v; want both entries without id and one c1", got, err)
	}
}

func TestErase_refusesAnEndNotAfterTheStart(t *testing.T) {
	f, c := newFakeLoki(t, http.StatusNoContent, "")
	at := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	for _, to := range []time.Time{at, at.Add(-time.Second)} {
		if err := c.Erase(t.Context(), "a", at, to); err == nil || !strings.HasPrefix(err.Error(), "période d'effacement invalide") {
			t.Errorf("Erase(from %s, to %s) = %v, want a refusal", at, to, err)
		}
	}
	if n := len(f.requests()); n != 0 {
		t.Errorf("%d requests sent, want none", n)
	}
}

// TestErase_zeroStartIsTheOrigin: Loki requires start (« start time not
// set »); a zero from is sent as the Unix epoch.
func TestErase_zeroStartIsTheOrigin(t *testing.T) {
	f, c := newFakeLoki(t, http.StatusNoContent, "")
	if err := c.Erase(t.Context(), "a", time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if got := f.requests()[0].URL.Query().Get("start"); got != "1970-01-01T00:00:00Z" {
		t.Errorf("start = %q, want the Unix epoch", got)
	}
}

// TestFlush_request: the forced write of the chunks held in memory is a POST
// /flush without any parameter.
func TestFlush_request(t *testing.T) {
	f, c := newFakeLoki(t, http.StatusNoContent, "")
	if err := c.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	reqs := f.requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests, want 1", len(reqs))
	}
	r := reqs[0]
	if r.Method != http.MethodPost || r.URL.Path != "/flush" || r.URL.RawQuery != "" || r.URL.ForceQuery {
		t.Errorf("request %s %s (query %q, force %v), want POST /flush without a query", r.Method, r.URL.Path, r.URL.RawQuery, r.URL.ForceQuery)
	}
}

func TestFlush_errorStatus(t *testing.T) {
	_, c := newFakeLoki(t, http.StatusInternalServerError, "boom")
	err := c.Flush(t.Context())
	if err == nil || err.Error() != "réponse HTTP 500 de Loki à l'écriture forcée des entrées récentes" {
		t.Errorf("err = %v, want the status of the forced write", err)
	}
}
