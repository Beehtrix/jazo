# J2c — GPU : vLLM, KEDA, KAI et scénario C2 — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

> **Révision du 11 novembre 2026.** Plan réaligné sur le code réel après la fusion de J2a, J2b et J2d : la file KAI par locataire, `HasKAI`, l'énumération `spec.runtime` et `spec.gpu` existent déjà (J2a) ; `bge-m3` est déjà au catalogue (J2d, llama.cpp) ; l'ADR 0007 est celui du chat, l'ADR de ce jalon porte le numéro 0009 ; la session sur le lab est isolée dans la Tâche 6.

**Goal:** Sur le lab (pool L4), un `ModelDeployment` au runtime `vllm` sert un modèle 7B quantifié derrière la gateway ; deux locataires se partagent un GPU par fractions KAI avec des files et des quotas ; KEDA fait passer un modèle de 1 à N réplicas sur la longueur de file vLLM ; la réclamation de GPU entre files (C2) est mesurée et documentée.

**Architecture:** Le réconciliateur `ModelDeployment` (J2a, `internal/operator/modeldeployment`) ne sait rendre que llama.cpp : il gagne un second rendu, `vllm` (Deployment GPU placé par KAI, cache Hugging Face sur PVC, ScaledObject KEDA sur `vllm:num_requests_waiting`, enregistrement LiteLLM `hosted_vllm`). Le réconciliateur `Tenant` crée déjà la file KAI du locataire quand la CRD `Queue` est servie. Le profil `cloud` ajoute KAI (avec la file racine `jazo`) et DCGM Exporter ; le profil `local` ajoute un exportateur factice, servi par le binaire de l'opérateur.

**Tech Stack:** vLLM `v0.32.0` (`vllm/vllm-openai`, amd64 et arm64 vérifiés le 11 novembre 2026), KAI Scheduler `v0.18.7` (chart OCI `ghcr.io/kai-scheduler/kai-scheduler/kai-scheduler`, `global.gpuSharingMode: NonMemoryEnforced` ; la `v0.19.0` est sortie le 11 novembre 2026, non retenue), DCGM Exporter `4.9.0` (chart `dcgm-exporter` du dépôt `gpu-helm-charts`), GPU Operator fourni par Kapsule (ne pas en installer un second), KEDA 2.21.0 (J2a).

**Spec:** `docs/superpowers/specs/2026-11-07-jazo-platform-design.md` §2 (C2), §5.2 (cloud : GPU Operator, vLLM, DCGM, KAI, KEDA sur la file vLLM), §5.3 (`spec.runtime`, `spec.gpu`, file KAI du `Tenant`), §5.7 (métriques vLLM, DCGM, KAI), §6. Décisions D7, D13, D14 de `docs/superpowers/plans/2026-11-08-j2-overview.md`.

## Global Constraints

- Aucune dépense sur le lab avant la Tâche 6. Les Tâches 1 à 5 se font sans cluster GPU (tests unitaires, envtest, `make kustomize-check`, `go test ./test/policy/...`).
- Pool GPU allumé uniquement pendant une session de test, éteint à la fin (`make lab-gpu-off`), lab détruit après chaque session (`make lab-destroy && make lab-verify-empty`). Budget J2c : 15 h de L4 (~12 €), 2 h de H100 au plus (~6 €).
- DRA n'est pas utilisé (non documenté par Scaleway, conflit probable avec le device plugin préinstallé) : la spec le prévoyait, l'écart est consigné dans l'ADR 0009.
- Les poids vLLM viennent de Hugging Face avec une révision épinglée (SHA de commit de 40 caractères hexadécimaux, jamais `main`) ; aucun modèle à accès restreint n'est déployable.
- Fractions KAI en mode `NonMemoryEnforced` : la mémoire n'est pas isolée ; `--gpu-memory-utilization` de vLLM vaut fraction × 0,9 (0,9 pour un GPU entier) pour que deux instances à 0,5 tiennent sur 24 Go. Consigné dans l'ADR 0009.
- Versions exactes dans `platform-core/VERSIONS.md` (aucune plage, aucun `latest`) ; images en amd64 et arm64, vérifiées par `docker manifest inspect` ; une image GPU sans arm64 est une exception nommée dans `test/policy`, avec sa raison.
- Avant d'écrire un argument de vLLM, une valeur du chart KAI ou un nom de métrique DCGM, le vérifier à l'étiquette épinglée (sources ou `helm show values`) et noter la vérification dans le rapport : ces versions sont postérieures aux connaissances du modèle.
- `docs/architecture.md` (sections touchées et ligne datée au journal) mis à jour dans le commit de chaque tâche. Code, identifiants et messages de commit en anglais ; textes du CLI et documents en français.
- Avant chaque commit : `make lint`, `make test`, `make kustomize-check`, `go test ./test/policy/...`.
- Rien de ce jalon ne doit changer le comportement du profil `local` pour les modèles llama.cpp existants (`chat-default`, `embed-default`) : l'e2e local doit rester vert sans GPU ni KAI.

