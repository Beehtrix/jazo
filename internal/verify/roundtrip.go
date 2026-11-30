// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package verify

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// TenantPrefix starts the name of every tenant the round trip creates:
	// nothing else on a platform is named that way.
	TenantPrefix = "verify-"
	// RefusalWait bounds the wait for the API to refuse a revoked key.
	RefusalWait = 60 * time.Second
	// TenantDeleteCheck is the name of the check that deletes the temporary
	// tenant.
	TenantDeleteCheck = "tenant-delete"

	// roundTripKey is the name of the temporary key.
	roundTripKey = "verify-key"
	// roundTripQuota is the monthly token quota of the temporary tenant: the
	// round trip spends a few dozen tokens of it.
	roundTripQuota int64 = 10_000
	// defaultCluster is the cluster the commands address without --cluster.
	defaultCluster = "jazo"

	operatorLogsFix = "lire les journaux de l'opérateur : kubectl -n " + operatorNamespace + " logs deploy/" + operatorDeployment
)

// revokeWait and revokePoll are the wait for the refusal of a revoked key
// and the delay between two attempts (variables for the tests).
var (
	revokeWait = RefusalWait
	revokePoll = 2 * time.Second
)

// ProductAPI is what the round trip does on the platform, the way the jazo
// tenant and jazo key commands do it. Each operation waits for its outcome
// within its own delay and says in its error what was still missing.
type ProductAPI interface {
	// TenantNames lists the tenants of the platform.
	TenantNames(ctx context.Context) ([]string, error)
	// CreateTenant creates a tenant allowed to call models, with a monthly
	// token quota, and returns once it is ready.
	CreateTenant(ctx context.Context, name string, models []string, tokenQuota int64) error
	// CreateKey creates a key of tenant and returns its value once issued.
	CreateKey(ctx context.Context, tenant, name string) (string, error)
	// RevokeKey deletes a key of tenant and returns once it is gone from the
	// cluster.
	RevokeKey(ctx context.Context, tenant, name string) error
	// DeleteTenant deletes a tenant and returns once it is gone; a tenant
	// that does not exist is no error.
	DeleteTenant(ctx context.Context, name string) error
}

// TenantDeleteCommand is the command that deletes tenant on cluster.
func TenantDeleteCommand(cluster, tenant string) string {
	cmd := "jazo tenant delete " + tenant
	if cluster != "" && cluster != defaultCluster {
		cmd += " --cluster " + cluster
	}
	return cmd
}

// RoundTripChecks returns the checks of the product round trip, in order: a
// temporary tenant TenantPrefix+suffix, a key, a call with that key, its
// revocation, the refusal of the revoked key, then the deletion of the
// tenant. They follow ReadChecks and take the same env: its Facts tell them
// when the cluster is out of reach, and receive the name of the tenant for
// as long as it may exist (see Facts.TemporaryTenant).
//
// The deletion is attempted as soon as the creation was, whatever failed in
// between. An interrupted run skips it: the caller then calls Cleanup. A nil
// p skips every check, the cluster being out of reach. No result ever holds
// env.AdminKey or the temporary key.
func RoundTripChecks(env Env, p ProductAPI, suffix string) []Check {
	if env.Model == "" {
		env.Model = DefaultModel
	}
	if env.HTTP == nil {
		env.HTTP, _ = HTTPClient("") // no file to read: never fails
	}
	t := &trip{r: &run{env: env}, p: p, tenant: TenantPrefix + suffix}
	checks := []Check{
		{Name: "leftovers", Run: t.leftovers},
		{Name: "tenant-create", Run: t.tenantCreate},
		{Name: "key-create", Run: t.keyCreate},
		{Name: "key-call", Run: t.keyCall},
		{Name: "key-revoke", Run: t.keyRevoke},
		{Name: TenantDeleteCheck, Run: t.tenantDelete},
	}
	for i := range checks {
		check := checks[i].Run
		checks[i].Run = func(ctx context.Context) Result {
			res := check(ctx)
			res.Detail = t.redact(res.Detail)
			res.Fix = t.redact(res.Fix)
			return res
		}
	}
	return checks
}

// Cleanup deletes the tenant of the round trip played with suffix, if it is
// still there. The caller gives it a context of its own: the one of the run
// may be over.
func Cleanup(ctx context.Context, p ProductAPI, suffix string) error {
	if p == nil {
		return nil
	}
	return p.DeleteTenant(ctx, TenantPrefix+suffix)
}

