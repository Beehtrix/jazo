// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"net/http"
	"regexp"
	"strconv"
	"time"

	"jazo.ai/platform/internal/api/auth"
	"jazo.ai/platform/internal/audit"
	"jazo.ai/platform/internal/product"
)

const (
	// defaultAuditLimit and maxAuditLimit bound the entries of one answer
	// (lower than audit.MaxLimit: the console shows pages, not exports).
	defaultAuditLimit = 100
	maxAuditLimit     = 1000
	// maxAuditPeriod bounds the period of one query, and so its cost in Loki.
	// It stays under Loki's default max_query_length (721h): a longer period
	// accepted here would come back as a 400 from Loki, hence a 500.
	maxAuditPeriod = 30 * 24 * time.Hour
)

var limitRE = regexp.MustCompile(`^[1-9][0-9]{0,3}$`)

// auditEntry is an entry as every reader sees it. It has no end_user field
// at all: the end user's identifier (often an e-mail address) is added only by
// auditEntryWithEndUser, for a caller who may read it, so a field added to
// audit.Entry reaches nobody until it is added here.
type auditEntry struct {
	Time             time.Time `json:"time"`
	ID               string    `json:"id"`
	Tenant           string    `json:"tenant"`
	Key              string    `json:"key"`
	Model            string    `json:"model"`
	ServedModel      string    `json:"served_model"`
	Backend          string    `json:"backend"`
	CallType         string    `json:"call_type"`
	PromptTokens     int64     `json:"prompt_tokens"`
	CompletionTokens int64     `json:"completion_tokens"`
	LatencyMS        int64     `json:"latency_ms"`
	Status           string    `json:"status"`
	ErrorCode        string    `json:"error_code,omitempty"`
	ErrorClass       string    `json:"error_class,omitempty"`
}

type auditEntryWithEndUser struct {
	auditEntry
	EndUser string `json:"end_user,omitempty"`
}

func entryView(e audit.Entry) auditEntry {
	return auditEntry{
		Time: e.Time, ID: e.ID, Tenant: e.Tenant, Key: e.Key, Model: e.Model, ServedModel: e.ServedModel,
		Backend: e.Backend, CallType: e.CallType, PromptTokens: e.PromptTokens, CompletionTokens: e.CompletionTokens,
		LatencyMS: e.LatencyMS, Status: e.Status, ErrorCode: e.ErrorCode, ErrorClass: e.ErrorClass,
	}
}

// getAudit answers GET /audit. The journal can hold end users' addresses and
// Loki has no authentication: every refusal happens before the query leaves.
// For a caller who cannot read end users (a tenant administrator), in order:
// the middleware answered 403 (no role, or only a viewer of the tenant) and
// 404 (a tenant that is not theirs); then a tenant that does not exist is
// 404; then any end_user, even empty, is 403; then the parameters are
// validated (400, a tenant is required); only then is Loki queried, for that
// tenant, and the entries are encoded without end_user.
func getAudit(o Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, _ := auth.IdentityFrom(r.Context())
		q := queryOf(r)
		withEndUser := auth.Can(id, auth.AuditReadEndUser, "")
		if !withEndUser {
			if vs := q["tenant"]; len(vs) == 1 && vs[0] != "" {
				// The middleware found a role in it. The tenant of the
				// request must exist as an object too, and be a tenant name
				// (never _platform).
				if product.ValidTenantName(vs[0]) != nil {
					writeNotFound(w)
					return
				}
				if _, err := o.Product.GetTenant(r.Context(), vs[0]); err != nil {
					backendError(w, o.Log, r, err)
					return
				}
			}
			if _, present := q["end_user"]; present {
				WriteError(w, http.StatusForbidden, CodeForbidden, "Accès refusé : seul un administrateur de la plateforme peut lire ou filtrer l'utilisateur final.")
				return
			}
		}
		f, msg := auditFilter(q, withEndUser, !withEndUser, time.Now())
		if msg != "" {
			invalid(w, msg)
			return
		}
		entries, err := o.Audit.Query(r.Context(), f)
		if err != nil {
			upstreamError(w, o.Log, r, "loki", journalDown, err)
			return
		}
		out := make([]any, 0, len(entries))
		for _, e := range entries {
			if withEndUser {
				out = append(out, auditEntryWithEndUser{entryView(e), e.EndUser})
			} else {
				out = append(out, entryView(e))
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"entries": out})
	}
}

