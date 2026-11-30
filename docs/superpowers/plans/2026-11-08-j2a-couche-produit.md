# J2a — Couche produit : CRDs, opérateur, locataires, clés, modèles — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Les objets de travail de la plateforme (locataires, clés d'API, modèles déployés) deviennent des CRDs `jazo.ai/v1alpha1` réconciliées par `jazo-operator` ; deux locataires avec quotas sont démontrés en local et en CI ; `jazo` gagne les commandes `tenant`, `key`, `model`, `upgrade`.

**Architecture:** Un opérateur `controller-runtime` dans le module existant (`api/v1alpha1`, `cmd/jazo-operator`, `internal/operator`). `Tenant` crée l'espace de noms, les quotas Kubernetes, les NetworkPolicies, l'équipe LiteLLM et le groupe Keycloak, et applique le quota mensuel de jetons en lisant Prometheus. `ApiKey` génère une clé LiteLLM rangée dans un Secret du locataire. `ModelDeployment` rend un moteur (llama.cpp en J2a, vLLM en J2c) avec son autoscaling KEDA et l'enregistre dans LiteLLM. L'image de l'opérateur est assemblée et poussée par `jazo install` à partir de binaires embarqués, sans Docker (décision D2 de la vue d'ensemble).

**Tech Stack:** Go 1.27, `sigs.k8s.io/controller-runtime` v0.25.2, `sigs.k8s.io/controller-tools` (controller-gen) v0.23.0, envtest `1.37.0` (setup-envtest branche `release-0.25`), KEDA chart `kedacore/keda` 2.21.0, LiteLLM 1.108.2 (API d'administration, `store_model_in_db`), Keycloak 26.8.2 (API d'administration, `admin-cli`), go-containerregistry (image `scratch`), Flux 2.10.

**Spec:** `docs/superpowers/specs/2026-11-07-jazo-platform-design.md` §5.3 (CRDs), §5.4 (gateway), §5.6 (CLI, upgrade), §5.10 (sécurité de base), §6 (laissé au constructeur). Décisions : `docs/superpowers/plans/2026-11-08-j2-overview.md` (D1 à D8).

## Global Constraints

- Groupe d'API `jazo.ai`, version `v1alpha1`, kinds `Tenant` (cluster-scoped), `ApiKey` (namespacé), `ModelDeployment` (namespacé). Champs exactement ceux de la spec §5.3 ; `spec.autoscaling.minReplicas >= 1` ; `scaleToZero` n'existe pas.
- Un espace de noms de locataire s'appelle `tenant-<nom>` et porte le label `jazo.ai/tenant: <nom>`. Les instances partagées vivent dans `jazo-models`.
- Rien dans les répertoires ouverts (`api/`, `cmd/jazo`, `cmd/jazo-operator`, `internal/`, `platform-core/`) n'importe un répertoire fermé (il n'y en a pas encore en J2).
- Versions exactes, images disponibles en amd64 et arm64, aucun tag `latest` (`test/policy`). KEDA 2.21.0 ; controller-runtime v0.25.2 ; controller-gen v0.23.0.
- Secrets jamais écrasés par l'opérateur ni par le CLI s'ils existent ; la valeur d'une clé d'API n'apparaît que dans son Secret et une fois sur la sortie de `jazo key create`.
- Aucun appel sortant à l'exécution par l'opérateur : LiteLLM, Keycloak et Prometheus sont joints par leurs services internes (`http://litellm.jazo-gateway.svc:4000`, `http://keycloak-service.jazo-auth.svc:8080`, `http://kube-prometheus-stack-prometheus.jazo-monitoring.svc:9090`).
- Textes utilisateur du CLI en français ; code, identifiants, messages de commit et conditions des CRDs en anglais (`Ready`, `AliasConflict`, `QuotaExceeded`).
- Les CRDs générées (`platform-core/product/crds/`) sont commitées ; `make manifests` ne doit produire aucun diff en CI.
- Première installation locale toujours < 15 min (e2e) ; relance < 5 min.
- `docs/architecture.md` est mis à jour dans le même commit que tout changement de composant, de flux, de port, de secret, d'espace de noms ou de commande (règle du dépôt, `CLAUDE.md`).

## Review Focus

1. **Un `Tenant` supprimé alors que des `ApiKey` et `ModelDeployment` existent dans son espace de noms** : l'utilisateur attend que les clés LiteLLM et les modèles enregistrés soient révoqués, pas orphelins. Test ajouté à la Tâche 4 (finalizer : supprime les `ApiKey` et `ModelDeployment` enfants, attend leur disparition, puis l'équipe LiteLLM et le groupe Keycloak).
2. **LiteLLM indisponible pendant une réconciliation** (pod en redémarrage) : l'opérateur doit réessayer avec backoff et poser une condition `Ready=False/LiteLLMUnavailable`, sans jamais marquer la ressource prête ni boucler à chaud. Tests aux Tâches 4, 6 et 7 avec un faux LiteLLM qui répond 503.
3. **Deux `ModelDeployment` qui réclament le même alias** : le second obtient `AliasConflict`, le premier garde l'alias, et la suppression du premier libère l'alias au tour suivant. Test à la Tâche 7.
4. **Quota mensuel atteint puis relevé** : le blocage doit être levé dans la minute qui suit la mise à jour du `spec.tokenQuotaPerMonth`, et le changement de mois remet le compteur à zéro. Tests à la Tâche 5 (horloge injectée).
5. **Relance de `jazo install` après recréation du cluster avec le même répertoire d'état** : la clé admin locale n'est plus connue de LiteLLM ; l'installeur doit détecter la clé refusée, supprimer et recréer l'`ApiKey` et réécrire `admin.key`. Test à la Tâche 10.

---

