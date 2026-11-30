// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package opimage

import (
	"context"
	"fmt"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/crane"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"

	"jazo.ai/platform/internal/artifact"
)

// Push uploads img to ref (for example "localhost:5111/jazo/operator:<tag>")
// and returns "<repo>@sha256:<digest>", like artifact.Push; auth, when not
// nil, authenticates to the registry. Plain HTTP is allowed only for
// loopback registries (artifact.CraneOptions); others require HTTPS.
func Push(ctx context.Context, ref string, img v1.Image, auth authn.Authenticator) (string, error) {
	parsed, err := name.ParseReference(ref)
	if err != nil {
		return "", fmt.Errorf("invalid reference %q: %w", ref, err)
	}
	ropts, err := artifact.CraneOptions(parsed.Context().RegistryStr(), auth)
	if err != nil {
		return "", err
	}
	opts := append([]crane.Option{crane.WithContext(ctx)}, ropts...)
	if err := crane.Push(img, ref, opts...); err != nil {
		return "", fmt.Errorf("push %s: %w", ref, err)
	}
	d, err := img.Digest()
	if err != nil {
		return "", err
	}
	return parsed.Context().Digest(d.String()).String(), nil
}