// auditFilter validates the query string of GET /audit into a filter. It
// returns a fixed French message, never a value of the request, when a
// parameter is refused. endUser says whether end_user is accepted at all;
// tenantRequired that a tenant must be named.
func auditFilter(q map[string][]string, endUser, tenantRequired bool, now time.Time) (audit.Filter, string) {
	var f audit.Filter
	known := map[string]bool{"tenant": true, "status": true, "model": true, "end_user": endUser, "since": true, "until": true, "limit": true}
	for k, vs := range q {
		if !known[k] {
			return f, "Paramètre inconnu."
		}
		if len(vs) != 1 {
			return f, "Chaque paramètre ne peut être donné qu'une fois."
		}
		if vs[0] == "" {
			return f, "Un paramètre est vide."
		}
	}
	get := func(k string) string {
		if vs := q[k]; len(vs) == 1 {
			return vs[0]
		}
		return ""
	}
	f.Tenant, f.Status, f.Model, f.EndUser = get("tenant"), get("status"), get("model"), get("end_user")
	if tenantRequired && f.Tenant == "" {
		return f, "Le paramètre tenant est obligatoire."
	}
	// Each value goes through the closed patterns of the audit package on
	// its own, so that the message names the parameter.
	for _, c := range []struct {
		name, msg string
		f         audit.Filter
	}{
		{"tenant", "Paramètre tenant invalide : nom de locataire ou _platform attendu.", audit.Filter{Tenant: f.Tenant}},
		{"status", "Paramètre status invalide : success ou failure attendu.", audit.Filter{Status: f.Status}},
		{"model", "Paramètre model invalide.", audit.Filter{Model: f.Model}},
		{"end_user", "Paramètre end_user invalide.", audit.Filter{EndUser: f.EndUser}},
	} {
		if _, err := c.f.LogQL(); err != nil {
			return f, c.msg
		}
	}
	f.Limit = defaultAuditLimit
	if s := get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if !limitRE.MatchString(s) || err != nil || n > maxAuditLimit {
			return f, "Paramètre limit invalide : entier de 1 à 1000."
		}
		f.Limit = n
	}
	until := now
	if s := get("until"); s != "" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return f, "Paramètre until invalide : date RFC 3339 attendue."
		}
		until = t
	}
	since := until.Add(-time.Hour)
	if s := get("since"); s != "" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return f, "Paramètre since invalide : date RFC 3339 attendue."
		}
		since = t
	}
	switch {
	case !until.After(since):
		return f, "Période invalide : la fin doit suivre le début."
	case until.Sub(since) > maxAuditPeriod:
		return f, "Période invalide : 30 jours au plus."
	}
	f.Since, f.Until = since, until
	if _, err := f.LogQL(); err != nil {
		return f, "Paramètres invalides."
	}
	return f, ""
}

type erasureView struct {
	Tenant    string    `json:"tenant"`
	From      time.Time `json:"from"`
	To        time.Time `json:"to"`
	CreatedAt time.Time `json:"createdAt"`
	Status    string    `json:"status"`
}

// listErasures answers GET /audit/erasures (platform administrators). A
// request with an empty tenant is one nobody made through jazo audit erase.
func listErasures(o Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		list, err := o.Audit.Erasures(r.Context())
		if err != nil {
			upstreamError(w, o.Log, r, "loki", journalDown, err)
			return
		}
		out := make([]erasureView, 0, len(list))
		for _, e := range list {
			out = append(out, erasureView{e.Tenant, e.From.UTC(), e.To.UTC(), e.CreatedAt.UTC(), e.Status})
		}
		writeJSON(w, http.StatusOK, map[string]any{"erasures": out})
	}
}