### Task 1: Types `jazo.ai/v1alpha1` et génération des CRDs

**Files:**
- Create: `api/v1alpha1/groupversion_info.go`, `api/v1alpha1/tenant_types.go`, `api/v1alpha1/apikey_types.go`, `api/v1alpha1/modeldeployment_types.go`, `api/v1alpha1/conditions.go`
- Create (generated, committed): `api/v1alpha1/zz_generated.deepcopy.go`, `platform-core/product/crds/jazo.ai_tenants.yaml`, `jazo.ai_apikeys.yaml`, `jazo.ai_modeldeployments.yaml`, `platform-core/product/crds/kustomization.yaml`
- Modify: `go.mod` (controller-runtime v0.25.2, controller-tools v0.23.0 en `tool`), `Makefile` (cibles `generate`, `manifests`, `verify-generated`), `.github/workflows/ci.yml` (job `test` : `make verify-generated`)
- Test: `api/v1alpha1/types_test.go`, `test/policy/crds_test.go`

**Interfaces:**
- Produces: `v1alpha1.Tenant{Spec: TenantSpec{DisplayName string; GPUQuota resource.Quantity; TokenQuotaPerMonth int64; AllowedModels []string; OIDCGroups []string; StorePrompts bool}, Status: TenantStatus{Usage TenantUsage{Month string; Tokens int64}; Conditions []metav1.Condition; Namespace string}}`
- Produces: `v1alpha1.ApiKey{Spec: ApiKeySpec{Name string; Models []string; ExpiresAt *metav1.Time}, Status: ApiKeyStatus{SecretRef *corev1.LocalObjectReference; KeyAlias string; Conditions []metav1.Condition}}`
- Produces: `v1alpha1.ModelDeployment{Spec: ModelDeploymentSpec{Model string; Runtime Runtime ("vllm"|"llamacpp", vide = défaut du profil); Autoscaling Autoscaling{MinReplicas int32 (min 1, défaut 1); MaxReplicas int32 (défaut 1); QueueTarget int32 (défaut 4)}; Quantization string; GPU GPUSpec{Count int32; Fraction string}; Aliases []string}, Status: ModelDeploymentStatus{Phase string; Endpoint string; ReadyReplicas int32; Conditions []metav1.Condition}}`
- Produces: `conditions.go` : constantes `ConditionReady = "Ready"`, raisons `ReasonReconciled`, `ReasonLiteLLMUnavailable`, `ReasonKeycloakUnavailable`, `ReasonAliasConflict`, `ReasonQuotaExceeded`, `ReasonUnknownModel`.

- [ ] **Step 1: Write the failing tests**

`api/v1alpha1/types_test.go` : `TestSchemeRegistersThreeKinds` (le `SchemeBuilder` enregistre `Tenant`, `ApiKey`, `ModelDeployment` et leurs listes) ; `TestDefaultsAutoscaling` (fonction `ApplyDefaults` : `MinReplicas` 0 → 1, `MaxReplicas` 0 → `MinReplicas`, `QueueTarget` 0 → 4).
`test/policy/crds_test.go` : `TestCRDsCommittedMatchTypes` (exécute `controller-gen` via `go tool` sur un répertoire temporaire et compare aux fichiers commités) ; `TestTenantCRDValidation` (le schéma contient `minimum: 1` pour `minReplicas` et `x-kubernetes-validations` refusant `aliases` dupliqués).

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./api/... ./test/policy/... -run 'Scheme|Defaults|CRDs' -v`
Expected: FAIL, paquet `api/v1alpha1` inexistant.

- [ ] **Step 3: Implement the types with controller-gen markers**

Marqueurs : `+kubebuilder:object:root=true`, `+kubebuilder:subresource:status`, `+kubebuilder:resource:scope=Cluster` pour `Tenant`, `+kubebuilder:validation:Minimum=1` sur `MinReplicas`, `+kubebuilder:validation:Enum=vllm;llamacpp` sur `Runtime`, `+kubebuilder:printcolumn` (Tenant : `DisplayName`, `Ready` ; ModelDeployment : `Model`, `Phase`, `Ready replicas` ; ApiKey : `Secret`, `Ready`), règle CEL sur `spec.aliases` : `self.all(a, self.filter(b, b == a).size() == 1)` avec message `aliases must be unique`. `ApplyDefaults(md *ModelDeployment)` dans `modeldeployment_types.go`.

- [ ] **Step 4: Generate and wire the Makefile**

`Makefile` : `generate` (deepcopy), `manifests` (CRDs vers `platform-core/product/crds/`, option `crd:crdVersions=v1`), `verify-generated` (`generate manifests` puis `git diff --exit-code -- api platform-core/product/crds`). `go.mod` : `tool sigs.k8s.io/controller-tools/cmd/controller-gen`. CI : `make verify-generated` dans le job `test`.

- [ ] **Step 5: Run tests, lint, kustomize-check**

Run: `make generate manifests && go test ./api/... ./test/policy/... && make lint && make verify-generated`
Expected: PASS, aucun diff.

- [ ] **Step 6: Commit**

```bash
git add api go.mod go.sum Makefile platform-core/product test/policy .github/workflows/ci.yml
git commit -m "feat(api): jazo.ai/v1alpha1 Tenant, ApiKey, ModelDeployment types and CRDs"
```

---

### Task 2: Squelette de l'opérateur et harnais envtest

**Files:**
- Create: `cmd/jazo-operator/main.go`, `internal/operator/manager.go` (construction du manager : scheme, métriques `:8080`, sondes `:8081`, pas d'élection de leader, `SyncPeriod` 10 min), `internal/operator/testutil/envtest.go` (démarrage d'envtest avec les CRDs de `platform-core/product/crds`, client, helpers `Eventually`), `internal/operator/testutil/fakes.go` (faux LiteLLM, faux Keycloak, faux Prometheus en `httptest`, pilotables : réponses, pannes 503, journal des appels)
- Modify: `Makefile` (`test-operator` : `setup-envtest use 1.37.0 -p path` puis `go test ./internal/operator/...` avec `KUBEBUILDER_ASSETS`), `.github/workflows/ci.yml` (job `test` : `make test-operator`)
- Test: `internal/operator/manager_test.go`, `internal/operator/testutil/fakes_test.go`

**Interfaces:**
- Produces: `operator.Options{MetricsAddr, ProbeAddr string; LiteLLM litellm.AdminAPI; Keycloak keycloak.AdminAPI; Prometheus promql.API; Clock func() time.Time; DefaultRuntime v1alpha1.Runtime; ClusterVars map[string]string}` et `operator.NewManager(cfg *rest.Config, o Options) (manager.Manager, error)` qui enregistre les trois réconciliateurs (Tâches 4 à 7 ajouteront les leurs).
- Produces: `testutil.Env{Client client.Client; Config *rest.Config; LiteLLM *FakeLiteLLM; Keycloak *FakeKeycloak; Prometheus *FakePrometheus; Clock *FakeClock}` et `testutil.Start(t) *Env` qui lance envtest et le manager avec les faux services.
- Consumes: Tâche 1.

- [ ] **Step 1: Write the failing tests**

`manager_test.go` : `TestManagerStartsAndServesProbes` (envtest + `GET /healthz` 200 sur l'adresse de sonde). `fakes_test.go` : `TestFakeLiteLLMRecordsTeamsKeysModels` (`/team/new` puis `/team/info` reflète l'équipe ; `SetDown(true)` fait répondre 503 ; `Calls()` liste les appels).

- [ ] **Step 2: Run tests to verify they fail**

Run: `make test-operator`
Expected: FAIL, paquets inexistants (après que `setup-envtest` a installé les binaires 1.37.0).

- [ ] **Step 3: Implement**

`main.go` : flags `--metrics-bind-address`, `--health-probe-bind-address`, `--litellm-url`, `--litellm-key-file` (défaut `/var/run/secrets/jazo/litellm/LITELLM_MASTER_KEY`), `--keycloak-url`, `--keycloak-admin-file` (répertoire du Secret `keycloak-admin`), `--prometheus-url`, `--default-runtime`, `--cluster-vars-file` (fichier JSON monté depuis la ConfigMap `jazo-cluster-vars`). Logs JSON (`zap`), niveau `info`.

- [ ] **Step 4: Run tests and lint**

Run: `make test-operator && make lint`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add cmd/jazo-operator internal/operator Makefile .github/workflows/ci.yml
git commit -m "feat(operator): manager skeleton, probes, envtest harness and fake services"
```

