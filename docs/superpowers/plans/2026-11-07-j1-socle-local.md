# J1 — Socle local sur k3d : plan d'implémentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `jazo install --profile local` sur un Mac vierge (Docker Desktop) crée un cluster k3d avec Flux, cert-manager, Envoy Gateway, CloudNativePG, Keycloak, LiteLLM, kube-prometheus-stack et un modèle llama.cpp ; un `curl` avec la clé admin obtient une complétion ; le tout en moins de 15 minutes, reproduit en CI.

**Architecture:** Un binaire Go `jazo` qui embarque `platform-core/` (contenu GitOps), crée le cluster k3d et son registre, installe Flux, pousse `platform-core` comme artefact OCI dans le registre du cluster, crée les Secrets et un ConfigMap de variables, puis laisse Flux réconcilier quatre `Kustomization` chaînées (`infra-controllers` → `infra-configs` → `platform-data` → `platform-apps` → `models`). Les valeurs par cluster (domaine, port, profil) entrent par `postBuild.substituteFrom`. Aucun opérateur ni CRD `jazo.ai` en J1 : le modèle et l'alias `chat-default` sont des manifestes statiques, l'opérateur arrive en J2.

**Tech Stack:** Go (dernier stable Homebrew, ≥ 1.25), cobra, client-go (server-side apply), `github.com/fluxcd/pkg/oci/client` ; k3d v5.9.0 ; Flux v2.10.0 ; cert-manager v1.21.3 ; Envoy Gateway v1.10.0 (Gateway API) ; CloudNativePG v1.30.1 ; Keycloak 26.8.2 (opérateur officiel) ; LiteLLM v1.108.2 (chart OCI officiel) ; kube-prometheus-stack ; llama.cpp `ghcr.io/ggml-org/llama.cpp:server` (multi-arch) ; GitHub Actions.

**Spec:** `docs/superpowers/specs/2026-11-07-jazo-platform-design.md` (sections 2, 4, 5.1, 5.2, 5.6, 5.10, 5.11, 5.12, jalon J1).

## Global Constraints

- Code, identifiants, commits en anglais ; messages du CLI, README et ADR en français.
- Un seul module Go à la racine : `jazo.ai/platform`. Un seul binaire : `cmd/jazo`.
- Toute `HelmRelease` a `spec.chart.spec.version` exact (pas de plage, pas de vide) ; toute image sans tag `latest`. Les versions retenues sont consignées dans `platform-core/VERSIONS.md`.
- Pas d'ingress-nginx. Entrée HTTP = Envoy Gateway + Gateway API.
- Aucun appel sortant à l'exécution sauf si `allowInternet: true` (défaut du profil `local`) : le seul téléchargement hors images est le GGUF du modèle, gardé par cette variable.
- Doit tourner sur Apple Silicon (arm64) et sur `ubuntu-latest` (amd64) : toute image choisie publie `linux/arm64` et `linux/amd64` (vérifier avec `docker buildx imagetools inspect`).
- `jazo install` est idempotent : relancé sur un cluster existant, il ne recrée rien et ne change aucun secret.
- Rien dans [ouvert] n'importe de [fermé] ; en J1 tout est [ouvert].
- Conventional commits ; un ADR court dans `docs/adr/` par choix structurant.
- Objectif de temps : `jazo install --profile local` < 15 min sur un Mac avec Docker Desktop à 8 Go et une connexion correcte ; le temps écoulé est imprimé.

## Review Focus

1. **Relance de `jazo install` sur un cluster existant** : doit terminer sans erreur et sans régénérer la clé maître LiteLLM (sinon toutes les clés émises sont invalidées). Test ajouté en Tâche 11 (`TestEnsure_keeps_existing_secret`) et en Tâche 13 (second run en e2e).
2. **Docker Desktop sous-dimensionné** (mémoire < 8 Gio) : l'installation reste bloquée avec des pods `Pending` sans message. Préflight refuse avec la consigne de réglage. Test en Tâche 3 (`TestDockerMemory_below_8Gi_fails`).
3. **Ports 8080/8443 déjà pris** : k3d échoue de façon obscure. Préflight le dit avant. Test en Tâche 3 (`TestPortFree_reports_busy_port`).
4. **`allowInternet: false` sans miroir** en profil local : l'init container du modèle doit échouer immédiatement avec un message clair, et `jazo install` doit remonter ce message plutôt qu'expirer en silence. Tests en Tâche 9 (manifeste) et Tâche 6 (`TestWaitReady_surfaces_failing_resource`).
5. **Échec de réconciliation Flux** (chart introuvable, valeurs invalides) : `WaitReady` doit sortir tôt avec le nom de la ressource et son message, pas attendre le timeout. Test en Tâche 6 (`TestWaitReady_stalled_helmrelease_returns_early`).

---

## Arborescence produite par J1

