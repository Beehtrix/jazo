// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"net"
	"slices"
	"testing"

	"sigs.k8s.io/yaml"

	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/secrets"
)

// TestCloudEnvoyProxySubstitution renders the EnvoyProxy of each TLS mode as
// Flux does (YAML serialisation, then ${NAME} substitution from the cluster
// variables, then parsing): the load balancer zone and source ranges come
// from jazo.yaml, the ranges as a list of CIDRs (JSON list substituted into a
// scalar position).
func TestCloudEnvoyProxySubstitution(t *testing.T) {
	cfg := config.Default(config.ProfileCloud)
	cfg.LoadBalancerIP, cfg.LoadBalancerZone = "51.159.1.2", "nl-ams-1"
	cfg.LoadBalancerSourceRanges = []string{"203.0.113.0/24", "198.51.100.7/32"}
	vars := secrets.Vars(cfg, "op", "api")
	for _, mode := range tlsModes {
		eps := cloudObjects(t, mode, "EnvoyProxy")
		if len(eps) != 1 {
			t.Fatalf("cloud-%s: %d EnvoyProxy", mode, len(eps))
		}
		raw, err := yaml.Marshal(eps[0])
		if err != nil {
			t.Fatal(err)
		}
		out := fluxVar.ReplaceAllStringFunc(string(raw), func(m string) string {
			sub := fluxVar.FindStringSubmatch(m)
			return sub[1] + vars[sub[2]]
		})
		var ep map[string]any
		if err := yaml.Unmarshal([]byte(out), &ep); err != nil {
			t.Fatalf("cloud-%s: substituted EnvoyProxy does not parse: %v\n%s", mode, err, out)
		}
		svc := []string{"spec", "provider", "kubernetes", "envoyService"}
		if got := str(ep, append(svc, "annotations", "service.beta.kubernetes.io/scw-loadbalancer-zone")...); got != "nl-ams-1" {
			t.Errorf("cloud-%s: load balancer zone = %q, want nl-ams-1 (JAZO_LB_ZONE)", mode, got)
		}
		if got := str(ep, append(svc, "loadBalancerIP")...); got != "51.159.1.2" {
			t.Errorf("cloud-%s: loadBalancerIP = %q", mode, got)
		}
		ranges := strs(ep, append(svc, "loadBalancerSourceRanges")...)
		if !slices.Equal(ranges, cfg.LoadBalancerSourceRanges) {
			t.Errorf("cloud-%s: loadBalancerSourceRanges = %v, want %v", mode, ranges, cfg.LoadBalancerSourceRanges)
		}
		for _, r := range ranges {
			if _, _, err := net.ParseCIDR(r); err != nil {
				t.Errorf("cloud-%s: %q is not a CIDR", mode, r)
			}
		}
	}
}
