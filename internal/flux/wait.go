// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package flux

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"jazo.ai/platform/internal/kube"
)

const (
	pollInterval = 5 * time.Second
	// listTimeout bounds each listing of the Flux objects.
	listTimeout = 30 * time.Second
	// failureGrace is how long a non-transient failure reason may persist
	// before WaitReady gives up.
	failureGrace = 60 * time.Second
	// sourceGrace is the grace of SourceNotReady: on a first install a
	// HelmRelease reports it while its chart is fetched and helm-controller
	// works through the other releases (over a minute on the J3a e2e); a wrong
	// chart name or version, or an unreachable repository, fails after it.
	sourceGrace = 5 * time.Minute
)

var (
	kustomizationGVR = schema.GroupVersionResource{Group: "kustomize.toolkit.fluxcd.io", Version: "v1", Resource: "kustomizations"}
	helmReleaseGVR   = schema.GroupVersionResource{Group: "helm.toolkit.fluxcd.io", Version: "v2", Resource: "helmreleases"}

	// Injectable for tests so they never sleep for real.
	now   = time.Now
	sleep = func(ctx context.Context, d time.Duration) error {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return nil
		}
	}

	transientReasons = map[string]bool{
		"Progressing": true, "DependencyNotReady": true, "ReconciliationSucceeded": true, "Unknown": true,
	}
	// graceByReason overrides failureGrace for some reasons.
	graceByReason = map[string]time.Duration{"SourceNotReady": sourceGrace}
)

// Status is the readiness of one Flux Kustomization or HelmRelease.
type Status struct {
	Kind, Namespace, Name string
	Ready                 bool
	Reason, Message       string
	Stalled               bool
	// Revision is status.lastAppliedRevision; for an OCI source Flux formats
	// it as <tag>@sha256:<digest>.
	Revision string
}

func (s Status) key() string { return s.Kind + "/" + s.Namespace + "/" + s.Name }

// AtRevision reports whether s has applied the expected artifact revision,
// given either as a tag ("v0.1.0": any digest pushed under that tag matches)
// or as a full revision ("v0.1.0@sha256:<hex>": exact match, so a tag
// re-pushed with new content is not mistaken for the old one). Only
// Kustomizations carry the artifact revision: other kinds, and an empty
// revision, always match.
func (s Status) AtRevision(revision string) bool {
	if revision == "" || s.Kind != "Kustomization" {
		return true
	}
	if strings.Contains(revision, "@") {
		return s.Revision == revision
	}
	return strings.HasPrefix(s.Revision, revision+"@")
}

// Reconciling reports whether s is not ready for a reason that belongs to
// the normal cycle of Flux: its own pass is running (Progressing, Ready
// unknown) or it waits for the pass of an object it depends on
// (DependencyNotReady). Flux goes through both at every interval on a
// healthy platform; a stalled object is not reconciling.
func (s Status) Reconciling() bool {
	return !s.Ready && !s.Stalled && transientReasons[s.Reason]
}

// ListStatuses reads every Kustomization and HelmRelease in the cluster.
func ListStatuses(ctx context.Context, c *kube.Client) ([]Status, error) {
	var out []Status
	for _, r := range []struct {
		gvr  schema.GroupVersionResource
		kind string
	}{{kustomizationGVR, "Kustomization"}, {helmReleaseGVR, "HelmRelease"}} {
		list, err := c.Dynamic.Resource(r.gvr).Namespace(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("lecture des %s Flux : %w", r.kind, err)
		}
		for i := range list.Items {
			out = append(out, statusOf(r.kind, &list.Items[i]))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key() < out[j].key() })
	return out, nil
}

func statusOf(kind string, o *unstructured.Unstructured) Status {
	st := Status{Kind: kind, Namespace: o.GetNamespace(), Name: o.GetName(), Reason: "Unknown"}
	st.Revision, _, _ = unstructured.NestedString(o.Object, "status", "lastAppliedRevision")
	var stalledMsg string
	conds, _, _ := unstructured.NestedSlice(o.Object, "status", "conditions")
	for _, ci := range conds {
		cm, ok := ci.(map[string]any)
		if !ok {
			continue
		}
		typ, _ := cm["type"].(string)
		status, _ := cm["status"].(string)
		reason, _ := cm["reason"].(string)
		msg, _ := cm["message"].(string)
		switch typ {
		case "Ready":
			st.Ready = status == "True"
			if reason != "" {
				st.Reason = reason
			}
			st.Message = msg
		case "Stalled":
			if status == "True" {
				st.Stalled = true
				stalledMsg = msg
			}
		}
	}
	if st.Stalled && stalledMsg != "" {
		st.Message = stalledMsg // the stall reason is more telling than the Ready message
	}
	return st
}

// WaitOptions configures WaitReady.
type WaitOptions struct {
	Timeout time.Duration
	// Revision, when set, is the artifact revision every Kustomization must
	// have applied (status.lastAppliedRevision): either a tag, matched as
	// <Revision>@sha256:..., or a full <tag>@sha256:<digest>, matched exactly.
	Revision string
	// OnUpdate is called whenever the readiness or revision of an object changes.
	OnUpdate func([]Status)
	// OnPoll is called after every successful listing; a non-nil error stops
	// the wait and is returned as is.
	OnPoll func([]Status) error
	// OnListError is called when a listing fails; the wait retries on the next poll.
	OnListError func(error)
}