## Review Focus

1. **Fraction trop petite pour le modèle** (0,25 d'un L4 pour un 7B) : l'opérateur refuse avant de créer le Deployment, `status.phase = Failed`, raison `InsufficientGPUMemory`, message « mémoire GPU insuffisante ». Et un vLLM qui tombe au démarrage donne `Failed` avec la fin de ses journaux, pas une boucle muette. Tests à la Tâche 2 ; observation à la Tâche 6.
2. **Pool GPU éteint alors que des `ModelDeployment` vLLM existent** : les pods restent `Pending`, `status.phase = Pending` avec la raison `NoGPUNode` (« aucun nœud GPU »), `jazo status` l'affiche, et le modèle démarre seul quand le pool revient. Test à la Tâche 2 (envtest sans nœud GPU), observation à la Tâche 6.
3. **KEDA monte à N alors que le GPU est plein** : les réplicas supplémentaires restent en attente dans la file KAI sans erreur ; `status.readyReplicas` reflète la réalité et la phase reste `Running`. Test à la Tâche 2 (phase avec un pod prêt et un pod en attente), mesure à la Tâche 6.
4. **Métriques DCGM absentes en local** : l'exportateur factice expose les mêmes noms et labels que DCGM 4.9.0, pour que les requêtes Grafana (J3) soient identiques sur les trois profils. Test à la Tâche 4.
5. **Changement de runtime sur un `ModelDeployment` existant** (`llamacpp` → `vllm` et retour) : le Deployment est remplacé, le cache de l'ancien runtime supprimé, l'enregistrement LiteLLM mis à jour (même identifiant, nouveau fournisseur et nouvelle adresse), sans alias orphelin. Test à la Tâche 2.

---

### Task 1: Catalogue GPU

**Files:**
- Modify: `internal/catalog/catalog.go`, `internal/catalog/catalog_test.go`, `platform-core/models/catalog.yaml`, `test/policy/catalog_test.go` (le créer s'il n'existe pas, sinon étendre le test du catalogue existant), `internal/cli/model.go` (`jazo model list`), `platform-core/VERSIONS.md`, `docs/architecture.md`

**Interfaces:**
- Produces (lu par les Tâches 2 et 5) : dans `catalog.Entry`, les champs `Repo string` (dépôt Hugging Face `org/nom`), `Revision string` (SHA de commit), `Quantization string`, `ContextLength int` (valeur de `--max-model-len`). Dans le YAML : `source.repo`, `source.revision`, `quantization`, `contextLength`. `MinGPUMemoryGiB`, `CacheSizeGiB`, `Gated`, `Task`, `Runtime` existent déjà.

- [ ] **Step 1 : tests du chargeur.** Une entrée `runtime: vllm` exige `source.repo` (forme `org/nom`) et `source.revision` (40 hexadécimaux minuscules), `contextLength > 0`, `minGpuMemoryGiB > 0`, et refuse `source.url`/`source.sha256` ; une entrée `llamacpp` garde les règles actuelles (`url` + `sha256`) et refuse `repo`/`revision`. Une entrée `gated: true` est acceptée sans source (liste seulement). Les entrées existantes se chargent sans changement.
- [ ] **Step 2 : implémentation dans `internal/catalog`.**
- [ ] **Step 3 : entrées du catalogue.** `qwen2.5-7b-instruct-awq` (dépôt `Qwen/Qwen2.5-7B-Instruct-AWQ`, `runtime: vllm`, `quantization: awq`, `minGpuMemoryGiB: 10`, `contextLength: 8192`, `cacheSizeGiB: 20`, licence Apache-2.0) ; `mistral-7b-instruct-v0.3-awq` (dépôt communautaire `solidrust/Mistral-7B-Instruct-v0.3-AWQ`, mêmes champs, commentaire « dépôt non officiel ») ; entrées listées mais non déployables, `gated: true` : `llama-3.1-8b-instruct`, `gemma-2-9b-it`. Les révisions sont lues sur `https://huggingface.co/api/models/<dépôt>` (champ `sha`) le jour de l'écriture. `bge-m3` existe déjà (llama.cpp, J2d) : ne pas l'ajouter une seconde fois. Le modèle de vision `qwen2-vl-2b-instruct` est reporté (noté dans `docs/j2c-reste-a-faire.md`, créé par cette tâche).
- [ ] **Step 4 : vérifier la quantification.** Confirmer dans les sources de vLLM à l'étiquette `v0.32.0` que le format AWQ de ces dépôts se charge encore. Sinon, remplacer par une variante `w4a16` du même modèle de base (non restreinte, Apache-2.0, ≤ 10 Gio de mémoire GPU), adapter le nom de l'entrée et le signaler dans le rapport.
- [ ] **Step 5 : `test/policy`.** Toute entrée `vllm` a une révision de 40 hexadécimaux ; aucune URL du catalogue ne passe par `/resolve/main/` sauf l'entrée historique `qwen2.5-0.5b-instruct`, exception nommée dans le test (sa somme de contrôle la protège).
- [ ] **Step 6 : `jazo model list`** affiche le runtime, la mémoire GPU minimale (« — » à 0) et « oui » dans la colonne d'accès restreint ; `jazo model deploy` d'une entrée `gated` échoue avec « modèle à accès restreint : non déployable ». Tests du CLI.
- [ ] **Step 7 : commit** `feat(catalog): GPU entries with pinned Hugging Face revisions (Qwen2.5-7B, Mistral 7B)`

---

### Task 2: Runtime `vllm` dans le réconciliateur `ModelDeployment`

**Files:**
- Create: `internal/operator/modeldeployment/vllm.go`, `internal/operator/modeldeployment/vllm_test.go`, `internal/operator/modeldeployment/gpu.go` (nœuds GPU, budget mémoire), `internal/operator/modeldeployment/gpu_test.go`
- Modify: `internal/operator/modeldeployment/{controller,llamacpp,monitoring,registration,phase}.go` et leurs tests, `api/v1alpha1/modeldeployment_types.go` (+ CRD régénérée), `internal/litellm/admin.go` (+ test), `internal/operator/manager.go` (passer `HasKAI` au réconciliateur), `platform-core/product/operator/` (RBAC : `get`, `list`, `watch` sur `nodes`), `internal/cli/model.go`, `docs/architecture.md`

**Interfaces:**
- Consumes : `catalog.Entry.{Repo,Revision,Quantization,ContextLength,MinGPUMemoryGiB,CacheSizeGiB}` (Tâche 1) ; `tenant.KAIDetector` et l'option `HasKAI` de `internal/operator/manager.go` (J2a).
- Produces (lu par les Tâches 5 et 6) :
  - runtime effectif = `spec.runtime`, sinon `entry.Runtime`, sinon `DefaultRuntime` ; une entrée `vllm` se déploie donc sans préciser `spec.runtime` ;
  - `GPUSpec` validé par le schéma : `fraction` suit `^0\.[0-9]{1,2}$`, `count ≥ 0`, pas les deux à la fois ; pour `vllm`, `spec.gpu` vide vaut `count: 1` ;
  - raisons de la condition `Ready` : `v1alpha1.ReasonNoGPUNode = "NoGPUNode"`, `ReasonInsufficientGPUMemory = "InsufficientGPUMemory"`, `ReasonRuntimeCrash = "RuntimeCrash"` ;
  - `litellm.Model.Upstream string` : nom envoyé au moteur (`litellm_params.model = Provider + "/" + Upstream`), vide = `Name` ;
  - `jazo model deploy --gpu-fraction 0.5` et `--gpu-count N` (exclusifs, refusés pour une entrée llama.cpp).

- [ ] **Step 1 : tests du rendu vLLM** (`vllm_test.go`), puis rendu dans `vllm.go` :
  - Deployment du nom du `ModelDeployment`, mêmes labels de sélection que llama.cpp, image `vllm/vllm-openai:v0.32.0`, port 8000 nommé comme celui de llama.cpp (le ServiceMonitor reste commun) ;
  - arguments `--model <repo> --revision <rev> --served-model-name <nom du ModelDeployment> --max-model-len <ContextLength> --gpu-memory-utilization <fraction × 0,9, ou 0,9> --port 8000`, plus `--quantization <q>` seulement si l'entrée en porte une et si l'argument existe à `v0.32.0` ;
  - GPU : annotation de pod `gpu-fraction: "<fraction>"` quand `spec.gpu.fraction` est renseigné, sinon `resources.limits["nvidia.com/gpu"] = count` ;
  - placement : `nodeSelector nvidia.com/gpu.present: "true"`, tolérance `nvidia.com/gpu` (`Exists`, `NoSchedule`) ; si `HasKAI()` : `schedulerName: kai-scheduler`, label `kai.scheduler/queue` = nom du locataire propriétaire de l'espace de noms (`default` dans l'espace partagé `jazo-models`), `priorityClassName: inference` ; sans KAI, ni l'un ni l'autre, et une fraction est refusée (« les fractions de GPU exigent KAI ») ;
  - cache : PVC `<nom>-hf-cache` de `CacheSizeGiB`, monté sur `HF_HOME` ; `/dev/shm` en `emptyDir` `Medium: Memory` de 2Gi ;
  - sondes : `startupProbe` sur `/health` tolérant 30 min (téléchargement et chargement), `readinessProbe` sur `/health` ; `terminationMessagePolicy: FallbackToLogsOnError` ;
  - NetworkPolicy de téléchargement : la même que llama.cpp (`downloadPolicy`), rendue seulement si l'accès à Internet est autorisé.
