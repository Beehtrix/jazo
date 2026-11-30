// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"jazo.ai/platform/internal/audit"
)

// auditRelay returns the relay configuration of the audit collector ConfigMap,
// decoded as written in platform-core (Flux escapes $$ not substituted).
func auditRelay(t *testing.T) map[string]any {
	t.Helper()
	for _, d := range loadDocs(t) {
		if d.obj["kind"] != "ConfigMap" {
			continue
		}
		if name, _ := lookup(d.obj, "metadata", "name"); name != "jazo-audit-collector-config" {
			continue
		}
		if ns, _ := lookup(d.obj, "metadata", "namespace"); ns != "jazo-monitoring" {
			t.Errorf("ConfigMap jazo-audit-collector-config: namespace %v, want jazo-monitoring", ns)
		}
		raw, _ := lookup(d.obj, "data", "relay")
		s, _ := raw.(string)
		var cfg map[string]any
		if err := yaml.Unmarshal([]byte(s), &cfg); err != nil || cfg == nil {
			t.Fatalf("%s: relay is not a YAML map: %v", d.file, err)
		}
		return cfg
	}
	t.Fatal("no ConfigMap jazo-audit-collector-config in platform-core")
	return nil
}

// auditStatements returns the OTTL log statements of every transform
// processor used by a pipeline, in pipeline order.
func auditStatements(t *testing.T, cfg map[string]any) []string {
	t.Helper()
	var used []string
	pipelines, _ := lookup(cfg, "service", "pipelines")
	pm, _ := pipelines.(map[string]any)
	for name, p := range pm {
		m, _ := p.(map[string]any)
		procs, _ := m["processors"].([]any)
		if len(procs) == 0 {
			t.Fatalf("audit collector: pipeline %s has no processor", name)
		}
		for _, x := range procs {
			s, _ := x.(string)
			used = append(used, s)
		}
	}
	var out []string
	for _, name := range used {
		if name != "transform" && !strings.HasPrefix(name, "transform/") {
			continue
		}
		list, _ := lookup(cfg, "processors", name, "log_statements")
		items, _ := list.([]any)
		for _, it := range items {
			switch x := it.(type) {
			case string:
				out = append(out, x)
			case map[string]any:
				sts, _ := x["statements"].([]any)
				for _, s := range sts {
					str, _ := s.(string)
					out = append(out, str)
				}
			}
		}
	}
	if len(out) == 0 {
		t.Fatal("audit collector: no transform log statement in any pipeline")
	}
	return out
}

var (
	// bodyKey matches a statement writing one key of the log body.
	bodyKey = regexp.MustCompile(`^set\(log\.body\["([^"]+)"\],`)
	// bodyWrite matches any editor whose target is the log body.
	bodyWrite = regexp.MustCompile(`^[a-z_]+\(log\.body\b`)
	// attrKey matches a statement writing a log or resource attribute.
	attrKey = regexp.MustCompile(`^set\((?:log|resource)\.attributes\["([^"]+)"\],`)
)

// bodyWholeWrites are the only statements allowed to write the whole body: the
// reset to a fresh table and its serialisation.
var bodyWholeWrites = []string{
	"set(log.body, {})",
	"set(log.body, String(log.body)) where IsMap(log.body)",
}

// writtenKeys returns the body keys and the attribute keys the statements write.
func writtenKeys(t *testing.T, statements []string) (body, attrs []string) {
	t.Helper()
	for _, s := range statements {
		s = strings.TrimSpace(s)
		if m := bodyKey.FindStringSubmatch(s); m != nil {
			if !slices.Contains(body, m[1]) {
				body = append(body, m[1])
			}
			continue
		}
		if m := attrKey.FindStringSubmatch(s); m != nil {
			attrs = append(attrs, m[1])
		}
		if bodyWrite.MatchString(s) && !slices.Contains(bodyWholeWrites, s) {
			t.Errorf("statement writes the log body other than key by key: %s", s)
		}
	}
	return body, attrs
}

