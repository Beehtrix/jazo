// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/version"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/audit"
	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/kube"
	"jazo.ai/platform/internal/product"
	"jazo.ai/platform/internal/state"
)

const (
	verifyKey    = "sk-verify-cli-secret-456"
	verifyChatID = "chatcmpl-cli-1"
	// verifySuffix is the suffix every run of --full draws in these tests;
	// verifyTempKey is the key the simulated operator issues for its tenant.
	verifySuffix     = "ab12cd"
	verifyTempTenant = "verify-" + verifySuffix
	verifyTempKey    = "sk-test-verify-key"
)

// verifyPlatform is a healthy platform as jazo verify sees it: a TLS server
// answering for every public host of example.com, a fake cluster, a journal
// holding the call of the api-chat check, and the local state « recette ».
type verifyPlatform struct {
	h       *harness
	journal *fakeJournal
	// broken lists the « host path » keys answered with a 503.
	broken map[string]bool
	// model is the model of the last chat call.
	model string
	// tempCalls counts the chat calls made with the temporary key of --full;
	// onTempCall, when set, runs when one arrives, before it is answered.
	tempCalls  int
	onTempCall func()
}

// accepts reports whether the API accepts the key of r: the admin key, or
// the temporary key of --full as long as its ApiKey exists in the cluster.
func (p *verifyPlatform) accepts(r *http.Request) bool {
	switch r.Header.Get("Authorization") {
	case "Bearer " + verifyKey:
		return true
	case "Bearer " + verifyTempKey:
		_, err := p.h.c.GetKey(r.Context(), verifyTempTenant, "verify-key")
		return err == nil
	}
	return false
}

// tenants lists the tenants of the cluster.
func (p *verifyPlatform) tenants() []string {
	p.h.t.Helper()
	list, err := p.h.c.ListTenants(context.Background())
	if err != nil {
		p.h.t.Fatal(err)
	}
	names := make([]string, len(list))
	for i := range list {
		names[i] = list[i].Name
	}
	return names
}