```
IAOrchestrator/
├── go.mod                         module jazo.ai/platform
├── embed.go                       package platform : `//go:embed all:platform-core` → `var PlatformCore embed.FS`
├── Makefile                       build, test, lint, e2e, kustomize-check
├── .golangci.yml
├── .github/workflows/ci.yml
├── cmd/jazo/main.go
├── internal/
│   ├── cli/                       root.go, version.go, preflight.go, install.go, status.go
│   ├── config/                    config.go (schéma jazo.yaml, défauts, validation)
│   ├── execx/                     runner.go (interface Runner + implémentation os/exec + fake de test)
│   ├── preflight/                 checks.go, docker.go, ports.go, disk.go
│   ├── k3d/                       k3d.go (registre, cluster, kubeconfig)
│   ├── kube/                      client.go, apply.go, wait.go
│   ├── flux/                      install.go, bootstrap.go, wait.go, manifests/install-v2.10.0.yaml
│   ├── artifact/                  stage.go, push.go
│   ├── secrets/                   secrets.go
│   ├── litellm/                   client.go
│   ├── state/                     state.go
│   └── installer/                 installer.go (orchestration), steps_test.go
├── platform-core/
│   ├── VERSIONS.md
│   ├── clusters/local/            kustomization.yaml, infra-controllers.yaml, infra-configs.yaml, platform-data.yaml, platform-apps.yaml, models.yaml
│   ├── infrastructure/
│   │   ├── controllers/           namespaces.yaml, helmrepositories.yaml, cert-manager.yaml, envoy-gateway.yaml, cnpg.yaml, keycloak-operator/ (YAML officiels vendorés), kustomization.yaml
│   │   └── configs/               ca.yaml (Issuer selfsigned, Certificate CA, ClusterIssuer), gateway.yaml, http-redirect.yaml, kustomization.yaml
│   ├── components/
│   │   ├── data/                  litellm-db.yaml, keycloak-db.yaml, kustomization.yaml
│   │   ├── keycloak/              keycloak.yaml, realm-jazo.yaml, httproute.yaml
│   │   ├── litellm/               helmrelease.yaml, config.yaml (ConfigMap), httproute.yaml
│   │   ├── monitoring/            kube-prometheus-stack.yaml, servicemonitors.yaml, httproute.yaml
│   │   └── kustomization.yaml
│   └── models/
│       ├── catalog.yaml
│       └── local/                 llamacpp-qwen2-5-0-5b.yaml, kustomization.yaml
├── test/
│   ├── policy/                    versions_test.go, catalog_sync_test.go (tests Go sur les manifestes)
│   └── e2e/                       jazo.yaml, e2e_test.go (tag `e2e`)
└── docs/adr/                      0001-envoy-gateway.md, 0002-oci-artifact-state.md, 0003-litellm-metrics.md
```

Namespaces : `flux-system`, `cert-manager`, `envoy-gateway-system`, `cnpg-system`, `jazo-auth`, `jazo-gateway`, `jazo-monitoring`, `jazo-models`.

Noms d'hôtes (profil local, `JAZO_DOMAIN=127.0.0.1.sslip.io`, `JAZO_HTTPS_PORT=8443`) : `api.<domain>` → LiteLLM, `auth.<domain>` → Keycloak, `grafana.<domain>` → Grafana.

---

### Task 1: Outillage, module Go, binaire `jazo version`, CI de base

**Files:**
- Create: `go.mod`, `cmd/jazo/main.go`, `internal/cli/root.go`, `internal/cli/version.go`, `internal/cli/version_test.go`, `Makefile`, `.golangci.yml`, `.github/workflows/ci.yml`, `embed.go`, `platform-core/.keep`
- Modify: `.gitignore` (ajouter `bin/`, `dist/`)

**Interfaces:**
- Produces: `cli.NewRootCmd(version string) *cobra.Command` ; `platform.PlatformCore embed.FS` (package `platform`, racine du module) ; `make build` → `bin/jazo` ; `make test`, `make lint`.

- [ ] **Step 1: Installer l'outillage** : `brew install go k3d fluxcd/tap/flux kustomize golangci-lint` puis `open -a Docker` ; attendre que `docker info` réponde. Dans Docker Desktop → Settings → Resources : mémoire ≥ 8 Go, disque ≥ 40 Go.

Run: `go version && k3d version && flux version --client && kustomize version && docker info --format '{{.MemTotal}}'`
Expected: quatre versions affichées, et un nombre ≥ 8589934592.

- [ ] **Step 2: Écrire le test** `internal/cli/version_test.go` : `TestVersionCommand_printsVersion` exécute `NewRootCmd("1.2.3")` avec args `["version"]` et un buffer de sortie ; assert sortie == `"jazo 1.2.3\n"`.

- [ ] **Step 3: Lancer le test, vérifier l'échec** : `go test ./internal/cli/...` → FAIL (package absent).

- [ ] **Step 4: Créer le module** : `go mod init jazo.ai/platform` ; `cmd/jazo/main.go` appelle `cli.NewRootCmd(version)` avec `var version = "dev"` surchargée par `-ldflags "-X main.version=..."` ; `root.go` : commande `jazo` (Use `jazo`, Short en français : « Plateforme d'orchestration IA souveraine ») ; `version.go` : sous-commande `version`. `embed.go` à la racine : `package platform` + `//go:embed all:platform-core` + `var PlatformCore embed.FS`.

- [ ] **Step 5: Lancer le test, vérifier le succès** : `go test ./internal/cli/...` → PASS.

- [ ] **Step 6: Makefile et lint** : cibles `build` (`go build -ldflags "-X main.version=$(git describe --tags --always --dirty)" -o bin/jazo ./cmd/jazo`), `test` (`go test ./...`), `lint` (`golangci-lint run`), `kustomize-check` (boucle `kubectl kustomize` sur chaque chemin de `platform-core/clusters/local/*.yaml`, remplie en Tâche 8), `e2e` (Tâche 13). `.golangci.yml` : `errcheck, govet, staticcheck, gofmt, goimports, revive`.

- [ ] **Step 7: CI** : `.github/workflows/ci.yml` avec un job `test` (ubuntu-latest : setup-go depuis `go.mod`, `make lint`, `make test`, `make build`) ; le job `e2e` est ajouté en Tâche 13.

Run: `make build && ./bin/jazo version && make lint`
Expected: `jazo <sha>`, lint sans erreur.

- [ ] **Step 8: Commit** : `git add -A && git commit -m "feat(cli): bootstrap Go module, jazo version command, CI"`

---

### Task 2: Configuration `jazo.yaml`

**Files:**
- Create: `internal/config/config.go`, `internal/config/config_test.go`, `test/e2e/jazo.yaml`

**Interfaces:**
- Produces:
  ```go
  type Profile string            // ProfileLocal = "local", ProfileCloud = "cloud", ProfileOnprem = "onprem"
  type Config struct {
      Name          string  `yaml:"name"`           // défaut "jazo"
      Profile       Profile `yaml:"profile"`
      Domain        string  `yaml:"domain"`         // défaut local "127.0.0.1.sslip.io"
      AllowInternet bool    `yaml:"allowInternet"`  // défaut local true
      Ports         Ports   `yaml:"ports"`          // HTTP 8080, HTTPS 8443
      Registry      Registry `yaml:"registry"`      // Name "jazo-registry", Port 5111
      PlatformCore  PlatformCore `yaml:"platformCore"` // Version "" = version du binaire ; Dir "" = contenu embarqué
  }
  func Default(p Profile) *Config
  func Load(path string) (*Config, error)   // Default(profile du fichier) puis surcharge par le fichier, puis Validate
  func (c *Config) Validate() error
  func (c *Config) BaseURL(host string) string // "https://" + host + "." + Domain + ":" + HTTPS, ex. BaseURL("api")
  ```

- [ ] **Step 1: Écrire les tests** `config_test.go` :
  - `TestLoad_appliesLocalDefaults` : fichier `profile: local` seul → Name `jazo`, Domain `127.0.0.1.sslip.io`, AllowInternet true, Ports 8080/8443, Registry `jazo-registry`/5111.
  - `TestLoad_rejectsUnknownProfile` : `profile: gpu` → erreur contenant `profil inconnu`.
  - `TestLoad_rejectsCloudInJ1` : `profile: cloud` → erreur contenant `non pris en charge en J1` (les profils `cloud` et `onprem` passent `Validate` seulement à partir de J2).
  - `TestValidate_rejectsBadDomain` : Domain `Api_Host` → erreur ; Domain `Nom` en majuscules → erreur (on exige `^[a-z0-9.-]+$`).
  - `TestBaseURL` : Default(local).BaseURL("api") == `https://api.127.0.0.1.sslip.io:8443`.

