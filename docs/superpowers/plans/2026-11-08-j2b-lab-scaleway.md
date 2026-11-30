# J2b — Lab Scaleway et profil `cloud` — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Un lab Scaleway reproductible, créé et détruit par OpenTofu, à coût nul au repos, sur lequel `jazo install --profile cloud` installe la même plateforme qu'en local en moins de 60 minutes, joignable en HTTPS public avec des certificats Let's Encrypt.

**Architecture:** `lab/` contient deux racines OpenTofu : `bootstrap` (projet Scaleway, application IAM et clé, bucket d'état) et `main` (réseau privé, cluster Kapsule, pool CPU permanent, pool GPU à taille 0 par défaut, espace de registre, IP fixe de load balancer). `platform-core/clusters/cloud/` est un overlay Flux qui remplace la CA locale par Let's Encrypt (HTTP-01 par hôte via Gateway API), expose Envoy Gateway par un Service `LoadBalancer` Scaleway sur l'IP réservée et tire l'artefact depuis le registre Scaleway avec un secret de tirage. Le CLI apprend le profil `cloud` : kubeconfig fourni, pas de k3d, registre authentifié, domaine `<ip>.sslip.io` par défaut.

**Tech Stack:** OpenTofu 1.12.1, provider `scaleway/scaleway` 2.91.0, Kapsule 1.37.1 (Cilium), nœud `POP2-2C-8G`, pool GPU `L4-1-24G` (taille 0 par défaut), backend S3 Scaleway + chiffrement d'état OpenTofu (`pbkdf2`), cert-manager v1.21.3 (`config.gatewayAPI.enabled=true`), Let's Encrypt staging puis production, registre `rg.fr-par.scw.cloud`, Flux `OCIRepository.secretRef`.

**Spec:** `docs/superpowers/specs/2026-11-07-jazo-platform-design.md` §5.2 (profils), §5.6 (install cloud, kubeconfig fourni), §5.10 (TLS, secrets du lab), §6 (modules Terraform, cycle on/off du pool GPU). Décisions D9 à D12 de `2026-11-08-j2-overview.md`.

## Global Constraints

- Aucun secret en clair dans `lab/` ni dans Git : clés Scaleway par variables d'environnement (`SCW_ACCESS_KEY`, `SCW_SECRET_KEY`, `SCW_DEFAULT_PROJECT_ID`), phrase de passe d'état dans `~/.jazo/lab/state-passphrase` (0600, générée une fois par `openssl rand -hex 32`) lue dans `TF_VAR_state_passphrase` par le Makefile ; `lab/out/` (kubeconfig, sorties) est ignoré par Git.
- Coût nul au repos : `gpu_pool_size` vaut 0 par défaut ; `make lab-gpu-off` fait partie de toute procédure de fin de session ; `tofu destroy` doit laisser zéro ressource facturable (vérifié par `scw` après destruction).
- Versions exactes : provider 2.91.0, Kapsule 1.37.1 ; `tofu validate` et `tofu fmt -check` en CI sans aucun `apply`.
- Le profil `cloud` réutilise les composants de `local` ; seules les différences vivent dans `clusters/cloud/` et dans des patches. `kustomize build` des deux profils passe en CI.
- `jazo install --profile cloud` ne crée aucune ressource Scaleway : il reçoit un kubeconfig, un domaine et un registre, et ne touche qu'au cluster.
- Let's Encrypt : issuer `letsencrypt-staging` par défaut sur le lab ; `letsencrypt-prod` par bascule explicite (`tls.issuer: prod` dans `jazo.yaml`) ; jamais plus de trois hôtes par cluster (api, auth, grafana).
- Textes utilisateur en français ; `docs/architecture.md` mis à jour avec chaque tâche qui change un flux, un port, un secret ou un composant.

## Review Focus

1. **Le load balancer n'obtient pas l'IP réservée** (mauvaise zone ou annotation) : l'utilisateur attend un échec explicite de `jazo preflight` (« l'IP du domaine ne correspond pas au Service ») plutôt qu'un Let's Encrypt qui échoue en silence. Test à la Tâche 4 (préflight compare l'IP résolue du domaine à l'IP du Service `envoy-gateway` une fois créé, avec un délai de 5 min).
2. **Limite de débit Let's Encrypt** (sslip.io partagé) : avec l'issuer de staging, un échec `Order` doit remonter dans `jazo install` comme message clair (« certificat refusé par Let's Encrypt : … ») au lieu d'un dépassement de délai anonyme. Test à la Tâche 3 (`healthCheckExprs` sur `Certificate` et lecture de l'événement d'erreur).
3. **`tofu destroy` avec un pool GPU allumé** : la destruction doit réussir et ne laisser ni volume, ni LB, ni IP orpheline (`delete_additional_resources = true`, IP réservée détruite en dernier). Test manuel à la Tâche 1 consigné dans le rapport, puis vérification `scw` scriptée (`make lab-verify-empty`).
4. **Relance de `jazo install --profile cloud` après expiration du secret de registre** : la relance doit recréer le secret de tirage depuis l'environnement et Flux doit reprendre. Test à la Tâche 4.
5. **Deux architectures** : le pool CPU est amd64 alors que le Mac de développement est arm64 ; l'image de l'opérateur poussée doit être celle de l'architecture des nœuds. Test à la Tâche 4 (lecture de `nodeInfo.architecture`, image amd64 poussée).

---

### Task 1: `lab/bootstrap` et `lab/main` en OpenTofu

**Files:**
- Create: `lab/README.md` (procédure : variables d'environnement, `make lab-bootstrap`, `make lab-apply`, `make lab-gpu-on/off`, `make lab-destroy`, `make lab-verify-empty`, coûts), `lab/bootstrap/{main.tf,variables.tf,outputs.tf,versions.tf}` (projet `jazo-lab`, application IAM `jazo-lab-tofu` + policy limitée au projet (`KubernetesFullAccess`, `ContainerRegistryFullAccess`, `ObjectStorageFullAccess`, `LoadBalancerFullAccess`, `VPCFullAccess`, `InstancesFullAccess`, `IPAMFullAccess` ; noms vérifiés par `scw iam permission-set list` à l'exécution), clé API de l'application écrite dans la sortie sensible, bucket `jazo-lab-tfstate` avec versioning), `lab/main/{versions.tf,backend.tf,encryption.tf,network.tf,cluster.tf,pools.tf,registry.tf,lb.tf,variables.tf,outputs.tf}`, `lab/main/jazo.cloud.yaml.tftpl` (gabarit de `jazo.yaml` rendu avec le domaine, le registre et le kubeconfig), `lab/.gitignore` (`out/`, `*.tfstate*`, `.terraform/`)
- Modify: `Makefile` (cibles `lab-*`), `.github/workflows/ci.yml` (job `lab-validate` : `tofu fmt -check`, `tofu init -backend=false`, `tofu validate` sur les deux racines)

**Interfaces:**
- Produces (sorties de `lab/main`) : `kubeconfig_path` (`lab/out/kubeconfig`, écrit par `local_sensitive_file`), `lb_ip`, `domain` (`<lb_ip>.sslip.io` sauf `var.domain`), `registry_endpoint` (`rg.fr-par.scw.cloud/jazo-lab`), `jazo_config_path` (`lab/out/jazo.yaml`), `cluster_id`.
- Variables : `kubernetes_version` (défaut `1.37.1`), `cpu_node_type` (`POP2-2C-8G`), `cpu_pool_size` (1), `gpu_node_type` (`L4-1-24G`), `gpu_pool_size` (0), `zone` (`fr-par-2`), `region` (`fr-par`), `domain` (défaut `lab.jazo-groupe.fr` ; vide = repli `<ip>.sslip.io`), `parent_domain` (`jazo-groupe.fr`, zone existante dans Scaleway DNS), `tls_issuer` (`staging`), `tls_mode` (`dns01` par défaut quand `domain` est défini, sinon `http01`).
- Ressources clés : `scaleway_vpc_private_network`, `scaleway_k8s_cluster` (`type = "kapsule"`, `cni = "cilium"`, `delete_additional_resources = true`, `private_network_id`), `scaleway_k8s_pool` ×2 (GPU : `size = var.gpu_pool_size`, `min_size = 0`, `autoscaling = false`, `root_volume_size_in_gb = 100`), `scaleway_registry_namespace` (privé), `scaleway_lb_ip` (zone `fr-par-2`).

- [ ] **Step 1: Write validation tests first** : `test/lab/validate_test.go` (build tag `lab`) exécute `tofu fmt -check` et `tofu validate` sur les deux racines et vérifie les valeurs par défaut (`gpu_pool_size` = 0, version 1.37.1) en lisant `variables.tf`.
- [ ] **Step 2: Run** `go test -tags lab ./test/lab/` — Expected: FAIL (fichiers absents).
- [ ] **Step 3: Implement the OpenTofu roots** ; `tofu init` avec le registre OpenTofu ; `tofu plan` contre le compte (lecture seule) doit lister exactement : 1 PN, 1 cluster, 2 pools, 1 registre, 1 IP.
- [ ] **Step 4: Apply once for real** (`make lab-bootstrap` puis `make lab-apply`, pool GPU à 0) : relever la durée, le kubeconfig, `kubectl get nodes` (1 nœud `Ready`, architecture amd64), `kubectl get sc` (nom de la classe par défaut, consigné dans `lab/README.md`), le coût prévisionnel ; puis `make lab-destroy` et `make lab-verify-empty` (Review Focus 3).
- [ ] **Step 5: Commit** — `git commit -m "feat(lab): Scaleway Kapsule lab in OpenTofu (bootstrap, cluster, pools, registry, fixed IP)"`

---

### Task 2: Profil `cloud` dans `platform-core`

**Files:**
- Create: `platform-core/clusters/cloud/*.yaml` (mêmes Kustomizations que `local`, chemins `./infrastructure/configs/cloud` et `./models/cloud`), `platform-core/infrastructure/configs/cloud/{kustomization,issuers,gateway,certificates,envoyproxy}.yaml` (ClusterIssuer `letsencrypt-staging` et `letsencrypt-prod` avec solveur `http01.gatewayHTTPRoute` (parentRefs → Gateway `jazo`) ; Gateway `jazo` avec trois écouteurs HTTPS nommés par hôte (`api`, `auth`, `grafana`) et un écouteur HTTP pour les défis et la redirection ; trois `Certificate` (issuer choisi par `${JAZO_TLS_ISSUER}`) ; `EnvoyProxy` avec `spec.provider.kubernetes.envoyService.loadBalancerIP: ${JAZO_LB_IP}` et annotations Scaleway `service.beta.kubernetes.io/scw-loadbalancer-type: LB-S`, `scw-loadbalancer-zone: fr-par-2`), `platform-core/models/cloud/qwen2-5-0-5b.yaml` (même `ModelDeployment` qu'en local tant que J2c n'est pas livré)
- Modify: `platform-core/infrastructure/controllers/cert-manager.yaml` (`config.gatewayAPI.enabled: true`, valable pour les deux profils), `platform-core/components/monitoring/kube-prometheus-stack.yaml` (URL Grafana déjà paramétrée par `JAZO_DOMAIN`/`JAZO_HTTPS_PORT` ; port 443 en cloud), `platform-core/VERSIONS.md`, `test/policy/layering_test.go` (les deux profils ont le même graphe), `Makefile` (`kustomize-check` parcourt `clusters/*`)

**Interfaces:**
- Produces: variables de substitution supplémentaires `JAZO_TLS_ISSUER` (`letsencrypt-staging`|`letsencrypt-prod`), `JAZO_LB_IP`, `JAZO_REGISTRY_SECRET` (nom du secret de tirage) ; en local elles sont présentes mais inutilisées.
- Consumes: Tâche 1 (IP, domaine).

- [ ] **Step 1: Write the failing tests** : `layering_test.go` (profil `cloud` listé, même graphe, `wait: true`) ; `TestCloudGatewayHasThreeHTTPSListeners` ; `TestCloudCertificatesUseIssuerVariable` ; `kustomize-check` sur `clusters/cloud`.
- [ ] **Step 2: Run** `go test ./test/policy/... && make kustomize-check` — Expected: FAIL.
- [ ] **Step 3: Implement** — Step 4: tests PASS — Step 5: Commit `git commit -m "feat(platform-core): cloud profile with Let's Encrypt HTTP-01 and Scaleway load balancer"`

---

### Task 3: Santé des certificats et messages d'erreur Let's Encrypt

**Files:**
- Modify: `platform-core/clusters/cloud/infra-configs.yaml` (`healthCheckExprs` sur `cert-manager.io/v1 Certificate` : `Ready=True`), `internal/flux/wait.go` (quand une `Kustomization` échoue sur un `Certificate`, lire les événements `Warning` de l'`Order`/`Challenge` associés et les afficher), `internal/flux/wait_test.go`

- [ ] **Step 1: Write the failing test** : `TestWaitReady_explainsCertificateFailure` (faux cluster avec un `Certificate` non prêt et un événement « too many certificates already issued » → message contenant la phrase et le nom de l'hôte).
- [ ] **Step 2–5:** fail → implement → pass → Commit `git commit -m "feat(flux): surface Let's Encrypt order failures during reconciliation"`

---

### Task 4: `jazo install --profile cloud`

**Files:**
- Modify: `internal/config/config.go` (`Kubeconfig string`, `Registry{Host, Namespace string; Auth RegistryAuth{User string; PasswordEnv string}}`, `TLS{Issuer string}`, `LoadBalancerIP string` ; validation : profil `cloud` exige `kubeconfig`, `domain`, `registry.host`, `loadBalancerIP`), `internal/preflight/cloud.go` (nouveaux contrôles : kubeconfig lisible et API joignable, ≥ 1 nœud `Ready`, classe de stockage par défaut présente, `kubectl auth can-i '*' '*'`, résolution DNS du domaine = `loadBalancerIP`, connexion au registre (`crane` `ping` + authentification), version Kubernetes ≥ 1.35), `internal/installer/installer.go` et `steps.go` (en `cloud` : pas d'étapes 2 et 3 ; étape 5 pousse `platform-core` et l'image de l'opérateur amd64 vers `rg.fr-par.scw.cloud/<ns>/jazo/...` avec authentification `nologin`/`SCW_SECRET_KEY` ; étape 6 crée aussi le Secret `flux-system/jazo-registry` (`dockerconfigjson`) ; étape 7 ajoute `secretRef` à l'`OCIRepository` ; étape 8 attend aussi le Service `envoy-gateway` avec l'IP attendue (Review Focus 1) ; étape 9 joint `https://api.<domaine>` avec la CA de staging Let's Encrypt embarquée quand l'issuer est `staging`), `internal/artifact/push.go` (`Push` avec `authn.Basic` quand des identifiants sont fournis ; HTTP clair toujours refusé hors bouclage), `internal/opimage/push.go` (idem), `internal/secrets/vars.go` (`JAZO_TLS_ISSUER`, `JAZO_LB_IP`, `JAZO_REGISTRY_SECRET`, `JAZO_HTTPS_PORT=443`), `internal/cli/install.go` (`--kubeconfig`), `internal/state` (`Profile`, `Domain`, `Registry`)
- Test: `internal/config/config_test.go`, `internal/preflight/cloud_test.go`, `internal/installer/installer_test.go` (`TestRun_cloudSkipsK3dAndUsesRegistryAuth`, `TestRun_cloudRecreatesRegistrySecret` (Review Focus 4), `TestRun_cloudPushesNodeArchImage` (Review Focus 5), `TestRun_cloudFailsWhenLBIPMismatch`)

- [ ] **Step 1: Write the failing tests** — Step 2: Run `make test` — Expected: FAIL.
- [ ] **Step 3: Implement** — l'identifiant du registre n'est jamais écrit dans `cluster.yaml` ; `jazo status` affiche le profil et le domaine.
- [ ] **Step 4: Run tests and lint** — Expected: PASS.
- [ ] **Step 5: Commit** — `git commit -m "feat(installer): cloud profile on a provided kubeconfig with authenticated registry"`

---

### Task 5: Validation réelle sur le lab et mesure < 60 min

**Files:**
- Create: `scripts/lab-e2e.sh` (`make lab-apply` → `jazo preflight --config lab/out/jazo.yaml` → `jazo install --profile cloud --config lab/out/jazo.yaml` chronométré → appel chat public (`--cacert` CA de staging) → `jazo status` → `demo/traffic.py --base-url https://api.<domaine>/v1 --duration 60` → `jazo upgrade` (J2a) → rapport JSON dans `lab/out/report.json`), `docs/lab.md` (procédure, mesures, coûts constatés, captures)
- Modify: `Makefile` (`lab-e2e`), `docs/architecture.md` (profil `cloud` : section 1 et 5 et 10), `docs/adr/0006-lab-tls-sslip-http01.md` (D9, avec la bascule DNS-01 quand un domaine existe)

- [ ] **Step 1: Run the full lab e2e once** (pool GPU éteint) ; attendu : installation < 60 min (cible interne : < 20 min), chat 200, Grafana joignable en HTTPS avec certificat de staging. Consigner les durées et le coût de la session (`scw billing consumption`).
- [ ] **Step 2: Destroy and verify empty** (`make lab-destroy && make lab-verify-empty`).
- [ ] **Step 3: Commit** — `git commit -m "docs(lab): first cloud install measured; lab e2e script and ADR 0006"`

---

### Task 6 : DNS-01 Scaleway et certificat joker sur `lab.jazo-groupe.fr` (mode par défaut du lab ; HTTP-01/sslip.io reste le repli testé en Tâche 2)

**Files:**
- Create: `platform-core/infrastructure/controllers/scaleway-webhook.yaml` (chart `scaleway/scaleway-certmanager-webhook` 0.1.3 depuis https://helm.scw.cloud, secret `cert-manager/scaleway-dns` créé par `jazo install` depuis `SCW_ACCESS_KEY`/`SCW_SECRET_KEY`), `platform-core/infrastructure/configs/cloud/issuer-dns01.yaml` (ClusterIssuer `letsencrypt-dns` avec solveur `dns01.webhook` `groupName: acme.scaleway.com`, `solverName: scaleway`), `lab/main/dns.tf` (`scaleway_domain_zone` pour `var.domain`, enregistrement `A` joker vers `lb_ip`)
- Modify: `platform-core/infrastructure/configs/cloud/certificates.yaml` (un `Certificate` joker `*.<domaine>` quand `JAZO_TLS_MODE=dns01`), `internal/config` (`tls.mode: http01|dns01`), tests de politique et d'installeur correspondants

- [ ] **Steps:** tests d'abord (rendu conditionnel, secret créé, préflight vérifie la délégation NS de la zone) → implémentation → validation sur le lab → Commit `git commit -m "feat(cloud): DNS-01 wildcard certificates with the Scaleway webhook"`

---

## Self-review

- Spec §5.2 : Kapsule par Terraform, pool GPU L4 (éteint par défaut), CSI Scaleway (classe par défaut), registre (Scaleway Container Registry tient lieu de Harbor en J2 ; Harbor arrive avec le miroir en J4, consigné dans `docs/lab.md`). §5.6 : `cloud` sur kubeconfig fourni, pas de création de cluster par le CLI. §5.10 : Let's Encrypt (HTTP-01 par défaut, DNS-01 conditionnel), secrets jamais en clair (état chiffré, variables d'environnement).
- Review Focus : 1 → T4, 2 → T3, 3 → T1, 4 → T4, 5 → T4.
- Dépendances : T4 consomme l'image de l'opérateur de J2a (Tâche 9 de J2a) ; si J2b est exécuté avant J2a, l'étape « image de l'opérateur » est ignorée et le profil `cloud` installe le modèle statique de J1 (branche de compatibilité explicitement testée).