func newVerifyPlatform(t *testing.T) *verifyPlatform {
	t.Helper()
	h, j := newJournal(t, audit.Entry{ID: verifyChatID, Tenant: "default", Model: "chat-default", Status: "success", EndUser: "alice@exemple.fr"})
	p := &verifyPlatform{h: h, journal: j, broken: map[string]bool{}}
	prevSuffix := newVerifySuffix
	newVerifySuffix = func() (string, error) { return verifySuffix, nil }
	t.Cleanup(func() { newVerifySuffix = prevSuffix })

	var base func(host string) string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, _, _ := net.SplitHostPort(r.Host)
		key := strings.TrimSuffix(name, ".example.com") + " " + r.URL.Path
		if p.broken[key] {
			http.Error(w, "indisponible", http.StatusServiceUnavailable)
			return
		}
		issuer := base("auth") + "/realms/jazo"
		answer := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		switch key {
		case "api /health/liveliness", "grafana /api/health", "chat /health", "console /healthz",
			"auth /realms/jazo/protocol/openid-connect/auth":
			_, _ = w.Write([]byte("ok"))
		case "api /v1/chat/completions", "api /v1/models":
			if !p.accepts(r) {
				w.WriteHeader(http.StatusUnauthorized)
				answer(map[string]any{"error": map[string]any{"message": "clé refusée : " + r.Header.Get("Authorization")}})
				return
			}
			if r.URL.Path == "/v1/models" {
				answer(map[string]any{"data": []any{}})
				return
			}
			if r.Header.Get("Authorization") == "Bearer "+verifyTempKey {
				p.tempCalls++
				if p.onTempCall != nil {
					p.onTempCall()
				}
			}
			var body struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			p.model = body.Model
			answer(map[string]any{"id": verifyChatID, "choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "Bonjour !"}}}})
		case "auth /realms/jazo/.well-known/openid-configuration", "console /console-config.json":
			answer(map[string]any{"issuer": issuer})
		case "grafana /login/generic_oauth":
			http.Redirect(w, r, issuer+"/protocol/openid-connect/auth", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	base = func(host string) string { return "https://" + host + ".example.com:" + port }

	// The certificate of httptest covers *.example.com: every host of the
	// platform is dialled to the test server.
	prevHTTP := newVerifyHTTPClient
	newVerifyHTTPClient = func(string) (*http.Client, error) {
		hc := srv.Client()
		hc.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		}
		hc.Timeout = 10 * time.Second
		return hc, nil
	}
	t.Cleanup(func() { newVerifyHTTPClient = prevHTTP })

	object := func(apiVersion, kind, ns, name string, status map[string]any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": apiVersion, "kind": kind,
			"metadata": map[string]any{"namespace": ns, "name": name}, "status": status,
		}}
	}
	ready := map[string]any{"type": "Ready", "status": "True", "reason": "Succeeded"}
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		{Group: "kustomize.toolkit.fluxcd.io", Version: "v1", Resource: "kustomizations"}: "KustomizationList",
		{Group: "helm.toolkit.fluxcd.io", Version: "v2", Resource: "helmreleases"}:        "HelmReleaseList",
		{Group: "cert-manager.io", Version: "v1", Resource: "certificates"}:               "CertificateList",
		{Group: "jazo.ai", Version: "v1alpha1", Resource: "modeldeployments"}:             "ModelDeploymentList",
	},
		object("kustomize.toolkit.fluxcd.io/v1", "Kustomization", "flux-system", "platform-core",
			map[string]any{"lastAppliedRevision": "v0.3.0@sha256:abc", "conditions": []any{ready}}),
		object("cert-manager.io/v1", "Certificate", "jazo-gateway", "jazo-tls", map[string]any{"conditions": []any{ready}}),
		object("jazo.ai/v1alpha1", "ModelDeployment", "tenant-default", "chat-default", map[string]any{"phase": "Running"}),
	)
	typed := kubefake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: "jazo-product", Name: "jazo-operator"},
		Status:     appsv1.DeploymentStatus{AvailableReplicas: 1},
	})
	typed.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{GitVersion: "v1.35.1"}
	prevKube := newKubeClient
	newKubeClient = func(string) (*kube.Client, error) { return &kube.Client{Dynamic: dyn, Typed: typed}, nil }
	t.Cleanup(func() { newKubeClient = prevKube })

	dir := state.Dir("recette")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st := &state.Cluster{
		Name: "recette", Profile: string(config.ProfileLocal), Domain: "example.com",
		Kubeconfig: filepath.Join(dir, "kubeconfig"), AdminKeyPath: filepath.Join(dir, "admin.key"),
		PlatformCoreVersion: "v0.3.0",
		Endpoints:           map[string]string{"api": base("api"), "auth": base("auth"), "grafana": base("grafana"), "chat": base("chat")},
		Config:              &config.Config{Profile: config.ProfileLocal, Domain: "example.com", Ports: config.Ports{HTTP: 80, HTTPS: atoi(t, port)}},
	}
	for path, content := range map[string]string{st.Kubeconfig: "apiVersion: v1\n", st.AdminKeyPath: verifyKey + "\n"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := state.Save(st); err != nil {
		t.Fatal(err)
	}
	return p
}

// refused runs a verification that must refuse the platform: an error for
// the exit code, the verdict on stdout and nothing on stderr.
func (p *verifyPlatform) refused(args ...string) string {
	p.h.t.Helper()
	out, errOut, err := p.h.run("", args...)
	if err == nil {
		p.h.t.Fatalf("jazo %s succeeded: the exit code would be 0\n%s", strings.Join(args, " "), out)
	}
	if errOut != "" {
		p.h.t.Errorf("stderr = %q, want nothing: the verdict is on stdout", errOut)
	}
	return out
}

