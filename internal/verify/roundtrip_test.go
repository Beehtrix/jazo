// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package verify

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"
)

const (
	tripSuffix = "ab12cd"
	tripTenant = "verify-ab12cd"
	tripKey    = "sk-temporary-key-789"
)

// roundTripNames are the checks of the round trip, in order.
var roundTripNames = []string{"leftovers", "tenant-create", "key-create", "key-call", "key-revoke", "tenant-delete"}

// fakeProduct is the product side of a platform: its tenants, and the keys
// its gateway accepts on the routes of the API host of the fixture.
type fakeProduct struct {
	mu      sync.Mutex
	tenants []string
	// models and quota are those of the last tenant created.
	models []string
	quota  int64
	// accepted are the key values the gateway lets through.
	accepted map[string]bool
	calls    []string

	listErr, createErr, keyErr, revokeErr, deleteErr error
	// keepKey makes a revocation leave the key valid at the gateway.
	keepKey bool
	// refusedAfter is the number of probes the gateway still accepts after
	// a revocation.
	refusedAfter int
	// refusal is the status of the gateway for a key it does not know.
	refusal int
	// onCall, when set, runs when the temporary key calls the model.
	onCall func()
}

// newProduct builds the product side of p: the chat and model routes of the
// API host accept the admin key and every key issued and not revoked.
func newProduct(p *platform, tenants ...string) *fakeProduct {
	f := &fakeProduct{tenants: tenants, accepted: map[string]bool{testKey: true}, refusal: http.StatusUnauthorized}
	bearer := func(r *http.Request) string { return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") }
	refuse := func(w http.ResponseWriter, key string) {
		// A gateway repeating the key in its error must not leak it.
		writeJSON(w, f.refusal, map[string]any{"error": map[string]any{"message": "clé refusée : " + key}})
	}
	p.route("api /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		key := bearer(r)
		if !f.accepts(key, false) {
			refuse(w, key)
			return
		}
		if key == tripKey && f.onCall != nil {
			f.onCall()
		}
		writeJSON(w, http.StatusOK, chatAnswer(testChatID, "Bonjour !", ""))
	})
	p.route("api /v1/models", func(w http.ResponseWriter, r *http.Request) {
		key := bearer(r)
		if !f.accepts(key, true) {
			refuse(w, key)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": []any{}})
	})
	return f
}

// accepts reports whether the gateway lets key through; a probe of a
// revoked key counts down refusedAfter.
func (f *fakeProduct) accepts(key string, probe bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.accepted[key] {
		return true
	}
	if probe && key == tripKey && f.refusedAfter > 0 {
		f.refusedAfter--
		return true
	}
	return false
}

func (f *fakeProduct) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeProduct) names() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.tenants...)
}

func (f *fakeProduct) TenantNames(context.Context) ([]string, error) {
	f.record("list")
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.names(), nil
}

func (f *fakeProduct) CreateTenant(_ context.Context, name string, models []string, quota int64) error {
	f.record("create " + name)
	f.mu.Lock()
	defer f.mu.Unlock()
	// A tenant may exist although its creation failed: it never got ready.
	f.tenants = append(f.tenants, name)
	f.models, f.quota = models, quota
	return f.createErr
}

