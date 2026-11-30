// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/yaml"

	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/secrets"
)

// LiteLLM's own purge (general_settings.maximum_spend_logs_retention_period)
// is not used: in v1.108.2 it runs from a scheduler job whose first run comes
// one interval after the start (no purge at startup), so no test could see it
// happen. A daily CronJob of the product purges the spend logs instead (D32).
const (
	purgeName      = "spend-log-purge"
	purgeNamespace = "jazo-gateway"
)

func purgeCronJob(t *testing.T) map[string]any {
	t.Helper()
	cj := rendered(t, litellmConfigDir, "CronJob", purgeName)
	if ns := str(cj, "metadata", "namespace"); ns != purgeNamespace {
		t.Errorf("CronJob %s: namespace %q, want %s", purgeName, ns, purgeNamespace)
	}
	return cj
}

func purgePod(t *testing.T) (pod, container map[string]any) {
	t.Helper()
	cj := purgeCronJob(t)
	jt := cj["spec"].(map[string]any)["jobTemplate"].(map[string]any)["spec"].(map[string]any)
	pod = jt["template"].(map[string]any)["spec"].(map[string]any)
	cs := list(pod, "containers")
	if len(cs) != 1 {
		t.Fatalf("CronJob %s: %d containers, want 1", purgeName, len(cs))
	}
	return pod, cs[0]
}

func TestSpendLogPurge_schedule(t *testing.T) {
	cj := purgeCronJob(t)
	if s := str(cj, "spec", "schedule"); !regexp.MustCompile(`^\d+ \d+ \* \* \*$`).MatchString(s) {
		t.Errorf("CronJob %s: schedule %q, want a daily one (minute hour * * *)", purgeName, s)
	}
	if p := str(cj, "spec", "concurrencyPolicy"); p != "Forbid" {
		t.Errorf("CronJob %s: concurrencyPolicy %q, want Forbid", purgeName, p)
	}
	for _, f := range []string{"successfulJobsHistoryLimit", "failedJobsHistoryLimit"} {
		n, ok := lookup(cj, "spec", f)
		if !ok {
			t.Errorf("CronJob %s: %s is not set (bounded history)", purgeName, f)
			continue
		}
		if v, _ := strconv.Atoi(fmt.Sprint(n)); v < 1 || v > 3 {
			t.Errorf("CronJob %s: %s = %v, want 1 to 3", purgeName, f, n)
		}
	}
	if _, ok := lookup(cj, "spec", "jobTemplate", "spec", "activeDeadlineSeconds"); !ok {
		t.Errorf("CronJob %s: no activeDeadlineSeconds", purgeName)
	}
	pod, _ := purgePod(t)
	if pod["restartPolicy"] != "Never" && pod["restartPolicy"] != "OnFailure" {
		t.Errorf("CronJob %s: restartPolicy %v", purgeName, pod["restartPolicy"])
	}
}

// The image is the PostgreSQL image of the databases, already pinned in
// VERSIONS.md: no new image.
func TestSpendLogPurge_imageIsTheDatabaseImage(t *testing.T) {
	_, c := purgePod(t)
	db := str(rendered(t, "platform-core/components/data/", "Cluster", "litellm-db"), "spec", "imageName")
	if db == "" || str(c, "image") != db {
		t.Errorf("CronJob %s: image %q, want the image of litellm-db (%q)", purgeName, str(c, "image"), db)
	}
	if !strings.Contains(versionsDoc(t), str(c, "image")) {
		t.Errorf("CronJob %s: image %q not listed in VERSIONS.md", purgeName, str(c, "image"))
	}
}

