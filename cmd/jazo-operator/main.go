// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Command jazo-operator reconciles the jazo.ai product resources (Tenant,
// ApiKey, ModelDeployment) against LiteLLM, Keycloak and Prometheus.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.uber.org/zap/zapcore"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/catalog"
	"jazo.ai/platform/internal/fakedcgm"
	"jazo.ai/platform/internal/keycloak"
	"jazo.ai/platform/internal/litellm"
	"jazo.ai/platform/internal/operator"
	"jazo.ai/platform/internal/operator/modeldeployment"
	"jazo.ai/platform/internal/operator/tenant"
	"jazo.ai/platform/internal/promql"
)

// keycloakRealm is the realm holding the tenant groups.
const keycloakRealm = "jazo"

// version is set at build time (-X main.version), reported by the MCP server.
var version = "dev"

type flags struct {
	metricsAddr, probeAddr        string
	litellmURL, litellmKeyFile    string
	keycloakURL, keycloakAdminDir string
	prometheusURL                 string
	defaultRuntime                string
	clusterVarsFile               string
	catalogFile                   string
	llamaCppImage, curlImage      string
	vllmImage                     string
	mcpAddr, mcpTokenFile         string
	simulatedGPUShare             float64
	apiServiceAccount             string
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "fake-dcgm" {
		if err := runFakeDCGM(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "fake-dcgm:", err)
			os.Exit(1)
		}
		return
	}
	var f flags
	flag.StringVar(&f.metricsAddr, "metrics-bind-address", ":8080", "address of the metrics endpoint")
	flag.StringVar(&f.probeAddr, "health-probe-bind-address", ":8081", "address of the health probe endpoint")
	flag.StringVar(&f.litellmURL, "litellm-url", "", "base URL of the LiteLLM proxy")
	flag.StringVar(&f.litellmKeyFile, "litellm-key-file", "/var/run/secrets/jazo/litellm/LITELLM_MASTER_KEY", "file holding the LiteLLM master key")
	flag.StringVar(&f.keycloakURL, "keycloak-url", "", "base URL of Keycloak")
	flag.StringVar(&f.keycloakAdminDir, "keycloak-admin-file", "", "directory of the keycloak-admin Secret (files username and password)")
	flag.StringVar(&f.prometheusURL, "prometheus-url", "", "base URL of Prometheus")
	flag.StringVar(&f.defaultRuntime, "default-runtime", string(v1alpha1.RuntimeLlamaCPP), "runtime of a ModelDeployment that sets none (llamacpp or vllm)")
	flag.StringVar(&f.clusterVarsFile, "cluster-vars-file", "", "JSON file of the cluster variables (ConfigMap jazo-cluster-vars); when empty, the JAZO_* environment variables")
	flag.StringVar(&f.catalogFile, "catalog-file", "/etc/jazo/catalog.yaml", "model catalogue (platform-core/models/catalog.yaml), read once at start")
	flag.StringVar(&f.llamaCppImage, "llamacpp-image", modeldeployment.DefaultLlamaCppImage, "llama.cpp server image of the model workloads")
	flag.StringVar(&f.curlImage, "curl-image", modeldeployment.DefaultCurlImage, "image of the model download init container")
	flag.StringVar(&f.vllmImage, "vllm-image", modeldeployment.DefaultVLLMImage, "vLLM server image of the GPU model workloads")
	flag.StringVar(&f.mcpAddr, "mcp-bind-address", ":8090", "address of the read-only MCP server jazo-platform")
	flag.StringVar(&f.mcpTokenFile, "mcp-token-file", "", "file holding the bearer token of the MCP server; empty or missing disables it")
	flag.Float64Var(&f.simulatedGPUShare, "simulated-gpu-share", 0, "GPU share counted per ready replica of a model without GPU in jazo_modeldeployment_gpu_allocated (local profile: 0.5); 0 counts nothing")
	flag.StringVar(&f.apiServiceAccount, "api-service-account", "", "<namespace>/<name> of the ServiceAccount of jazo-api: it gets get on Secrets in each tenant namespace, to read the key it has just created; empty grants nothing")
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.JSONEncoder(), zap.Level(zapcore.InfoLevel)))
	log := ctrl.Log.WithName("setup")
	if err := run(f); err != nil {
		log.Error(err, "operator stopped")
		os.Exit(1)
	}
}

