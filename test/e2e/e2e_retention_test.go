// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

//go:build e2e

package e2e

// Retention of the spend logs of LiteLLM (J3b, D32): the CronJob
// jazo-gateway/spend-log-purge deletes the rows of LiteLLM_SpendLogs older
// than audit.spendLogRetentionDays (35 days by default), and nothing else.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	gatewayNS     = "jazo-gateway"
	purgeCronJob  = "spend-log-purge"
	dbCluster     = "litellm-db"
	purgeJobWait  = 3 * time.Minute
	purgeRowsWait = 3 * time.Minute
	// Age of the row the purge must remove; the default retention is 35 days.
	oldRowAgeDays = 40
)

var sqlTokenRE = regexp.MustCompile(`^[A-Za-z0-9_@.-]+$`)

// sqlToken refuses a value that is not safe to write between single quotes
// of a statement built by this file (the values are its own: a test constant
// or a random suffix).
func sqlToken(s string) error {
	if !sqlTokenRE.MatchString(s) {
		return fmt.Errorf("%q is not a plain token", s)
	}
	return nil
}

// psqlInt reads the output of `psql -tA` for a statement that returns one
// integer.
func psqlInt(out string) (int, error) {
	s := strings.TrimSpace(out)
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("expected one integer, got %q", truncate(s))
	}
	return n, nil
}

// dbPrimary returns the name of the primary pod of litellm-db. CloudNativePG
// labels it cnpg.io/instanceRole=primary (role=primary on older releases).
func dbPrimary(ctx context.Context, e *productEnv) (string, error) {
	var last string
	for _, sel := range []string{"cnpg.io/cluster=" + dbCluster + ",cnpg.io/instanceRole=primary", "cnpg.io/cluster=" + dbCluster + ",role=primary"} {
		out, err := kubectl(ctx, e.kubeconfig, "-n", gatewayNS, "get", "pod", "-l", sel, "-o", "jsonpath={.items[0].metadata.name}")
		if err == nil && out != "" {
			return out, nil
		}
		last = fmt.Sprintf("%s: %v: %s", sel, err, truncate(out))
	}
	return "", fmt.Errorf("no primary pod of %s: %s", dbCluster, last)
}

// psql runs one statement in the database of LiteLLM, as the postgres user of
// the primary pod (local socket), and returns its tuples-only output.
func psql(ctx context.Context, e *productEnv, pod, sql string) (string, error) {
	return kubectl(ctx, e.kubeconfig, "-n", gatewayNS, "exec", pod, "-c", "postgres", "--",
		"psql", "-d", "app", "-v", "ON_ERROR_STOP=1", "-tA", "-c", sql)
}

// tenantTokens reads status.usage.tokens of tenant, the figure the operator
// publishes as jazo_tenant_tokens_used.
func tenantTokens(ctx context.Context, e *productEnv, tenant string) (int, error) {
	out, err := kubectl(ctx, e.kubeconfig, "get", "tenant", tenant, "-o", "jsonpath={.status.usage.tokens}")
	if err != nil {
		return 0, fmt.Errorf("read the usage of %s: %v: %s", tenant, err, truncate(out))
	}
	if out == "" {
		return 0, nil
	}
	return strconv.Atoi(out)
}

