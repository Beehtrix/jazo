// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package audit

import (
	"strings"
	"testing"
	"time"
)

func TestFilter_LogQL(t *testing.T) {
	for _, tc := range []struct {
		name string
		f    Filter
		want string
	}{
		{"no filter", Filter{}, `{service_name="jazo-audit"}`},
		{"labels", Filter{Tenant: "equipe-a", Status: "failure"}, `{service_name="jazo-audit",tenant="equipe-a",status="failure"}`},
		{"platform tenant", Filter{Tenant: PlatformTenant}, `{service_name="jazo-audit",tenant="_platform"}`},
		{"fields", Filter{Tenant: "a", Model: "qwen2.5:0.5b/instruct", EndUser: "alice@exemple.fr"},
			`{service_name="jazo-audit",tenant="a"} | json | model="qwen2.5:0.5b/instruct" | end_user="alice@exemple.fr"`},
		{"end user only", Filter{EndUser: "élodie"}, `{service_name="jazo-audit"} | json | end_user="élodie"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.f.LogQL()
			if err != nil || got != tc.want {
				t.Errorf("LogQL() = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// TestFilter_LogQL_refusesHostileValues pins Review Focus 3: a value that
// would change the selector is refused, the error names the flag in French
// and no LogQL is returned.
func TestFilter_LogQL_refusesHostileValues(t *testing.T) {
	long := strings.Repeat("m", 129)
	for _, tc := range []struct {
		name    string
		f       Filter
		wantErr string
	}{
		{"selector injection", Filter{Tenant: `a"} or {tenant=~".+`}, "valeur de --tenant invalide"},
		{"uppercase tenant", Filter{Tenant: "Equipe"}, "valeur de --tenant invalide"},
		{"tenant with a trailing dash", Filter{Tenant: "a-"}, "valeur de --tenant invalide"},
		{"regex tenant", Filter{Tenant: ".+"}, "valeur de --tenant invalide"},
		{"status", Filter{Status: "ok"}, "valeur de --status invalide"},
		{"status injection", Filter{Status: `success",tenant=~".+`}, "valeur de --status invalide"},
		{"model with a quote", Filter{Model: `m" or "1"="1`}, "valeur de --model invalide"},
		{"model too long", Filter{Model: long}, "valeur de --model invalide"},
		{"end user with a pipe", Filter{EndUser: `x | line_format "{{.}}"`}, "valeur de --end-user invalide"},
		{"end user with a backslash", Filter{EndUser: `a\"b`}, "valeur de --end-user invalide"},
		{"end user with a brace", Filter{EndUser: "a}"}, "valeur de --end-user invalide"},
		{"end user too long", Filter{EndUser: strings.Repeat("u", 255)}, "valeur de --end-user invalide"},
		{"negative limit", Filter{Limit: -1}, "valeur de --limit invalide"},
		{"limit too high", Filter{Limit: 5001}, "valeur de --limit invalide"},
		{"window", Filter{Since: time.Unix(100, 0), Until: time.Unix(50, 0)}, "période invalide"},
		{"start in the future, end now", Filter{Since: time.Now().Add(time.Hour)}, "période invalide"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.f.LogQL()
			if err == nil || !strings.HasPrefix(err.Error(), tc.wantErr) {
				t.Errorf("LogQL() error = %v, want prefix %q", err, tc.wantErr)
			}
			if got != "" {
				t.Errorf("LogQL() = %q, want no query", got)
			}
		})
	}
}

func TestFilter_limit(t *testing.T) {
	if got := (Filter{}).limit(); got != DefaultLimit || DefaultLimit != 100 {
		t.Errorf("default limit = %d (DefaultLimit %d), want 100", got, DefaultLimit)
	}
	if got := (Filter{Limit: 5000}).limit(); got != 5000 {
		t.Errorf("limit 5000 = %d", got)
	}
}