func atoi(t *testing.T, s string) int {
	t.Helper()
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			t.Fatalf("not a number: %q", s)
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// verifyReport is what a client reads in the file of --report.
type verifyReport struct {
	OK                  bool   `json:"ok"`
	Interrupted         bool   `json:"interrupted"`
	Cluster             string `json:"cluster"`
	Profile             string `json:"profile"`
	Domain              string `json:"domain"`
	JazoVersion         string `json:"jazo_version"`
	PlatformCoreVersion string `json:"platform_core_version"`
	KubernetesVersion   string `json:"kubernetes_version"`
	Results             []struct {
		Name, Level, Detail, Fix string
	} `json:"results"`
}

func readVerifyReport(t *testing.T, path string) (verifyReport, string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var r verifyReport
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatalf("the report is not JSON: %v\n%s", err, raw)
	}
	return r, string(raw)
}

func TestVerifyCmd_isRegistered(t *testing.T) {
	cmd, _, err := NewRootCmd("dev").Find([]string{"verify"})
	if err != nil || cmd.Name() != "verify" {
		t.Fatalf("jazo verify is not registered: %v", err)
	}
	if cmd.Short != "Vérifie qu'une plateforme installée est recevable (recette)" {
		t.Errorf("Short = %q", cmd.Short)
	}
	for flag, def := range map[string]string{"cluster": "jazo", "model": "chat-default", "full": "false", "report": "", "timeout": "3m0s"} {
		f := cmd.Flags().Lookup(flag)
		if f == nil {
			t.Errorf("flag --%s is missing", flag)
		} else if f.DefValue != def {
			t.Errorf("default of --%s = %q, want %q", flag, f.DefValue, def)
		}
	}
}

func TestVerifyCmd_exitCodeAndReportFile(t *testing.T) {
	t.Run("acceptable platform", func(t *testing.T) {
		p := newVerifyPlatform(t)
		path := filepath.Join(t.TempDir(), "recette.json")
		out := p.h.ok("verify", "--cluster", "recette", "--report", path)

		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		if lines[0] != "Vérification de la plateforme « recette » (profil local, domaine example.com)" {
			t.Errorf("first line = %q", lines[0])
		}
		if last := lines[len(lines)-1]; last != "Plateforme recevable." {
			t.Errorf("last line = %q, want the verdict", last)
		}
		for _, want := range []string{
			"OK      state ", "OK      kubernetes     API joignable, Kubernetes v1.35.1", "IGNORÉ  load-balancer ",
			"OK      api-chat       chat-default a répondu : « Bonjour ! »", "OK      audit ",
			"15 contrôles, 0 avertissement, 0 échec, 1 ignoré", "Rapport écrit dans " + path,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("stdout lacks %q:\n%s", want, out)
			}
		}

		r, raw := readVerifyReport(t, path)
		if !r.OK || r.Interrupted || len(r.Results) != 15 {
			t.Errorf("report: ok %v, interrupted %v, %d results; want true, false, 15", r.OK, r.Interrupted, len(r.Results))
		}
		if r.Cluster != "recette" || r.Profile != "local" || r.Domain != "example.com" || r.JazoVersion != "dev" ||
			r.PlatformCoreVersion != "v0.3.0" || r.KubernetesVersion != "v1.35.1" {
			t.Errorf("report header = %+v", r)
		}
		// No secret and no user address, on the terminal or in the file.
		for name, text := range map[string]string{"stdout": out, "report": raw} {
			if strings.Contains(text, verifyKey) || strings.Contains(text, "alice@") {
				t.Errorf("the %s holds the admin key or the address of a user", name)
			}
		}
		if p.journal.opened != 1 || p.journal.stopped != 1 {
			t.Errorf("journal opened %d, stopped %d; want 1 and 1", p.journal.opened, p.journal.stopped)
		}
		if f := p.journal.queries[0]; f.Tenant != "default" || f.Since.IsZero() {
			t.Errorf("audit filter = %+v", f)
		}
	})

	t.Run("refused platform", func(t *testing.T) {
		p := newVerifyPlatform(t)
		p.broken["grafana /api/health"] = true
		path := filepath.Join(t.TempDir(), "recette.json")
		out := p.refused("verify", "--cluster", "recette", "--report", path)
		for _, want := range []string{
			"ÉCHEC   grafana ", "/api/health → HTTP 503", "        correction : ",
			"15 contrôles, 0 avertissement, 1 échec, 1 ignoré", "Rapport écrit dans " + path,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("stdout lacks %q:\n%s", want, out)
			}
		}
		if !strings.HasSuffix(out, "Plateforme non recevable : 1 contrôle(s) en échec.\n") {
			t.Errorf("stdout does not end with the verdict:\n%s", out)
		}
		r, _ := readVerifyReport(t, path)
		if r.OK {
			t.Error("report: ok = true for a refused platform")
		}
		for _, res := range r.Results {
			if res.Name == "grafana" && (res.Level != "fail" || res.Fix == "") {
				t.Errorf("report: grafana = %+v, want a failure with its fix", res)
			}
		}
	})
}