func TestSpendLogPurge_restrictedContext(t *testing.T) {
	pod, c := purgePod(t)
	if v, _ := lookup(pod, "securityContext", "runAsNonRoot"); v != true {
		t.Errorf("CronJob %s: pod runAsNonRoot is not true", purgeName)
	}
	if str(pod, "securityContext", "seccompProfile", "type") != "RuntimeDefault" {
		t.Errorf("CronJob %s: seccompProfile is not RuntimeDefault", purgeName)
	}
	if v, _ := lookup(pod, "automountServiceAccountToken"); v != false {
		t.Errorf("CronJob %s: automountServiceAccountToken is not false (the job never calls Kubernetes)", purgeName)
	}
	if v, _ := lookup(c, "securityContext", "readOnlyRootFilesystem"); v != true {
		t.Errorf("CronJob %s: readOnlyRootFilesystem is not true", purgeName)
	}
	if v, _ := lookup(c, "securityContext", "allowPrivilegeEscalation"); v != false {
		t.Errorf("CronJob %s: allowPrivilegeEscalation is not false", purgeName)
	}
	if v, _ := lookup(c, "securityContext", "privileged"); v == true {
		t.Errorf("CronJob %s: privileged", purgeName)
	}
	if drop := strs(c, "securityContext", "capabilities", "drop"); !slices.Equal(drop, []string{"ALL"}) {
		t.Errorf("CronJob %s: capabilities.drop %v, want [ALL]", purgeName, drop)
	}
	if u := fmt.Sprint(mustLookup(c, pod, "runAsUser")); u == "0" || u == "<nil>" {
		t.Errorf("CronJob %s: runAsUser %s, want a non-root numeric user", purgeName, u)
	}
	for _, res := range []struct{ kind, name string }{{"requests", "cpu"}, {"requests", "memory"}, {"limits", "memory"}} {
		got := str(c, "resources", res.kind, res.name)
		if got == "" {
			t.Errorf("CronJob %s: resources.%s.%s is not set", purgeName, res.kind, res.name)
			continue
		}
		q, ceiling := resource.MustParse(got), resource.MustParse("256Mi")
		if res.name == "memory" && q.Cmp(ceiling) > 0 {
			t.Errorf("CronJob %s: memory %s %s above 256Mi", purgeName, res.kind, got)
		}
	}
}

// mustLookup reads key in the container security context, then in the pod's.
func mustLookup(c, pod map[string]any, key string) any {
	if v, ok := lookup(c, "securityContext", key); ok {
		return v
	}
	v, _ := lookup(pod, "securityContext", key)
	return v
}

// The job connects with the application user of litellm-db (the owner of
// LiteLLM's tables), from the Secret of CloudNativePG: never the superuser,
// never a value written in the manifest.
func TestSpendLogPurge_credentials(t *testing.T) {
	_, c := purgePod(t)
	env := map[string]map[string]any{}
	for _, e := range list(c, "env") {
		env[str(e, "name")] = e
	}
	for name, key := range map[string]string{"PGUSER": "username", "PGPASSWORD": "password"} {
		e := env[name]
		if e == nil {
			t.Errorf("CronJob %s: no %s", purgeName, name)
			continue
		}
		if _, plain := e["value"]; plain {
			t.Errorf("CronJob %s: %s has a literal value", purgeName, name)
		}
		if got := str(e, "valueFrom", "secretKeyRef", "name"); got != "litellm-db-app" {
			t.Errorf("CronJob %s: %s comes from Secret %q, want litellm-db-app", purgeName, name, got)
		}
		if got := str(e, "valueFrom", "secretKeyRef", "key"); got != key {
			t.Errorf("CronJob %s: %s comes from key %q, want %s", purgeName, name, got, key)
		}
	}
	for name, want := range map[string]string{"PGHOST": "litellm-db-rw", "PGDATABASE": "app"} {
		if got := str(env[name], "value"); got != want {
			t.Errorf("CronJob %s: %s = %q, want %s", purgeName, name, got, want)
		}
	}
	if strings.Contains(strings.ToLower(fmt.Sprint(c)), "superuser") {
		t.Errorf("CronJob %s: refers to the superuser", purgeName)
	}
}