- [ ] **Step 2 : sélection du runtime dans `controller.go`.** `runtimeProblem` accepte `vllm` ; `applyWorkload` rend l'un ou l'autre ; au changement de runtime, le PVC de cache de l'autre runtime est supprimé (`deleteOwned`) et le Deployment est remplacé par le même `Apply` (Review Focus 5, test dans les deux sens).
- [ ] **Step 3 : signal KEDA et enregistrement par runtime.** `QueueQuery` renvoie pour vLLM `sum(vllm:num_requests_waiting{namespace="<ns>",pod=~"<nom>-.*"})` ; `Endpoint`/`APIBase` utilisent le port 8000 pour vLLM ; l'enregistrement LiteLLM utilise `Provider: "hosted_vllm"` et `Upstream: <nom du ModelDeployment>` ; `litellm.ModelCovers` compare aussi `Upstream`, et la lecture des modèles de LiteLLM le restitue. Test : un changement de runtime réenregistre les mêmes identifiants avec le nouveau fournisseur, sans en laisser d'ancien.
- [ ] **Step 4 : nœuds GPU et budget mémoire** (`gpu.go`). Les nœuds GPU portent `nvidia.com/gpu.present=true` ; leur mémoire par GPU est le label `nvidia.com/gpu.memory` (Mio). Aucun nœud GPU : le Deployment est quand même appliqué, `status.phase = Pending`, raison `NoGPUNode`, message « aucun nœud GPU », nouvelle tentative périodique (Review Focus 2). Sinon, budget = plus grande mémoire GPU × part (fraction ou 1) × 0,9 ; si budget < `MinGPUMemoryGiB` : refus avant tout Deployment, `Failed`, `InsufficientGPUMemory`, « mémoire GPU insuffisante : <budget> Gio disponibles, <minimum> Gio requis » (Review Focus 1). Label de mémoire absent : pas de contrôle.
- [ ] **Step 5 : phase.** Dans `phase.go`, le conteneur du serveur en `CrashLoopBackOff`, ou terminé en erreur au moins deux fois, donne `Failed`, raison `RuntimeCrash`, avec les 300 derniers caractères de son message de fin (Review Focus 1). Un pod prêt et d'autres en attente d'ordonnancement : `Running`, `readyReplicas` exact (Review Focus 3).
- [ ] **Step 6 : CLI.** `jazo model deploy` gagne `--gpu-fraction` et `--gpu-count`, validés avant l'appel à l'API ; `jazo model list --deployed` (ou la vue existante des déploiements) affiche le runtime et la part de GPU.
- [ ] **Step 7 : commit** `feat(operator): vLLM runtime with KAI queue placement and KEDA on queue length`