func TestVerifyCmd_modelFlag(t *testing.T) {
	p := newVerifyPlatform(t)
	out := p.h.ok("verify", "--cluster", "recette", "--model", "qwen-chat")
	if p.model != "qwen-chat" || !strings.Contains(out, "qwen-chat a répondu") {
		t.Errorf("model called = %q, stdout:\n%s", p.model, out)
	}
	if strings.Contains(out, "Rapport écrit") {
		t.Error("a report is announced without --report")
	}
}

// The journal is opened only to look for a call that went through.
func TestVerifyCmd_noJournalWithoutCall(t *testing.T) {
	p := newVerifyPlatform(t)
	p.broken["api /v1/chat/completions"] = true
	out := p.refused("verify", "--cluster", "recette")
	if !strings.Contains(out, "IGNORÉ  audit ") || !strings.Contains(out, "Plateforme non recevable : 1 contrôle(s) en échec.") {
		t.Errorf("stdout:\n%s", out)
	}
	if p.journal.opened != 0 {
		t.Errorf("journal opened %d time(s) although the call failed", p.journal.opened)
	}
}

func TestVerifyCmd_journalOutOfReach(t *testing.T) {
	p := newVerifyPlatform(t)
	openAuditJournal = func(context.Context, string, io.Writer) (auditJournal, func(), error) {
		return nil, nil, context.DeadlineExceeded
	}
	prev := verifyAuditWait
	verifyAuditWait = 50 * time.Millisecond
	t.Cleanup(func() { verifyAuditWait = prev })
	out := p.refused("verify", "--cluster", "recette")
	if !strings.Contains(out, "ÉCHEC   audit ") || !strings.Contains(out, "dernière erreur") {
		t.Errorf("stdout:\n%s", out)
	}
}

func TestVerifyCmd_unusableKubeconfig(t *testing.T) {
	p := newVerifyPlatform(t)
	newKubeClient = func(string) (*kube.Client, error) { return nil, context.Canceled }
	out := p.refused("verify", "--cluster", "recette")
	for _, want := range []string{"ÉCHEC   kubernetes ", "kubeconfig inutilisable", "IGNORÉ  flux ", "OK      api-chat ", "Plateforme non recevable : 1 contrôle(s) en échec."} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
}

func TestVerifyCmd_interruptedByTimeout(t *testing.T) {
	p := newVerifyPlatform(t)
	path := filepath.Join(t.TempDir(), "recette.json")
	out := p.refused("verify", "--cluster", "recette", "--timeout", "1ns", "--report", path)
	if !strings.Contains(out, "Plateforme non recevable : ") || !strings.Contains(out, "vérification interrompue après 1ns (--timeout).") {
		t.Errorf("stdout:\n%s", out)
	}
	if strings.Contains(out, "Plateforme recevable.") {
		t.Error("an interrupted run declares the platform acceptable")
	}
	if r, _ := readVerifyReport(t, path); r.OK || !r.Interrupted {
		t.Errorf("report: ok %v, interrupted %v; want false and true", r.OK, r.Interrupted)
	}
}