// WaitReady polls until at least one Flux object exists and all are Ready
// (and, with o.Revision, all Kustomizations are at that revision). It fails
// early on Stalled objects or on a non-transient failure lasting more than a
// minute, and on timeout lists what is still not Ready. A failed listing is
// retried until the timeout.
//
// With o.Revision, a Kustomization seen Ready at that revision stays counted
// as ready while it only shows Progressing or DependencyNotReady at the same
// applied revision: every Kustomization of the local profile re-reconciles
// each minute and flips out of Ready for a few seconds (its dependents for
// ~30 s), so requiring all objects Ready in the same poll can delay the end
// of an installation whose platform is already up. HelmReleases are not
// remembered: they do not carry the artifact revision.
func WaitReady(ctx context.Context, c *kube.Client, o WaitOptions) error {
	start := now()
	failingSince := map[string]time.Time{}
	readyAt := map[string]string{} // Kustomization key -> revision it was seen Ready at
	var lastSig string
	var last []Status
	var lastErr error

	for {
		lctx, cancel := context.WithTimeout(ctx, listTimeout)
		statuses, err := ListStatuses(lctx, c)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("attente de Flux interrompue : %w", ctx.Err())
			}
			lastErr = err
			if o.OnListError != nil {
				o.OnListError(err)
			}
		} else {
			lastErr = nil
			last = statuses
			done, err := evaluate(statuses, o, failingSince, readyAt, &lastSig)
			if err != nil || done {
				return err
			}
		}

		if now().Sub(start) >= o.Timeout {
			if lastErr != nil {
				return fmt.Errorf("délai de %s dépassé : %w", o.Timeout, lastErr)
			}
			return timeoutError(last, o)
		}
		if err := sleep(ctx, pollInterval); err != nil {
			return fmt.Errorf("attente de Flux interrompue : %w", err)
		}
	}
}

// evaluate processes one successful listing and reports whether the wait is over.
func evaluate(statuses []Status, o WaitOptions, failingSince map[string]time.Time, readyAt map[string]string, lastSig *string) (bool, error) {
	if sig := signature(statuses, o.Revision); sig != *lastSig {
		*lastSig = sig
		if o.OnUpdate != nil {
			o.OnUpdate(statuses)
		}
	}
	if o.OnPoll != nil {
		if err := o.OnPoll(statuses); err != nil {
			return true, err
		}
	}

	allReady := len(statuses) > 0
	seen := map[string]bool{}
	for _, s := range statuses {
		remember := o.Revision != "" && s.Kind == "Kustomization"
		if remember && s.Ready && s.AtRevision(o.Revision) {
			readyAt[s.key()] = s.Revision
		}
		if !s.AtRevision(o.Revision) {
			delete(readyAt, s.key())
			allReady = false
		}
		if s.Ready {
			continue
		}
		if remember && stillReady(s, readyAt) {
			continue
		}
		delete(readyAt, s.key())
		allReady = false
		if s.Stalled {
			return true, fmt.Errorf("%s bloqué : %s", s.key(), s.Message)
		}
		if transientReasons[s.Reason] {
			continue
		}
		// A new reason restarts the grace of the resource.
		k := s.key() + "\x00" + s.Reason
		seen[k] = true
		since, ok := failingSince[k]
		if !ok {
			failingSince[k] = now()
			continue
		}
		grace := failureGrace
		if g, ok := graceByReason[s.Reason]; ok {
			grace = g
		}
		if now().Sub(since) > grace {
			return true, fmt.Errorf("%s en échec (%s) : %s", s.key(), s.Reason, s.Message)
		}
	}
	for k := range failingSince {
		if !seen[k] {
			delete(failingSince, k)
		}
	}
	return allReady, nil
}

func signature(statuses []Status, revision string) string {
	var b strings.Builder
	for _, s := range statuses {
		fmt.Fprintf(&b, "%s|%t|%s|%t\n", s.key(), s.Ready, s.Reason, s.AtRevision(revision))
	}
	return b.String()
}

func timeoutError(statuses []Status, o WaitOptions) error {
	if len(statuses) == 0 {
		return fmt.Errorf("délai de %s dépassé : aucune ressource Flux (Kustomization, HelmRelease) trouvée", o.Timeout)
	}
	var lines []string
	for _, s := range statuses {
		switch {
		case !s.Ready:
			lines = append(lines, fmt.Sprintf("  - %s : %s : %s", s.key(), s.Reason, s.Message))
		case !s.AtRevision(o.Revision):
			lines = append(lines, fmt.Sprintf("  - %s : révision %q appliquée, %s attendue", s.key(), s.Revision, o.Revision))
		}
	}
	return fmt.Errorf("délai de %s dépassé, ressources Flux non prêtes :\n%s", o.Timeout, strings.Join(lines, "\n"))
}

// stillReady reports whether a Kustomization seen Ready at its current applied
// revision only shows a transient interval reconcile now.
func stillReady(s Status, readyAt map[string]string) bool {
	rev, ok := readyAt[s.key()]
	return ok && s.Revision == rev && !s.Stalled && (s.Reason == "Progressing" || s.Reason == "DependencyNotReady")
}