// Three statements in one transaction, on three named tables, with the retention as a
// validated integer of days taken from the cluster variable.
func TestSpendLogPurge_statement(t *testing.T) {
	_, c := purgePod(t)
	var days string
	for _, e := range list(c, "env") {
		if str(e, "name") == "RETENTION" {
			days = str(e, "value")
		}
	}
	want := "${SPEND_LOG_RETENTION:=" + strconv.Itoa(config.DefaultSpendLogRetentionDays) + "}d"
	if days != want {
		t.Errorf("CronJob %s: RETENTION = %q, want %q", purgeName, days, want)
	}
	script := strings.Join(append(strs(c, "command"), strs(c, "args")...), "\n")
	if !strings.Contains(script, "psql") || !strings.Contains(script, "ON_ERROR_STOP") {
		t.Errorf("CronJob %s: the script does not run psql with ON_ERROR_STOP", purgeName)
	}
	// The value is checked to be digits before it reaches SQL.
	if !strings.Contains(script, `*[!0-9]*`) {
		t.Errorf("CronJob %s: the script does not refuse a RETENTION whose days are not digits", purgeName)
	}
	if !strings.Contains(script, "psql --single-transaction") {
		t.Errorf("CronJob %s: psql is not run with --single-transaction", purgeName)
	}
	up := strings.ToUpper(script)
	if n := strings.Count(up, "DELETE FROM"); n != 3 {
		t.Errorf("CronJob %s: %d DELETE statements, want 3", purgeName, n)
	}
	for _, bad := range []string{"DROP ", "TRUNCATE", "UPDATE ", "ALTER ", "INSERT "} {
		if strings.Contains(up, bad) {
			t.Errorf("CronJob %s: the script contains %q", purgeName, bad)
		}
	}
	var tables []string
	for _, m := range regexp.MustCompile(`DELETE FROM "([A-Za-z_]+)"`).FindAllStringSubmatch(script, -1) {
		tables = append(tables, m[1])
	}
	if want := []string{"LiteLLM_SpendLogs", "LiteLLM_DailyEndUserSpend", "LiteLLM_EndUserTable"}; !slices.Equal(tables, want) {
		t.Errorf("CronJob %s: DELETE on %v, want %v in this order", purgeName, tables, want)
	}
	// The statements are compared whole: a condition moved, dropped or turned
	// into an OR changes what is deleted.
	wantSQL := []string{
		`DELETE FROM "LiteLLM_SpendLogs" WHERE "startTime" < (now() AT TIME ZONE 'UTC') - make_interval(days => :'days'::int);`,
		`DELETE FROM "LiteLLM_DailyEndUserSpend" WHERE "date" < to_char((now() AT TIME ZONE 'UTC') - make_interval(days => :'days'::int), 'YYYY-MM-DD');`,
		`DELETE FROM "LiteLLM_EndUserTable" e WHERE NOT e.blocked AND e.alias IS NULL AND e.budget_id IS NULL AND e.object_permission_id IS NULL` +
			` AND e.allowed_model_region IS NULL AND e.default_model IS NULL AND cardinality(e.models) = 0` +
			` AND NOT EXISTS (SELECT 1 FROM "LiteLLM_SpendLogs" s WHERE s.end_user = e.user_id)` +
			` AND NOT EXISTS (SELECT 1 FROM "LiteLLM_DailyEndUserSpend" d WHERE d.end_user_id = e.user_id);`,
	}
	var gotSQL []string
	if _, body, ok := strings.Cut(script, "<<'SQL'\n"); ok {
		body, _, _ = strings.Cut(body, "\nSQL")
		for _, l := range strings.Split(body, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				gotSQL = append(gotSQL, l)
			}
		}
	}
	if !slices.Equal(gotSQL, wantSQL) {
		t.Errorf("CronJob %s: SQL sent to psql:\n%s\nwant:\n%s", purgeName, strings.Join(gotSQL, "\n"), strings.Join(wantSQL, "\n"))
	}
	// More than four digits never reach the numeric test of the shell nor psql.
	if !strings.Contains(script, `''|*[!0-9]*|?????*)`) {
		t.Errorf("CronJob %s: the script does not refuse a RETENTION of more than four digits", purgeName)
	}
	for _, e := range list(c, "env") {
		if str(e, "name") == "PGSSLMODE" && str(e, "value") != "require" {
			t.Errorf("CronJob %s: PGSSLMODE = %q, want require", purgeName, str(e, "value"))
		}
	}
	if !hasEnv(c, "PGSSLMODE") {
		t.Errorf("CronJob %s: PGSSLMODE is not set (a connection must not fall back to clear text)", purgeName)
	}
	if strings.Contains(script, "${") {
		t.Errorf("CronJob %s: the script holds a ${...} that Flux would substitute", purgeName)
	}
	// Flux substitutes ${NAME}: the script must not carry another one.
	for _, m := range fluxVar.FindAllStringSubmatch(script, -1) {
		t.Errorf("CronJob %s: the script holds a Flux substitution %s", purgeName, m[0])
	}
}

// The existing NetworkPolicies do not select the pods of the job nor those of
// litellm-db: the namespace jazo-gateway has none, so the job needs none.
func TestSpendLogPurge_noNetworkPolicyBlocksIt(t *testing.T) {
	for _, d := range loadDocs(t) {
		if d.obj["kind"] == "NetworkPolicy" && str(d.obj, "metadata", "namespace") == purgeNamespace {
			t.Errorf("%s: NetworkPolicy %s in %s: check that it lets the job %s reach litellm-db on 5432",
				d.file, str(d.obj, "metadata", "name"), purgeNamespace, purgeName)
		}
	}
}

// LiteLLM's own purge stays off: two purges would hide which one ran.
func TestSpendLogPurge_litellmSettingNotSet(t *testing.T) {
	gs, _ := litellmProxyConfig(t)["general_settings"].(map[string]any)
	for k := range gs {
		if strings.HasPrefix(k, "maximum_") && strings.Contains(k, "retention") {
			t.Errorf("general_settings.%s is set: the retention is the CronJob %s's", k, purgeName)
		}
	}
}

