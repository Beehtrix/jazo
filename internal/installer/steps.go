// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package installer

// Step functions of Installer.Run, in execution order.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"jazo.ai/platform/internal/artifact"
	"jazo.ai/platform/internal/flux"
	"jazo.ai/platform/internal/k3d"
	"jazo.ai/platform/internal/opimage"
	"jazo.ai/platform/internal/preflight"
	"jazo.ai/platform/internal/secrets"
)

func (r *run) preflight(ctx context.Context) error {
	results, ok := r.Deps.Preflight(ctx)
	if !ok && !r.cloud() && onlyRerunFailures(results) {
		// A previous install holds the HTTP/HTTPS ports and has used the disk
		// space a first install needs: both are expected on a re-run.
		exists, err := r.Deps.K3d.ClusterExists(ctx, r.Cfg.Name)
		if err != nil {
			return err
		}
		if exists {
			ok = true
			for i := range results {
				switch res := &results[i]; {
				case res.OK:
				case isPortCheck(res.Name):
					*res = preflight.Result{Name: res.Name, OK: true, Message: "port utilisé par le cluster " + r.Cfg.Name}
				default:
					*res = preflight.Result{Name: res.Name, OK: true, Warn: true,
						Message: res.Message + " — accepté : le cluster " + r.Cfg.Name + " existe déjà"}
				}
			}
		}
	}
	preflight.Render(r.Deps.Out, results)
	if !ok {
		return errors.New("préflight échoué : corrigez les points ci-dessus")
	}
	return nil
}

func isPortCheck(name string) bool { return name == "port-http" || name == "port-https" }

// onlyRerunFailures reports whether every failed check is one that an existing
// cluster explains: a busy port, or a check that marks itself RerunOK.
func onlyRerunFailures(results []preflight.Result) bool {
	for _, res := range results {
		if !res.OK && !isPortCheck(res.Name) && !res.RerunOK {
			return false
		}
	}
	return true
}

func (r *run) registry(ctx context.Context) error {
	name := r.Cfg.Registry.Name
	exists, err := r.Deps.K3d.RegistryExists(ctx, name)
	if err != nil {
		return err
	}
	if exists {
		r.printf("  registre déjà présent\n")
		return nil
	}
	return r.Deps.K3d.CreateRegistry(ctx, name, r.Cfg.Registry.Port)
}

func (r *run) cluster(ctx context.Context) error {
	name := r.Cfg.Name
	exists, err := r.Deps.K3d.ClusterExists(ctx, name)
	if err != nil {
		return err
	}
	if exists {
		r.printf("  cluster déjà présent\n")
	} else {
		err := r.Deps.K3d.CreateCluster(ctx, name, k3d.ClusterOptions{
			RegistryName: r.Cfg.Registry.Name,
			HTTPPort:     r.Cfg.Ports.HTTP,
			HTTPSPort:    r.Cfg.Ports.HTTPS,
		})
		if err != nil {
			return err
		}
	}
	if err := r.Deps.K3d.WriteKubeconfig(ctx, name, r.st.Kubeconfig); err != nil {
		return err
	}
	r.kube, err = r.Deps.NewKube(r.st.Kubeconfig)
	return err
}

func (r *run) installFlux(ctx context.Context) error {
	if err := r.connect(); err != nil {
		return err
	}
	return r.Deps.Flux.Install(ctx, r.kube, indent{r.Deps.Out})
}

// publish pushes the operator image, the jazo-api image, then the
// platform-core artifact, all tagged r.tag, to the k3d registry (local) or
// <host>/<namespace> with the registry credentials (cloud); the artifact
// records both image digests.
func (r *run) publish(ctx context.Context) error {
	auth, err := r.registryAuth()
	if err != nil {
		return err
	}
	r.auth = auth
	arch, err := r.kube.NodeArchitecture(ctx)
	if err != nil {
		return err
	}
	if err := r.pushOperatorImage(ctx, arch); err != nil {
		return err
	}
	if err := r.pushAPIImage(ctx, arch); err != nil {
		return err
	}
	return r.pushArtifact(ctx)
}