func TestVerifyCmd_refusesBeforeAnyCheck(t *testing.T) {
	p := newVerifyPlatform(t)
	missing := filepath.Join(t.TempDir(), "absent", "recette.json")
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"report folder":   {[]string{"--cluster", "recette", "--report", missing}, "Erreur : --report : le dossier " + filepath.Dir(missing) + " n'existe pas\n"},
		"timeout":         {[]string{"--cluster", "recette", "--timeout", "0s"}, "Erreur : valeur de --timeout invalide « 0s » : durée positive attendue, par exemple 3m\n"},
		"model":           {[]string{"--cluster", "recette", "--model", " "}, "Erreur : valeur de --model invalide : nom de modèle attendu\n"},
		"unknown cluster": {[]string{"--cluster", "absent"}, "Erreur : aucune installation « absent » trouvée (lancez « jazo install »)"},
		"extra argument":  {[]string{"recette"}, "Erreur : argument inattendu : recette\n"},
	} {
		t.Run(name, func(t *testing.T) {
			out, errOut := p.h.fails(append([]string{"verify"}, tc.args...)...)
			if out != "" || !strings.HasPrefix(errOut, tc.want) {
				t.Errorf("stdout = %q, stderr = %q; want stderr starting with %q", out, errOut, tc.want)
			}
		})
	}
	if p.model != "" || p.journal.opened != 0 {
		t.Error("the platform was called by a refused command")
	}
}

// fullChecks are the checks --full adds, in order.
var fullChecks = []string{"leftovers", "tenant-create", "key-create", "key-call", "key-revoke", "tenant-delete"}