// spendLogRetention (c8) checks the CronJob spend-log-purge on rows written in
// the primary of litellm-db (no secret is read or logged):
//   - LiteLLM_SpendLogs: a row dated 40 days ago for the tenant default is
//     removed, a row dated one hour ago (1 000 000 tokens) stays;
//   - LiteLLM_DailyEndUserSpend: a row of 40 days ago is removed, one of today
//     stays;
//   - LiteLLM_EndUserTable: an unrestricted row that no other table mentions
//     is removed, a blocked one and one with an alias stay, and the one of
//     the end user who still has a row of today in the daily table stays;
//   - the monthly usage of default, published by the operator, does not rise
//     by the 1 000 000 tokens of the recent row once the operator has
//     refreshed it: it does not come from the spend logs.
func spendLogRetention(t *testing.T, e *productEnv) {
	t.Helper()
	ctx := e.ctx
	const tenant = "default"
	const bigRow = 1000000
	pod, err := dbPrimary(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := kubectl(ctx, e.kubeconfig, "-n", gatewayNS, "get", "cronjob", purgeCronJob, "-o", "jsonpath={.spec.schedule}"); err != nil || out == "" {
		t.Fatalf("CronJob %s/%s: want it present (components/litellm/spend-log-purge.yaml); got %v: %q", gatewayNS, purgeCronJob, err, truncate(out))
	}

	suffix := make([]byte, 4)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	h := hex.EncodeToString(suffix)
	oldLog, newLog := "e2e-retention-log-old-"+h, "e2e-retention-log-new-"+h
	oldDay, newDay := "e2e-retention-day-old-"+h, "e2e-retention-day-new-"+h
	active := "e2e-retention-" + h + "@example.org"        // has a row of today: kept
	orphan := "e2e-retention-orphan-" + h + "@example.org" // no restriction, no row elsewhere: removed
	blocked := "e2e-retention-blocked-" + h + "@example.org"
	aliased := "e2e-retention-aliased-" + h + "@example.org"
	for _, v := range []string{oldLog, newLog, oldDay, newDay, active, orphan, blocked, aliased, tenant} {
		if err := sqlToken(v); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(sql string) (string, error) {
		out, err := psql(ctx, e, pod, sql)
		if err != nil {
			return out, fmt.Errorf("%v: %s", err, truncate(out))
		}
		return out, nil
	}
	count := func(table, col, id string) (int, error) {
		out, err := exec(fmt.Sprintf(`SELECT count(*) FROM "%s" WHERE %s = '%s'`, table, col, id))
		if err != nil {
			return 0, fmt.Errorf("count %s %s: %v", table, id, err)
		}
		return psqlInt(out)
	}
	t.Cleanup(func() {
		for _, sql := range []string{
			`DELETE FROM "LiteLLM_SpendLogs" WHERE request_id LIKE 'e2e-retention-%'`,
			`DELETE FROM "LiteLLM_DailyEndUserSpend" WHERE id LIKE 'e2e-retention-%'`,
			`DELETE FROM "LiteLLM_EndUserTable" WHERE user_id LIKE 'e2e-retention-%'`,
		} {
			if out, err := psql(context.WithoutCancel(ctx), e, pod, sql); err != nil {
				t.Errorf("clean the rows of the test (%s): %v: %s", sql, err, truncate(out))
			}
		}
	})

	logRow := func(id string, ageInterval string, tokens int) string {
		return fmt.Sprintf(`INSERT INTO "LiteLLM_SpendLogs" (request_id, call_type, api_key, "startTime", "endTime", total_tokens, team_id, end_user, status) `+
			`VALUES ('%s', 'acompletion', 'e2e-retention', (now() AT TIME ZONE 'UTC') - interval '%s', (now() AT TIME ZONE 'UTC') - interval '%s', %d, '%s', 'e2e-retention-user', 'success')`,
			id, ageInterval, ageInterval, tokens, tenant)
	}
	// id and updated_at have no default in the database (Prisma fills them).
	dayRow := func(id, user string, ageDays int) string {
		return fmt.Sprintf(`INSERT INTO "LiteLLM_DailyEndUserSpend" (id, end_user_id, "date", api_key, updated_at) `+
			`VALUES ('%s', '%s', to_char((now() AT TIME ZONE 'UTC') - interval '%d days', 'YYYY-MM-DD'), 'e2e-retention', now())`, id, user, ageDays)
	}
	for _, sql := range []string{
		logRow(oldLog, fmt.Sprintf("%d days", oldRowAgeDays), 1000),
		logRow(newLog, "1 hour", bigRow),
		dayRow(oldDay, active, oldRowAgeDays),
		dayRow(newDay, active, 0),
		fmt.Sprintf(`INSERT INTO "LiteLLM_EndUserTable" (user_id) VALUES ('%s'), ('%s')`, active, orphan),
		fmt.Sprintf(`INSERT INTO "LiteLLM_EndUserTable" (user_id, blocked) VALUES ('%s', true)`, blocked),
		fmt.Sprintf(`INSERT INTO "LiteLLM_EndUserTable" (user_id, alias) VALUES ('%s', 'e2e-retention')`, aliased),
	} {
		if _, err := exec(sql); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}
	before, err := tenantTokens(ctx, e, tenant)
	if err != nil {
		t.Fatal(err)
	}
	readAt := time.Now()

	job := fmt.Sprintf("e2e-spend-purge-%d", time.Now().Unix())
	if out, err := kubectl(ctx, e.kubeconfig, "-n", gatewayNS, "create", "job", job, "--from=cronjob/"+purgeCronJob); err != nil {
		t.Fatalf("create job %s from the CronJob: %v: %s", job, err, truncate(out))
	}
	t.Cleanup(func() {
		if out, err := kubectl(context.WithoutCancel(ctx), e.kubeconfig, "-n", gatewayNS, "delete", "job", job, "--wait=false"); err != nil {
			t.Logf("delete job %s: %v: %s", job, err, truncate(out))
		}
	})
	// Complete or Failed, whichever comes first: a failed Job is reported at once.
	cond := `{.status.conditions[?(@.type=="Complete")].status}/{.status.conditions[?(@.type=="Failed")].status}`
	var state string
	ok, last := poll(ctx, purgeJobWait, 3*time.Second, func() (bool, string) {
		out, err := kubectl(ctx, e.kubeconfig, "-n", gatewayNS, "get", "job", job, "-o", "jsonpath="+cond)
		if err != nil {
			return false, err.Error()
		}
		state = out
		return strings.Contains(out, "True"), out
	})
	logs, _ := kubectl(ctx, e.kubeconfig, "-n", gatewayNS, "logs", "job/"+job, "--tail=20")
	if !ok || strings.HasSuffix(state, "/True") {
		t.Fatalf("job %s: want it complete within %s; conditions Complete/Failed = %q (%s)\nlogs: %s", job, purgeJobWait, state, last, truncate(logs))
	}
	t.Logf("job %s: %s", job, strings.ReplaceAll(truncate(logs), "\n", " | "))

	type want struct {
		table, col, id string
		count          int
		why            string
	}
	for _, w := range []want{
		{"LiteLLM_SpendLogs", "request_id", oldLog, 0, "spend log of 40 days"},
		{"LiteLLM_SpendLogs", "request_id", newLog, 1, "spend log of one hour"},
		{"LiteLLM_DailyEndUserSpend", "id", oldDay, 0, "daily end-user row of 40 days"},
		{"LiteLLM_DailyEndUserSpend", "id", newDay, 1, "daily end-user row of today"},
		{"LiteLLM_EndUserTable", "user_id", orphan, 0, "unrestricted end user mentioned nowhere else"},
		{"LiteLLM_EndUserTable", "user_id", blocked, 1, "blocked end user"},
		{"LiteLLM_EndUserTable", "user_id", aliased, 1, "end user with an alias"},
		{"LiteLLM_EndUserTable", "user_id", active, 1, "end user with a daily row of today"},
	} {
		// The Job is complete: the transaction is committed, no wait needed.
		if n, err := count(w.table, w.col, w.id); err != nil || n != w.count {
			t.Errorf("%s (%s): want %d row(s) after the purge; got %d, %v", w.why, w.table, w.count, n, err)
		}
	}

	// The operator refreshes status.usage every 60 s: wait 75 s from the first
	// read, then the figure must not have risen by the tokens of the recent row.
	if wait := 75*time.Second - time.Since(readAt); wait > 0 {
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for an operator refresh of the usage: %v", ctx.Err())
		case <-time.After(wait):
		}
	}
	after, err := tenantTokens(ctx, e, tenant)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("usage of %s: %d tokens before, %d after (a spend log of %d tokens was added in between)", tenant, before, after, bigRow)
	if after-before >= bigRow {
		t.Errorf("the monthly usage of %s rose from %d to %d: it counts the spend logs, it must come from Prometheus", tenant, before, after)
	}
}
