// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package verify

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/state"
)

func TestReadChecks_namesInOrder(t *testing.T) {
	var names []string
	for _, c := range ReadChecks(Env{}) {
		names = append(names, c.Name)
	}
	const wantNames = "state kubernetes flux certificates operator models load-balancer tls api-chat auth grafana sso chat-ui console audit"
	if got := strings.Join(names, " "); got != wantNames {
		t.Errorf("checks = %s\nwant     %s", got, wantNames)
	}
}

func TestChecks_allPassOnHealthyPlatform(t *testing.T) {
	p := newPlatform(t)
	env := p.env()
	got := p.run(env)
	for _, c := range ReadChecks(env) {
		want(t, got, c.Name, LevelOK)
	}
	want(t, got, "state", LevelOK, "profil cloud", "domaine example.com", "platform-core v0.3.0")
	want(t, got, "kubernetes", LevelOK, "v1.35.1")
	want(t, got, "flux", LevelOK, "3 objets Flux prêts", "v0.3.0")
	want(t, got, "certificates", LevelOK, "1 certificat")
	want(t, got, "operator", LevelOK, "jazo-product/jazo-operator")
	want(t, got, "models", LevelOK, "1 modèle")
	want(t, got, "load-balancer", LevelOK, testLBIP)
	if v := env.Facts.KubernetesVersion(); v != "v1.35.1" {
		t.Errorf("Facts.KubernetesVersion() = %q, want v1.35.1", v)
	}
}

// A state written by an older jazo lacks the configuration, the chat address
// and sometimes the admin key: the checks that need them say so.
func TestChecks_oldStateSkipsNotPanics(t *testing.T) {
	p := newPlatform(t)
	p.st.Config = nil
	p.st.Tenant = ""
	delete(p.st.Endpoints, "chat")
	if err := os.Remove(p.st.AdminKeyPath); err != nil {
		t.Fatal(err)
	}
	env := p.env()
	env.AdminKey = ""
	got := p.run(env)

	want(t, got, "state", LevelFail, "clé administrateur absente", "jazo install")
	want(t, got, "load-balancer", LevelSkip, "adresse IP réservée")
	want(t, got, "api-chat", LevelSkip, "clé administrateur")
	want(t, got, "chat-ui", LevelSkip, "chat")
	want(t, got, "console", LevelSkip, "configuration")
	want(t, got, "audit", LevelSkip, "api-chat")
	for _, name := range []string{"kubernetes", "flux", "certificates", "operator", "models", "tls", "auth", "grafana", "sso"} {
		want(t, got, name, LevelOK)
	}
	for name, r := range got {
		if strings.Contains(r.Detail, "erreur interne") {
			t.Errorf("%s panicked: %s", name, r.Detail)
		}
	}
}

func TestChecks_emptyEnvNeverPanics(t *testing.T) {
	for _, env := range []Env{{}, {State: &state.Cluster{}}} {
		for _, r := range Run(context.Background(), ReadChecks(env), testWait, nil) {
			if strings.Contains(r.Detail, "erreur interne") {
				t.Errorf("%s panicked: %s", r.Name, r.Detail)
			}
			if r.Level == LevelOK {
				t.Errorf("%s passed on an empty environment: %s", r.Name, r.Detail)
			}
			if r.Level == LevelFail && r.Fix == "" {
				t.Errorf("%s failed without a fix: %s", r.Name, r.Detail)
			}
		}
	}
}

func TestState_fails(t *testing.T) {
	t.Run("no state", func(t *testing.T) {
		p := newPlatform(t)
		env := p.env()
		env.State = nil
		want(t, p.run(env), "state", LevelFail, "illisible", "jazo install")
	})
	t.Run("kubeconfig missing", func(t *testing.T) {
		p := newPlatform(t)
		if err := os.Remove(p.st.Kubeconfig); err != nil {
			t.Fatal(err)
		}
		want(t, p.run(p.env()), "state", LevelFail, "kubeconfig absent", p.st.Kubeconfig)
	})
	t.Run("admin key readable by others", func(t *testing.T) {
		p := newPlatform(t)
		if err := os.Chmod(p.st.AdminKeyPath, 0o644); err != nil {
			t.Fatal(err)
		}
		want(t, p.run(p.env()), "state", LevelFail, "lisible par d'autres comptes", "0644", "chmod 600 "+p.st.AdminKeyPath)
	})
	t.Run("authority missing", func(t *testing.T) {
		p := newPlatform(t)
		p.st.CACertPath = p.st.Kubeconfig + ".absent"
		want(t, p.run(p.env()), "state", LevelFail, "autorité de certification absente")
	})
}

