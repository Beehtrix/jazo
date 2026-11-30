// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

// oidcVerifier accepts only the access tokens Keycloak issues to the console
// for this API.
type oidcVerifier struct {
	verifier        *oidc.IDTokenVerifier
	issuer          string // canonical form, see canonicalIssuer
	authorizedParty string
}

// NewOIDCVerifier builds the Verifier of the Keycloak realm. A token is
// accepted when all of this holds, and refused otherwise:
//
//   - signed with RS256 by a key of jwksURL (other algorithms, "none" included, are refused);
//   - `iss` equals issuer after canonicalisation (see canonicalIssuer), `aud` is
//     or contains audience, `azp` equals authorizedParty;
//   - `typ` is "Bearer" (an ID token is refused whatever its audience);
//   - `exp` is present and in the future, `nbf` (if any) is not in the future;
//   - `sub` is present and `groups`, if present, is a list of strings.
//
// jwksURL is read lazily, at the first token and again after a signature
// failure (go-oidc re-reads the keys on ANY failure, unknown `kid` or not),
// so building the verifier does not need the network. Reads time out after 5 s
// and the last successful answer is replayed for 10 s, so forged tokens cannot
// make jazo-api query Keycloak more than once per 10 s; the cost is up to 10 s
// of 401 for tokens of a freshly rotated key. jwksURL is a separate URL from
// issuer because the pod reaches Keycloak on the cluster network while tokens
// carry the public issuer. ctx configures the key set and should live as long
// as the process. Empty or relative URLs, or an issuer with userinfo, query,
// fragment or escapes, are an error: the caller must not start without a
// verifier.
func NewOIDCVerifier(ctx context.Context, issuer, jwksURL, audience, authorizedParty string) (Verifier, error) {
	return newOIDCVerifier(ctx, issuer, jwksURL, audience, authorizedParty, jwksTimeout, jwksReplay, time.Now)
}

func newOIDCVerifier(ctx context.Context, issuer, jwksURL, audience, authorizedParty string,
	timeout, replay time.Duration, now func() time.Time) (Verifier, error) {
	canon, err := canonicalIssuer(issuer)
	if err != nil {
		return nil, fmt.Errorf("issuer URL: %w", err)
	}
	if err := absoluteURL("JWKS URL", jwksURL); err != nil {
		return nil, err
	}
	if audience == "" || authorizedParty == "" {
		return nil, errors.New("audience and authorized party must not be empty")
	}
	client := &http.Client{
		Timeout:   timeout,
		Transport: &replayTransport{next: http.DefaultTransport, ttl: replay, now: now},
	}
	keys := oidc.NewRemoteKeySet(oidc.ClientContext(ctx, client), jwksURL)
	return &oidcVerifier{
		verifier: oidc.NewVerifier(issuer, keys, &oidc.Config{
			ClientID:             audience,
			SupportedSigningAlgs: []string{"RS256"},
			// The issuer is compared in Verify (canonical form): go-oidc only
			// accepts the exact string, and the cloud profile writes ":443".
			SkipIssuerCheck: true,
		}),
		issuer:          canon,
		authorizedParty: authorizedParty,
	}, nil
}

func absoluteURL(what, s string) error {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%s %q is not an absolute http(s) URL", what, s)
	}
	return nil
}

// canonicalIssuer returns the comparison form of an issuer URL: lower-case
// scheme and host, the port dropped only when it is exactly 443 (https) or 80
// (http), the path as is (no trailing-slash, case or percent-encoding
// tolerance). It refuses what is not a plain http(s) URL: userinfo, query,
// fragment, opaque form, escapes in the path, empty host.
func canonicalIssuer(s string) (string, error) {
	u, err := url.Parse(s)
	if err != nil {
		return "", errors.New("not a URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("not an absolute http(s) URL")
	}
	if u.Host == "" || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return "", errors.New("no host")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" ||
		u.Opaque != "" || u.RawPath != "" {
		return "", errors.New("must not carry userinfo, query, fragment or escapes")
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := u.Port()
	isDefault := (port == "443" && u.Scheme == "https") || (port == "80" && u.Scheme == "http")
	if port != "" && !isDefault {
		host += ":" + port
	}
	return u.Scheme + "://" + host + u.Path, nil
}

// Verify checks the token and returns the caller. Errors never contain the
// token, its signature or the group names.
func (v *oidcVerifier) Verify(ctx context.Context, raw string) (Identity, error) {
	tok, err := v.verifier.Verify(ctx, raw)
	if err != nil {
		return Identity{}, fmt.Errorf("token refused: %w", err)
	}
	// The library check of `iss` is off (SkipIssuerCheck): this comparison is
	// the only one, keep it here, right after the library call.
	if got, err := canonicalIssuer(tok.Issuer); err != nil || got != v.issuer {
		return Identity{}, errors.New("token refused: iss is not the issuer of the realm")
	}
	// Belt: go-oidc already refuses a token without exp (zero Expiry counts
	// as expired); this keeps the rule even if the library changes.
	if tok.Expiry.IsZero() {
		return Identity{}, errors.New("token refused: no exp claim")
	}
	if tok.Subject == "" {
		return Identity{}, errors.New("token refused: no sub claim")
	}
	var c struct {
		AuthorizedParty string          `json:"azp"`
		Type            string          `json:"typ"`
		Username        string          `json:"preferred_username"`
		Groups          json.RawMessage `json:"groups"`
	}
	if err := tok.Claims(&c); err != nil {
		return Identity{}, errors.New("token refused: unreadable azp, typ, preferred_username or groups claim")
	}
	if c.AuthorizedParty != v.authorizedParty {
		return Identity{}, fmt.Errorf("token refused: azp %q, want %q", c.AuthorizedParty, v.authorizedParty)
	}
	if c.Type != "Bearer" {
		return Identity{}, fmt.Errorf("token refused: typ %q, want Bearer", c.Type)
	}
	var groups []string
	if len(c.Groups) > 0 { // absent: no groups, no role
		if err := json.Unmarshal(c.Groups, &groups); err != nil || groups == nil {
			return Identity{}, errors.New("token refused: groups is not a list of strings")
		}
	}
	pa, admin, viewer := RolesFromGroups(groups)
	return Identity{Subject: tok.Subject, Username: c.Username, PlatformAdmin: pa, Admin: admin, Viewer: viewer}, nil
}
