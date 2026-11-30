// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package operator_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/operator/testutil"
)

func TestManagerStartsAndServesProbes(t *testing.T) {
	env := testutil.Start(t)

	url := "http://" + env.ProbeAddr + "/healthz"
	hc := &http.Client{Timeout: time.Second}
	testutil.Eventually(t, 10*time.Second, func() bool {
		resp, err := hc.Get(url)
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})

	// The product CRDs are installed and the jazo.ai types are in the client scheme.
	if err := env.Client.List(context.Background(), &v1alpha1.TenantList{}); err != nil {
		t.Fatalf("list tenants: %v", err)
	}
}