// With the API down, one check fails and those reading the cluster are
// skipped; the checks of the public addresses still run.
func TestKubernetes_unreachableSkipsClusterChecks(t *testing.T) {
	p := newPlatform(t)
	p.typed.PrependReactor("get", "version", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("dial tcp 10.0.0.1:6443: i/o timeout")
	})
	got := p.run(p.env())
	onlyFailure(t, got, "kubernetes")
	want(t, got, "kubernetes", LevelFail, "API Kubernetes injoignable", "i/o timeout")
	for _, name := range []string{"flux", "certificates", "operator", "models", "load-balancer"} {
		want(t, got, name, LevelSkip, "voir le contrôle kubernetes")
	}
	want(t, got, "api-chat", LevelOK)
	want(t, got, "audit", LevelOK)
}

func TestKubernetes_noClient(t *testing.T) {
	p := newPlatform(t)
	env := p.env()
	env.Kube, env.KubeError = nil, errors.New("yaml: ligne 3 illisible")
	got := p.run(env)
	want(t, got, "kubernetes", LevelFail, "kubeconfig inutilisable : yaml: ligne 3 illisible")
	want(t, got, "flux", LevelSkip)
}

func TestFlux_fails(t *testing.T) {
	t.Run("not ready", func(t *testing.T) {
		p := newPlatform(t)
		p.add(helmReleaseGVR, fluxObject("HelmRelease", "jazo-monitoring", "loki", false, ""))
		got := p.run(p.env())
		onlyFailure(t, got, "flux")
		want(t, got, "flux", LevelFail, "1 objet(s) Flux sur 4", "HelmRelease jazo-monitoring/loki (HealthCheckFailed)")
	})
	t.Run("not at the revision of the state", func(t *testing.T) {
		p := newPlatform(t)
		p.st.PlatformCoreVersion = "v0.4.0"
		want(t, p.run(p.env()), "flux", LevelFail, "pas à la révision v0.4.0", "Kustomization flux-system/platform-core (v0.3.0@sha256:abc)", "jazo upgrade")
	})
	t.Run("nothing applied", func(t *testing.T) {
		p := newPlatform(t)
		p.remove(kustomizationGVR, "flux-system", "platform-core")
		p.remove(kustomizationGVR, "flux-system", "product-api")
		p.remove(helmReleaseGVR, "jazo-auth", "keycloak")
		want(t, p.run(p.env()), "flux", LevelFail, "aucune Kustomization")
	})
	t.Run("unreadable", func(t *testing.T) {
		p := newPlatform(t)
		p.dyn.PrependReactor("list", "kustomizations", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewNotFound(kustomizationGVR.GroupResource(), "")
		})
		want(t, p.run(p.env()), "flux", LevelFail, "Kustomization", "flux-system")
	})
}

func TestCertificates(t *testing.T) {
	t.Run("not ready", func(t *testing.T) {
		p := newPlatform(t)
		p.add(certificateGVR, certificate("jazo-auth", "keycloak-tls", false))
		got := p.run(p.env())
		onlyFailure(t, got, "certificates")
		want(t, got, "certificates", LevelFail, "1 certificat(s) sur 2", "jazo-auth/keycloak-tls", "describe certificate")
	})
	t.Run("skipped without cert-manager", func(t *testing.T) {
		p := newPlatform(t)
		p.dyn.PrependReactor("list", "certificates", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewNotFound(certificateGVR.GroupResource(), "")
		})
		want(t, p.run(p.env()), "certificates", LevelSkip, "cert-manager")
	})
	t.Run("skipped without certificate", func(t *testing.T) {
		p := newPlatform(t)
		p.remove(certificateGVR, "jazo-gateway", "jazo-tls")
		want(t, p.run(p.env()), "certificates", LevelSkip, "aucun Certificate")
	})
}