func TestVerifyCmd_fullRoundTrip(t *testing.T) {
	p := newVerifyPlatform(t)
	path := filepath.Join(t.TempDir(), "recette.json")
	out := p.h.ok("verify", "--cluster", "recette", "--full", "--report", path)

	for _, want := range []string{
		"OK      leftovers      aucun locataire verify-* laissé par une vérification précédente",
		"OK      tenant-create  locataire " + verifyTempTenant + " prêt en ", "(modèle chat-default, quota de 10000 jetons par mois)",
		"OK      key-create     clé verify-key émise en ",
		"OK      key-call       chat-default a répondu avec la clé temporaire du locataire " + verifyTempTenant,
		"OK      key-revoke     clé verify-key révoquée, refusée par l'API (HTTP 401) en ",
		"OK      tenant-delete  locataire " + verifyTempTenant + " supprimé en ",
		"21 contrôles, 0 avertissement, 0 échec, 1 ignoré",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if !strings.HasSuffix(out, "Plateforme recevable.\n") {
		t.Errorf("stdout does not end with the verdict:\n%s", out)
	}
	if strings.Contains(out, "Nettoyage") {
		t.Errorf("a cleanup is announced after a round trip that deleted its tenant:\n%s", out)
	}
	if p.tempCalls != 1 {
		t.Errorf("%d chat call(s) with the temporary key, want 1", p.tempCalls)
	}
	if left := p.tenants(); len(left) != 0 {
		t.Errorf("tenants left on the platform: %v", left)
	}

	r, raw := readVerifyReport(t, path)
	if !r.OK || r.Interrupted || len(r.Results) != 21 {
		t.Fatalf("report: ok %v, interrupted %v, %d results; want true, false, 21", r.OK, r.Interrupted, len(r.Results))
	}
	for i, name := range fullChecks {
		if got := r.Results[15+i]; got.Name != name || got.Level != "ok" {
			t.Errorf("report: result %d = %s %s, want %s ok", 15+i, got.Name, got.Level, name)
		}
	}
	for name, text := range map[string]string{"stdout": out, "report": raw} {
		if strings.Contains(text, verifyTempKey) || strings.Contains(text, verifyKey) {
			t.Errorf("the %s holds a key", name)
		}
	}
}

// Without --full, nothing is created: no product client is even built.
func TestVerifyCmd_readOnlyWithoutFull(t *testing.T) {
	p := newVerifyPlatform(t)
	p.h.ok("verify", "--cluster", "recette")
	if p.h.built != 0 || p.tempCalls != 0 || len(p.tenants()) != 0 {
		t.Errorf("product client built %d time(s), %d call(s) with a temporary key, tenants %v", p.h.built, p.tempCalls, p.tenants())
	}
}

// An interruption (Ctrl-C) ends the checks, not the cleanup: the temporary
// tenant is deleted on a context of its own.
func TestVerifyCmd_fullInterruptedCleansUp(t *testing.T) {
	p := newVerifyPlatform(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var during []string
	p.onTempCall = func() {
		during = p.tenants()
		cancel()
	}
	path := filepath.Join(t.TempDir(), "recette.json")
	out, errOut, err := p.h.runContext(ctx, "", "verify", "--cluster", "recette", "--full", "--report", path)
	if err == nil || errOut != "" {
		t.Fatalf("err = %v, stderr = %q; want the refusal and nothing on stderr\n%s", err, errOut, out)
	}
	if len(during) != 1 || during[0] != verifyTempTenant {
		t.Fatalf("tenants during the call = %v, want %s", during, verifyTempTenant)
	}
	for _, want := range []string{
		"OK      key-create ", "IGNORÉ  key-call ", "IGNORÉ  key-revoke ", "IGNORÉ  tenant-delete ",
		"Nettoyage : suppression du locataire temporaire " + verifyTempTenant + " (au plus 2 min) ; si elle est interrompue : jazo tenant delete " + verifyTempTenant + " --cluster recette",
		"Nettoyage : locataire " + verifyTempTenant + " supprimé",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if !strings.HasSuffix(out, "Plateforme non recevable : vérification interrompue.\n") {
		t.Errorf("stdout does not end with the verdict of an interrupted run:\n%s", out)
	}
	if left := p.tenants(); len(left) != 0 {
		t.Errorf("tenants left after the interruption: %v", left)
	}
	if r, raw := readVerifyReport(t, path); r.OK || !r.Interrupted || strings.Contains(raw, verifyTempKey) {
		t.Errorf("report: ok %v, interrupted %v; want false and true, and no key", r.OK, r.Interrupted)
	}
}

// The round trip tried the deletion and failed: it is not tried a second
// time, and what remains is named with the command that deletes it.
func TestVerifyCmd_fullNamesWhatRemains(t *testing.T) {
	p := newVerifyPlatform(t)
	p.h.tenantDeleteErr = errors.New("webhook indisponible")
	out := p.refused("verify", "--cluster", "recette", "--full")
	command := "jazo tenant delete " + verifyTempTenant + " --cluster recette"
	for _, want := range []string{
		"OK      key-revoke ",
		"ÉCHEC   tenant-delete  locataire " + verifyTempTenant + " non supprimé : suppression du locataire " + verifyTempTenant + " : webhook indisponible",
		"correction : le supprimer : " + command,
		"\nLe locataire " + verifyTempTenant + " reste sur la plateforme ; le supprimer : " + command + "\n",
		"21 contrôles, 0 avertissement, 1 échec, 1 ignoré",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Nettoyage") {
		t.Errorf("the deletion is tried a second time:\n%s", out)
	}
	if !strings.HasSuffix(out, "Plateforme non recevable : 1 contrôle(s) en échec.\n") {
		t.Errorf("stdout does not end with the verdict:\n%s", out)
	}
}

// The cleanup of an interrupted run fails too: the tenant is named.
func TestVerifyCmd_fullCleanupFails(t *testing.T) {
	p := newVerifyPlatform(t)
	p.h.tenantDeleteErr = errors.New("webhook indisponible")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p.onTempCall = cancel
	out, errOut, err := p.h.runContext(ctx, "", "verify", "--cluster", "recette", "--full")
	if err == nil || errOut != "" {
		t.Fatalf("err = %v, stderr = %q\n%s", err, errOut, out)
	}
	want := "Nettoyage impossible : suppression du locataire " + verifyTempTenant + " : webhook indisponible\n" +
		"Le locataire " + verifyTempTenant + " reste sur la plateforme ; le supprimer : jazo tenant delete " + verifyTempTenant + " --cluster recette\n"
	if !strings.Contains(out, want) {
		t.Errorf("stdout lacks %q:\n%s", want, out)
	}
}

// A tenant left by an earlier run is reported with its command, and the
// round trip is played all the same; the leftover is not deleted.
func TestVerifyCmd_fullReportsLeftover(t *testing.T) {
	p := newVerifyPlatform(t)
	old := &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "verify-0ld123"}}
	if err := p.h.c.C.Create(context.Background(), old); err != nil {
		t.Fatal(err)
	}
	out := p.h.ok("verify", "--cluster", "recette", "--full")
	for _, want := range []string{
		"AVERT   leftovers ", "jazo tenant delete verify-0ld123 --cluster recette",
		"tenant-delete  locataire " + verifyTempTenant + " supprimé en ",
		"21 contrôles, 1 avertissement, 0 échec, 1 ignoré", "Plateforme recevable.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if left := p.tenants(); len(left) != 1 || left[0] != "verify-0ld123" {
		t.Errorf("tenants = %v, want the leftover alone", left)
	}
}

// The cluster answers but no product client can be built: one failure, on
// leftovers, and nothing is created.
func TestVerifyCmd_fullWithoutProductClient(t *testing.T) {
	p := newVerifyPlatform(t)
	newProductClient = func(string) (*product.Client, error) { return nil, errors.New("schéma illisible") }
	out := p.refused("verify", "--cluster", "recette", "--full")
	for _, want := range []string{
		"ÉCHEC   leftovers      lecture des locataires impossible : connexion au cluster : schéma illisible",
		"IGNORÉ  tenant-create ", "IGNORÉ  tenant-delete ", "21 contrôles, 0 avertissement, 1 échec, 6 ignorés",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Nettoyage") || strings.Contains(out, "reste sur la plateforme") {
		t.Errorf("a cleanup is announced although nothing was created:\n%s", out)
	}
}

// Without a usable kubeconfig the round trip is skipped, not failed.
func TestVerifyCmd_fullWithoutCluster(t *testing.T) {
	p := newVerifyPlatform(t)
	newKubeClient = func(string) (*kube.Client, error) { return nil, context.Canceled }
	out := p.refused("verify", "--cluster", "recette", "--full")
	for _, name := range fullChecks {
		if !strings.Contains(out, "IGNORÉ  "+name) {
			t.Errorf("stdout lacks the skipped check %s:\n%s", name, out)
		}
	}
	if p.h.built != 0 || !strings.Contains(out, "Plateforme non recevable : 1 contrôle(s) en échec.") {
		t.Errorf("product client built %d time(s); stdout:\n%s", p.h.built, out)
	}
}

func TestVerifyCmd_fullTimeoutDefault(t *testing.T) {
	cmd, _, err := NewRootCmd("dev").Find([]string{"verify"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"verify-<suffixe>", "10 000 jetons", "Les entrées d'audit de ce locataire restent dans le", "Sans --full, rien n'est modifié"} {
		if !strings.Contains(cmd.Long, want) {
			t.Errorf("the help lacks %q", want)
		}
	}
	if usage := cmd.Flags().Lookup("timeout").Usage; !strings.Contains(usage, "6m par défaut avec --full") {
		t.Errorf("usage of --timeout = %q", usage)
	}
	if verifyFullTimeout != 6*time.Minute {
		t.Errorf("verifyFullTimeout = %s", verifyFullTimeout)
	}
}