---

### Task 3: KAI Scheduler dans le profil `cloud`

**Files:**
- Create: `platform-core/components/kai/{helmrepository,helmrelease,kustomization}.yaml` (chart OCI `v0.18.7`, espace de noms `kai-scheduler`, `global.gpuSharingMode: NonMemoryEnforced`), `platform-core/infrastructure/configs/cloud-kai/{queue-jazo.yaml,kustomization.yaml}` (file racine `jazo` : `scheduling.run.ai/v2`, sans parent, GPU, CPU et mémoire `quota: -1`, `limit: -1`, `overQuotaWeight: 1`), `platform-core/clusters/cloud/kai-configs.yaml` (Kustomization Flux `kai-configs`, `dependsOn` la Kustomization qui installe KAI)
- Modify: `platform-core/clusters/cloud/{platform-apps,kustomization}.yaml` (KAI dans le profil `cloud` seulement), `internal/operator/tenant/controller_test.go`, la liste des Kustomizations attendues par `jazo install`, `jazo upgrade` et `jazo status` si elle est énumérée dans le code, `test/policy` (version et images de KAI), `platform-core/VERSIONS.md`, `docs/architecture.md`

**Interfaces:**
- Consumes : la file par locataire déjà rendue par `internal/operator/tenant/resources.go` (`queue()`, parent `jazo`, quota GPU = `spec.gpuQuota`), `tenant.KAIDetector`.
- Produces : file racine `jazo` ; les files des locataires `default` et `chat` sont créées par l'opérateur, pas par un fichier statique (une file `default` statique entrerait en conflit avec celle du locataire `default`). Tâche 2 : `kai.scheduler/queue: default` pour l'espace partagé désigne donc la file du locataire `default`.