func (r *run) pushArtifact(ctx context.Context) error {
	dir, err := os.MkdirTemp("", "jazo-platform-core-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	n, err := artifact.Stage(r.Source, r.SourceRoot, dir)
	if err != nil {
		return err
	}
	if r.models, err = sharedModels(os.DirFS(dir), string(r.Cfg.Profile)); err != nil {
		return err
	}
	ref := r.pushHost() + "/" + artifactRepo + ":" + r.tag
	digest, err := r.Deps.Push(ctx, dir, ref, artifact.Meta{
		Source:   artifactSource,
		Revision: r.version,
		Annotations: map[string]string{
			operatorDigestAnnotation: r.operatorDigest,
			apiDigestAnnotation:      r.apiDigest,
		},
	}, r.auth)
	if err != nil {
		return err
	}
	r.digest = digestOf(digest)
	r.printf("  platform-core : %d fichiers poussés : %s\n", n, digest)
	return nil
}

// pushOperatorImage builds the operator image for the architecture of the
// cluster nodes (amd64 on Kapsule, whatever the machine running jazo) from
// the embedded binary and pushes it to the registry.
func (r *run) pushOperatorImage(ctx context.Context, arch string) error {
	digest, err := r.pushImage(ctx, opimage.OperatorEntrypoint, r.Deps.OperatorBinary, arch, operatorImageRef(r.pushHost(), r.tag))
	if err != nil {
		return fmt.Errorf("image de l'opérateur : %w", err)
	}
	r.operatorDigest = digestOf(digest)
	r.printf("  opérateur linux/%s : %s\n", arch, digest)
	return nil
}

// pushAPIImage does the same for jazo-api, after the operator image.
func (r *run) pushAPIImage(ctx context.Context, arch string) error {
	digest, err := r.pushImage(ctx, opimage.APIEntrypoint, r.Deps.APIBinary, arch, apiImageRef(r.pushHost(), r.tag))
	if err != nil {
		return fmt.Errorf("image de jazo-api : %w", err)
	}
	r.apiDigest = digestOf(digest)
	r.printf("  API linux/%s : %s\n", arch, digest)
	return nil
}

// pushImage assembles the image of the embedded binary and pushes it to ref.
func (r *run) pushImage(ctx context.Context, entrypoint string, binary func(string) ([]byte, error), arch, ref string) (string, error) {
	bin, err := binary(arch)
	if err != nil {
		return "", err
	}
	// A fixed creation time keeps the image reproducible: the same binary gives the same digest.
	img, err := opimage.Build(entrypoint, bin, arch, time.Unix(0, 0).UTC())
	if err != nil {
		return "", err
	}
	return r.Deps.PushImage(ctx, ref, img, r.auth)
}

// operatorImageRef is the operator image reference in the registry at host.
func operatorImageRef(host, tag string) string { return host + "/" + operatorRepo + ":" + tag }

// apiImageRef is the jazo-api image reference in the registry at host.
func apiImageRef(host, tag string) string { return host + "/" + apiRepo + ":" + tag }

func (r *run) secretsAndVars(ctx context.Context) error {
	if err := r.ensureSecrets(ctx); err != nil {
		return err
	}
	return r.credentialsAndVars(ctx)
}

// ensureSecrets creates the missing cluster Secrets; existing ones are kept.
// The secrets are generated once and read by the platform in-cluster; the
// installer itself no longer needs any of them.
func (r *run) ensureSecrets(ctx context.Context) error {
	_, err := r.kube.EnsureSecrets(ctx)
	return err
}

// credentialsAndVars refreshes the registry (and DNS) credentials in cloud,
// then writes the cluster variables, which name the operator and API images of r.tag.
func (r *run) credentialsAndVars(ctx context.Context) error {
	if r.cloud() {
		if err := r.credentialSecrets(ctx); err != nil {
			return err
		}
	}
	vars := secrets.Vars(r.Cfg, operatorImageRef(r.pullHost(), r.tag), apiImageRef(r.pullHost(), r.tag))
	// Flux substitutes from flux-system; the operator reads the same data
	// from its own namespace (envFrom).
	for _, ns := range []string{fluxNamespace, secrets.ProductNamespace} {
		if err := r.kube.EnsureConfigMap(ctx, ns, clusterVarsCM, vars); err != nil {
			return err
		}
	}
	return nil
}

func (r *run) bootstrap(ctx context.Context) error {
	s := flux.Source{
		URL:  "oci://" + r.pullHost() + "/" + artifactRepo,
		Tag:  r.tag,
		Path: "./clusters/" + string(r.Cfg.Profile),
		// Flux re-resolves an unchanged tag only at the source interval: a
		// fresh reconcile request makes a re-pushed tag (same tag, new
		// content) picked up at once.
		RequestedAt: r.Deps.Now().UTC().Format(time.RFC3339Nano),
	}
	if r.cloud() {
		s.SecretRef = registrySecret
	} else {
		// The k3d registry is plain HTTP inside the cluster.
		s.Insecure = true
	}
	return r.Deps.Flux.Bootstrap(ctx, r.kube, s)
}

// revision is the artifact revision Flux must apply: <tag>@sha256:<hex> once
// the digest is known, so that a tag re-pushed with new content is not
// taken for the previous one; the tag alone otherwise.
func (r *run) revision() string {
	if r.digest == "" {
		return r.tag
	}
	return r.tag + "@" + r.digest
}

func (r *run) reconcile(ctx context.Context) error {
	timeout := r.Timeout
	if timeout == 0 {
		timeout = defaultTimeout
	}
	hooks := []func([]flux.Status) error{r.modelWatch(ctx), r.certificateWatch(ctx)}
	if r.cloud() {
		hooks = append(hooks, r.loadBalancerWatch(ctx))
	}
	err := r.Deps.Flux.WaitReady(ctx, r.kube, flux.WaitOptions{
		Timeout:  timeout,
		Revision: r.revision(),
		OnUpdate: r.statusPrinter(),
		OnPoll:   r.pollHooks(hooks...),
		OnListError: func(err error) {
			r.printf("  ⚠ lecture des ressources Flux impossible, nouvel essai : %v (%s)\n", err, mmss(r.elapsed()))
		},
	})
	if err != nil {
		if !r.modelFailureShown {
			if merr := r.checkModelPods(ctx); merr != nil {
				return fmt.Errorf("%s : %w", merr.Error(), err)
			}
		}
		return err
	}
	if r.cloud() {
		if err := r.waitLoadBalancer(ctx); err != nil {
			return err
		}
	}
	return r.writeTrustedCA(ctx)
}

// pollHooks composes WaitReady poll hooks; the first error stops the wait.
func (r *run) pollHooks(hooks ...func([]flux.Status) error) func([]flux.Status) error {
	return func(statuses []flux.Status) error {
		for _, h := range hooks {
			if err := h(statuses); err != nil {
				return err
			}
		}
		return nil
	}
}

// certificateWatch returns a WaitReady poll hook: while infra-configs is not
// Ready it explains, one line per change, why the gateway Certificates are
// not issued, and stops the wait on a terminal Let's Encrypt failure.
func (r *run) certificateWatch(ctx context.Context) func([]flux.Status) error {
	var diag *flux.CertificateDiagnostics
	return func(statuses []flux.Status) error {
		c, err := raw(r.kube)
		if err != nil || c.Dynamic == nil {
			return nil // not the real client (tests): nothing to inspect
		}
		if diag == nil {
			diag = flux.NewCertificateDiagnostics(ctx, c, gatewayNamespace)
		}
		return diag.Watch(statuses, func(line string) {
			r.printf("  ⏳ %s (%s)\n", line, mmss(r.elapsed()))
		})
	}
}

// modelWatch returns a WaitReady poll hook: once the models Kustomization
// has been not Ready for modelsGrace, it looks for a failed init container
// (e.g. the model download refused offline) and stops the wait with its message.
// The grace only starts once the operator Kustomization is Ready at the
// published revision: on a re-run, the pods of the previous operator may
// still carry the failure this run fixes, until the new operator re-renders
// them (first cloud install).
func (r *run) modelWatch(ctx context.Context) func([]flux.Status) error {
	var since time.Time
	return func(statuses []flux.Status) error {
		ready, operatorDone := false, true
		for _, s := range statuses {
			if s.Kind != "Kustomization" {
				continue
			}
			switch s.Name {
			case modelsKustomization:
				ready = s.Ready
			case operatorKustomization:
				operatorDone = s.Ready && s.AtRevision(r.revision())
			}
		}
		if ready || !operatorDone {
			since = time.Time{}
			return nil
		}
		t := r.Deps.Now()
		if since.IsZero() {
			since = t
			return nil
		}
		if t.Sub(since) < modelsGrace {
			return nil
		}
		return r.checkModelPods(ctx)
	}
}

// checkModelPods prints and returns the failure of a model init container, if any.
// Errors reading the pods are ignored: this is a diagnostic aid only.
func (r *run) checkModelPods(ctx context.Context) error {
	f, err := r.kube.FailedInitContainer(ctx, modelsNamespace)
	if err != nil || f == nil {
		return nil
	}
	r.modelFailureShown = true
	msg := fmt.Sprintf("modèle %s/%s : %s", f.Pod, f.Container, f.Message)
	r.printf("  ✘ %s\n", msg)
	return errors.New(msg)
}

// statusPrinter returns a WaitReady callback printing one line per object whose state changed.
func (r *run) statusPrinter() func([]flux.Status) {
	seen := map[string]string{}
	return func(statuses []flux.Status) {
		for _, s := range statuses {
			key := s.Kind + "/" + s.Namespace + "/" + s.Name
			var line string
			switch {
			case !s.Ready:
				line = "  ⏳ " + key + " — " + s.Reason
			case !s.AtRevision(r.revision()):
				line = "  ⏳ " + key + " (révision en attente)"
			default:
				line = "  ✔ " + key
			}
			if seen[key] == line {
				continue
			}
			seen[key] = line
			r.printf("%s (%s)\n", line, mmss(r.elapsed()))
		}
	}
}

func waitHealthy(ctx context.Context, c litellmAPI) error {
	ctx, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	for {
		err := c.Health(ctx)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("LiteLLM ne répond pas après %s : %w", healthTimeout, err)
		case <-time.After(healthInterval):
		}
	}
}