// fluxRender serialises obj as kustomize does, then substitutes ${NAME} and
// ${NAME:=default} as Flux does: from vars, or the default when vars has no
// such key. Quotes the serialisation drops do not come back, so a value that
// looks like a number after substitution is a number.
func fluxRender(t *testing.T, obj map[string]any, vars map[string]string) string {
	t.Helper()
	raw, err := yaml.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`\$\{([A-Za-z0-9_]+)(?::=([^}]*))?\}`)
	return re.ReplaceAllStringFunc(string(raw), func(m string) string {
		sub := re.FindStringSubmatch(m)
		if v, ok := vars[sub[1]]; ok {
			return v
		}
		return sub[2]
	})
}

// The API server refuses an env value that is not a string: the CronJob
// substituted by Flux must decode strictly into a typed CronJob, with the
// manifest default and with a value of the cluster variable.
func TestSpendLogPurge_survivesFluxSubstitution(t *testing.T) {
	for _, c := range []struct {
		name string
		vars map[string]string
		days string
	}{
		{"default", nil, "35"},
		{"variable", map[string]string{"SPEND_LOG_RETENTION": "90"}, "90"},
	} {
		out := fluxRender(t, purgeCronJob(t), c.vars)
		// sigs.k8s.io/yaml coerces a number into a string field: go through
		// JSON, as the API server does.
		js, err := yaml.YAMLToJSON([]byte(out))
		if err != nil {
			t.Fatal(err)
		}
		var cj batchv1.CronJob
		dec := json.NewDecoder(bytes.NewReader(js))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cj); err != nil {
			t.Errorf("%s: the substituted CronJob does not decode: %v\n%s", c.name, err, out)
			continue
		}
		var got string
		for _, e := range cj.Spec.JobTemplate.Spec.Template.Spec.Containers[0].Env {
			if e.Name == "RETENTION" {
				got = e.Value
			}
		}
		if got != c.days+"d" {
			t.Errorf("%s: RETENTION = %q, want %q", c.name, got, c.days+"d")
		}
	}
}

// Every ${NAME} in a container env value, args or command of platform-core
// stays a string once substituted (defaults, and the cluster variables of the
// local and cloud profiles): a purely numeric or boolean result is refused by
// the API server.
func TestSubstitution_containerStringsStayStrings(t *testing.T) {
	var cfgs []map[string]string
	cfgs = append(cfgs, nil)
	for _, p := range []config.Profile{config.ProfileLocal, config.ProfileCloud} {
		cfgs = append(cfgs, secrets.Vars(config.Default(p), "op", "api"))
	}
	checked := 0
	for _, d := range loadDocs(t) {
		for _, vars := range cfgs {
			out := fluxRender(t, d.obj, vars)
			var sub map[string]any
			if err := yaml.Unmarshal([]byte(out), &sub); err != nil {
				// A value that breaks the whole-document syntax is not what
				// this test looks for (the variables are checked elsewhere).
				continue
			}
			walkContainerStrings(d.obj, sub, false, func(path string, orig string, now any) {
				checked++
				if _, ok := now.(string); !ok {
					t.Errorf("%s: %s = %q becomes %v (%T) after substitution, want a string", d.file, path, orig, now, now)
				}
			})
		}
	}
	if checked == 0 {
		t.Fatal("no ${NAME} found in a container env, args or command: walk is broken")
	}
}

// walkContainerStrings walks orig and sub in step and calls fn for each string
// of orig holding ${ at an env value, an args item or a command item of a
// container.
func walkContainerStrings(orig, sub any, inContainer bool, fn func(path, orig string, now any)) {
	var walk func(o, s any, path string, container bool)
	walk = func(o, s any, path string, container bool) {
		switch ov := o.(type) {
		case map[string]any:
			sv, _ := s.(map[string]any)
			for k, v := range ov {
				switch {
				case container && (k == "args" || k == "command"):
					ol, _ := v.([]any)
					sl, _ := sv[k].([]any)
					for i, it := range ol {
						if str, ok := it.(string); ok && strings.Contains(str, "${") && i < len(sl) {
							fn(path+"."+k, str, sl[i])
						}
					}
				case container && k == "env":
					ol, _ := v.([]any)
					sl, _ := sv[k].([]any)
					for i, it := range ol {
						m, _ := it.(map[string]any)
						sm := map[string]any{}
						if i < len(sl) {
							sm, _ = sl[i].(map[string]any)
						}
						if str, ok := m["value"].(string); ok && strings.Contains(str, "${") {
							fn(path+".env["+fmt.Sprint(m["name"])+"]", str, sm["value"])
						}
					}
				default:
					walk(v, sv[k], path+"."+k, k == "containers" || k == "initContainers" || (container && false))
				}
			}
		case []any:
			sl, _ := s.([]any)
			for i, v := range ov {
				if i < len(sl) {
					walk(v, sl[i], fmt.Sprintf("%s[%d]", path, i), container)
				}
			}
		}
	}
	walk(orig, sub, "", inContainer)
}