---

### Task 3: Clients d'administration LiteLLM, Keycloak et Prometheus

**Files:**
- Modify: `internal/litellm/client.go` (étend le client existant), Create: `internal/litellm/admin.go`, `internal/litellm/admin_test.go`
- Create: `internal/keycloak/client.go`, `internal/keycloak/client_test.go`
- Create: `internal/promql/client.go`, `internal/promql/client_test.go`

**Interfaces:**
- Produces (`litellm.AdminAPI`, implémentée par `*litellm.Client`) : `EnsureTeam(ctx, Team{ID, Alias string; Models []string; Blocked bool}) error` (crée ou met à jour ; idempotent) ; `DeleteTeam(ctx, id) error` (NotFound ignoré) ; `TeamInfo(ctx, id) (Team, error)` ; `BlockTeam(ctx, id, blocked bool) error` ; `GenerateKey(ctx, KeyRequest{TeamID, Alias string; Models []string; Duration string}) (secret string, err error)` ; `KeyInfo(ctx, secret) (KeyInfo{Alias, TeamID string; Models []string; Expires *time.Time}, error)` ; `DeleteKeyByAlias(ctx, alias) error` ; `EnsureModel(ctx, Model{ID, Name, Provider, APIBase string; Params map[string]string}) error` (ID déterministe = `md-<namespace>-<name>-<alias>`) ; `DeleteModel(ctx, id) error` ; `ListModels(ctx) ([]Model, error)`. `IsNotFound(err) bool`, `IsUnavailable(err) bool` (5xx, réseau).
- Produces (`keycloak.AdminAPI`) : `NewClient(baseURL, realm, adminUser, adminPassword string) *Client` (jeton par `password` grant sur `master`/`admin-cli`, renouvelé avant expiration) ; `EnsureGroup(ctx, path string) (id string, err error)` (chemin `tenants/<nom>`, crée les parents) ; `DeleteGroup(ctx, path) error` ; `GroupExists(ctx, path) (bool, error)`.
- Produces (`promql.API`) : `Scalar(ctx, query string, at time.Time) (float64, bool, error)` (valeur d'un vecteur à un élément ; `false` si vide).
- Consumes: le `*litellm.Client` de J1 (méthodes `Health`, `Chat`, `Models` conservées ; `EnsureTeam(ctx, id, alias)` de J1 devient un appel à la nouvelle signature, l'installeur est adapté à la Tâche 10).

- [ ] **Step 1: Write the failing tests** (serveurs `httptest` : vérifier chemins, corps JSON, en-tête `Authorization`, idempotence sur appel répété, 503 → `IsUnavailable`, 404 → `IsNotFound`, renouvellement du jeton Keycloak après expiration simulée)

- [ ] **Step 2: Run tests to verify they fail** — Run: `go test ./internal/litellm/ ./internal/keycloak/ ./internal/promql/` — Expected: FAIL.

- [ ] **Step 3: Implement** — corps JSON conformes à LiteLLM 1.108 (`/team/new`, `/team/update`, `/team/delete` avec `team_ids`, `/team/block`, `/team/unblock`, `/team/info`, `/key/generate`, `/key/info`, `/key/delete` avec `key_aliases`, `/model/new`, `/model/delete` avec `id`, `/model/info`) ; Keycloak : `POST /realms/master/protocol/openid-connect/token`, `GET/POST /admin/realms/jazo/groups`, `POST /admin/realms/jazo/groups/{id}/children`, `DELETE /admin/realms/jazo/groups/{id}` ; Prometheus : `GET /api/v1/query`.

- [ ] **Step 4: Run tests and lint** — Expected: PASS.

- [ ] **Step 5: Commit** — `git commit -m "feat: LiteLLM admin, Keycloak admin and PromQL clients"`

---

### Task 4: Réconciliateur `Tenant`

**Files:**
- Create: `internal/operator/tenant/controller.go`, `internal/operator/tenant/resources.go` (Namespace, ResourceQuota, NetworkPolicies, Queue KAI optionnelle), `internal/operator/tenant/controller_test.go`
- Modify: `internal/operator/manager.go` (enregistre le réconciliateur)

**Interfaces:**
- Produces: `tenant.Reconciler{Client; LiteLLM litellm.AdminAPI; Keycloak keycloak.AdminAPI; HasKAI func() bool}` ; finalizer `jazo.ai/tenant` ; objets créés avec `ownerReferences` vers le `Tenant` (cluster-scoped → les objets namespacés portent le label `jazo.ai/tenant` et sont supprimés explicitement par le finalizer) : Namespace `tenant-<nom>` (labels `jazo.ai/tenant`, `pod-security.kubernetes.io/enforce: baseline` en J2, `restricted` en J4), ResourceQuota `jazo-gpu` (`requests.nvidia.com/gpu` = `spec.gpuQuota`, seulement si > 0), NetworkPolicy `default-deny` (ingress + egress) et `allow-platform` (egress DNS vers `kube-system`, egress vers `jazo-gateway` port 4000, ingress depuis `jazo-gateway` et `jazo-monitoring`), Queue `scheduling.run.ai/v2` nommée `<nom>` si `HasKAI()`.
- Produces: équipe LiteLLM `{ID: <nom>, Alias: displayName, Models: allowedModels}` ; groupe Keycloak `tenants/<nom>` ; `status.namespace`, condition `Ready`.
- Consumes: Tâches 1 à 3.

- [ ] **Step 1: Write the failing tests** (envtest) : `TestTenantCreatesNamespaceQuotaPoliciesTeamGroup` ; `TestTenantWithoutGPUQuotaHasNoResourceQuota` ; `TestTenantUpdateAllowedModelsUpdatesTeam` ; `TestTenantLiteLLMDownSetsConditionAndRetries` (faux LiteLLM 503 → `Ready=False/LiteLLMUnavailable`, puis rétabli → `Ready=True` sans intervention) ; `TestTenantDeleteRevokesChildrenThenTeamAndGroup` (Review Focus 1 : crée un `ApiKey` et un `ModelDeployment` dans l'espace, supprime le `Tenant`, vérifie l'ordre des appels dans le faux LiteLLM : clés et modèles supprimés avant l'équipe, puis groupe Keycloak, puis espace de noms) ; `TestTenantCreatesKAIQueueOnlyWhenCRDPresent`.

- [ ] **Step 2: Run tests to verify they fail** — Run: `make test-operator` — Expected: FAIL.

- [ ] **Step 3: Implement** — réconciliation idempotente par server-side apply (field manager `jazo-operator`) ; `RequeueAfter` 30 s en cas d'indisponibilité, backoff exponentiel du manager sur erreur ; événements Kubernetes (`Normal/Reconciled`, `Warning/LiteLLMUnavailable`).

- [ ] **Step 4: Run tests and lint** — Expected: PASS.

- [ ] **Step 5: Commit** — `git commit -m "feat(operator): Tenant reconciler (namespace, quotas, policies, LiteLLM team, Keycloak group)"`

---

### Task 5: Quota mensuel de jetons

**Files:**
- Create: `internal/operator/tenant/quota.go`, `internal/operator/tenant/quota_test.go`
- Modify: `internal/operator/tenant/controller.go` (appel à chaque réconciliation + `RequeueAfter` 60 s)

**Interfaces:**
- Produces: `quota.Evaluate(ctx, prom promql.API, now time.Time, tenant string) (Usage{Month string; Tokens int64}, error)` avec la requête `sum(increase(litellm_total_tokens_metric_total{team="<tenant>"}[<durée depuis le 1er du mois>]))` ; `quota.Apply(ctx, lite litellm.AdminAPI, t *v1alpha1.Tenant, usage Usage) (blocked bool, err error)` : bloque si `spec.tokenQuotaPerMonth > 0 && usage.Tokens >= quota`, débloque sinon ; `status.usage` mis à jour ; condition `QuotaExceeded` (True/False).
- Consumes: Tâches 3 et 4.

- [ ] **Step 1: Write the failing tests** : `TestQuotaBlocksTeamWhenExceeded` ; `TestQuotaUnblocksWhenRaised` (Review Focus 4, horloge fixe) ; `TestQuotaResetsOnNewMonth` (horloge passe au 1er du mois suivant → requête sur une fenêtre courte, usage 0, déblocage) ; `TestQuotaZeroMeansUnlimited` ; `TestQuotaPrometheusDownKeepsLastState` (ne bloque ni ne débloque, condition `Unknown`).

- [ ] **Step 2: Run tests to verify they fail** — Expected: FAIL.

- [ ] **Step 3: Implement** — la fenêtre `increase` est `now - firstOfMonth(now)` arrondie à la minute supérieure, minimum 2 min ; `Usage.Month` au format `2026-11`.

- [ ] **Step 4: Run tests and lint** — Expected: PASS.

- [ ] **Step 5: Commit** — `git commit -m "feat(operator): monthly token quota enforcement via Prometheus and LiteLLM team block"`

---

### Task 6: Réconciliateur `ApiKey`

**Files:**
- Create: `internal/operator/apikey/controller.go`, `internal/operator/apikey/controller_test.go`
- Modify: `internal/operator/manager.go`

**Interfaces:**
- Produces: `apikey.Reconciler{Client; LiteLLM litellm.AdminAPI}` ; finalizer `jazo.ai/apikey` ; Secret `<name>-apikey` (type `Opaque`, clé `api-key`, `ownerReference` vers l'`ApiKey`, labels `jazo.ai/tenant`, `jazo.ai/apikey`) ; alias LiteLLM `<namespace>/<name>` ; `status.secretRef`, `status.keyAlias`, condition `Ready`.
- Règles : le locataire est déduit du label `jazo.ai/tenant` de l'espace de noms (sinon condition `Ready=False/NoTenant`) ; `spec.models` doit être inclus dans `Tenant.spec.allowedModels` (sinon `Ready=False/ModelNotAllowed`, et la clé LiteLLM est générée avec l'intersection vide → refus de tout modèle, par sécurité) ; si le Secret existe et que `KeyInfo` confirme la clé → rien ; si le Secret existe mais LiteLLM ne connaît plus la clé → nouvelle génération et réécriture du Secret (seul cas d'écrasement, journalisé) ; `expiresAt` → `Duration` LiteLLM calculée à la création.
- Consumes: Tâches 1, 3, 4.

- [ ] **Step 1: Write the failing tests** : `TestApiKeyGeneratesSecretAndLiteLLMKey` ; `TestApiKeyIsIdempotentWhenSecretValid` (aucun second `/key/generate`) ; `TestApiKeyRegeneratesWhenLiteLLMForgotIt` ; `TestApiKeyRefusesModelsOutsideTenant` ; `TestApiKeyDeleteRevokesLiteLLMKey` ; `TestApiKeyLiteLLMDownRetries` (Review Focus 2).

- [ ] **Step 2: Run tests to verify they fail** — Expected: FAIL.

- [ ] **Step 3: Implement** — ordre : vérifier le Tenant → générer/valider → écrire le Secret → `status`.

- [ ] **Step 4: Run tests and lint** — Expected: PASS.

- [ ] **Step 5: Commit** — `git commit -m "feat(operator): ApiKey reconciler backed by LiteLLM keys and tenant Secrets"`

---

### Task 7: Catalogue et réconciliateur `ModelDeployment` (runtime llama.cpp)

**Files:**
- Create: `internal/catalog/catalog.go` (`Load(r io.Reader) (Catalog, error)`, `Catalog.Get(name) (Entry, bool)`, `Entry{Name, Runtime, File, URL, SHA256, License string; MinGPUMemoryGiB int; Gated bool}`), `internal/catalog/catalog_test.go`
- Create: `internal/operator/modeldeployment/controller.go`, `internal/operator/modeldeployment/llamacpp.go` (rendu Deployment/Service/PVC/ServiceMonitor/ScaledObject), `internal/operator/modeldeployment/aliases.go`, `internal/operator/modeldeployment/controller_test.go`
- Modify: `platform-core/models/catalog.yaml` (ajout de `runtime`, `license`, `minGpuMemoryGiB`, `gated` sur l'entrée existante), `internal/operator/manager.go`

**Interfaces:**
- Produces: `modeldeployment.Reconciler{Client; LiteLLM litellm.AdminAPI; Catalog catalog.Catalog; DefaultRuntime v1alpha1.Runtime; AllowInternet bool; Images Images{LlamaCpp, Curl string}}` ; objets rendus dans l'espace du `ModelDeployment`, nom `<name>`, labels `jazo.ai/model: <name>` ; le Deployment reprend exactement la forme de `platform-core/models/local/llamacpp-qwen2-5-0-5b.yaml` de J1 (init container de téléchargement gardé par `AllowInternet`, `terminationMessagePolicy: FallbackToLogsOnError`, requêtes 250m/1Gi, limite 2Gi, PVC 2Gi, sonde `/health`) ; ScaledObject KEDA `kind: Deployment`, `minReplicaCount` = `spec.autoscaling.minReplicas`, `maxReplicaCount` = `maxReplicas`, déclencheur `prometheus` sur `sum(llamacpp:requests_deferred{namespace="<ns>",pod=~"<name>-.*"})` avec `threshold` = `queueTarget` ; enregistrement LiteLLM d'un modèle par nom (`spec.model`) et par alias, `Provider: "openai"`, `APIBase: http://<name>.<ns>.svc:8080/v1` ; `status.endpoint`, `status.phase` (`Pending`, `Downloading`, `Running`, `Failed`), `status.readyReplicas`.
- Produces: `aliases.Resolve(ctx, c client.Client, md *v1alpha1.ModelDeployment) (owned []string, conflicts map[string]string, err error)` : un alias appartient au `ModelDeployment` le plus ancien (`creationTimestamp`, puis nom) qui le déclare.
- Consumes: Tâches 1 à 3 ; valeurs `JAZO_ALLOW_INTERNET` et images depuis les flags du manager.

- [ ] **Step 1: Write the failing tests** : `TestCatalogLoadsJ1Entry` (le catalogue commité se charge et l'entrée `qwen2.5-0.5b-instruct` a le SHA-256 de `VERSIONS.md`) ; `TestModelDeploymentRendersLlamaCppObjects` (Deployment, Service, PVC, ServiceMonitor, ScaledObject conformes, image épinglée) ; `TestModelDeploymentRegistersModelAndAliases` (deux entrées `/model/new` : nom et alias, ID déterministes) ; `TestAliasConflictGoesToNewest` (Review Focus 3, y compris libération après suppression) ; `TestUnknownCatalogEntrySetsCondition` ; `TestModelDeploymentDeleteUnregisters` ; `TestLiteLLMDownRetries` (Review Focus 2).

- [ ] **Step 2: Run tests to verify they fail** — Expected: FAIL.

- [ ] **Step 3: Implement** — `status.phase` dérivé du Deployment (init container en cours → `Downloading`, `FailedInitContainer` → `Failed` avec le message de terminaison).

- [ ] **Step 4: Run tests and lint** — Expected: PASS.

- [ ] **Step 5: Commit** — `git commit -m "feat(operator): ModelDeployment reconciler for llama.cpp with KEDA and LiteLLM registration"`

---

### Task 8: Câblage `platform-core` : KEDA, CRDs, opérateur, LiteLLM dynamique, modèle en CR

**Files:**
- Create: `platform-core/components/keda/helmrepository.yaml` (dans `infrastructure/controllers/helmrepositories.yaml` en réalité : dépôt `kedacore` https://kedacore.github.io/charts), `platform-core/components/keda/helmrelease.yaml` (chart `keda` 2.21.0, namespace `keda`), `platform-core/components/keda/kustomization.yaml`
- Create: `platform-core/product/operator/{deployment,rbac,service,servicemonitor,kustomization}.yaml` (image `${JAZO_OPERATOR_IMAGE}`, montages des Secrets `litellm-secrets` et `keycloak-admin` et de la ConfigMap `jazo-cluster-vars`, `runAsNonRoot`, `readOnlyRootFilesystem`, requêtes 50m/64Mi), `platform-core/product/kustomization.yaml`
- Create: `platform-core/clusters/local/product.yaml` (Kustomizations `product-crds` (chemin `./product/crds`, après `infra-controllers`) et `product-operator` (chemin `./product/operator`, dépend de `platform-apps` et `product-crds`, `wait: true`))
- Modify: `platform-core/clusters/local/*.yaml` (`models` dépend désormais de `product-operator` ; `platform-apps` inclut `components/keda`), `platform-core/components/litellm/config.yaml` (`general_settings.store_model_in_db: true`, suppression de `model_list`), `platform-core/components/litellm/helmrelease.yaml` (`STORE_MODEL_IN_DB=True`), `platform-core/models/local/llamacpp-qwen2-5-0-5b.yaml` → remplacé par `platform-core/models/local/qwen2-5-0-5b.yaml` (un `ModelDeployment` nommé `qwen2-5-0-5b`, `spec.model: qwen2.5-0.5b-instruct`, `aliases: [chat-default]`, espace `jazo-models`), `platform-core/components/monitoring/configs/` (le ServiceMonitor `llamacpp` statique disparaît, l'opérateur le rend), `platform-core/VERSIONS.md` (KEDA, opérateur), `platform-core/infrastructure/controllers/namespaces.yaml` (`keda`)
- Test: `test/policy/versions_test.go` (KEDA épinglé), `test/policy/layering_test.go` (nouveau : graphe des Kustomizations attendu, `wait: true` partout, `product-operator` avant `models`)

**Interfaces:**
- Produces: variable de substitution `JAZO_OPERATOR_IMAGE` (fournie par la Tâche 9 dans `jazo-cluster-vars`).
- Consumes: Tâches 1 et 7.

- [ ] **Step 1: Write the failing tests** (`layering_test.go`, `versions_test.go` étendu, `catalog_sync_test.go` adapté : le SHA-256 du catalogue est désormais la seule source, le test vérifie que le `ModelDeployment` commité référence une entrée existante).

- [ ] **Step 2: Run tests to verify they fail** — Run: `go test ./test/policy/... && make kustomize-check` — Expected: FAIL.

- [ ] **Step 3: Implement the manifests** — `kustomize-check` étendu aux nouveaux chemins ; `healthCheckExprs` non nécessaires (Deployments standard).

- [ ] **Step 4: Run tests** — Run: `go test ./test/policy/... && make kustomize-check && make lint` — Expected: PASS.

- [ ] **Step 5: Commit** — `git commit -m "feat(platform-core): KEDA, product CRDs and operator layer, LiteLLM models from CRs"`

---

### Task 9: Image de l'opérateur fabriquée et poussée par `jazo install`

**Files:**
- Create: `internal/opimage/build.go` (`Build(binary []byte, arch string, created time.Time) (v1.Image, error)` : image `scratch` à une couche `/jazo-operator` mode 0755, config `User: "65532:65532"`, `Entrypoint: ["/jazo-operator"]`, `Env: ["SSL_CERT_FILE=/dev/null"]` non — aucune TLS requise), `internal/opimage/push.go` (`Push(ctx, ref string, img v1.Image) (digest string, err error)`, même règle de bouclage que `artifact.Push`), `internal/opimage/embed.go` (`//go:embed bin/jazo-operator-linux-amd64 bin/jazo-operator-linux-arm64`, `Binary(arch) ([]byte, error)`), `internal/opimage/build_test.go`
- Modify: `Makefile` (`build-operator` : `GOOS=linux GOARCH=amd64|arm64 go build -ldflags "-s -w" -o internal/opimage/bin/…` avant `build` ; `.gitignore` sur `internal/opimage/bin/`), `internal/installer/installer.go` (étape 5 devient « Publication des artefacts » : pousse `platform-core` puis l'image `jazo/operator:<tag>` pour l'architecture du cluster, lue depuis le nœud k3d (`kubectl get node -o jsonpath` de `status.nodeInfo.architecture`)), `internal/secrets/vars.go` (`JAZO_OPERATOR_IMAGE=<registre interne>/jazo/operator:<tag>`), `.github/workflows/ci.yml` (`make build-operator` avant `make build`)
- Test: `internal/opimage/build_test.go`, `internal/installer/installer_test.go` (étape et variable)

**Interfaces:**
- Produces: `opimage.Build`, `opimage.Push`, `opimage.Binary` ; `Deps.PushImage func(ctx, ref string, img v1.Image) (string, error)` dans l'installeur.
- Consumes: Tâche 8 (variable attendue), `artifact.isLoopbackRegistry` (règle HTTP clair).

- [ ] **Step 1: Write the failing tests** : `TestBuildProducesSingleLayerNonRootImage` (manifest : une couche, `config.User` 65532, `architecture` et `os` corrects) ; `TestBuildRejectsUnknownArch` ; `TestPushToLocalRegistry` (registre `registry:2` en `httptest` via `go-containerregistry/pkg/registry`, puis `crane.Manifest` retrouve le digest) ; installeur : `TestRun_pushesOperatorImageWithArtifactTag` (même étiquette, variable `JAZO_OPERATOR_IMAGE` dans la ConfigMap).

- [ ] **Step 2: Run tests to verify they fail** — Expected: FAIL.

- [ ] **Step 3: Implement** — en développement sans binaires embarqués (fichiers absents), `Binary` renvoie une erreur explicite « exécutez make build-operator » ; `make build` l'enchaîne.

- [ ] **Step 4: Run tests, lint, build** — Run: `make build && make test && make lint` — Expected: PASS ; taille de `bin/jazo` relevée dans le rapport (attendu < 120 Mo).

- [ ] **Step 5: Commit** — `git commit -m "feat(installer): build and push the operator image from embedded binaries"`

---

### Task 10: `jazo install` crée le locataire `default` et la clé admin par CRDs

**Files:**
- Modify: `internal/installer/steps.go` (étape 9 : applique `Tenant default` (displayName « Locataire par défaut », `allowedModels` = tous les noms et alias du catalogue local, quota 0) puis `ApiKey default-admin` dans `tenant-default` ; attend `status.secretRef` (délai 3 min) ; lit le Secret ; écrit `admin.key`), `internal/installer/installer.go` (`Deps.LiteLLM` conservé pour la validation `/v1/models` ; nouveau `Deps.WaitSecret`), `internal/installer/installer_test.go`, `internal/kube/apply.go` (`ApplyObject` typé via unstructured déjà présent : aucune modification attendue), `internal/state/state.go` (champ `Tenant string`)
- Test: `internal/installer/installer_test.go`

**Interfaces:**
- Consumes: Tâches 6 et 8.
- Comportement : relance avec `admin.key` valide → aucun changement ; clé refusée (401/403 sur `/v1/models`) → suppression de l'`ApiKey` CR, attente de sa disparition, recréation, nouveau Secret, `admin.key` réécrit (Review Focus 5).

- [ ] **Step 1: Write the failing tests** : `TestRun_createsDefaultTenantAndAdminKeyViaCRDs` ; `TestRun_reusesValidAdminKey` ; `TestRun_recreatesApiKeyWhenRejected` ; `TestRun_timesOutWhenSecretNeverAppears` (message : « l'opérateur n'a pas produit la clé ; `kubectl -n jazo-product logs deploy/jazo-operator` »).

- [ ] **Step 2: Run tests to verify they fail** — Expected: FAIL.

- [ ] **Step 3: Implement** — Step 4: tests + lint — Step 5: Commit `git commit -m "feat(installer): default tenant and admin key through CRDs"`

---

### Task 11: Commandes `jazo tenant`, `jazo key`, `jazo model` et `jazo status` étendu

**Files:**
- Create: `internal/cli/tenant.go`, `internal/cli/key.go`, `internal/cli/model.go`, `internal/product/client.go` (client typé `controller-runtime` construit depuis le kubeconfig de l'état ; `ListTenants`, `ApplyTenant`, `DeleteTenant`, `ListKeys(tenant)`, `CreateKey`, `RevokeKey`, `ListModelDeployments`, `DeployModel`, `DeleteModel`, `WaitKeySecret`), `internal/cli/tenant_test.go`, `internal/cli/key_test.go`, `internal/cli/model_test.go`
- Modify: `internal/cli/status.go` (sections « Locataires » (nom, prêt, quota, usage du mois, bloqué) et « Modèles déployés » (nom, espace, phase, réplicas, alias, conflit)), `internal/cli/root.go`

**Interfaces:**
- Produces, sorties en français, tables alignées, erreurs explicites :
  - `jazo tenant create <nom> [--display-name] [--token-quota N] [--gpu-quota Q] [--models a,b] [--oidc-group g]`, `jazo tenant list`, `jazo tenant delete <nom> [--yes]` (demande confirmation : « supprime aussi ses clés et modèles »).
  - `jazo key create <nom> --tenant <t> [--models a,b] [--expires 2027-01-31]` : affiche la clé **une seule fois** et le chemin du Secret ; `jazo key list --tenant <t>` ; `jazo key revoke <nom> --tenant <t>`.
  - `jazo model list` (catalogue : nom, runtime, licence, accès restreint ; puis déployés) ; `jazo model deploy <entrée> [--tenant <t>|--shared] [--alias chat-default] [--min 1 --max 1 --queue-target 4]` ; `jazo model delete <nom> [--tenant <t>|--shared]`.
- Consumes: Tâches 1, 6, 7.

- [ ] **Step 1: Write the failing tests** (client `fake` de controller-runtime) : création/liste/suppression de chaque objet, confirmation refusée, clé affichée une fois, `model deploy` avec entrée inconnue refusée avant tout appel, `status` avec un locataire bloqué affiche « bloqué (quota atteint) ».

- [ ] **Step 2: Run tests to verify they fail** — Step 3: Implement — Step 4: tests + lint — Step 5: Commit `git commit -m "feat(cli): tenant, key and model commands; status shows tenants and models"`

---

### Task 12: `jazo upgrade`

**Files:**
- Create: `internal/cli/upgrade.go`, `internal/installer/upgrade.go` (`Upgrade(ctx) error` : étapes 5 à 8 de l'installeur (publication des artefacts, variables, amorçage mis à jour, réconciliation jusqu'à la nouvelle révision) puis vérification `/v1/models` avec la clé existante), tests `internal/installer/upgrade_test.go`, `internal/cli/upgrade_test.go`
- Modify: `internal/state/state.go` (historique : `Upgrades []UpgradeRecord{From, To string; At time.Time; Duration}`), `docs/adr/0002-oci-artifact-state.md` (section « Mise à niveau »)

**Interfaces:**
- `jazo upgrade [--to <version>] [--platform-core-dir d] [--timeout 20m]` : `--to` différent de la version du binaire → erreur « ce binaire livre la version X ; téléchargez le CLI <version> » ; sans `--to` → version du binaire ; affiche « révision précédente → nouvelle », durée, et l'état final.
- Consumes: Tâche 9 (étiquette commune artefact + image).

- [ ] **Step 1: Write the failing tests** : `TestUpgrade_pushesNewRevisionAndWaits` ; `TestUpgrade_refusesOtherVersion` ; `TestUpgrade_noChangeIsFast` (même contenu → même digest → retour immédiat avec message « déjà à jour ») ; `TestUpgrade_recordsHistory`.

- [ ] **Step 2–5:** fail → implement → pass → `git commit -m "feat(cli): jazo upgrade publishes a new platform-core revision and follows it"`

---

### Task 13: e2e à deux locataires et mise à niveau

**Files:**
- Modify: `test/e2e/e2e_test.go` (nouveaux sous-tests après l'installation : (d) `jazo tenant create demo-b --token-quota 400 --models chat-default` ; `jazo key create app --tenant demo-b` ; appel chat avec cette clé → 200 ; appel sur `qwen2.5-0.5b-instruct` (non autorisé) → 4xx ; générer du trafic jusqu'à dépasser 400 jetons ; attendre ≤ 150 s qu'un appel renvoie un 4xx dont le corps contient `blocked` ou `budget` ; `jazo status` montre « bloqué » ; relever le quota à 100000 ; attendre ≤ 150 s le retour du 200 ; (e) `jazo upgrade --platform-core-dir <copie modifiée>` (ajout d'une annotation sur le `ModelDeployment`) → nouvelle révision appliquée, clé admin toujours valide, durée < 5 min ; (f) `jazo tenant delete demo-b --yes` → espace supprimé, clé révoquée (appel → 401)), `test/e2e/jazo.yaml` (inchangé), `.github/workflows/ci.yml` (`E2E_TIMEOUT` 60m, job 65 min)
- Modify: `Makefile` (`E2E_TIMEOUT` défaut 50m)

- [ ] **Step 1: Write the new sub-tests** — Step 2: Run `make e2e` locally (expected PASS, first install still < 15 min, report the measured durations) — Step 3: Commit `git commit -m "test(e2e): two tenants with quotas, model allow-list, upgrade and tenant deletion"`

---

### Task 14: Documentation, ADR et architecture

**Files:**
- Create: `docs/adr/0004-operator-image-built-by-cli.md` (D2), `docs/adr/0005-monthly-token-quota.md` (D3 + D4), `docs/j2a-reste-a-faire.md`
- Modify: `README.md` (section « Locataires, clés et modèles » avec les commandes ; `jazo upgrade`), `docs/architecture.md` (sections 1, 2, 3, 4, 6, 7, 9, 10, 12 + journal), `docs/go-to-market/script-demo-j1.md` → copie `script-demo-j2.md` avec la séquence « deux locataires, quota atteint en direct »

- [ ] **Step 1: Write** — Step 2: `make lint test kustomize-check` — Step 3: Commit `git commit -m "docs: J2a architecture, ADRs 0004-0005, README commands, demo script v2"`

---

## Self-review (fait à la rédaction)

- Spec §5.3 : les trois CRDs et leurs champs sont couverts (Tâches 1, 4–7) ; `spec.gpu`, `spec.quantization`, file KAI et pré-chargement S3 sont portés mais inactifs en J2a (J2c, J4). §5.4 : LiteLLM habillé par les CRDs (Tâches 6, 7, 10). §5.6 : commandes `model`, `tenant`, `key`, `upgrade` (Tâches 11, 12) ; `audit` et `mirror` hors J2. §5.10 : PSS `baseline` et NetworkPolicies posées dès J2a (Tâche 4), `restricted` en J4.
- Types cohérents : `litellm.AdminAPI`, `keycloak.AdminAPI`, `promql.API` nommés identiquement de la Tâche 2 à la Tâche 7 ; `JAZO_OPERATOR_IMAGE` produit en Tâche 9, consommé en Tâche 8 (ordre d'exécution : la Tâche 8 l'attend, l'e2e de la Tâche 13 valide l'ensemble).
- Review Focus : 1 → T4, 2 → T4/T6/T7, 3 → T7, 4 → T5, 5 → T10.
- Proportion : le plan décrit signatures, objets rendus et tests ; les corps sont laissés à l'implémenteur sauf la règle d'attribution des alias et la fenêtre PromQL du quota.