- [ ] **Step 2: Lancer, vérifier l'échec** : `go test ./internal/config/...` → FAIL.

- [ ] **Step 3: Implémenter** `config.go` (yaml.v3, `KnownFields(true)` pour refuser les clés inconnues).

- [ ] **Step 4: Lancer, vérifier le succès** : PASS.

- [ ] **Step 5: Écrire** `test/e2e/jazo.yaml` : `name: jazo-e2e`, `profile: local`, `allowInternet: true` (le reste par défaut).

- [ ] **Step 6: Commit** : `git commit -m "feat(config): jazo.yaml schema with local defaults and validation"`

---

### Task 3: Préflight

**Files:**
- Create: `internal/execx/runner.go`, `internal/execx/fake.go`, `internal/preflight/checks.go`, `internal/preflight/docker.go`, `internal/preflight/ports.go`, `internal/preflight/disk.go`, `internal/preflight/checks_test.go`, `internal/cli/preflight.go`

**Interfaces:**
- Produces:
  ```go
  // execx
  type Runner interface { Run(ctx context.Context, name string, args ...string) (stdout string, stderr string, err error) }
  func NewRunner() Runner
  type Fake struct { Calls [][]string; Responses map[string]FakeResponse } // clé = name + " " + strings.Join(args, " ")
  // preflight
  type Result struct { Name string; OK bool; Message string; Fix string }
  type Check func(ctx context.Context) Result
  func Checks(cfg *config.Config, r execx.Runner, listen func(network, addr string) (net.Listener, error)) []Check
  func RunAll(ctx context.Context, checks []Check) (results []Result, ok bool)
  func Render(w io.Writer, results []Result) // tableau : ✔/✘, nom, message, et la consigne Fix sur les échecs
  ```
- Checks pour `local` : `docker-daemon` (`docker info --format '{{json .}}'` ; échec si erreur), `docker-memory` (`MemTotal` ≥ 8 Gio ; Fix : « Docker Desktop → Settings → Resources → Memory ≥ 8 Go »), `docker-arch` (informatif : affiche `Architecture`), `k3d-version` (`k3d version` ; exige ≥ 5.6.0), `port-http`/`port-https` (bind `127.0.0.1:<port>` puis fermeture), `disk-free` (≥ 20 Gio sur `$HOME` via `syscall.Statfs`), `internet` (si `AllowInternet` : `HEAD https://huggingface.co` avec timeout 5 s ; sinon ignoré).

- [ ] **Step 1: Écrire les tests** `checks_test.go` avec `execx.Fake` :
  - `TestDockerDaemon_down_fails` : réponse err → Result.OK false, Fix contient `open -a Docker`.
  - `TestDockerMemory_below_8Gi_fails` : `MemTotal: 4294967296` → OK false, Fix contient `8 Go`.
  - `TestDockerMemory_at_8Gi_passes`.
  - `TestK3dVersion_tooOld_fails` : `k3d version v5.4.0` → OK false.
  - `TestPortFree_reports_busy_port` : `listen` factice renvoie `EADDRINUSE` pour 8443 → OK false, Message contient `8443`.
  - `TestRunAll_okOnlyWhenAllPass`.

- [ ] **Step 2: Lancer, vérifier l'échec**. **Step 3: Implémenter** (`execx.NewRunner` = `exec.CommandContext`). **Step 4: PASS.**

- [ ] **Step 5: Commande** `jazo preflight [--config jazo.yaml] [--profile local]` : charge la config (fichier ou `Default`), `RunAll`, `Render`, code de sortie 1 si `!ok`.

Run: `./bin/jazo preflight --profile local`
Expected: tableau avec toutes les lignes ✔ (Docker démarré, ports libres).

- [ ] **Step 6: Commit** : `git commit -m "feat(preflight): docker, k3d, ports, disk and internet checks"`

---

### Task 4: Pilotage de k3d

**Files:**
- Create: `internal/k3d/k3d.go`, `internal/k3d/k3d_test.go`

**Interfaces:**
- Produces:
  ```go
  type Client struct { R execx.Runner }
  type ClusterOptions struct { RegistryName string; HTTPPort, HTTPSPort int }
  func (c *Client) RegistryExists(ctx, name string) (bool, error)  // `k3d registry list -o json`, nom = "k3d-"+name
  func (c *Client) CreateRegistry(ctx, name string, port int) error // `k3d registry create <name> --port <port>`
  func (c *Client) ClusterExists(ctx, name string) (bool, error)   // `k3d cluster list -o json`
  func (c *Client) CreateCluster(ctx, name string, o ClusterOptions) error
  func (c *Client) WriteKubeconfig(ctx, name, path string) error    // `k3d kubeconfig get <name>` → fichier 0600
  func RegistryInClusterHost(name string) string                    // "k3d-" + name + ":5000"
  func RegistryHostAddr(port int) string                            // "localhost:" + port
  ```
- Arguments exacts de `CreateCluster` : `k3d cluster create <name> --registry-use k3d-<registry>:5000 -p <http>:80@loadbalancer -p <https>:443@loadbalancer --k3s-arg --disable=traefik@server:* --wait --timeout 5m`.