// TestAudit_collectorKeepsClosedFieldList checks that the body written by the
// collector is a fresh table whose keys are exactly audit.Fields: the reset
// comes first, and no processor that could add data runs before it.
func TestAudit_collectorKeepsClosedFieldList(t *testing.T) {
	cfg := auditRelay(t)
	statements := auditStatements(t, cfg)
	body, _ := writtenKeys(t, statements)
	got, want := slices.Clone(body), slices.Clone(audit.Fields)
	sort.Strings(got)
	sort.Strings(want)
	if !slices.Equal(got, want) {
		t.Errorf("body keys written by the collector %v, want exactly audit.Fields %v", got, want)
	}
	reset := slices.Index(statements, bodyWholeWrites[0])
	if reset < 0 {
		t.Fatalf("no %q: the body must be rebuilt from a fresh table", bodyWholeWrites[0])
	}
	for _, s := range statements[:reset] {
		if bodyKey.MatchString(s) {
			t.Errorf("body key written before the reset: %s", s)
		}
	}
	procs, _ := lookup(cfg, "service", "pipelines", "logs", "processors")
	list, _ := procs.([]any)
	if len(list) == 0 || list[0] != "transform/audit" {
		t.Errorf("logs pipeline processors %v: transform/audit must come first", list)
	}
	for _, p := range list {
		name, _ := p.(string)
		kind, _, _ := strings.Cut(name, "/")
		if !slices.Contains([]string{"transform", "filter", "groupbyattrs", "batch", "memory_limiter"}, kind) {
			t.Errorf("logs pipeline processor %v is not allowed in the audit collector", p)
		}
	}
}

// TestAudit_noPromptFieldNamed checks that no key written by the collector
// (body or attribute) names a field that carries a prompt, a response or an
// error text.
func TestAudit_noPromptFieldNamed(t *testing.T) {
	body, attrs := writtenKeys(t, auditStatements(t, auditRelay(t)))
	for _, k := range append(body, attrs...) {
		for _, bad := range []string{"messages", "response", "error_str", "model_parameters", "hidden_params"} {
			if k == bad {
				t.Errorf("collector writes key %q", k)
			}
		}
	}
	for _, k := range attrs {
		if !slices.Contains([]string{"service.name", "tenant", "status"}, k) {
			t.Errorf("collector writes attribute %q: only service.name, tenant and status are Loki labels", k)
		}
	}
}

// TestAudit_collectorTokenFromEnv checks that the receiver requires the token
// header and that its value comes from the environment (a Secret), never a
// literal; $$ survives Flux substitution as $.
func TestAudit_collectorTokenFromEnv(t *testing.T) {
	cfg := auditRelay(t)
	recv, _ := lookup(cfg, "receivers", "webhook_event")
	r, _ := recv.(map[string]any)
	if r == nil {
		t.Fatal("audit collector: no webhook_event receiver")
	}
	for k, want := range map[string]any{
		"endpoint": "0.0.0.0:8088", "path": "/audit", "split_logs_at_newline": true,
	} {
		if r[k] != want {
			t.Errorf("webhook_event %s = %v, want %v", k, r[k], want)
		}
	}
	if k, _ := lookup(r, "required_header", "key"); k != "X-Jazo-Audit-Token" {
		t.Errorf("required_header.key %v, want X-Jazo-Audit-Token", k)
	}
	if v, _ := lookup(r, "required_header", "value"); v != "$${env:JAZO_AUDIT_TOKEN}" {
		t.Errorf("required_header.value %v, want $${env:JAZO_AUDIT_TOKEN}", v)
	}
}

// TestAudit_eraseReachesTheWholeJournal pins two values jazo audit erase
// relies on to remove recent entries from the disk (J3a Task 8b).
func TestAudit_eraseReachesTheWholeJournal(t *testing.T) {
	loki := rendered(t, auditDir, "HelmRelease", auditLoki)
	// The forced write (POST /flush) reaches only the pod behind the
	// port-forward: with a second replica, the chunks in its memory would
	// stay out of the erasure.
	if v, _ := lookup(loki, "spec", "values", "singleBinary", "replicas"); v != float64(1) {
		t.Errorf("HelmRelease %s: singleBinary.replicas = %v, want 1: jazo audit erase ne force l'écriture que du pod atteint par le transfert de port", auditLoki, v)
	}
	// Loki 3.7.9 processes a delete request once, on the chunks of the
	// index the compactor reads when its retention pass starts, at the
	// earliest delete_request_cancel_period + 1 min after the request. A
	// chunk written by the flush that follows the request reaches that
	// index about 17 min later at most: up to 16 min until the next rotation
	// of the TSDB head (15 min periods on the wall clock, checked every
	// minute) and 1 min until the upload (the compactor refreshes its
	// listing cache per table). 25 min + 1 min leaves 8 min of margin over
	// the 17 min and about one minute for the flush itself; 20 min would
	// leave 3, under the 5 asked. Only entries Loki received before the
	// flush are covered, not those still on their way to it.
	if v := str(loki, "spec", "values", "loki", "compactor", "delete_request_cancel_period"); v != "25m" {
		t.Errorf("HelmRelease %s: compactor.delete_request_cancel_period = %q, want 25m (borne de l'effacement sur le disque, Tâche 8b)", auditLoki, v)
	}
}