- [ ] **Step 1 :** composant KAI et file racine, après lecture de `helm show values` à `v0.18.7` (nom exact de la clé de partage, images, file par défaut du chart laissée telle quelle). Le profil `local` n'est pas modifié (D7).
- [ ] **Step 2 :** test du contrôleur `Tenant` : avec la CRD `Queue` servie, la file du locataire a `parentQueue: jazo` et `resources.gpu.quota` égal à `spec.gpuQuota` pour `0.5` et pour `2` ; la file suit un changement de `gpuQuota` ; sans la CRD, rien n'est créé et rien n'échoue. Compléter ce qui manque dans les tests existants, ne pas dupliquer.
- [ ] **Step 3 :** le locataire `chat` (créé sans quota GPU) obtient une file à quota 0 : vérifier par test que c'est accepté par le rendu (valeur numérique 0, pas de champ absent).
- [ ] **Step 4 : commit** `feat(cloud): KAI scheduler and the jazo root queue`

---

### Task 4: DCGM Exporter (cloud) et exportateur factice (local)

**Files:**
- Create: `platform-core/components/dcgm/{helmrepository,helmrelease,kustomization}.yaml` (chart `dcgm-exporter` `4.9.0`, ServiceMonitor activé, `nodeSelector nvidia.com/gpu.present: "true"`, tolérance GPU), `internal/fakedcgm/{server.go,server_test.go}`, `platform-core/components/fake-dcgm/{deployment,service,servicemonitor,kustomization}.yaml` (profil `local` seulement, espace `jazo-monitoring`), `demo/fake-dcgm/README.md`, `test/policy/dcgm_names_test.go`, `test/policy/testdata/dcgm-4.9.0-sample.txt`
- Modify: `cmd/jazo-operator/main.go` (sous-commande `fake-dcgm`), `platform-core/clusters/{cloud,local}/platform-apps.yaml`, `test/policy` (images), `platform-core/VERSIONS.md`, le test de budget de ressources du profil `local` s'il existe, `docs/architecture.md`

