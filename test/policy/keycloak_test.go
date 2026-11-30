// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"reflect"
	"regexp"
	"slices"
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"
)

// TestKeycloak_memoryBudget pins the Keycloak memory request below the
// operator's 1700Mi default (the 8 GB CI runner must also hold the chat
// stack and a tenant model) while keeping the 2Gi limit that sizes the JVM.
func TestKeycloak_memoryBudget(t *testing.T) {
	kc := rendered(t, "platform-core/components/", "Keycloak", "keycloak")
	for _, c := range []struct {
		path []string
		max  string
		want string
	}{
		{[]string{"spec", "resources", "requests", "memory"}, "832Mi", ""},
		{[]string{"spec", "resources", "limits", "memory"}, "", "2Gi"},
	} {
		got := str(kc, c.path...)
		if got == "" {
			t.Fatalf("keycloak: %v not set", c.path)
		}
		q := resource.MustParse(got)
		if c.max != "" && q.Cmp(resource.MustParse(c.max)) > 0 {
			t.Errorf("keycloak: %v = %s, want ≤ %s", c.path, got, c.max)
		}
		if c.want != "" && q.Cmp(resource.MustParse(c.want)) != 0 {
			t.Errorf("keycloak: %v = %s, want %s", c.path, got, c.want)
		}
	}
}

// The backchannel URLs of the discovery document come from the forwarded
// headers of the request (backchannelDynamic with proxy.headers xforwarded).
// Envoy sends no X-Forwarded-Port and passes the client's headers through:
// the route auth must pin the public host and port and drop the prefix, or
// token_endpoint and jwks_uri lose the port and reflect what a client sends.
func TestKeycloak_authRoutePinsForwardedHeaders(t *testing.T) {
	kc := rendered(t, "platform-core/components/", "Keycloak", "keycloak")
	if v, _ := lookup(kc, "spec", "hostname", "backchannelDynamic"); v != true {
		t.Errorf("Keycloak: hostname.backchannelDynamic %v, want true (in-cluster clients use the internal Service)", v)
	}
	if v := str(kc, "spec", "proxy", "headers"); v != "xforwarded" {
		t.Errorf("Keycloak: proxy.headers %q, want xforwarded: the route auth pins X-Forwarded-Host and -Port for that mode", v)
	}
	route := rendered(t, "platform-core/components/", "HTTPRoute", "auth")
	rules := list(route, "spec", "rules")
	if len(rules) != 1 {
		t.Fatalf("HTTPRoute auth: %d rules, want 1", len(rules))
	}
	var set map[string]string
	var removed []string
	for _, f := range list(rules[0], "filters") {
		if str(f, "type") != "RequestHeaderModifier" {
			continue
		}
		set = map[string]string{}
		for _, h := range list(f, "requestHeaderModifier", "set") {
			set[str(h, "name")] = str(h, "value")
		}
		removed = strs(f, "requestHeaderModifier", "remove")
	}
	// The port travels in the host: a header value made of one variable
	// would become a number after the Flux substitution (and be refused).
	if want := map[string]string{"X-Forwarded-Host": "auth.${JAZO_DOMAIN}:${JAZO_HTTPS_PORT}"}; !reflect.DeepEqual(set, want) {
		t.Errorf("HTTPRoute auth: RequestHeaderModifier set %v, want %v", set, want)
	}
	for _, h := range []string{"X-Forwarded-Port", "X-Forwarded-Prefix"} {
		if !slices.Contains(removed, h) {
			t.Errorf("HTTPRoute auth: RequestHeaderModifier remove %v, want %s", removed, h)
		}
	}
}

// soleScalarRE matches a value that Flux or YAML would turn into a number or
// a boolean: one ${VAR} reference (with an optional default), digits, true, false.
var soleScalarRE = regexp.MustCompile(`^(\$\{[A-Za-z_][A-Za-z0-9_]*(:?[-=][^}]*)?\}|[0-9]+|true|false)$`)

// A header value of an HTTPRoute is a string. After the Flux substitution a
// value that is only ${VAR} reads as a number (the API server then refuses
// the route: "expected string, got 8443"), whatever the quotes written in the
// file, since kustomize re-serialises them away.
func TestHTTPRoutes_headerValuesAreNeverBareScalars(t *testing.T) {
	routes := 0
	for _, d := range loadDocs(t) {
		if d.obj["kind"] != "HTTPRoute" {
			continue
		}
		routes++
		var walk func(v any)
		walk = func(v any) {
			switch x := v.(type) {
			case map[string]any:
				for k, child := range x {
					if k == "requestHeaderModifier" || k == "responseHeaderModifier" {
						m, _ := child.(map[string]any)
						for _, op := range []string{"set", "add"} {
							for _, h := range list(m, op) {
								if v := str(h, "value"); soleScalarRE.MatchString(v) {
									t.Errorf("%s: HTTPRoute %s: %s %s header %s has value %q, which becomes a number or boolean: put it in a longer string",
										d.file, str(d.obj, "metadata", "name"), k, op, str(h, "name"), v)
								}
							}
						}
					}
					walk(child)
				}
			case []any:
				for _, e := range x {
					walk(e)
				}
			}
		}
		walk(d.obj)
	}
	if routes == 0 {
		t.Fatal("no HTTPRoute found: the guard checks nothing")
	}
}
