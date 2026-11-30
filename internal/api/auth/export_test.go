// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package auth

import (
	"context"
	"time"
)

// NewTestVerifier is NewOIDCVerifier with the key-read timeout, the replay
// interval and the clock of the key transport injected.
func NewTestVerifier(ctx context.Context, issuer, jwksURL, audience, azp string,
	timeout, replay time.Duration, now func() time.Time) (Verifier, error) {
	return newOIDCVerifier(ctx, issuer, jwksURL, audience, azp, timeout, replay, now)
}