- [ ] **Step 1: Tests** avec `execx.Fake` : `TestCreateCluster_args` (assert la liste d'arguments ci-dessus, mot pour mot) ; `TestRegistryExists_parsesList` (JSON contenant `k3d-jazo-registry` → true) ; `TestClusterExists_false_whenAbsent`.
- [ ] **Step 2: Échec.** **Step 3: Implémenter.** **Step 4: PASS.**
- [ ] **Step 5: Vérification manuelle** : un petit `main` jetable ou `go run` n'est pas nécessaire ; on valide en Tâche 12. Si l'implémenteur veut vérifier tôt : `k3d registry create jazo-registry --port 5111 && k3d cluster create jazo --registry-use k3d-jazo-registry:5000 -p 8080:80@loadbalancer -p 8443:443@loadbalancer --k3s-arg "--disable=traefik@server:*" --wait` puis `k3d cluster delete jazo && k3d registry delete k3d-jazo-registry`. Noter dans `docs/adr/0002-oci-artifact-state.md` (Tâche 7) que le registre est joignable depuis le cluster sous `k3d-jazo-registry:5000` et depuis l'hôte sous `localhost:5111`.
- [ ] **Step 6: Commit** : `git commit -m "feat(k3d): registry and cluster lifecycle wrappers"`

---

### Task 5: Client Kubernetes (server-side apply, attentes)

**Files:**
- Create: `internal/kube/client.go`, `internal/kube/apply.go`, `internal/kube/wait.go`, `internal/kube/apply_test.go`, `internal/kube/wait_test.go`

**Interfaces:**
- Produces:
  ```go
  type Client struct { Dynamic dynamic.Interface; Typed kubernetes.Interface; Mapper meta.RESTMapper; Discovery discovery.DiscoveryInterface }
  func NewClient(kubeconfigPath string) (*Client, error)
  type Applied struct { GVK schema.GroupVersionKind; Namespace, Name string }
  func (c *Client) ApplyYAML(ctx, manifests []byte) ([]Applied, error) // multi-doc, SSA, FieldManager "jazo", Force true ; CRDs appliqués d'abord puis mapper réinitialisé
  func (c *Client) EnsureNamespace(ctx, name string) error
  func (c *Client) EnsureSecret(ctx, ns, name string, data map[string][]byte) (existing map[string][]byte, created bool, err error) // ne modifie jamais un Secret existant ; renvoie son contenu
  func (c *Client) EnsureConfigMap(ctx, ns, name string, data map[string]string) error // SSA (écrase)
  func (c *Client) WaitDeploymentsAvailable(ctx, ns string, names []string, timeout time.Duration) error
  func (c *Client) ReadSecretKey(ctx, ns, name, key string) ([]byte, error)
  ```

- [ ] **Step 1: Tests** (`fake` dynamic + typed clients de client-go) : `TestApplyYAML_appliesEachDocument` (3 docs → 3 Applied, un CRD en premier) ; `TestEnsureSecret_doesNotOverwrite` (secret existant avec `k: old` → `created=false`, `existing["k"]=="old"`, valeur inchangée) ; `TestWaitDeploymentsAvailable_timesOutWithName` (erreur contient le nom du Deployment non disponible).
- [ ] **Step 2: Échec. Step 3: Implémenter. Step 4: PASS.**
- [ ] **Step 5: Commit** : `git commit -m "feat(kube): client with server-side apply and readiness helpers"`

---

### Task 6: Flux : installation, bootstrap OCI, attente de réconciliation

**Files:**
- Create: `internal/flux/manifests/install-v2.10.0.yaml` (téléchargé une fois : `curl -sSL -o internal/flux/manifests/install-v2.10.0.yaml https://github.com/fluxcd/flux2/releases/download/v2.10.0/install.yaml`), `internal/flux/install.go`, `internal/flux/bootstrap.go`, `internal/flux/wait.go`, `internal/flux/flux_test.go`, `internal/flux/testdata/bootstrap.golden.yaml`

**Interfaces:**
- Produces:
  ```go
  const Version = "v2.10.0"
  const ManifestSHA256 = "<relevé après téléchargement>"
  func Install(ctx, c *kube.Client, out io.Writer) error // ApplyYAML du manifeste embarqué, puis WaitDeploymentsAvailable flux-system {source-controller, kustomize-controller, helm-controller, notification-controller} 3 min
  type Source struct { URL string; Tag string; Insecure bool; Path string } // URL "oci://k3d-jazo-registry:5000/jazo/platform-core", Path "./clusters/local"
  func BootstrapManifests(s Source) ([]byte, error) // OCIRepository flux-system/jazo-platform-core (interval 1m, ref.tag, insecure) + Kustomization flux-system/jazo-root (sourceRef OCIRepository, path, prune true, interval 1m, timeout 10m, wait false)
  func Bootstrap(ctx, c *kube.Client, s Source) error
  type Status struct { Kind, Namespace, Name string; Ready bool; Reason, Message string; Stalled bool }
  func ListStatuses(ctx, c *kube.Client) ([]Status, error) // toutes les Kustomization (kustomize.toolkit.fluxcd.io/v1) et HelmRelease (helm.toolkit.fluxcd.io/v2)
  func WaitReady(ctx, c *kube.Client, timeout time.Duration, onUpdate func([]Status)) error // poll 5 s ; succès quand tout est Ready ; retour anticipé avec erreur si une ressource a Stalled=True ou Ready=False avec Reason ∉ {Progressing, DependencyNotReady, ReconciliationSucceeded, Unknown} depuis plus de 60 s ; l'erreur cite Kind/Namespace/Name et Message
  ```

- [ ] **Step 1: Tests** : `TestManifestChecksum` (sha256 du fichier embarqué == `ManifestSHA256`) ; `TestBootstrapManifests_golden` (compare à `testdata/bootstrap.golden.yaml`) ; `TestWaitReady_stalled_helmrelease_returns_early` (fake dynamic : une HelmRelease `Stalled=True, Message="chart not found"` → erreur en < 10 s de temps simulé contenant `chart not found`) ; `TestWaitReady_surfaces_failing_resource` (Ready=False Reason=`BuildFailed` → erreur contient `BuildFailed` et le nom) ; `TestWaitReady_succeeds_whenAllReady`.
- [ ] **Step 2: Échec. Step 3: Implémenter** (horloge injectable pour les tests). **Step 4: PASS.**
- [ ] **Step 5: Commit** : `git commit -m "feat(flux): embedded install manifest, OCI bootstrap, readiness wait"`

---

### Task 7: Artefact OCI de `platform-core`

**Files:**
- Create: `internal/artifact/stage.go`, `internal/artifact/push.go`, `internal/artifact/artifact_test.go`, `internal/artifact/push_integration_test.go` (tag `integration`), `docs/adr/0002-oci-artifact-state.md`

**Interfaces:**
- Produces:
  ```go
  func Stage(src fs.FS, root string, dst string) (int, error) // copie l'arbre `root` ("platform-core") de src vers dst ; renvoie le nombre de fichiers ; si cfg.PlatformCore.Dir != "" l'appelant passe os.DirFS(dir) et root "."
  type Meta struct { Source, Revision string }
  func Push(ctx, dir, ref string, m Meta) (digest string, err error) // ref "localhost:5111/jazo/platform-core:<tag>" ; client fluxcd/pkg/oci avec option plain-HTTP ; renvoie "<ref>@sha256:…"
  ```
- Tag de l'artefact : `cfg.PlatformCore.Version` ou, à défaut, la version du binaire (`dev` → `dev-<unix timestamp>` pour forcer Flux à re-tirer en développement).

- [ ] **Step 1: Tests** : `TestStage_copiesTree` (fs.FS en mémoire avec 3 fichiers dont un `.sops.yaml` → 3 fichiers copiés, contenus identiques) ; `TestPush_integration` (tag `integration` : démarre `docker run -d -p 0:5000 registry:2`, pousse un dossier, vérifie `GET /v2/jazo/platform-core/tags/list` contient le tag).
- [ ] **Step 2: Échec. Step 3: Implémenter** (vérifier la signature exacte de `client.Push` dans la version de `github.com/fluxcd/pkg/oci` retenue : elle a changé entre versions). **Step 4: PASS** (`go test ./internal/artifact/...` et `go test -tags integration ./internal/artifact/...` avec Docker démarré).
- [ ] **Step 5: ADR** `docs/adr/0002-oci-artifact-state.md` : décision (état désiré en artefact OCI, pas de Git chez le client), noms du registre (`k3d-jazo-registry:5000` en cluster, `localhost:5111` sur l'hôte), format de tag.
- [ ] **Step 6: Commit** : `git commit -m "feat(artifact): stage embedded platform-core and push as Flux OCI artifact"`

---

### Task 8: `platform-core` — couche infrastructure (namespaces, cert-manager, Envoy Gateway, CloudNativePG, opérateur Keycloak, CA et Gateway)

**Files:**
- Create: `platform-core/VERSIONS.md`, `platform-core/clusters/local/{kustomization.yaml,infra-controllers.yaml,infra-configs.yaml}`, `platform-core/infrastructure/controllers/{kustomization.yaml,namespaces.yaml,helmrepositories.yaml,cert-manager.yaml,envoy-gateway.yaml,cnpg.yaml}`, `platform-core/infrastructure/controllers/keycloak-operator/{kustomization.yaml,crds.yaml,operator.yaml}`, `platform-core/infrastructure/configs/{kustomization.yaml,ca.yaml,gateway.yaml,http-redirect.yaml}`, `test/policy/versions_test.go`, `docs/adr/0001-envoy-gateway.md`
- Modify: `Makefile` (cible `kustomize-check`)

**Interfaces:**
- Consumes: variables `${JAZO_DOMAIN}`, `${JAZO_HTTPS_PORT}`, `${JAZO_PROFILE}`, `${JAZO_CLUSTER_NAME}`, `${JAZO_ALLOW_INTERNET}` depuis le ConfigMap `flux-system/jazo-cluster-vars` (créé en Tâche 11).
- Produces: `ClusterIssuer` `jazo-local-ca` ; `Gateway` `jazo-gateway/jazo` avec listener `https` (port 443, hostname `*.${JAZO_DOMAIN}`, TLS terminate, secret `jazo-wildcard-tls` émis par cert-manager via l'annotation `cert-manager.io/cluster-issuer: jazo-local-ca`) et listener `http` (port 80) ; `HTTPRoute` `http-redirect` (80 → 301 https) ; `HelmRepository` `jetstack`, `cnpg`, `prometheus-community` (https) et `envoy-gateway`, `litellm` (type `oci`) dans `flux-system` ; namespaces listés en tête de plan.

- [ ] **Step 1: Test de politique** `test/policy/versions_test.go` : `TestHelmReleases_pinExactVersion` parcourt `platform-core/` (via `platform.PlatformCore`), décode chaque `HelmRelease` et exige `spec.chart.spec.version` qui matche `^v?\d+\.\d+\.\d+$` ; `TestImages_noLatestTag` : aucun `image:` se terminant par `:latest` ou sans tag.
- [ ] **Step 2: Lancer** → FAIL (aucun manifeste).
- [ ] **Step 3: Écrire les manifestes.** Décisions fixées :
  - `clusters/local/kustomization.yaml` liste les quatre fichiers de `Kustomization` Flux ; chacune : `sourceRef OCIRepository jazo-platform-core`, `interval 1m`, `prune true`, `postBuild.substituteFrom: [{kind: ConfigMap, name: jazo-cluster-vars}]`. `infra-controllers` : `path ./infrastructure/controllers`, `wait true`, `timeout 5m`. `infra-configs` : `path ./infrastructure/configs`, `dependsOn infra-controllers`, `wait true`.
  - cert-manager : chart `cert-manager` (repo jetstack) version `v1.21.3`, values `crds.enabled: true`, `config.apiVersion: controller.config.cert-manager.io/v1alpha1`, `config.kind: ControllerConfiguration`, `config.enableGatewayAPI: true`.
  - Envoy Gateway : chart `oci://docker.io/envoyproxy/gateway-helm` version `v1.10.0`, namespace `envoy-gateway-system` ; vérifier que le chart installe les CRD Gateway API (sinon les vendorer dans `controllers/gateway-api-crds.yaml`) ; `GatewayClass` `jazo` avec `controllerName gateway.envoyproxy.io/gatewayclass-controller`.
  - CloudNativePG : chart `cloudnative-pg` (repo cnpg), version de chart correspondant à l'opérateur `1.30.1`, namespace `cnpg-system`.
  - Opérateur Keycloak : YAML officiels de la release 26.8.2 (`keycloaks.k8s.keycloak.org-v1.yml`, `keycloakrealmimports.k8s.keycloak.org-v1.yml`, `kubernetes.yml`) vendorés tels quels, `kustomization.yaml` avec `namespace: jazo-auth`.
  - `configs/ca.yaml` : `Issuer` `selfsigned` (cert-manager ns) → `Certificate` `jazo-local-ca` (isCA, secret `jazo-local-ca`, commonName `JAZO Local CA`) → `ClusterIssuer` `jazo-local-ca` (ca.secretName).
  - `VERSIONS.md` : tableau brique / chart / version de chart / version d'app / image(s) et digests (digests en J4).
- [ ] **Step 4: Vérifier** : `make kustomize-check` (chaque `path` des Kustomizations se rend avec `kubectl kustomize`) ; `go test ./test/policy/...` → PASS.
- [ ] **Step 5: ADR** `docs/adr/0001-envoy-gateway.md` : ingress-nginx retiré en mars 2026 (lien kubernetes.io), choix Envoy Gateway + Gateway API, conséquences (HTTPRoute partout, cert-manager en mode Gateway API).
- [ ] **Step 6: Commit** : `git commit -m "feat(platform-core): infrastructure layer with cert-manager, Envoy Gateway, CNPG, Keycloak operator"`

---

### Task 9: `platform-core` — données, Keycloak, LiteLLM, modèle llama.cpp

**Files:**
- Create: `platform-core/clusters/local/{platform-data.yaml,platform-apps.yaml,models.yaml}`, `platform-core/components/data/{kustomization.yaml,litellm-db.yaml,keycloak-db.yaml}`, `platform-core/components/keycloak/{keycloak.yaml,realm-jazo.yaml,httproute.yaml}`, `platform-core/components/litellm/{helmrelease.yaml,config.yaml,httproute.yaml}`, `platform-core/components/kustomization.yaml`, `platform-core/models/catalog.yaml`, `platform-core/models/local/{kustomization.yaml,llamacpp-qwen2-5-0-5b.yaml}`, `test/policy/catalog_sync_test.go`

**Interfaces:**
- Consumes: Secrets créés par le CLI (Tâche 11) : `jazo-gateway/litellm-secrets` (`LITELLM_MASTER_KEY`, `LITELLM_SALT_KEY`), `jazo-auth/keycloak-admin` (`username`, `password`), `jazo-auth/grafana-oidc-client` et `jazo-monitoring/grafana-oidc-client` (`client-secret`, même valeur).
- Produces: service LiteLLM `jazo-gateway/litellm:4000` exposé sur `api.${JAZO_DOMAIN}` ; Keycloak sur `auth.${JAZO_DOMAIN}` avec realm `jazo` et client OIDC `grafana` ; modèle `qwen2.5-0.5b-instruct` et alias `chat-default` servis par LiteLLM.

- [ ] **Step 1: Test de synchronisation** `test/policy/catalog_sync_test.go` : `TestLocalModelManifest_matchesCatalog` lit `models/catalog.yaml` (entrée `qwen2.5-0.5b-instruct`) et `models/local/llamacpp-qwen2-5-0-5b.yaml`, et exige que l'URL et le sha256 de l'init container soient identiques à ceux du catalogue.
- [ ] **Step 2: Lancer** → FAIL.
- [ ] **Step 3: Écrire les manifestes.** Décisions fixées :
  - `platform-data` : `path ./components/data`, `dependsOn infra-configs`, `wait true`, `timeout 10m` (le kstatus de Flux attend la condition Ready des `Cluster` CNPG). Deux `Cluster` CNPG : `jazo-gateway/litellm-db` et `jazo-auth/keycloak-db`, `instances: 1`, `storage.size: 2Gi`, image CNPG PostgreSQL 17. CNPG crée les Secrets `<name>-app` (clés `username`, `password`, `dbname`, `host`, `port`, `uri`).
  - `platform-apps` : `path ./components`, `dependsOn platform-data`, `wait true`, `timeout 15m`.
  - Keycloak : `Keycloak` CR `jazo-auth/keycloak`, `instances: 1`, `db.vendor postgres`, `db.host keycloak-db-rw`, `db.usernameSecret/passwordSecret` → `keycloak-db-app`, `hostname.hostname: https://auth.${JAZO_DOMAIN}:${JAZO_HTTPS_PORT}`, `hostname.backchannelDynamic: true`, `http.httpEnabled: true` (TLS terminé par la gateway), `proxy.headers: xforwarded`, `bootstrapAdmin.user.secret: keycloak-admin`. `KeycloakRealmImport` realm `jazo` : client `grafana` (confidential, secret depuis `grafana-oidc-client` via `placeholders`), redirect `https://grafana.${JAZO_DOMAIN}:${JAZO_HTTPS_PORT}/login/generic_oauth`, groupe `platform-admins`, mapper `groups` dans le token. `HTTPRoute` `auth` → `keycloak-service:8080`.
  - LiteLLM : chart `oci://ghcr.io/berriai/litellm-helm`, version de chart correspondant à l'image `v1.108.2-stable` (noter les deux dans `VERSIONS.md`), namespace `jazo-gateway`, `db.deployStandalone: false`, `db.useExisting: true` avec `db.endpoint litellm-db-rw`, `db.database app`, `db.secret.name litellm-db-app`, `db.secret.usernameKey username`, `db.secret.passwordKey password` ; `masterkeySecretName litellm-secrets`, `masterkeySecretKey LITELLM_MASTER_KEY` ; `environmentSecrets: [litellm-secrets]` ; `proxy_config` depuis `config.yaml` : `model_list` avec `qwen2.5-0.5b-instruct` et `chat-default` → `openai/qwen2.5-0.5b-instruct`, `api_base http://llamacpp-qwen2-5-0-5b.jazo-models.svc:8080/v1`, `api_key none` ; `litellm_settings: {callbacks: [prometheus], json_logs: true, drop_params: true}` ; `general_settings: {store_prompts_in_spend_logs: false}`. `HTTPRoute` `api` → `litellm:4000`.
  - `models` : `path ./models/local`, `dependsOn platform-apps`, `wait true`, `timeout 10m`. `PVC` `jazo-models/model-cache` 2Gi ; `Deployment` `llamacpp-qwen2-5-0-5b` : init container `curlimages/curl` (tag épinglé) qui, si `${JAZO_ALLOW_INTERNET}` ≠ `true`, écrit `« allowInternet est désactivé et aucun miroir n'est configuré : impossible de télécharger le modèle »` sur stderr et sort en 1 ; sinon télécharge `https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/main/qwen2.5-0.5b-instruct-q4_k_m.gguf` vers le PVC (saute si le fichier existe) et vérifie `sha256sum -c` ; conteneur `ghcr.io/ggml-org/llama.cpp:server-<tag épinglé>` avec args `-m /models/qwen2.5-0.5b-instruct-q4_k_m.gguf --host 0.0.0.0 --port 8080 -c 4096 --alias qwen2.5-0.5b-instruct --metrics`, requests `cpu 1, memory 1Gi`, readiness `GET /health`. `Service` 8080.
  - `catalog.yaml` : `apiVersion jazo.ai/v1alpha1`, `kind ModelCatalog`, une entrée `qwen2.5-0.5b-instruct` (runtime `llamacpp`, source url + sha256 relevé par `curl -sL <url> | shasum -a 256`, licence `Apache-2.0`, `gated: false`, `minGpuMemoryGiB: 0`).
- [ ] **Step 4: Vérifier** : `make kustomize-check` et `go test ./test/policy/...` → PASS.
- [ ] **Step 5: Commit** : `git commit -m "feat(platform-core): CNPG databases, Keycloak realm, LiteLLM gateway, llama.cpp model"`

---

### Task 10: `platform-core` — monitoring et SSO Grafana

**Files:**
- Create: `platform-core/components/monitoring/{kube-prometheus-stack.yaml,servicemonitors.yaml,httproute.yaml}`, `docs/adr/0003-litellm-metrics.md`
- Modify: `platform-core/components/kustomization.yaml`, `platform-core/VERSIONS.md`

**Interfaces:**
- Consumes: Secret `jazo-monitoring/grafana-oidc-client` (`client-secret`), Secret `jazo-monitoring/grafana-admin` (`admin-user`, `admin-password`) créés en Tâche 11.
- Produces: Prometheus `jazo-monitoring/prometheus-kube-prometheus-prometheus:9090` (nom par défaut du chart) ; Grafana sur `grafana.${JAZO_DOMAIN}` avec connexion Keycloak, groupe `platform-admins` → rôle Admin.

- [ ] **Step 1: Manifestes.** `HelmRelease` `kube-prometheus-stack` (repo prometheus-community, version de chart épinglée, namespace `jazo-monitoring`) values : `prometheus.prometheusSpec.serviceMonitorSelectorNilUsesHelmValues: false` (prend tous les ServiceMonitor), rétention 7d, 5Gi ; `grafana.admin.existingSecret grafana-admin` ; `grafana.grafana.ini`: `server.root_url https://grafana.${JAZO_DOMAIN}:${JAZO_HTTPS_PORT}`, `auth.generic_oauth` activé avec `name Keycloak`, `client_id grafana`, `client_secret $__file{/etc/secrets/grafana-oidc-client/client-secret}` (montage via `grafana.extraSecretMounts`), `auth_url https://auth.${JAZO_DOMAIN}:${JAZO_HTTPS_PORT}/realms/jazo/protocol/openid-connect/auth`, `token_url http://keycloak-service.jazo-auth.svc:8080/realms/jazo/protocol/openid-connect/token`, `api_url http://keycloak-service.jazo-auth.svc:8080/realms/jazo/protocol/openid-connect/userinfo`, `role_attribute_path contains(groups[*], 'platform-admins') && 'Admin' || 'Viewer'`. `ServiceMonitor` pour `litellm` (port 4000, path `/metrics`) et `llamacpp` (port 8080, path `/metrics`). `HTTPRoute` `grafana` → `prometheus-grafana:80`.
- [ ] **Step 2: Vérifier** : `make kustomize-check` et `go test ./test/policy/...` → PASS.
- [ ] **Step 3: Vérification des métriques LiteLLM (à faire en Tâche 12 quand le cluster tourne, consignée ici)** : `curl -s http://<litellm-pod>:4000/metrics | grep -c '^litellm_'`. Si > 0 : ADR `0003-litellm-metrics.md` = « métriques Prometheus natives disponibles en version ouverte, vérifié sur v1.108.2 ». Si 0 ou endpoint gated : ADR = « gated : la vue Usage métier et Coûts s'alimentera depuis la table `LiteLLM_SpendLogs` par un exporter dans `jazo-api` (J3) » et retirer `prometheus` des callbacks. Le ServiceMonitor `litellm` reste dans les deux cas (LiteLLM expose `/metrics` de base).
- [ ] **Step 4: Commit** : `git commit -m "feat(platform-core): kube-prometheus-stack with Grafana SSO via Keycloak"`

---

### Task 11: Secrets, état local, client LiteLLM

**Files:**
- Create: `internal/secrets/secrets.go`, `internal/secrets/secrets_test.go`, `internal/state/state.go`, `internal/state/state_test.go`, `internal/litellm/client.go`, `internal/litellm/client_test.go`

**Interfaces:**
- Produces:
  ```go
  // secrets
  func RandomToken(prefix string, nbytes int) (string, error)     // prefix + hex(nbytes aléatoires) ; "sk-jazo-" + 32 hex pour la clé maître
  type ClusterSecrets struct { LiteLLMMasterKey, LiteLLMSaltKey, KeycloakAdminPassword, GrafanaOIDCClientSecret, GrafanaAdminPassword string }
  func Generate() (*ClusterSecrets, error)
  func Ensure(ctx, c *kube.Client, gen *ClusterSecrets) (*ClusterSecrets, error) // EnsureNamespace pour jazo-auth, jazo-gateway, jazo-monitoring, jazo-models ; EnsureSecret pour chacun des 5 Secrets (noms et clés : Tâches 9 et 10 ; keycloak-admin.username = "admin", grafana-admin.admin-user = "admin") ; renvoie les valeurs réellement en place (existantes si déjà créées)
  func Vars(cfg *config.Config) map[string]string                 // JAZO_CLUSTER_NAME, JAZO_PROFILE, JAZO_DOMAIN, JAZO_HTTPS_PORT, JAZO_ALLOW_INTERNET
  // state
  type Cluster struct { Name, Profile, Domain string; Kubeconfig, CACertPath, AdminKeyPath string; Endpoints map[string]string; PlatformCoreVersion string; InstalledAt time.Time; InstallSeconds float64 }
  func Dir(name string) string                                     // $JAZO_HOME ou ~/.jazo, puis clusters/<name>
  func Save(c *Cluster) error ; func Load(name string) (*Cluster, error) ; func WriteSecretFile(path string, data []byte) error // 0600
  // litellm
  type Client struct { BaseURL string; Key string; HTTP *http.Client }
  func (c *Client) Health(ctx) error                                // GET /health/liveliness == 200
  func (c *Client) EnsureTeam(ctx, id, alias string) error          // POST /team/new {team_id, team_alias} ; 200 ou erreur "already exists" → nil
  func (c *Client) GenerateKey(ctx, teamID, alias string) (string, error) // POST /key/generate {team_id, key_alias, models: ["all-team-models"]} → .key
  func (c *Client) Models(ctx) ([]string, error)                     // GET /v1/models → ids
  func (c *Client) Chat(ctx, model, prompt string) (string, error)   // POST /v1/chat/completions, max_tokens 32 → content
  ```

- [ ] **Step 1: Tests** : `TestRandomToken_format` ; `TestEnsure_keeps_existing_secret` (fake kube avec `litellm-secrets` déjà présent → la valeur renvoyée est l'existante, pas celle de `gen`) ; `TestEnsure_createsAllFive` ; `TestVars_local` ; `TestSaveLoad_roundtrip` (répertoire temporaire via `JAZO_HOME`) ; `TestWriteSecretFile_mode0600` ; `TestLiteLLM_EnsureTeam_tolerates_exists` et `TestLiteLLM_GenerateKey_parsesKey` avec `httptest.Server`.
- [ ] **Step 2: Échec. Step 3: Implémenter. Step 4: PASS.**
- [ ] **Step 5: Commit** : `git commit -m "feat: cluster secrets, local state, LiteLLM admin client"`

---

### Task 12: `jazo install` et `jazo status`

**Files:**
- Create: `internal/installer/installer.go`, `internal/installer/installer_test.go`, `internal/cli/install.go`, `internal/cli/status.go`
- Modify: `README.md` (créer : démarrage rapide en français)

**Interfaces:**
- Consumes: tout ce qui précède.
- Produces:
  ```go
  type Deps struct { K3d k3dAPI; NewKube func(kubeconfig string) (kubeAPI, error); Push func(ctx, dir, ref string, m artifact.Meta) (string, error); Flux fluxAPI; LiteLLM func(baseURL, key string) litellmAPI; Now func() time.Time; Out io.Writer }
  type Installer struct { Cfg *config.Config; Version string; Deps Deps }
  func (i *Installer) Run(ctx) (*state.Cluster, error)
  ```
  Étapes imprimées (préfixe `[n/9]`, en français, avec le temps écoulé à chaque ligne) :
  1. Préflight (Tâche 3 ; arrêt si échec).
  2. Registre k3d (`RegistryExists` → `CreateRegistry` si absent).
  3. Cluster k3d (idem) + `WriteKubeconfig` vers `state.Dir(name)/kubeconfig`.
  4. Flux (`flux.Install`).
  5. Artefact : `Stage` → `Push` vers `localhost:<registry.port>/jazo/platform-core:<tag>`.
  6. Secrets et variables : `secrets.Ensure`, `EnsureConfigMap flux-system/jazo-cluster-vars`.
  7. Bootstrap Flux (`flux.Bootstrap` avec URL `oci://k3d-<registry>:5000/jazo/platform-core`, tag, `Path ./clusters/<profile>`).
  8. Réconciliation : `flux.WaitReady` 20 min, affichage d'une ligne par changement d'état ; puis lecture du CA (`ReadSecretKey cert-manager/jazo-local-ca tls.crt`) écrit dans `state.Dir/ca.crt`.
  9. Clé admin : client LiteLLM sur `cfg.BaseURL("api")` avec le CA et la clé maître ; `Health` (retry 2 min) ; `EnsureTeam("default","default")` ; `GenerateKey("default","default-admin")` écrit dans `state.Dir/admin.key` (0600) ; sauf si `admin.key` existe déjà (idempotence).
  Puis `state.Save`, et le résumé : endpoints `api`, `auth`, `grafana`, chemin du CA, chemin de la clé, exemple de `curl`, identifiants Keycloak (`admin` + chemin vers le mot de passe récupérable par `jazo status --show-secrets`), et « Installation terminée en 11m32s ».
- `jazo status [--name jazo] [--show-secrets]` : charge l'état, liste `flux.ListStatuses` en tableau, puis `litellm.Models` ; `--show-secrets` affiche le mot de passe Keycloak admin lu dans le cluster.

- [ ] **Step 1: Tests** `installer_test.go` avec des fakes de toutes les dépendances : `TestRun_happyPath_callsStepsInOrder` (ordre exact des appels) ; `TestRun_skipsRegistryAndCluster_whenExisting` ; `TestRun_stopsOnPreflightFailure` ; `TestRun_doesNotRegenerateAdminKey_whenFileExists` ; `TestRun_reportsElapsedSeconds`.
- [ ] **Step 2: Échec. Step 3: Implémenter** `installer.go`, puis `cli/install.go` (`--config`, `--profile`, `--platform-core-dir` pour le développement, `--timeout` défaut 20m) et `cli/status.go`. **Step 4: PASS.**
- [ ] **Step 5: Première installation réelle** :

Run: `make build && time ./bin/jazo install --profile local --platform-core-dir ./platform-core`
Expected: les 9 étapes passent ; « Installation terminée en … » < 15m00s. Noter le temps dans `docs/adr/0002-oci-artifact-state.md` (section « mesures »).

- [ ] **Step 6: Vérifier le scénario** :

```bash
KEY=$(cat ~/.jazo/clusters/jazo/admin.key)
curl --cacert ~/.jazo/clusters/jazo/ca.crt -s https://api.127.0.0.1.sslip.io:8443/v1/chat/completions \
  -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -d '{"model":"chat-default","messages":[{"role":"user","content":"Dis bonjour en un mot."}],"max_tokens":16}'
```
Expected: JSON avec `choices[0].message.content` non vide. Puis ouvrir `https://grafana.127.0.0.1.sslip.io:8443`, « Se connecter avec Keycloak », utilisateur `admin` (mot de passe via `jazo status --show-secrets`) → Grafana ouvert avec le rôle Admin. Puis `./bin/jazo install --profile local` une seconde fois → termine sans erreur, `admin.key` inchangé.

- [ ] **Step 7: Exécuter l'étape 3 de la Tâche 10** (métriques LiteLLM) et écrire l'ADR 0003.
- [ ] **Step 8: README.md** (français) : prérequis (Docker Desktop ≥ 8 Go, k3d, Go), `make build`, `jazo preflight`, `jazo install --profile local`, l'exemple `curl`, `jazo status`, comment détruire (`k3d cluster delete jazo && k3d registry delete k3d-jazo-registry`).
- [ ] **Step 9: Commit** : `git commit -m "feat(cli): jazo install and jazo status for the local profile"`

---

### Task 13: Test de bout en bout et CI

**Files:**
- Create: `test/e2e/e2e_test.go` (tag `e2e`), `.github/workflows/ci.yml` (job `e2e`), `Makefile` (cible `e2e`)

**Interfaces:**
- Consumes: `bin/jazo`, `test/e2e/jazo.yaml`, `litellm.Client`, `state.Load`.

- [ ] **Step 1: Écrire le test** `e2e_test.go` (`//go:build e2e`) : `TestLocalInstall` lance `bin/jazo install --config test/e2e/jazo.yaml --platform-core-dir ./platform-core` avec `JAZO_HOME` temporaire, mesure la durée, puis : (a) durée < 15 min ; (b) `state.Load("jazo-e2e")` renvoie des endpoints ; (c) `litellm.Client{BaseURL: api, Key: admin.key}.Chat(ctx, "chat-default", "Réponds par un seul mot : bonjour")` renvoie une chaîne non vide ; (d) `Models` contient `qwen2.5-0.5b-instruct` et `chat-default` ; (e) requête Prometheus (`kubectl port-forward` ou `Typed.CoreV1().Services().ProxyGet`) `up{job=~".*llamacpp.*"} == 1` ; (f) second `jazo install` identique termine en < 3 min sans erreur et la clé admin est inchangée. Nettoyage en `t.Cleanup` : `k3d cluster delete jazo-e2e`, `k3d registry delete k3d-jazo-registry` (sauf `E2E_KEEP=1`).
- [ ] **Step 2: Lancer localement** : `make e2e` (= `go test -tags e2e -timeout 40m ./test/e2e/...`) → PASS, et noter la durée.
- [ ] **Step 3: CI** : job `e2e` (ubuntu-latest, `needs: test`) : installer k3d v5.9.0 (`curl -s https://raw.githubusercontent.com/k3d-io/k3d/main/install.sh | TAG=v5.9.0 bash`), `make build`, `make e2e` ; artefacts de diagnostic en cas d'échec (`kubectl get kustomizations,helmreleases -A -o wide`, `kubectl get pods -A`, logs des pods non prêts) via une étape `if: failure()`.
- [ ] **Step 4: Pousser une branche et vérifier** que les deux jobs passent sur GitHub (le dépôt distant est créé à ce moment : `gh repo create <org>/IAOrchestrator --private --source . --push`, nom d'organisation à demander à Ayo).
- [ ] **Step 5: Commit** : `git commit -m "test(e2e): local install end-to-end with CI job"`

---

## Hors plan (J2)

CRDs et opérateur, MinIO et `jazo mirror sync`, Loki/OTel et audit, KEDA, lab Scaleway, profil `cloud`.