**Interfaces:**
- Produces (lu par J3) : métriques `DCGM_FI_DEV_GPU_UTIL`, `DCGM_FI_DEV_FB_USED`, `DCGM_FI_DEV_FB_FREE`, `DCGM_FI_DEV_POWER_USAGE`, `DCGM_FI_DEV_GPU_TEMP` — ou leurs noms à 4.9.0 s'ils ont changé — avec les labels `gpu`, `UUID`, `modelName`, `Hostname`, `pod`, `namespace`, `container`.

- [ ] **Step 1 : noms réels.** Relever les noms, types, unités et labels dans `etc/default-counters.csv` de `NVIDIA/dcgm-exporter` à l'étiquette `4.9.0` et écrire `test/policy/testdata/dcgm-4.9.0-sample.txt` au format d'exposition Prometheus (la Tâche 6 le remplace par un relevé du lab). Trouver l'étiquette exacte de l'image (`docker manifest inspect`) et ses architectures.
- [ ] **Step 2 : exportateur factice.** `internal/fakedcgm` : serveur HTTP `/metrics` et `/healthz`, 2 GPU simulés (`modelName` « NVIDIA L4 », 23 034 Mio), charge rejouable (profil déterministe fonction de l'heure : même courbe à chaque passage), utilisation attribuée à des pods fictifs des espaces `tenant-*`. Lancé par `jazo-operator fake-dcgm --listen :9400` : l'image de l'opérateur est réutilisée (ADR 0004), aucune image de plus à fabriquer. Ressources du pod : 10m / 32Mi demandés, 64Mi de limite.
- [ ] **Step 3 : test de politique.** Les noms et labels exposés par `internal/fakedcgm` sont un sous-ensemble de ceux de `dcgm-4.9.0-sample.txt` (Review Focus 4).
- [ ] **Step 4 : composant DCGM du profil `cloud`.** Sans nœud GPU, le DaemonSet n'a aucun pod. Si le GPU Operator de Kapsule fournit déjà un DCGM Exporter, la Tâche 6 tranche (note dans `docs/j2c-reste-a-faire.md`).
- [ ] **Step 5 : commit** `feat(monitoring): DCGM exporter on cloud, fake exporter on local with identical metric names`

---

### Task 5: Contrôle préalable, `jazo status` et script du scénario C2

**Files:**
- Create: `demo/c2/scenario.sh`, `demo/c2/README.md`, `docs/adr/0009-kai-fractions-non-memory-enforced.md`
- Modify: `internal/preflight/cloud.go` (+ test), `internal/cli/status.go` (+ test), `docs/lab.md`, `docs/architecture.md`

**Interfaces:**
- Consumes : `--gpu-fraction` (Tâche 2), `jazo tenant create --gpu-quota` (J2a), `make lab-gpu-on` / `make lab-gpu-off` (J2b).

- [ ] **Step 1 : contrôle `gpu`** dans `internal/preflight/cloud.go` : avertissement (jamais un échec) quand aucun nœud n'a de `nvidia.com/gpu` allouable, avec le message « aucun nœud GPU : les modèles vLLM resteront en attente ».
- [ ] **Step 2 : `jazo status`** : ligne GPU — nœuds GPU, GPU alloués / totaux, et par file KAI le quota et l'usage ; « — » sans KAI ou sans GPU ; un `ModelDeployment` en `Pending/NoGPUNode` apparaît avec sa raison.
- [ ] **Step 3 : `demo/c2/scenario.sh`** (bash, `set -euo pipefail`, aucun secret affiché, chaque étape horodatée dans un fichier de mesures) :
  1. vérifie un nœud GPU prêt ;
  2. `jazo tenant create equipe-a --gpu-quota 0.5` et `equipe-b --gpu-quota 0.5` ;
  3. `jazo model deploy qwen2.5-7b-instruct-awq --tenant equipe-a --alias chat-a --gpu-fraction 0.5 --max 2`, de même pour `equipe-b` (`chat-b`, `--max 1`) ; mesure du délai jusqu'à `Running` ;
  4. vérifie que les deux instances sont sur le même GPU (mémoire par processus) ;
  5. trafic sur `chat-a` (`demo/traffic.py`) jusqu'à dépasser `queueTarget` : KEDA demande 2 réplicas, le second reste en attente (GPU plein) ;
  6. `jazo model delete` de `chat-b` : le second réplica de A démarre, hors quota ;
  7. redéploiement de `chat-b` : KAI reprend 0,5 GPU à A (réclamation entre files, D14) ; mesure du délai de reprise ;
  8. mesures : jetons par seconde par instance, latence p95, délais ; nettoyage des deux locataires.
- [ ] **Step 4 : ADR 0009** : fractions KAI non isolées en mémoire, `--gpu-memory-utilization` dérivé de la fraction, DRA écarté, réclamation entre files plutôt que préemption stricte, exportateur factice dans le binaire de l'opérateur. `docs/lab.md` : procédure d'une session GPU (allumage, scénario, extinction, destruction, coût).
- [ ] **Step 5 : commit** `feat(cli): GPU preflight and status, C2 scenario script, ADR 0009`

---

### Task 6: Session sur le lab — C2 mesuré

Exécutée par le contrôleur de la session (identifiants du lab, dépense réelle), pas par un sous-agent ; un défaut de code trouvé pendant la session repart en correction auprès d'un implémenteur, avec revue.

**Files:**
- Create: `docs/c2-rapport.md`
- Modify: `test/policy/testdata/dcgm-4.9.0-sample.txt` (relevé réel), `docs/j2c-reste-a-faire.md`, `docs/lab.md`, `docs/architecture.md`

- [ ] **Step 1 : annoncer à Ayo la durée et le coût prévus de la session avant d'allumer le pool GPU.**
- [ ] **Step 2 : reconnaissance** (pool L4 allumé) : labels `nvidia.com/gpu.*` des nœuds, teintes, classe d'exécution, présence d'un DCGM Exporter fourni par Kapsule, version du device plugin ; ajuster le composant DCGM si doublon.
- [ ] **Step 3 :** `jazo upgrade` du lab avec le binaire J2c, puis `demo/c2/scenario.sh` ; observer les Review Focus 1, 2 et 3.
- [ ] **Step 4 :** relevé des métriques DCGM réelles dans `testdata`, test de politique rejoué.
- [ ] **Step 5 :** `make lab-gpu-off`, `make lab-destroy`, `make lab-verify-empty` ; durée GPU et coût consignés.
- [ ] **Step 6 :** `docs/c2-rapport.md` (mesures, coût, écarts) ; commit `docs(c2): GPU sharing, autoscaling and reclaim measured on the lab`

---

## Self-review

- Spec §5.2 cloud : vLLM (T2), KAI (T3), KEDA sur la file vLLM (T2), DCGM (T4), GPU Operator fourni par Kapsule ; DRA écarté et consigné (T5). §5.3 : `spec.runtime`, `spec.gpu.{count,fraction}`, `spec.autoscaling.queueTarget` (T2), file KAI du `Tenant` (J2a, vérifiée en T3). §5.7 : métriques vLLM, DCGM, KAI collectées ; les vues Grafana sont J3. C2 démontré et mesuré en T6, avec la réclamation entre files de D14.
- Review Focus : 1 → T2/T6, 2 → T2/T6, 3 → T2/T6, 4 → T4, 5 → T2.
- Noms cohérents entre tâches : `Entry.Repo/Revision/Quantization/ContextLength` (T1 → T2), `--gpu-fraction` (T2 → T5), `kai.scheduler/queue` = nom du locataire (T2 ↔ T3), raisons `NoGPUNode`/`InsufficientGPUMemory`/`RuntimeCrash` (T2 → T5).