func TestOperator_fails(t *testing.T) {
	t.Run("absent", func(t *testing.T) {
		p := newPlatform(t)
		if err := p.typed.AppsV1().Deployments(operatorNamespace).Delete(context.Background(), operatorDeployment, metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		got := p.run(p.env())
		onlyFailure(t, got, "operator")
		want(t, got, "operator", LevelFail, "n'existe pas", "jazo upgrade")
	})
	t.Run("no replica available", func(t *testing.T) {
		p := newPlatform(t)
		if _, err := p.typed.AppsV1().Deployments(operatorNamespace).Update(context.Background(), operator(0), metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		want(t, p.run(p.env()), "operator", LevelFail, "aucun réplica disponible", "describe deployment jazo-operator")
	})
}

func TestModels(t *testing.T) {
	t.Run("none deployed", func(t *testing.T) {
		p := newPlatform(t)
		p.remove(modelDeploymentGVR, "tenant-default", "chat-default")
		got := p.run(p.env())
		want(t, got, "models", LevelFail, "aucun modèle déployé", "jazo model deploy")
	})
	t.Run("none running", func(t *testing.T) {
		p := newPlatform(t)
		p.remove(modelDeploymentGVR, "tenant-default", "chat-default")
		p.add(modelDeploymentGVR, modelDeployment("tenant-default", "chat-default", "Downloading"))
		p.add(modelDeploymentGVR, modelDeployment("tenant-default", "embed", ""))
		want(t, p.run(p.env()), "models", LevelFail, "aucun modèle en phase Running", "tenant-default/chat-default (Downloading)", "tenant-default/embed (inconnu)")
	})
	t.Run("others cited as a warning", func(t *testing.T) {
		p := newPlatform(t)
		p.add(modelDeploymentGVR, modelDeployment("tenant-a", "code", "Failed"))
		got := p.run(p.env())
		want(t, got, "models", LevelWarn, "1 modèle(s) en phase Running", "tenant-a/code (Failed)", "jazo model list")
		if got["models"].Fix == "" {
			t.Error("models: warning without a fix")
		}
	})
	t.Run("resource absent", func(t *testing.T) {
		p := newPlatform(t)
		p.dyn.PrependReactor("list", "modeldeployments", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewNotFound(modelDeploymentGVR.GroupResource(), "")
		})
		want(t, p.run(p.env()), "models", LevelFail, "ModelDeployment n'existe pas")
	})
	t.Run("long lists are cut", func(t *testing.T) {
		p := newPlatform(t)
		for _, name := range []string{"a", "b", "c", "d", "e", "f", "g"} {
			p.add(modelDeploymentGVR, modelDeployment("tenant-a", name, "Pending"))
		}
		want(t, p.run(p.env()), "models", LevelWarn, "tenant-a/e (Pending)… (et 2 autres)")
	})
}

func TestLoadBalancer(t *testing.T) {
	t.Run("skipped in the local profile", func(t *testing.T) {
		p := newPlatform(t)
		p.st.Profile = string(config.ProfileLocal)
		want(t, p.run(p.env()), "load-balancer", LevelSkip, "profil cloud")
	})
	t.Run("other address", func(t *testing.T) {
		p := newPlatform(t)
		p.st.Config.LoadBalancerIP = "203.0.113.99"
		got := p.run(p.env())
		onlyFailure(t, got, "load-balancer")
		want(t, got, "load-balancer", LevelFail, "a l'adresse "+testLBIP, "attendue : 203.0.113.99")
	})
	t.Run("no address yet", func(t *testing.T) {
		p := newPlatform(t)
		if _, err := p.typed.CoreV1().Services("envoy-gateway-system").Update(context.Background(), envoyService(""), metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		want(t, p.run(p.env()), "load-balancer", LevelFail, "pas encore d'adresse")
	})
	t.Run("no service", func(t *testing.T) {
		p := newPlatform(t)
		if err := p.typed.CoreV1().Services("envoy-gateway-system").Delete(context.Background(), "envoy-jazo", metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		want(t, p.run(p.env()), "load-balancer", LevelFail, "aucun Service Envoy")
	})
}

func TestHelpers(t *testing.T) {
	if got := firsts([]string{"a", "b"}); got != "a, b" {
		t.Errorf("firsts = %q", got)
	}
	long := short(errors.New(strings.Repeat("é", 300) + "\nsuite"))
	if n := len([]rune(long)); n != detailMax+1 || strings.Contains(long, "\n") {
		t.Errorf("short kept %d characters, want %d and one line", n, detailMax+1)
	}
}
