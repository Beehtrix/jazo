// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package verify

import (
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"
)

// Flux reconciles every object again at each interval: for the time of the
// pass its Ready condition is Unknown (Progressing), and an object depending
// on it says DependencyNotReady until its next try. A healthy platform shows
// such objects at any instant (acceptance of November 2026: two runs out of
// six refused a settled platform), so the flux check reads them again.

// shortFluxWait bounds the settling wait of the flux check to wait.
func shortFluxWait(t *testing.T, wait time.Duration) {
	t.Helper()
	w, p := fluxWait, fluxPoll
	fluxWait, fluxPoll = wait, 5*time.Millisecond
	t.Cleanup(func() { fluxWait, fluxPoll = w, p })
}

// fluxObjectIn is fluxObject with the Ready condition given.
func fluxObjectIn(kind, namespace, name, status, reason, revision string) *unstructured.Unstructured {
	o := fluxObject(kind, namespace, name, true, revision)
	_ = unstructured.SetNestedSlice(o.Object, []any{map[string]any{"type": "Ready", "status": status, "reason": reason}}, "status", "conditions")
	return o
}

// set replaces a Kustomization without going through the reactors (they run
// under the lock of the fake client).
func (p *platform) set(o *unstructured.Unstructured) {
	p.t.Helper()
	if err := p.dyn.Tracker().Update(kustomizationGVR, o, o.GetNamespace()); err != nil {
		p.t.Fatal(err)
	}
}

// atList calls change when the Kustomizations are listed for the nth time,
// before the answer is built.
func (p *platform) atList(n int, change func()) {
	lists := 0
	p.dyn.PrependReactor("list", "kustomizations", func(k8stesting.Action) (bool, runtime.Object, error) {
		lists++
		if lists == n {
			change()
		}
		return false, nil, nil
	})
}

func TestFlux_waitsForReconciliation(t *testing.T) {
	const rev = testRevision + "@sha256:abc"
	ready := func(name string) *unstructured.Unstructured {
		return fluxObject("Kustomization", "flux-system", name, true, rev)
	}
	progressing := func(name string) *unstructured.Unstructured {
		return fluxObjectIn("Kustomization", "flux-system", name, "Unknown", "Progressing", rev)
	}

	t.Run("reconciling then ready", func(t *testing.T) {
		shortFluxWait(t, 5*time.Second)
		p := newPlatform(t)
		p.set(progressing("product-api"))
		p.atList(3, func() { p.set(ready("product-api")) })
		want(t, p.run(p.env()), "flux", LevelOK, "3 objets Flux prêts", testRevision)
	})
	t.Run("waiting for a dependency then ready", func(t *testing.T) {
		shortFluxWait(t, 5*time.Second)
		p := newPlatform(t)
		p.set(fluxObjectIn("Kustomization", "flux-system", "product-api", "False", "DependencyNotReady", rev))
		p.atList(2, func() { p.set(ready("product-api")) })
		want(t, p.run(p.env()), "flux", LevelOK, "3 objets Flux prêts")
	})
	t.Run("each object is judged on its own pass", func(t *testing.T) {
		// product-api ends its pass when platform-core starts the next one:
		// no listing shows both ready, and nothing is wrong.
		shortFluxWait(t, 5*time.Second)
		p := newPlatform(t)
		p.set(progressing("product-api"))
		p.atList(2, func() {
			p.set(ready("product-api"))
			p.set(progressing("platform-core"))
		})
		want(t, p.run(p.env()), "flux", LevelOK, "3 objets Flux prêts")
	})
	t.Run("still reconciling after the wait", func(t *testing.T) {
		shortFluxWait(t, 60*time.Millisecond)
		p := newPlatform(t)
		p.set(progressing("product-api"))
		got := p.run(p.env())
		onlyFailure(t, got, "flux")
		want(t, got, "flux", LevelFail, "1 objet(s) Flux sur 3", "encore en réconciliation après", "Kustomization flux-system/product-api (Progressing)")
		if fix := got["flux"].Fix; !containsAll(fix, "jazo status", "jazo verify") {
			t.Errorf("fix %q: want the wait then a new run", fix)
		}
	})
	t.Run("a failure is not waited for", func(t *testing.T) {
		// The wait is far longer than the delay of a check: waiting would
		// turn the finding into an overrun.
		shortFluxWait(t, time.Minute)
		p := newPlatform(t)
		p.set(progressing("product-api"))
		p.add(helmReleaseGVR, fluxObject("HelmRelease", "jazo-monitoring", "loki", false, ""))
		got := p.run(p.env())
		want(t, got, "flux", LevelFail, "2 objet(s) Flux sur 4 pas prêt(s)", "HelmRelease jazo-monitoring/loki (HealthCheckFailed)", "Kustomization flux-system/product-api (Progressing)")
		if s := got["flux"].Seconds; s > 5 {
			t.Errorf("the check took %v s: a failure must not wait for the objects still reconciling", s)
		}
	})
	t.Run("a revision behind is read once ready", func(t *testing.T) {
		shortFluxWait(t, 5*time.Second)
		p := newPlatform(t)
		p.st.PlatformCoreVersion = "v0.4.0"
		p.set(progressing("product-api"))
		p.atList(2, func() { p.set(ready("product-api")) })
		want(t, p.run(p.env()), "flux", LevelFail, "pas à la révision v0.4.0", "Kustomization flux-system/product-api")
	})
}

func containsAll(s string, fragments ...string) bool {
	for _, f := range fragments {
		if !strings.Contains(s, f) {
			return false
		}
	}
	return true
}
