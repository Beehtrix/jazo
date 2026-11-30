// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package audit

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestEntry_jsonKeysAreFields checks that the JSON keys of Entry are exactly
// Fields, in order, and that only error_code, error_class and end_user are
// omitted when empty.
func TestEntry_jsonKeysAreFields(t *testing.T) {
	typ := reflect.TypeFor[Entry]()
	var keys []string
	omit := map[string]bool{}
	for i := range typ.NumField() {
		name, opts, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		keys = append(keys, name)
		if opts == "omitempty" {
			omit[name] = true
		}
	}
	if !reflect.DeepEqual(keys, Fields) {
		t.Errorf("Entry JSON keys %v, want Fields %v", keys, Fields)
	}
	want := map[string]bool{"error_code": true, "error_class": true, "end_user": true}
	if !reflect.DeepEqual(omit, want) {
		t.Errorf("omitempty keys %v, want %v", omit, want)
	}
	if len(Fields) != 15 {
		t.Errorf("%d fields, want 15", len(Fields))
	}
}

func TestEntry_decodesCollectorBody(t *testing.T) {
	body := `{"id":"c1","tenant":"equipe-a","key":"k","model":"m","served_model":"s","backend":"b",` +
		`"call_type":"acompletion","prompt_tokens":12,"completion_tokens":7,"latency_ms":1235,` +
		`"status":"success","end_user":"alice","time":"2026-11-12T10:00:01.5Z"}`
	dec := json.NewDecoder(strings.NewReader(body))
	dec.DisallowUnknownFields()
	var e Entry
	if err := dec.Decode(&e); err != nil {
		t.Fatal(err)
	}
	want := Entry{
		Time: time.Date(2026, 11, 12, 10, 0, 1, 5e8, time.UTC), ID: "c1", Tenant: "equipe-a", Key: "k",
		Model: "m", ServedModel: "s", Backend: "b", CallType: "acompletion", PromptTokens: 12,
		CompletionTokens: 7, LatencyMS: 1235, Status: "success", EndUser: "alice",
	}
	if !e.Time.Equal(want.Time) {
		t.Errorf("time %v, want %v", e.Time, want.Time)
	}
	e.Time = want.Time
	if e != want {
		t.Errorf("entry %+v, want %+v", e, want)
	}
}

func TestConstants(t *testing.T) {
	if PlatformTenant != "_platform" || ServiceName != "jazo-audit" {
		t.Errorf("PlatformTenant %q, ServiceName %q", PlatformTenant, ServiceName)
	}
}