func (f *fakeProduct) CreateKey(_ context.Context, tenant, name string) (string, error) {
	f.record("key " + tenant + "/" + name)
	if f.keyErr != nil {
		return "", f.keyErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.accepted[tripKey] = true
	return tripKey, nil
}

func (f *fakeProduct) RevokeKey(_ context.Context, tenant, name string) error {
	f.record("revoke " + tenant + "/" + name)
	if f.revokeErr != nil {
		return f.revokeErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.keepKey {
		delete(f.accepted, tripKey)
	}
	return nil
}

func (f *fakeProduct) DeleteTenant(ctx context.Context, name string) error {
	f.record("delete " + name)
	if err := ctx.Err(); err != nil {
		return err
	}
	if f.deleteErr != nil {
		return f.deleteErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	kept := f.tenants[:0]
	for _, t := range f.tenants {
		if t != name {
			kept = append(kept, t)
		}
	}
	f.tenants = kept
	delete(f.accepted, tripKey)
	return nil
}

// shortRevocation shortens the wait for the refusal of a revoked key.
func shortRevocation(t *testing.T) {
	t.Helper()
	wait, poll := revokeWait, revokePoll
	revokeWait, revokePoll = 300*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { revokeWait, revokePoll = wait, poll })
}

// playTrip plays the round trip under ctx and returns its results by name.
func playTrip(ctx context.Context, env Env, p ProductAPI) map[string]Result {
	return byName(Run(ctx, RoundTripChecks(env, p, tripSuffix), 10*time.Second, nil))
}

func TestRoundTrip_nominal(t *testing.T) {
	shortRevocation(t)
	p := newPlatform(t)
	f := newProduct(p, "default", "chat")
	env := p.env()

	checks := RoundTripChecks(env, f, tripSuffix)
	names := make([]string, len(checks))
	for i, c := range checks {
		names[i] = c.Name
	}
	if !reflect.DeepEqual(names, roundTripNames) {
		t.Fatalf("checks = %v, want %v", names, roundTripNames)
	}
	got := byName(Run(context.Background(), checks, 10*time.Second, nil))

	want(t, got, "leftovers", LevelOK)
	want(t, got, "tenant-create", LevelOK, tripTenant, DefaultModel)
	want(t, got, "key-create", LevelOK, "verify-key")
	want(t, got, "key-call", LevelOK, DefaultModel, tripTenant)
	want(t, got, "key-revoke", LevelOK, "HTTP 401")
	want(t, got, "tenant-delete", LevelOK, tripTenant)

	wantCalls := []string{"list", "create " + tripTenant, "key " + tripTenant + "/verify-key", "revoke " + tripTenant + "/verify-key", "delete " + tripTenant}
	if !reflect.DeepEqual(f.calls, wantCalls) {
		t.Errorf("calls = %v, want %v", f.calls, wantCalls)
	}
	if !reflect.DeepEqual(f.models, []string{DefaultModel}) || f.quota != roundTripQuota || f.quota <= 0 {
		t.Errorf("temporary tenant: models %v, quota %d; want [%s] and the test quota %d", f.models, f.quota, DefaultModel, roundTripQuota)
	}
	if left := f.names(); !reflect.DeepEqual(left, []string{"default", "chat"}) {
		t.Errorf("tenants left = %v, want the two of the platform", left)
	}
	if name := env.Facts.TemporaryTenant(); name != "" {
		t.Errorf("TemporaryTenant() = %q after a completed round trip, want none", name)
	}
	if n := p.hit("api /v1/chat/completions"); n != 1 {
		t.Errorf("%d chat calls, want the one of key-call", n)
	}
}

// The model asked on the command line is the one the temporary tenant may
// call and the one the temporary key calls.
func TestRoundTrip_modelOfTheRun(t *testing.T) {
	shortRevocation(t)
	p := newPlatform(t)
	f := newProduct(p)
	env := p.env()
	env.Model = "qwen-chat"
	got := playTrip(context.Background(), env, f)
	want(t, got, "key-call", LevelOK, "qwen-chat")
	if !reflect.DeepEqual(f.models, []string{"qwen-chat"}) {
		t.Errorf("allowed models = %v, want [qwen-chat]", f.models)
	}
}

func TestRoundTrip_cleansUpOnFailure(t *testing.T) {
	t.Run("failure at key-call", func(t *testing.T) {
		shortRevocation(t)
		p := newPlatform(t)
		f := newProduct(p)
		p.status("api /v1/chat/completions", http.StatusInternalServerError)
		env := p.env()
		got := playTrip(context.Background(), env, f)

		onlyFailure(t, got, "key-call")
		want(t, got, "key-call", LevelFail, "HTTP 500")
		want(t, got, "key-revoke", LevelOK)
		want(t, got, "tenant-delete", LevelOK, tripTenant)
		if left := f.names(); len(left) != 0 {
			t.Errorf("tenants left = %v, want none", left)
		}
		if name := env.Facts.TemporaryTenant(); name != "" {
			t.Errorf("TemporaryTenant() = %q, want none: the tenant was deleted", name)
		}
	})

	t.Run("the temporary key is refused", func(t *testing.T) {
		shortRevocation(t)
		p := newPlatform(t)
		f := newProduct(p)
		// The gateway does not know the key the operator issued.
		p.route("api /v1/chat/completions", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": map[string]any{"message": "clé inconnue"}})
		})
		got := playTrip(context.Background(), p.env(), f)
		want(t, got, "key-call", LevelFail, "HTTP 401", "jazo-operator")
		if strings.Contains(got["key-call"].Fix, "admin.key") {
			t.Errorf("key-call: the fix names the admin key, which this call does not use: %s", got["key-call"].Fix)
		}
		want(t, got, "tenant-delete", LevelOK)
	})

	t.Run("tenant never ready", func(t *testing.T) {
		p := newPlatform(t)
		f := newProduct(p)
		f.createErr = errors.New("le locataire n'est pas prêt après 1 min : KeycloakUnavailable")
		got := playTrip(context.Background(), p.env(), f)

		onlyFailure(t, got, "tenant-create")
		want(t, got, "tenant-create", LevelFail, "KeycloakUnavailable")
		for _, name := range []string{"key-create", "key-call", "key-revoke"} {
			want(t, got, name, LevelSkip)
		}
		// What the failed creation left is deleted all the same.
		want(t, got, "tenant-delete", LevelOK, tripTenant)
		if left := f.names(); len(left) != 0 {
			t.Errorf("tenants left = %v, want none", left)
		}
	})

	t.Run("key never issued", func(t *testing.T) {
		p := newPlatform(t)
		f := newProduct(p)
		f.keyErr = errors.New("la clé n'a pas été émise : ModelNotAllowed")
		got := playTrip(context.Background(), p.env(), f)
		onlyFailure(t, got, "key-create")
		want(t, got, "key-call", LevelSkip, "key-create")
		want(t, got, "key-revoke", LevelSkip, "key-create")
		want(t, got, "tenant-delete", LevelOK)
	})

	t.Run("deletion fails, then Cleanup", func(t *testing.T) {
		shortRevocation(t)
		p := newPlatform(t)
		p.st.Name = "prod"
		f := newProduct(p)
		f.deleteErr = errors.New("le locataire existe encore après 2 min (finalizer jazo.ai/tenant)")
		env := p.env()
		got := playTrip(context.Background(), env, f)

		onlyFailure(t, got, "tenant-delete")
		// What remains is named with the command that deletes it.
		want(t, got, "tenant-delete", LevelFail, "finalizer", "jazo tenant delete "+tripTenant+" --cluster prod")
		if name := env.Facts.TemporaryTenant(); name != tripTenant {
			t.Errorf("TemporaryTenant() = %q, want %q: it is still there", name, tripTenant)
		}
		if err := Cleanup(context.Background(), f, tripSuffix); err == nil {
			t.Error("Cleanup() = nil although the deletion failed")
		}
		f.deleteErr = nil
		if err := Cleanup(context.Background(), f, tripSuffix); err != nil {
			t.Errorf("Cleanup() = %v", err)
		}
		if left := f.names(); len(left) != 0 {
			t.Errorf("tenants left after Cleanup = %v, want none", left)
		}
		// Nothing left: Cleanup is harmless.
		if err := Cleanup(context.Background(), f, tripSuffix); err != nil {
			t.Errorf("second Cleanup() = %v", err)
		}
		if err := Cleanup(context.Background(), nil, tripSuffix); err != nil {
			t.Errorf("Cleanup without a product client = %v", err)
		}
	})

	t.Run("interrupted half-way, then Cleanup on a fresh context", func(t *testing.T) {
		shortRevocation(t)
		p := newPlatform(t)
		f := newProduct(p)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		f.onCall = cancel // the interruption arrives during key-call
		env := p.env()
		got := playTrip(ctx, env, f)

		for _, name := range []string{"key-revoke", "tenant-delete"} {
			want(t, got, name, LevelSkip, "interrompu")
		}
		for name, r := range got {
			if r.Level == LevelFail {
				t.Errorf("%s failed: an interruption is not a finding (%s)", name, r.Detail)
			}
		}
		if left := f.names(); !reflect.DeepEqual(left, []string{tripTenant}) {
			t.Fatalf("tenants = %v, want the temporary one still there", left)
		}
		if name := env.Facts.TemporaryTenant(); name != tripTenant {
			t.Errorf("TemporaryTenant() = %q, want %q", name, tripTenant)
		}
		if err := Cleanup(context.Background(), f, tripSuffix); err != nil {
			t.Fatalf("Cleanup() = %v", err)
		}
		if left := f.names(); len(left) != 0 {
			t.Errorf("tenants left after Cleanup = %v, want none", left)
		}
	})
}

func TestRoundTrip_reportsLeftover(t *testing.T) {
	t.Run("named with the command that deletes it", func(t *testing.T) {
		shortRevocation(t)
		p := newPlatform(t)
		f := newProduct(p, "default", "verify-0ld123", "equipe-a", "verify-0ld456")
		got := playTrip(context.Background(), p.env(), f)

		want(t, got, "leftovers", LevelWarn, "verify-0ld123", "verify-0ld456",
			"jazo tenant delete verify-0ld123", "jazo tenant delete verify-0ld456")
		for _, other := range []string{"equipe-a", "default"} {
			if strings.Contains(got["leftovers"].Detail+got["leftovers"].Fix, other) {
				t.Errorf("leftovers names %s, which is no tenant of jazo verify: %+v", other, got["leftovers"])
			}
		}
		if strings.Contains(got["leftovers"].Fix, "--cluster") {
			t.Errorf("leftovers: --cluster given for the default cluster: %s", got["leftovers"].Fix)
		}
		// The warning comes before the creation and does not prevent it.
		if f.calls[0] != "list" || f.calls[1] != "create "+tripTenant {
			t.Errorf("calls = %v, want the listing before the creation", f.calls)
		}
		want(t, got, "tenant-create", LevelOK)
		want(t, got, "tenant-delete", LevelOK)
		// The run deletes its own tenant, never one it did not create.
		if left := f.names(); !reflect.DeepEqual(left, []string{"default", "verify-0ld123", "equipe-a", "verify-0ld456"}) {
			t.Errorf("tenants left = %v", left)
		}
	})

	t.Run("another cluster", func(t *testing.T) {
		shortRevocation(t)
		p := newPlatform(t)
		p.st.Name = "prod"
		got := playTrip(context.Background(), p.env(), newProduct(p, "verify-0ld123"))
		want(t, got, "leftovers", LevelWarn, "jazo tenant delete verify-0ld123 --cluster prod")
	})

	t.Run("same name as this run", func(t *testing.T) {
		p := newPlatform(t)
		f := newProduct(p, tripTenant)
		env := p.env()
		got := playTrip(context.Background(), env, f)
		want(t, got, "leftovers", LevelWarn, tripTenant)
		for _, name := range roundTripNames[1:] {
			want(t, got, name, LevelSkip, "leftovers")
		}
		// A tenant this run did not create is neither adopted nor deleted.
		if !reflect.DeepEqual(f.calls, []string{"list"}) || env.Facts.TemporaryTenant() != "" {
			t.Errorf("calls = %v, temporary tenant %q; want the listing only", f.calls, env.Facts.TemporaryTenant())
		}
	})

	t.Run("tenants unreadable", func(t *testing.T) {
		p := newPlatform(t)
		f := newProduct(p)
		f.listErr = errors.New("no matches for kind Tenant in version jazo.ai/v1alpha1")
		got := playTrip(context.Background(), p.env(), f)
		onlyFailure(t, got, "leftovers")
		want(t, got, "leftovers", LevelFail, "no matches for kind Tenant")
		for _, name := range roundTripNames[1:] {
			want(t, got, name, LevelSkip, "leftovers")
		}
		if !reflect.DeepEqual(f.calls, []string{"list"}) {
			t.Errorf("calls = %v, want the listing only", f.calls)
		}
	})
}

func TestRoundTrip_revokedKeyStillAcceptedFails(t *testing.T) {
	t.Run("still accepted", func(t *testing.T) {
		shortRevocation(t)
		p := newPlatform(t)
		f := newProduct(p)
		f.keepKey = true
		got := playTrip(context.Background(), p.env(), f)

		onlyFailure(t, got, "key-revoke")
		want(t, got, "key-revoke", LevelFail, "encore acceptée", "verify-key")
		if n := p.hit("api /v1/models"); n < 2 {
			t.Errorf("%d probe(s) of the revoked key, want several until the delay", n)
		}
		want(t, got, "tenant-delete", LevelOK)
	})

	t.Run("refused after a while", func(t *testing.T) {
		shortRevocation(t)
		p := newPlatform(t)
		f := newProduct(p)
		f.refusedAfter = 3
		got := playTrip(context.Background(), p.env(), f)
		want(t, got, "key-revoke", LevelOK, "HTTP 401")
		if n := p.hit("api /v1/models"); n != 4 {
			t.Errorf("%d probes, want 4: three accepted, then the refusal", n)
		}
	})

	t.Run("refused with a 403", func(t *testing.T) {
		shortRevocation(t)
		p := newPlatform(t)
		f := newProduct(p)
		f.refusal = http.StatusForbidden
		// The chat route keeps its own answer: only the probe is refused.
		got := playTrip(context.Background(), p.env(), f)
		want(t, got, "key-revoke", LevelOK, "HTTP 403")
	})

	t.Run("the API does not answer on the key", func(t *testing.T) {
		shortRevocation(t)
		p := newPlatform(t)
		f := newProduct(p)
		p.status("api /v1/models", http.StatusServiceUnavailable)
		got := playTrip(context.Background(), p.env(), f)
		onlyFailure(t, got, "key-revoke")
		want(t, got, "key-revoke", LevelFail, "HTTP 503")
		if strings.Contains(got["key-revoke"].Detail, "encore acceptée") {
			t.Errorf("key-revoke says the key is accepted although the API answered 503: %s", got["key-revoke"].Detail)
		}
	})

	t.Run("throttled is not refused", func(t *testing.T) {
		shortRevocation(t)
		p := newPlatform(t)
		f := newProduct(p)
		p.status("api /v1/models", http.StatusTooManyRequests)
		got := playTrip(context.Background(), p.env(), f)
		want(t, got, "key-revoke", LevelFail, "HTTP 429")
	})

	t.Run("revocation refused by the cluster", func(t *testing.T) {
		shortRevocation(t)
		p := newPlatform(t)
		f := newProduct(p)
		f.revokeErr = errors.New("la clé existe encore après 1 min (finalizer jazo.ai/apikey)")
		got := playTrip(context.Background(), p.env(), f)
		onlyFailure(t, got, "key-revoke")
		want(t, got, "key-revoke", LevelFail, "finalizer jazo.ai/apikey")
		if n := p.hit("api /v1/models"); n != 0 {
			t.Errorf("%d probe(s) although the key was not revoked", n)
		}
		want(t, got, "tenant-delete", LevelOK)
	})
}

func TestRoundTrip_tempKeyNeverPrinted(t *testing.T) {
	leak := func(t *testing.T, got map[string]Result) {
		t.Helper()
		for name, r := range got {
			for _, secret := range []string{tripKey, testKey} {
				if strings.Contains(r.Detail+r.Fix, secret) {
					t.Errorf("%s holds a key: %s | %s", name, r.Detail, r.Fix)
				}
			}
		}
	}

	t.Run("nominal", func(t *testing.T) {
		shortRevocation(t)
		p := newPlatform(t)
		leak(t, playTrip(context.Background(), p.env(), newProduct(p)))
	})

	t.Run("the gateway repeats the key it refuses", func(t *testing.T) {
		shortRevocation(t)
		p := newPlatform(t)
		f := newProduct(p)
		p.route("api /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "requête refusée pour " + r.Header.Get("Authorization")}})
		})
		got := playTrip(context.Background(), p.env(), f)
		want(t, got, "key-call", LevelFail, "HTTP 400", "***")
		leak(t, got)
	})

	t.Run("the cluster repeats the key in its errors", func(t *testing.T) {
		shortRevocation(t)
		p := newPlatform(t)
		f := newProduct(p)
		f.revokeErr = fmt.Errorf("refus de révoquer %s", tripKey)
		f.deleteErr = fmt.Errorf("refus de supprimer le locataire de %s", tripKey)
		got := playTrip(context.Background(), p.env(), f)
		want(t, got, "key-revoke", LevelFail, "***")
		want(t, got, "tenant-delete", LevelFail, "***")
		leak(t, got)
	})

	t.Run("still accepted", func(t *testing.T) {
		shortRevocation(t)
		p := newPlatform(t)
		f := newProduct(p)
		f.keepKey = true
		leak(t, playTrip(context.Background(), p.env(), f))
	})
}

// Without a cluster the round trip creates nothing: one cause, one failure,
// the one of the kubernetes check.
func TestRoundTrip_skippedWithoutCluster(t *testing.T) {
	t.Run("no product client", func(t *testing.T) {
		p := newPlatform(t)
		got := playTrip(context.Background(), p.env(), nil)
		for _, name := range roundTripNames {
			want(t, got, name, LevelSkip, "voir le contrôle kubernetes")
		}
	})

	t.Run("API found down by the read checks", func(t *testing.T) {
		p := newPlatform(t)
		p.typed.PrependReactor("get", "version", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("dial tcp 10.0.0.1:6443: i/o timeout")
		})
		f := newProduct(p)
		env := p.env()
		checks := append(ReadChecks(env), RoundTripChecks(env, f, tripSuffix)...)
		got := byName(Run(context.Background(), checks, 10*time.Second, nil))
		onlyFailure(t, got, "kubernetes")
		for _, name := range roundTripNames {
			want(t, got, name, LevelSkip, "voir le contrôle kubernetes")
		}
		if len(f.calls) != 0 {
			t.Errorf("calls = %v, want none on a cluster out of reach", f.calls)
		}
	})
}
