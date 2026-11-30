// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package artifact

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/fluxcd/pkg/oci"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/crane"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

// Meta is the provenance recorded in the artifact annotations.
type Meta struct {
	Source, Revision string
	// Annotations are extra manifest annotations.
	Annotations map[string]string
}

// created is the fixed creation time of every artifact: the digest then
// depends only on the tree and Meta, so pushing the same content again gives
// the same digest (jazo upgrade relies on it).
const created = "1970-01-01T00:00:00Z"

// Push uploads dir as a Flux-compatible OCI artifact to ref
// (for example "localhost:5111/jazo/platform-core:<tag>") and returns "<repo>@sha256:<digest>".
// auth, when not nil, authenticates to the registry (nil = anonymous).
// Plain HTTP is allowed only for loopback registries (see IsLoopbackRegistry); others require HTTPS.
// The artifact is reproducible: the same tree and Meta give the same digest.
func Push(ctx context.Context, dir, ref string, m Meta, auth authn.Authenticator) (string, error) {
	parsed, err := name.ParseReference(ref)
	if err != nil {
		return "", fmt.Errorf("invalid reference %q: %w", ref, err)
	}
	opts, err := CraneOptions(parsed.Context().RegistryStr(), auth)
	if err != nil {
		return "", err
	}
	c := oci.NewClient(opts)
	digest, err := c.Push(ctx, ref, dir, oci.WithPushMetadata(oci.Metadata{
		Created:     created,
		Source:      m.Source,
		Revision:    m.Revision,
		Annotations: m.Annotations,
	}))
	if err != nil {
		return "", fmt.Errorf("push %s: %w", ref, err)
	}
	return digest, nil
}

// RequireTLS refuses a registry that is not loopback but that
// go-containerregistry would reach over plain HTTP (its heuristic sends
// RFC 1918 addresses to http and cannot be turned off): off loopback, only
// HTTPS is allowed, with or without credentials.
func RequireTLS(registry string) error {
	if IsLoopbackRegistry(registry) {
		return nil
	}
	r, err := name.NewRegistry(registry)
	if err != nil {
		return fmt.Errorf("registre %q invalide : %w", registry, err)
	}
	if r.Scheme() != "https" {
		return fmt.Errorf("registre %s : HTTP clair refusé hors bouclage (adresse privée que go-containerregistry joindrait en HTTP) ; utilisez un nom d'hôte servi en HTTPS", registry)
	}
	return nil
}

// CraneOptions returns the options to reach registry (host[:port]): plain
// HTTP only when it is a loopback registry, HTTPS otherwise (RequireTLS
// refuses the others), whatever the credentials; auth, when not nil,
// authenticates the requests.
func CraneOptions(registry string, auth authn.Authenticator) ([]crane.Option, error) {
	var opts []crane.Option
	if IsLoopbackRegistry(registry) {
		opts = append(opts, crane.Insecure)
	} else if err := RequireTLS(registry); err != nil {
		return nil, err
	}
	if auth != nil {
		opts = append(opts, crane.WithAuth(auth))
	}
	return opts, nil
}

// Ping checks that the registry of repo (host[:port]/path) is reachable and
// accepts auth for pushing to repo, without pushing anything: token
// exchange for the push scope, then GET /v2/. Errors never carry the
// credentials.
func Ping(ctx context.Context, repo string, auth authn.Authenticator) error {
	var nopts []name.Option
	host, _, _ := strings.Cut(repo, "/")
	if IsLoopbackRegistry(host) {
		nopts = append(nopts, name.Insecure)
	} else if err := RequireTLS(host); err != nil {
		return err
	}
	r, err := name.NewRepository(repo, nopts...)
	if err != nil {
		return fmt.Errorf("dépôt %q invalide : %w", repo, err)
	}
	if auth == nil {
		auth = authn.Anonymous
	}
	reg := r.Registry
	tr, err := transport.NewWithContext(ctx, reg, auth, remote.DefaultTransport, []string{r.Scope(transport.PushScope)})
	if err != nil {
		return fmt.Errorf("registre %s : authentification refusée ou registre injoignable : %w", reg.RegistryStr(), err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reg.Scheme()+"://"+reg.RegistryStr()+"/v2/", nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		return fmt.Errorf("registre %s injoignable : %w", reg.RegistryStr(), err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("registre %s : HTTP %d (identifiants refusés ?)", reg.RegistryStr(), resp.StatusCode)
	}
	return nil
}

// IsLoopbackRegistry reports whether a registry host (with optional port) is
// localhost, a *.localhost name or a loopback IP address. Only such registries
// may be reached over plain HTTP.
func IsLoopbackRegistry(registry string) bool {
	host := registry
	if h, _, err := net.SplitHostPort(registry); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
