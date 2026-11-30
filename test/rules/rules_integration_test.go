// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

//go:build integration

// Package rules proves, against the pinned Prometheus image and without a
// cluster, that the recording rules of platform-core compute what the cost
// model (ADR 0010) promises and that the default alerts fire at their
// thresholds and not below: promtool runs the unit tests of testdata on the
// rule groups of each PrometheusRule.
package rules

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

const (
	costRulesFile  = "../../platform-core/components/monitoring/configs/rules-cost.yaml"
	alertRulesFile = "../../platform-core/components/monitoring/configs/rules-alerts.yaml"
	versionsFile   = "../../platform-core/VERSIONS.md"
	costTestFile   = "testdata/cost_test.yaml"
	alertsTestFile = "testdata/alerts_test.yaml"
)

// prometheusImageRe finds the pinned Prometheus image in VERSIONS.md, the
// only place it is written down.
var prometheusImageRe = regexp.MustCompile("`(quay\\.io/prometheus/prometheus:v[0-9][^`]*)`")

// costVars are the values the test gives the cluster variables of the rules;
// a ${NAME:=default} form is replaced like ${NAME}.
var costVars = map[string]string{
	"COST_GPU_HOUR":               "2",
	"COST_API_REFERENCE_PER_MTOK": "10",
}

var fluxVarRe = regexp.MustCompile(`\$\{([A-Za-z0-9_]+)(?::=[^}]*)?\}`)

// prometheusImage returns the Prometheus image pinned in VERSIONS.md.
func prometheusImage(t *testing.T) string {
	t.Helper()
	versions, err := os.ReadFile(versionsFile)
	if err != nil {
		t.Fatal(err)
	}
	m := prometheusImageRe.FindAllSubmatch(versions, -1)
	if len(m) != 1 {
		t.Fatalf("%s: want exactly one pinned quay.io/prometheus/prometheus image, found %d", versionsFile, len(m))
	}
	return string(m[0][1])
}

// ruleGroups returns the rule groups of the PrometheusRule name of file as a
// Prometheus rule file, with the cluster variables substituted as Flux does.
// wantVars lists, in order, the only substitutions the file may carry.
func ruleGroups(t *testing.T, file, name string, wantVars ...string) []byte {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var substituted []string
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		for _, m := range fluxVarRe.FindAllStringSubmatch(line, -1) {
			substituted = append(substituted, m[1])
		}
	}
	if strings.Join(substituted, ",") != strings.Join(wantVars, ",") {
		t.Fatalf("%s: substitutions %v, want %v and nothing else", file, substituted, wantVars)
	}
	out := fluxVarRe.ReplaceAllStringFunc(string(raw), func(s string) string {
		return costVars[fluxVarRe.FindStringSubmatch(s)[1]]
	})
	var pr struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
		Spec struct {
			Groups []any `json:"groups"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal([]byte(out), &pr); err != nil {
		t.Fatal(err)
	}
	if pr.Kind != "PrometheusRule" || pr.Metadata.Name != name || len(pr.Spec.Groups) == 0 {
		t.Fatalf("%s: want the PrometheusRule %s with rule groups", file, name)
	}
	groups, err := yaml.Marshal(map[string]any{"groups": pr.Spec.Groups})
	if err != nil {
		t.Fatal(err)
	}
	return groups
}

// promtoolTest runs promtool test rules on testFile, next to the rule file
// ruleFile holding groups. It needs Docker: without it the test fails, it
// never passes unchecked.
func promtoolTest(t *testing.T, ruleFile string, groups []byte, testFile string) {
	t.Helper()
	image := prometheusImage(t)
	if _, err := exec.LookPath("docker"); err != nil {
		t.Fatal("docker not found on PATH: the rule tests run promtool from " + image)
	}
	if out, err := exec.Command("docker", "info").CombinedOutput(); err != nil {
		t.Fatalf("docker daemon not reachable (the rule tests run promtool from %s): %v\n%s", image, err, out)
	}
	dir := t.TempDir()
	tests, err := os.ReadFile(testFile)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{ruleFile: groups, filepath.Base(testFile): tests} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The image runs as a non-root user that could not read the 0700
	// temporary directory on Linux: run promtool as the caller.
	cmd := exec.Command("docker", "run", "--rm", "--network", "none",
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"-v", dir+":/work:ro", "-w", "/work", "--entrypoint", "/bin/promtool",
		image, "test", "rules", filepath.Base(testFile))
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("promtool test rules: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "SUCCESS") {
		t.Fatalf("promtool test rules did not report SUCCESS:\n%s", out.String())
	}
}

// TestCostRules runs promtool test rules on testdata/cost_test.yaml. The two
// constants are the only lines of rules-cost.yaml to carry a substitution.
func TestCostRules(t *testing.T) {
	groups := ruleGroups(t, costRulesFile, "jazo-cost", "COST_GPU_HOUR", "COST_API_REFERENCE_PER_MTOK")
	promtoolTest(t, "rules-cost.yaml", groups, costTestFile)
}

// TestAlertRules runs promtool test rules on testdata/alerts_test.yaml: each
// default alert fires at its threshold and not just below it. The alerts
// carry no substitution.
func TestAlertRules(t *testing.T) {
	groups := ruleGroups(t, alertRulesFile, "jazo-alerts")
	promtoolTest(t, "rules-alerts.yaml", groups, alertsTestFile)
}