// runFakeDCGM serves the fake DCGM exporter of the local profile
// (internal/fakedcgm) with the operator image: `jazo-operator fake-dcgm --listen :9400`.
// The hostname label is the node name (NODE_NAME, set from the downward API),
// as the real exporter reports it.
func runFakeDCGM(args []string) error {
	fs := flag.NewFlagSet("fake-dcgm", flag.ContinueOnError)
	listen := fs.String("listen", ":9400", "address of the /metrics and /healthz endpoints")
	if err := fs.Parse(args); err != nil {
		return err
	}
	host := os.Getenv("NODE_NAME")
	if host == "" {
		host, _ = os.Hostname()
	}
	return fakedcgm.Serve(ctrl.SetupSignalHandler(), *listen, host)
}

func run(f flags) error {
	opts, err := options(f)
	if err != nil {
		return err
	}
	cfg, err := ctrl.GetConfig()
	if err != nil {
		return fmt.Errorf("kubernetes config: %w", err)
	}
	mgr, err := operator.NewManager(cfg, opts)
	if err != nil {
		return err
	}
	return mgr.Start(ctrl.SetupSignalHandler())
}

// options validates the flags and builds the real clients.
func options(f flags) (operator.Options, error) {
	if f.litellmURL == "" || f.keycloakURL == "" || f.prometheusURL == "" || f.keycloakAdminDir == "" {
		return operator.Options{}, errors.New("--litellm-url, --keycloak-url, --keycloak-admin-file and --prometheus-url are required")
	}
	rt := v1alpha1.Runtime(f.defaultRuntime)
	if rt != v1alpha1.RuntimeLlamaCPP && rt != v1alpha1.RuntimeVLLM {
		return operator.Options{}, fmt.Errorf("--default-runtime %q: want llamacpp or vllm", f.defaultRuntime)
	}
	if f.simulatedGPUShare < 0 || f.simulatedGPUShare > 1 {
		return operator.Options{}, fmt.Errorf("--simulated-gpu-share %v: want a value between 0 and 1", f.simulatedGPUShare)
	}
	if _, err := tenant.ParseServiceAccount(f.apiServiceAccount); err != nil {
		return operator.Options{}, err
	}
	key, err := readSecret(f.litellmKeyFile)
	if err != nil {
		return operator.Options{}, err
	}
	user, err := readSecret(filepath.Join(f.keycloakAdminDir, "username"))
	if err != nil {
		return operator.Options{}, err
	}
	password, err := readSecret(filepath.Join(f.keycloakAdminDir, "password"))
	if err != nil {
		return operator.Options{}, err
	}
	vars := varsFromEnv(os.Environ())
	if f.clusterVarsFile != "" {
		vars = map[string]string{}
		b, err := os.ReadFile(f.clusterVarsFile)
		if err != nil {
			return operator.Options{}, fmt.Errorf("read cluster variables: %w", err)
		}
		if err := json.Unmarshal(b, &vars); err != nil {
			return operator.Options{}, fmt.Errorf("parse cluster variables %s: %w", f.clusterVarsFile, err)
		}
	}
	cat, err := catalog.LoadFile(f.catalogFile)
	if err != nil {
		return operator.Options{}, err
	}
	mcpToken, err := optionalSecret(f.mcpTokenFile)
	if err != nil {
		return operator.Options{}, err
	}
	return operator.Options{
		MetricsAddr:       f.metricsAddr,
		ProbeAddr:         f.probeAddr,
		LiteLLM:           &litellm.Client{BaseURL: f.litellmURL, Key: key},
		Keycloak:          keycloak.NewClient(f.keycloakURL, keycloakRealm, user, password),
		Prometheus:        promql.NewClient(f.prometheusURL),
		DefaultRuntime:    rt,
		ClusterVars:       vars,
		Catalog:           cat,
		Images:            operator.Images{LlamaCpp: f.llamaCppImage, Curl: f.curlImage, VLLM: f.vllmImage},
		MCPToken:          mcpToken,
		MCPAddr:           f.mcpAddr,
		Version:           version,
		SimulatedGPUShare: f.simulatedGPUShare,
		APIServiceAccount: f.apiServiceAccount,
	}, nil
}

// varsFromEnv returns the cluster variables found in environ ("KEY=value"
// entries): those whose name starts with JAZO_, as the Deployment loads them
// from the jazo-cluster-vars ConfigMap with envFrom.
func varsFromEnv(environ []string) map[string]string {
	vars := map[string]string{}
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if ok && strings.HasPrefix(k, "JAZO_") {
			vars[k] = v
		}
	}
	return vars
}

// readSecret reads a mounted secret file and trims the surrounding whitespace.
func readSecret(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read secret: %w", err)
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return "", fmt.Errorf("secret file %s is empty", path)
	}
	return s, nil
}

// optionalSecret reads a mounted secret file that may be absent (optional
// Secret volume, cluster installed before the file existed): "" then.
func optionalSecret(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return readSecret(path)
}