// trip is what the checks of one round trip share. The mutex guards the
// fields below it: the engine may abandon a check that overran its delay
// while the next one starts.
type trip struct {
	r      *run
	p      ProductAPI
	tenant string

	mu sync.Mutex
	// off, when not empty, is why the round trip is not played.
	off string
	// attempted says the creation of the tenant was asked; ready, that it
	// succeeded.
	attempted, ready bool
	// key is the value of the temporary key.
	key string
}

func (t *trip) stop(why string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.off == "" {
		t.off = why
	}
}

func (t *trip) stopped() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.off
}

func (t *trip) keyValue() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.key
}

func (t *trip) redact(s string) string {
	return Redact(s, t.r.env.AdminKey, t.keyValue())
}

// cause is err on one bounded line, redacted before it is bounded: a key
// cut in two would go unnoticed.
func (t *trip) cause(err error) string {
	return clip(t.redact(err.Error()), detailMax)
}

func (t *trip) deleteCommand(tenant string) string {
	return TenantDeleteCommand(t.r.st().Name, tenant)
}

func (t *trip) leftovers(ctx context.Context) Result {
	if t.p == nil || t.r.env.Facts.kubeIsDown() {
		t.stop(kubeDownDetail)
		return skipped(kubeDownDetail)
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	names, err := t.p.TenantNames(ctx)
	if err != nil {
		t.stop("locataires illisibles (voir le contrôle leftovers)")
		return failed("lecture des locataires impossible : "+t.cause(err),
			"vérifier que l'opérateur est installé (voir le contrôle operator) ; relancer « jazo upgrade »")
	}
	var old []string
	same := false
	for _, name := range names {
		if strings.HasPrefix(name, TenantPrefix) {
			old = append(old, name)
			same = same || name == t.tenant
		}
	}
	if len(old) == 0 {
		return passed("aucun locataire %s* laissé par une vérification précédente", TenantPrefix)
	}
	sort.Strings(old)
	shown := old
	if len(shown) > listed {
		shown = shown[:listed]
	}
	commands := make([]string, len(shown))
	for i, name := range shown {
		commands[i] = t.deleteCommand(name)
	}
	fix := "supprimer ce qu'une vérification précédente a laissé : " + strings.Join(commands, " ; ")
	if same {
		// Never adopted, never deleted: this run did not create it.
		t.stop(fmt.Sprintf("le locataire %s existe déjà (voir le contrôle leftovers)", t.tenant))
		return warned(fmt.Sprintf("le locataire %s existe déjà : l'aller-retour n'est pas joué", t.tenant), fix+" ; puis relancer jazo verify --full")
	}
	return warned(fmt.Sprintf("%d locataire(s) laissé(s) par une vérification précédente : %s", len(old), firsts(old)), fix)
}

func (t *trip) tenantCreate(ctx context.Context) Result {
	if why := t.stopped(); why != "" {
		return skipped(why)
	}
	model := t.r.env.Model
	// Recorded before the call: a creation cut short may still have happened.
	t.r.env.Facts.setTemporaryTenant(t.tenant)
	t.mu.Lock()
	t.attempted = true
	t.mu.Unlock()
	start := time.Now()
	if err := t.p.CreateTenant(ctx, t.tenant, []string{model}, roundTripQuota); err != nil {
		return failed(fmt.Sprintf("locataire %s non prêt : %s", t.tenant, t.cause(err)), operatorLogsFix)
	}
	t.mu.Lock()
	t.ready = true
	t.mu.Unlock()
	return passed("locataire %s prêt en %s (modèle %s, quota de %d jetons par mois)", t.tenant, seconds(time.Since(start)), model, roundTripQuota)
}

func (t *trip) keyCreate(ctx context.Context) Result {
	if why := t.stopped(); why != "" {
		return skipped(why)
	}
	t.mu.Lock()
	ready := t.ready
	t.mu.Unlock()
	if !ready {
		return skipped("locataire de recette non créé (voir le contrôle tenant-create)")
	}
	start := time.Now()
	key, err := t.p.CreateKey(ctx, t.tenant, roundTripKey)
	if err != nil {
		return failed(fmt.Sprintf("clé %s du locataire %s non émise : %s", roundTripKey, t.tenant, t.cause(err)), operatorLogsFix)
	}
	if key = strings.TrimSpace(key); key == "" {
		return failed(fmt.Sprintf("clé %s du locataire %s émise sans valeur", roundTripKey, t.tenant), operatorLogsFix)
	}
	t.mu.Lock()
	t.key = key
	t.mu.Unlock()
	return passed("clé %s émise en %s", roundTripKey, seconds(time.Since(start)))
}

// temporaryKey returns the temporary key, or the result of a check that
// cannot run without it.
func (t *trip) temporaryKey() (string, *Result) {
	why := t.stopped()
	if why == "" {
		if key := t.keyValue(); key != "" {
			return key, nil
		}
		why = "aucune clé temporaire (voir le contrôle key-create)"
	}
	res := skipped(why)
	return "", &res
}

func (t *trip) keyCall(ctx context.Context) Result {
	key, skip := t.temporaryKey()
	if skip != nil {
		return *skip
	}
	api := t.r.endpoint("api")
	if api == "" {
		return missingEndpoint("api")
	}
	model := t.r.env.Model
	keyFix := "la clé que l'opérateur vient d'émettre est refusée par l'API : " + operatorLogsFix
	if _, refusal := chatOnce(ctx, t.r.env.HTTP, api, model, key, keyFix); refusal != nil {
		return *refusal
	}
	return passed("%s a répondu avec la clé temporaire du locataire %s", model, t.tenant)
}

// keyRevoke runs even when the call with the key failed: what was issued is
// revoked, and the refusal is still worth knowing.
func (t *trip) keyRevoke(ctx context.Context) Result {
	key, skip := t.temporaryKey()
	if skip != nil {
		return *skip
	}
	api := t.r.endpoint("api")
	if api == "" {
		// The key goes with its tenant.
		return skipped("adresse « api » absente de l'état local (voir le contrôle key-call)")
	}
	if err := t.p.RevokeKey(ctx, t.tenant, roundTripKey); err != nil {
		return failed(fmt.Sprintf("clé %s non révoquée : %s", roundTripKey, t.cause(err)), operatorLogsFix)
	}
	// The key is gone from the cluster; the API must now refuse it.
	target := api + "/v1/models"
	start := time.Now()
	accepted, last := false, ""
	for {
		status, err := t.probe(ctx, target, key)
		switch {
		case err != nil:
			accepted, last = false, t.cause(err)
		case keyRefused(status):
			return passed("clé %s révoquée, refusée par l'API (HTTP %d) en %s", roundTripKey, status, seconds(time.Since(start)))
		default:
			accepted, last = status == http.StatusOK, fmt.Sprintf("HTTP %d", status)
		}
		if time.Since(start) >= revokeWait {
			break
		}
		select {
		case <-ctx.Done():
			// The engine words it: interrupted, or out of its delay.
			return failed("refus de la clé révoquée non constaté : "+t.cause(ctx.Err()), "relancer jazo verify --full")
		case <-time.After(revokePoll):
		}
	}
	if accepted {
		return failed(fmt.Sprintf("la clé %s est encore acceptée par l'API %s après sa révocation (GET %s → HTTP 200)", roundTripKey, seconds(revokeWait), target),
			"une clé révoquée doit être refusée : "+operatorLogsFix)
	}
	return failed(fmt.Sprintf("refus de la clé %s révoquée non constaté en %s : GET %s → %s", roundTripKey, seconds(revokeWait), target, last),
		"lire « jazo status » ; relancer jazo verify --full")
}

// probe asks the API for its models with key and returns the status.
func (t *trip) probe(ctx context.Context, target, key string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := send(t.r.env.HTTP, req)
	if err != nil {
		return 0, err
	}
	return resp.status, nil
}

// keyRefused reports whether status is the answer of an API that refuses a
// key: 401 or 403, or the 400 some gateways answer to a key they do not
// know. A 404 or a 429 says nothing about the key.
func keyRefused(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusBadRequest
}

func (t *trip) tenantDelete(ctx context.Context) Result {
	t.mu.Lock()
	attempted := t.attempted
	t.mu.Unlock()
	if !attempted {
		if why := t.stopped(); why != "" {
			return skipped(why)
		}
		return skipped("aucun locataire de recette créé (voir le contrôle tenant-create)")
	}
	start := time.Now()
	if err := t.p.DeleteTenant(ctx, t.tenant); err != nil {
		return failed(fmt.Sprintf("locataire %s non supprimé : %s", t.tenant, t.cause(err)),
			fmt.Sprintf("le supprimer : %s ; %s", t.deleteCommand(t.tenant), operatorLogsFix))
	}
	t.r.env.Facts.setTemporaryTenant("")
	return passed("locataire %s supprimé en %s", t.tenant, seconds(time.Since(start)))
}