func hasEnv(c map[string]any, name string) bool {
	for _, e := range list(c, "env") {
		if str(e, "name") == name {
			return true
		}
	}
	return false
}

// D43 (J3c): a purge that does not succeed is no longer silent. The alert
// reads the CronJob itself through kube-state-metrics (cronjobs collector,
// in the default list of its chart 9.0.0, not narrowed by the values of
// kube-prometheus-stack): its last success is more than 26 hours old, or it
// exists for more than 26 hours without any success.
const (
	purgeAlert     = "JazoSpendLogPurgeFailed"
	purgeAlertExpr = `(time() - max by (namespace, cronjob) (kube_cronjob_status_last_successful_time{namespace="jazo-gateway", cronjob="spend-log-purge"})) > 26 * 3600 ` +
		`or ( (time() - max by (namespace, cronjob) (kube_cronjob_created{namespace="jazo-gateway", cronjob="spend-log-purge"})) > 26 * 3600 ` +
		`unless on (namespace, cronjob) kube_cronjob_status_last_successful_time{namespace="jazo-gateway", cronjob="spend-log-purge"} )`
	alertsFile = "platform-core/components/monitoring/configs/rules-alerts.yaml"
)

// defaultAlerts returns the alerting rules of the group jazo-alerts.
func defaultAlerts(t *testing.T) []map[string]any {
	t.Helper()
	var pr map[string]any
	if err := yaml.Unmarshal(readEmbedded(t, alertsFile), &pr); err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, g := range list(pr, "spec", "groups") {
		if str(g, "name") != "jazo-alerts" {
			continue
		}
		for _, r := range list(g, "rules") {
			if str(r, "alert") != "" {
				out = append(out, r)
			}
		}
	}
	if len(out) == 0 {
		t.Fatalf("%s: no alert in the group jazo-alerts", alertsFile)
	}
	return out
}

func TestSpendLogPurge_failureAlert(t *testing.T) {
	var rule map[string]any
	for _, r := range defaultAlerts(t) {
		if str(r, "alert") == purgeAlert {
			rule = r
		}
	}
	if rule == nil {
		t.Fatalf("%s: no alert %s (D43)", alertsFile, purgeAlert)
	}
	if got := strings.Join(strings.Fields(str(rule, "expr")), " "); got != purgeAlertExpr {
		t.Errorf("%s: expr %q, want %q", purgeAlert, got, purgeAlertExpr)
	}
	// The expression names the CronJob and its namespace as deployed, in
	// each of its three selectors.
	sel := `{namespace="` + purgeNamespace + `", cronjob="` + purgeName + `"}`
	if strings.Count(purgeAlertExpr, sel) != 3 {
		t.Errorf("%s: the expression does not name the CronJob %s/%s", purgeAlert, purgeNamespace, purgeName)
	}
	purgeCronJob(t)
	if f := str(rule, "for"); f != "15m" {
		t.Errorf("%s: for %q, want 15m", purgeAlert, f)
	}
	if s := str(rule, "labels", "severity"); s != "warning" {
		t.Errorf("%s: severity %q, want warning", purgeAlert, s)
	}
	for _, k := range []string{"summary", "description"} {
		if strings.TrimSpace(str(rule, "annotations", k)) == "" {
			t.Errorf("%s: annotation %s is empty", purgeAlert, k)
		}
	}
}

// TestDefaultAlerts_listedEverywhere: each default alert is named by the
// view « Santé plateforme », unit-tested by test/rules and checked loaded by
// the e2e (g2-d); a new alert cannot miss one of them.
func TestDefaultAlerts_listedEverywhere(t *testing.T) {
	root := repoRoot(t)
	for _, f := range []string{
		"platform-core/components/monitoring/dashboards/platform-health.json",
		"test/rules/testdata/alerts_test.yaml",
		"test/e2e/e2e_dashboards_test.go",
	} {
		data, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range defaultAlerts(t) {
			name := str(r, "alert")
			if !bytes.Contains(data, []byte(name)) {
				t.Errorf("%s does not name the default alert %s", f, name)
			}
		}
	}
}
