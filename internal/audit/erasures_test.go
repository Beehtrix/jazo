// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package audit

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// recordedDeleteList is the shape GET /loki/api/v1/delete has at Loki v3.7.9
// (pkg/compactor/deletion/request_handler.go GetAllDeleteRequestsHandler: the
// requests of the store, user_id and sequence number cleared, oldest first;
// deletionproto.DeleteRequest JSON tags; model.Time as seconds.millis; status
// received, processed or "N% Complete").
const recordedDeleteList = `[
 {"request_id":"r1","start_time":0,"end_time":1789000000.123,"query":"{service_name=\"jazo-audit\",tenant=\"a\"}","status":"processed","created_at":1789000001.5,"user_id":""},
 {"request_id":"r2","start_time":0,"end_time":1789100000,"query":"{service_name=\"jazo-audit\",tenant=\"_platform\"}","status":"received","created_at":1789100001.25,"user_id":""},
 {"request_id":"r3","start_time":1789000000,"end_time":1789200000.5,"query":"{service_name=\"jazo-audit\"}","status":"50% Complete","created_at":1789200001,"user_id":""},
 {"request_id":"r4","start_time":0,"end_time":1789300000,"query":"{service_name=\"jazo-audit\",tenant=\"a\"} |= \"secret@example.com\"","status":"received\u001b[31m","created_at":1789300001,"user_id":""}
]`

func TestErasures_decodes(t *testing.T) {
	f, c := newFakeLoki(t, 200, recordedDeleteList)
	got, err := c.Erasures(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	reqs := f.requests()
	if len(reqs) != 1 || reqs[0].Method != "GET" || reqs[0].URL.Path != "/loki/api/v1/delete" || reqs[0].URL.RawQuery != "" {
		t.Fatalf("requests: %v", reqs)
	}
	// Newest first.
	if len(got) != 4 {
		t.Fatalf("got %d erasures: %+v", len(got), got)
	}
	want := []Erasure{
		{Tenant: "", From: time.Unix(0, 0), To: time.UnixMilli(1789300000000), CreatedAt: time.UnixMilli(1789300001000), Status: "unknown"},
		{Tenant: "", From: time.Unix(1789000000, 0), To: time.UnixMilli(1789200000500), CreatedAt: time.UnixMilli(1789200001000), Status: "50% Complete"},
		{Tenant: PlatformTenant, From: time.Unix(0, 0), To: time.UnixMilli(1789100000000), CreatedAt: time.UnixMilli(1789100001250), Status: "received"},
		{Tenant: "a", From: time.Unix(0, 0), To: time.UnixMilli(1789000000123), CreatedAt: time.UnixMilli(1789000001500), Status: "processed"},
	}
	for i := range want {
		g := got[i]
		if g.Tenant != want[i].Tenant || !g.From.Equal(want[i].From) || !g.To.Equal(want[i].To) || !g.CreatedAt.Equal(want[i].CreatedAt) || g.Status != want[i].Status {
			t.Errorf("erasure %d = %+v, want %+v", i, g, want[i])
		}
	}
	// A request nobody made through Erase is listed, with no tenant and
	// nothing of its query.
	if strings.Contains(fmt.Sprintf("%+v", got), "secret@example.com") {
		t.Errorf("the raw query of a foreign request is echoed: %+v", got)
	}
}

func TestErasures_empty(t *testing.T) {
	_, c := newFakeLoki(t, 200, `[]`)
	got, err := c.Erasures(t.Context())
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestErasures_capsTheNumberOfRequests(t *testing.T) {
	var b strings.Builder
	b.WriteString("[")
	for i := 0; i < MaxErasures+50; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"request_id":"r%d","start_time":0,"end_time":1789000000,"query":"{service_name=\"jazo-audit\",tenant=\"a\"}","status":"received","created_at":%d}`, i, 1789000000+i)
	}
	b.WriteString("]")
	_, c := newFakeLoki(t, 200, b.String())
	got, err := c.Erasures(t.Context())
	if err != nil || len(got) != MaxErasures {
		t.Fatalf("got %d, %v", len(got), err)
	}
	if got[0].CreatedAt.Unix() != 1789000000+MaxErasures+49 {
		t.Errorf("first = %v, want the newest", got[0].CreatedAt)
	}
}

func TestErasures_boundsTheBody(t *testing.T) {
	_, c := newFakeLoki(t, 200, `[`+strings.Repeat(" ", maxErasuresBody+1)+`]`)
	if _, err := c.Erasures(t.Context()); err == nil {
		t.Fatal("a body above 1 MiB was accepted")
	}
}

func TestErasures_failures(t *testing.T) {
	_, c := newFakeLoki(t, 503, `down`)
	if _, err := c.Erasures(t.Context()); !IsUnavailable(err) {
		t.Errorf("503: %v is not unavailable", err)
	}
	_, c = newFakeLoki(t, 400, `Retention is not enabled`)
	_, err := c.Erasures(t.Context())
	var se *StatusError
	if err == nil || IsUnavailable(err) || !errors.As(err, &se) || se.Status != 400 || se.Body != "Retention is not enabled" {
		t.Errorf("400: %v", err)
	}
	_, c = newFakeLoki(t, 200, `{"not":"a list"}`)
	if _, err := c.Erasures(t.Context()); err == nil || IsUnavailable(err) {
		t.Errorf("undecodable: %v", err)
	}
	down := &Client{BaseURL: "http://127.0.0.1:1"}
	if _, err := down.Erasures(t.Context()); !IsUnavailable(err) {
		t.Errorf("connection refused: %v is not unavailable", err)
	}
}

// What Erase writes is what Erasures recognises: the pattern follows
// ServiceName, so a change of one without the other fails here.
func TestErasures_recognisesWhatEraseWrites(t *testing.T) {
	for _, tenant := range []string{"equipe-a", PlatformTenant, "a"} {
		f, c := newFakeLoki(t, 204, "")
		if err := c.Erase(t.Context(), tenant, time.Time{}, time.Time{}); err != nil {
			t.Fatal(err)
		}
		query := f.requests()[0].URL.Query().Get("query")
		body, _ := json.Marshal([]map[string]any{{"start_time": 0, "end_time": 1789000000, "query": query, "status": "received", "created_at": 1789000001}})
		_, c2 := newFakeLoki(t, 200, string(body))
		got, err := c2.Erasures(t.Context())
		if err != nil || len(got) != 1 || got[0].Tenant != tenant {
			t.Errorf("tenant %q: query %q read back as %+v, %v", tenant, query, got, err)
		}
	}
}
