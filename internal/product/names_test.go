// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package product_test

import (
	"strings"
	"testing"

	"jazo.ai/platform/internal/product"
)

func TestValidTenantName(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		wantErr string // substring of the error, empty when valid
	}{
		{"one letter", "a", ""},
		{"with dash", "equipe-b", ""},
		{"56 characters", strings.Repeat("a", 56), ""},
		{"57 characters", strings.Repeat("a", 57), "56 caractères"},
		{"reserved", "platform-admins", "réservé"},
		{"slash", "a/b", "invalide"},
		{"uppercase", "A", "invalide"},
		{"empty", "", "invalide"},
		{"64 characters", strings.Repeat("a", 64), "invalide"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := product.ValidTenantName(tt.in)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Errorf("ValidTenantName(%q) = %v, want nil", tt.in, err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Errorf("ValidTenantName(%q) = %v, want error containing %q", tt.in, err, tt.wantErr)
			}
		})
	}
}

func TestValidDeploymentName(t *testing.T) {
	for in, ok := range map[string]bool{"a": true, "qwen2-5": true, "Bad_Name": false, "": false, "-a": false, strings.Repeat("a", 64): false, "a.b": false} {
		if err := product.ValidDeploymentName(in); (err == nil) != ok {
			t.Errorf("%q: %v, want valid=%v", in, err, ok)
		}
	}
}

func TestValidServedModelName(t *testing.T) {
	for in, ok := range map[string]bool{
		"qwen2.5-0.5b-instruct": true, "acme/qwen2.5": true, "m": true,
		"": false, "a b": false, "/m": false, "a/": false, "a/b/c": false, "A/m": false, "-m": false, "m;x": false,
		strings.Repeat("a", 128): false,
	} {
		if err := product.ValidServedModelName(in); (err == nil) != ok {
			t.Errorf("%q: %v, want valid=%v", in, err, ok)
		}
	}
}

func TestValidKeyName(t *testing.T) {
	for _, ok := range []string{"ci", "a", "my-key-2", strings.Repeat("a", 56)} {
		if err := product.ValidKeyName(ok); err != nil {
			t.Errorf("product.ValidKeyName(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"", "Ci", "a_b", "-a", "a-", "x-apikey", "-apikey", strings.Repeat("a", 57), "a.b", "a b"} {
		if product.ValidKeyName(bad) == nil {
			t.Errorf("product.ValidKeyName(%q) accepted", bad)
		}
	}
}
