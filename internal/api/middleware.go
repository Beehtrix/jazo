// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"jazo.ai/platform/internal/api/auth"
)

// maxTokenBytes bounds the bearer value handed to the verifier.
const maxTokenBytes = 16 << 10

// maxCauseBytes bounds the refusal cause written to the log: go-jose copies
// header fields of a forged token into its error texts.
const maxCauseBytes = 512

// compactJWS is the only accepted shape of a bearer value: three base64url
// segments. A JSON serialisation (which go-jose also parses, stripping any
// Unicode white space) never reaches the verifier.
var compactJWS = regexp.MustCompile(`^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$`)

// queryKey carries the query string parsed by authorized.
type queryKey struct{}

// queryOf returns the query string authorized parsed; it never parses a
// second time. It is nil on the routes open to any valid token (action
// Authenticated), which authorized lets through before parsing: such a route
// must not read query parameters.
func queryOf(r *http.Request) url.Values {
	q, _ := r.Context().Value(queryKey{}).(url.Values)
	return q
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…[truncated]"
}

// authenticated runs the verifier before next and puts the identity in the
// request context. Every failure is a 401 with the same body; the cause is
// logged at warn level without the token (the Authorization header is never
// logged, and an error text that happens to contain the token is redacted).
func authenticated(o Options, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || len(token) > maxTokenBytes || !compactJWS.MatchString(token) {
			unauthenticated(w)
			return
		}
		id, err := o.Verifier.Verify(r.Context(), token)
		if err != nil {
			o.Log.Warn("token refused", "method", r.Method, "path", r.URL.Path,
				"cause", truncate(strings.ReplaceAll(err.Error(), token, "[redacted]"), maxCauseBytes))
			unauthenticated(w)
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.WithIdentity(r.Context(), id)))
	})
}

func unauthenticated(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	WriteError(w, http.StatusUnauthorized, CodeUnauthenticated, "Jeton d'accès absent ou invalide.")
}

// authorized checks, once the route is matched, that the caller may perform
// the action of the route. Deny by default, in this order:
//
//  1. action Authenticated: any valid token passes;
//  2. an identity with no role anywhere (platform administrator included
//     among the roles): 403 on every other route, whatever the tenant, so
//     nothing leaks;
//  3. a query string the parser refuses (a ';' for instance): 400 for every
//     caller with a role, before the tenant is looked at, never a silently
//     dropped pair;
//  4. a repeated ?tenant=: 400 for every caller with a role, never "first
//     value wins";
//  5. platform administrator: auth.Can decides;
//  6. the route names a tenant (path or query) and the value is not empty: a
//     caller with no role in it gets 404 (writeNotFound: invalid and
//     nonexistent names included, so existence is never confirmed); with a role
//     but not the level required, 403;
//  7. no tenant, or an empty optional one: auth.CanAnywhere, else 403. That is
//     only an entry gate: the handler restricts what it returns to the tenants
//     of the caller.
func authorized(rt Route, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forbidden := func() {
			WriteError(w, http.StatusForbidden, CodeForbidden, "Accès refusé : vos droits ne permettent pas cette action.")
		}
		id, ok := auth.IdentityFrom(r.Context())
		if !ok {
			forbidden()
			return
		}
		if rt.Action == auth.Authenticated {
			next.ServeHTTP(w, r)
			return
		}
		// The query string is parsed once, here: the handlers read the same
		// values (queryOf), and a pair the parser refuses is never dropped
		// silently.
		query, err := url.ParseQuery(r.URL.RawQuery)
		tenant, values := "", 0
		switch rt.Tenant {
		case TenantPath:
			tenant, values = r.PathValue("tenant"), 1
		case TenantQuery:
			vs := query["tenant"]
			values = len(vs)
			if values > 0 {
				tenant = vs[0]
			}
		}
		if !id.PlatformAdmin && len(id.Tenants()) == 0 {
			forbidden()
			return
		}
		if err != nil {
			invalid(w, "Paramètres de requête invalides.")
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), queryKey{}, query))
		if values > 1 { // ?tenant=a&tenant=b: ambiguous, never guess
			invalid(w, "Le paramètre tenant ne peut être donné qu'une fois.")
			return
		}
		switch {
		case id.PlatformAdmin:
			if !auth.Can(id, rt.Action, tenant) {
				forbidden()
				return
			}
		case tenant != "":
			if id.RoleIn(tenant) == "" {
				writeNotFound(w)
				return
			}
			if !auth.Can(id, rt.Action, tenant) {
				forbidden()
				return
			}
		default:
			if !auth.CanAnywhere(id, rt.Action) {
				forbidden()
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
