# JAZO — Plateforme d'orchestration IA souveraine : conception v1

- Date : 7 novembre 2026
- Auteur : Ayo (décisions) et Claude (rédaction, choix marqués « mon choix »)
- Statut : validé par Ayo le 7 novembre 2026
- Source : `docs/plan-jazo.md` (plan en 7 phases) et la discussion d'origine

Ce document décrit ce qu'on construit jusqu'à la première démo client (mi-mars 2027), pourquoi, et les choix déjà pris. Un constructeur compétent doit pouvoir en tirer un plan sans revenir vers nous. Les sections 5 et 6 séparent ce qui est décidé de ce qui lui est laissé. La section 8 liste chaque décision et qui l'a prise.

## 1. Intention

On construit une **distribution souveraine d'infrastructure IA** : un produit qui transforme des serveurs GPU (on-prem, bare-metal ou cloud souverain) en plateforme IA prête à l'emploi en une journée, avec catalogue de modèles, gateway LLM, dashboard de pilotage et dossier de conformité. L'analogie : ce que Rancher et OpenShift ont fait pour Kubernetes, pour l'IA d'entreprise en Europe.

**Pourquoi maintenant.** L'ordonnanceur GPU vient d'être commoditisé : NVIDIA a publié Run:ai en open source (octobre 2026), KAI Scheduler et le driver DRA sont à la CNCF. Gang scheduling, GPU fractionnés et quotas par équipe sont gratuits et sur Kubernetes. Dans le même temps, les grandes entreprises rapatrient leurs LLM on-premise (RGPD, NIS 2, Cloud Act) et la charge day-2 (upgrades, sécurité, fiabilité) retombe sur leurs équipes. C'est ce vide qu'on comble.

**Ce qu'on ne refait pas.** L'ordonnanceur, le moteur d'inférence, la gateway. On les intègre, on les package, on les rend opérables par l'équipe infra du client.

**Cible.** ETI et grands comptes français en secteurs régulés (banque, santé, industrie, secteur public), persona n°1 : DSI ou responsable infra qui a déjà, ou va acheter, 4 à 32 GPU. Niche : le on-prem/hybride que le client opère lui-même avec notre outil. On n'est pas un cloud.

**Promesse.** « Vos GPU deviennent une plateforme IA souveraine, pilotée et conforme, en une journée. »

## 2. Le fil conducteur : la démo de 15 minutes

Tout ce qu'on construit est jugé sur sa contribution à ce scénario, joué de bout en bout devant un DSI :

1. **Installation** : `jazo install` sur un cluster vierge, chronométré.
2. **Déploiement d'un modèle** : un modèle du catalogue (Mistral, Qwen) servi en un clic ou une ligne de YAML.
3. **Appel API depuis une app métier** : l'app appelle l'API compatible OpenAI avec une clé de locataire ; quota et audit s'enregistrent.
4. **Dashboard** : utilisation GPU, coût par équipe, latence et tokens par modèle, journal d'audit.

**Comment les 15 minutes se jouent** (mon choix) : l'installation ne tient pas en direct dans le créneau (jusqu'à 60 min sur le lab). Elle est montrée en enregistrement accéléré avec le chronomètre imprimé par `jazo install`, et un second cluster déjà installé sert aux étapes 2 à 4. Les poids des modèles de la démo sont pré-positionnés dans le miroir S3 : le déploiement de l'étape 2 se mesure en dizaines de secondes, pas en minutes. Si le temps le permet, un `jazo install --profile local` tourne en parallèle sur le portable pour montrer l'outil en vrai. Le kit de démo (J5) contient donc : l'enregistrement, un cluster lab chaud, le portable, et le budget lab de la journée.

Critères de succès du POC (définition de « fini » pour la v1) :

| # | Critère | Mesuré comment |
| --- | --- | --- |
| C1 | Cluster vierge → premier appel LLM en moins de 60 minutes | `jazo install` imprime le temps écoulé, sur le lab cloud |
| C2 | Deux équipes avec quotas séparés se partagent un même GPU | Deux `Tenant`, chacun avec son `ModelDeployment` en fraction de GPU (KAI) sur le même GPU. Le test de charge (k6) sature le modèle de l'équipe A : l'autoscaling (section 5.3) demande une réplique de plus, qui dépasse le quota de A ; KAI la met en file ou préempte selon les priorités configurées. La vue Capacité GPU montre les files et la préemption |
| C3 | Dashboard : utilisation GPU, coût par équipe, latence/tokens par modèle, journal d'audit | Les 6 vues de la section 5.7 avec des données réelles du lab |
| C4 | Fonctionne sans accès internet | **Préparé, pas livré en v1** (décision Ayo) : images épinglées par digest, miroir Harbor et `jazo mirror sync` dès J4 ; le bundle hors-ligne vient en Phase 5 |

## 3. Objectifs, non-objectifs, anti-objectifs

**Objectifs v1 (avant la première démo client, mi-mars 2027)**

- O1. `jazo install` : cluster vierge → premier appel LLM en moins de 60 min sur le lab cloud, moins de 15 min sur un k3d local.
- O2. Multi-locataire : locataires avec quota GPU, quota tokens/mois, modèles autorisés ; partage d'un GPU prouvé.
- O3. Catalogue de modèles versionné, déploiement déclaratif avec autoscaling 1→N, API compatible OpenAI derrière une gateway avec SSO, clés, quotas, audit et routage par nom logique.
- O4. Dashboard de pilotage en 6 vues, avec modèle de coût (coût GPU-heure réparti au prorata de l'usage mesuré).
- O5. Déclaratif et versionné : la plateforme est décrite par `platform-core` à une version donnée plus un overlay dérivé de `jazo.yaml`, publiés comme artefact OCI que Flux suit ; un upgrade est un nouvel artefact ; tout ce que fait la console est faisable en CLI et en YAML.
- O6. Air-gap préparé : images par digest, miroir d'images et de modèles rempli par `jazo mirror sync`, aucun appel sortant à l'exécution par défaut.
- O7. Base de sécurité dès le départ : TLS partout, Pod Security « restricted » sur les namespaces locataires, NetworkPolicies par défaut, secrets jamais en clair dans un dépôt.

**Non-objectifs v1 (plus tard, ou jamais)**

- Entraînement et fine-tuning (Kueue + Ray viendront après la première démo).
- Multi-cluster, fédération.
- Livraison du bundle air-gap (USB/ISO, mise à jour par bundle signé) : Phase 5.
- Scale-to-zero avec réveil à la requête (exige un activateur qui retient l'appel pendant le démarrage d'un 7B) : après la démo. En v1, le minimum de répliques est 1.
- Console et dashboards cloisonnés par locataire : la v1 est la vue plateforme-admin (persona DSI). Les rôles `tenant-admin` et `viewer` existent dans l'API avec un filtrage par locataire, mais les dashboards Grafana ne sont visibles que par `platform-admin`.
- IdP externe sans Keycloak : Keycloak est toujours installé et reste l'émetteur OIDC de tous les composants ; le client y fédère son AD/Entra ID (Phase 5).
- Qualification SecNumCloud (portée par l'hébergeur ; on documente la compatibilité).
- Facturation réelle (chargeback) : on fait du showback, pas des factures.
- Stockage des prompts et réponses : désactivé par défaut, option activable par locataire.
- Mode Git chez le client (`jazo gitops export` : Flux suit un dépôt du client au lieu de l'artefact OCI) : après la démo.
- Provisionnement RKE2 par SSH sur un inventaire de machines : après la première démo (voir 5.6).
- Validation du GPU Operator sur RKE2 : pas de bare-metal dans le budget v1, on le dit explicitement (voir 5.2).
- Application mobile, marketplace de modèles tiers, GPU non-NVIDIA (AMD viendra, pas en v1).

**Anti-objectifs (ce qui ferait un échec même si ça marche)**

- Un produit que seule notre équipe sait opérer. L'équipe infra du client doit pouvoir l'upgrader seule.
- Une dépendance cachée à un cloud américain ou une télémétrie sortante.
- Un fork de l'ordonnanceur, de vLLM ou de la gateway.
- Une console qui fait des choses que le CLI et le YAML ne font pas.
- Un « Grafana nu » comme interface produit.
- Une démo qui ne tourne que sur notre machine.
- Un composant en fin de vie dans le socle (un RSSI le relèvera : c'est pour ça qu'ingress-nginx, retiré en mars 2026, est exclu).

## 4. Contraintes

- **Développement sur Mac Apple Silicon, sans GPU.** Le profil `local` doit tourner sur k3d (Linux arm64 dans Docker) avec un moteur d'inférence CPU. Le GPU réel n'existe que sur le lab.
- **Temps** : 2 à 3 jours par semaine à côté des missions. Première démo client visée mi-mars 2027.
- **Lab** : cloud GPU à l'heure, plafond ≈ 300 €/mois, coût nul au repos. Fournisseur : Scaleway (mon choix, section 8). Pool GPU L4 par défaut ; H100 uniquement pour un test ciblé, pool éteint hors sessions.
- **Clients** : français, régulés, données on-prem. Interface et documentation produit en français ; code, commits et noms techniques en anglais.
- **Licence** : open-core. Ouvert (Apache 2.0) : socle GitOps, CLI, opérateur, CRDs. Fermé : console, API de contrôle, rapports de conformité. On démarre en **un seul monorepo privé** dont les répertoires suivent la future scission.
- **Reproductibilité** : toutes les versions de charts et tous les digests d'images sont épinglés.
- **Prérequis externes** : un nom de domaine public (DNS chez Scaleway) et des certificats Let's Encrypt sont nécessaires dès J2 pour une démo dans un navigateur ; un compte Scaleway avec clés API ; un jeton Hugging Face pour les modèles à accès restreint.

## 5. Architecture décidée

### 5.1 Vue d'ensemble

```
┌──────────────────────────────────────────────────────────────────┐
│  Console (Next.js, fermé)        CLI jazo (Go, ouvert)           │
│        │ REST + OIDC                    │ kubectl + artefacts     │
│  jazo-api (Go, fermé)                   │                         │
│        │                                │                         │
├────────▼────────────────────────────────▼─────────────────────────┤
│  Couche produit (ouvert)                                          │
│  CRDs jazo.ai/v1alpha1 : ModelDeployment · Tenant · ApiKey       │
│  jazo-operator (controller-runtime)                               │
├───────────────────────────────────────────────────────────────────┤
│  Socle platform-core (Flux, ouvert)                               │
│  Keycloak · LiteLLM · KAI Scheduler · KEDA · vLLM / llama.cpp     │
│  Prometheus + DCGM + Loki + OTel · Grafana · Harbor · MinIO/S3    │
│  cert-manager · Envoy Gateway (Gateway API) · Longhorn (onprem)   │
├───────────────────────────────────────────────────────────────────┤
│  Kubernetes : k3d (local) · Kapsule (cloud) · RKE2 (onprem)       │
│  NVIDIA GPU Operator + driver DRA (cloud, onprem)                 │
└───────────────────────────────────────────────────────────────────┘
```

Deux niveaux d'état, et c'est important pour le modèle déclaratif :

- **Configuration de plateforme** (quelles briques, quelles versions, quel profil, quelles valeurs) : `platform-core` à une version donnée + l'overlay dérivé de `jazo.yaml`, appliqués par Flux. Un upgrade est un changement de version.
- **Objets de travail** (locataires, modèles déployés, clés) : des CRDs. On les crée par CLI, par API (console) ou par YAML appliqué par Flux depuis un dépôt du client s'il le souhaite. Les trois chemins produisent les mêmes objets.

### 5.2 Profils

Un profil est un overlay Flux (`platform-core/clusters/<profil>/`) : mêmes briques, valeurs différentes.

| | `local` | `cloud` | `onprem` |
| --- | --- | --- | --- |
| Kubernetes | k3d créé par `jazo install` | Scaleway Kapsule créé par Terraform (`lab/`), pool GPU L4 | RKE2 existant, profil `cis` (kubeconfig fourni en v1) |
| GPU | aucun | GPU Operator + DRA | GPU Operator + DRA (non validé en v1) |
| Inférence | llama.cpp server (image multi-arch, modèle GGUF ≈ 0,5 B) | vLLM | vLLM |
| Métriques GPU | exporter factice `demo/fake-dcgm` (mêmes noms de métriques que DCGM) | DCGM Exporter | DCGM Exporter |
| Ordonnancement | KAI si une image arm64 existe, sinon ResourceQuota seul (le constructeur vérifie) | KAI Scheduler | KAI Scheduler |
| Autoscaling | KEDA (sur métriques llama.cpp ou LiteLLM) | KEDA sur la file vLLM | KEDA sur la file vLLM |
| Stockage | local-path + MinIO | CSI Scaleway + Object Storage | Longhorn + MinIO |
| Registre | registre `registry:2` minimal (Harbor n'a pas d'image arm64 officielle) | Harbor | Harbor, obligatoire |
| Validation v1 | e2e en CI à chaque commit | e2e sur le lab à chaque jalon | `kustomize build` en CI + un test de fumée en J4 sur des VM CPU Scaleway (RKE2 `cis`, Longhorn, llama.cpp) |
| Objectif de temps `jazo install` | < 15 min | < 60 min | < 60 min |

Le profil `local` existe pour développer et tester sans GPU : tout le reste (CRDs, gateway, audit, dashboards, console) y fonctionne à l'identique. Le profil `onprem` est écrit et contrôlé en v1 mais pas validé avec GPU : on le dit en démo plutôt que de le laisser deviner.

### 5.3 CRDs (`jazo.ai/v1alpha1`)

**`ModelDeployment`** (namespacé : dans le namespace du locataire pour une instance dédiée, dans `jazo-models` pour une instance partagée entre locataires via la gateway)

- `spec.model` : référence au catalogue (`mistral-7b-instruct-awq`, `qwen2.5-0.5b-instruct-gguf`…)
- `spec.runtime` : `vllm` | `llamacpp` (défaut selon le profil)
- `spec.autoscaling` : `{ minReplicas (≥ 1 en v1), maxReplicas, queueTarget }` ; KEDA crée les répliques sur la longueur de file vLLM. `scaleToZero` n'existe pas en v1.
- `spec.quantization`
- `spec.gpu` : `{ count, fraction }` (fraction via KAI ; MIG hors v1)
- `spec.aliases` : noms logiques (`chat-default`) ; l'opérateur garantit l'unicité dans le cluster
- `status` : `phase`, `endpoint`, `readyReplicas`, `conditions`
- Réconcilie : Deployment + Service du moteur, ScaledObject KEDA, annotations de file KAI, enregistrement du modèle et de ses alias dans LiteLLM, ServiceMonitor, pré-chargement des poids depuis le miroir S3 avec vérification du checksum.

**`Tenant`** (cluster-scoped)

- `spec.displayName`, `spec.gpuQuota` (quota de la file KAI, en GPU fractionnaires), `spec.tokenQuotaPerMonth`, `spec.allowedModels`, `spec.oidcGroups`, `spec.storePrompts` (défaut `false`)
- `status` : usage du mois, conditions
- Réconcilie : Namespace, file KAI, ResourceQuota, NetworkPolicy par défaut, « team » LiteLLM, groupe et rôle Keycloak (client Keycloak Admin, toujours présent).

**`ApiKey`** (namespacé dans le locataire)

- `spec.name`, `spec.models` (sous-ensemble des modèles autorisés du locataire), `spec.expiresAt`
- `status.secretRef` : la clé vit dans un Secret du namespace du locataire, seul son hash est dans LiteLLM.
- Réconcilie : clé LiteLLM rattachée à la team du locataire.

**Catalogue de modèles** : fichier versionné `platform-core/models/catalog.yaml` (nom, source Hugging Face ou S3, checksums, runtime et quantification par défaut, licence du modèle, accès restreint ou non, mémoire GPU minimale). Chargé par l'opérateur. Promotion en CRD plus tard si besoin. Contenu v1 : Mistral 7B Instruct (AWQ 4 bits par défaut, pour que deux instances tiennent sur un L4 de 24 Go), Qwen 2.5 7B Instruct (AWQ), bge-m3 (embeddings), un modèle vision ouvert, Qwen 2.5 0.5B GGUF pour le profil local. Llama 3.x 8B et Gemma figurent au catalogue comme « accès restreint : jeton Hugging Face et acceptation de licence requis » et ne font pas partie de la démo.

### 5.4 Gateway et routage

LiteLLM est la gateway : proxy compatible OpenAI, clés, teams, quotas, journal par appel. On ne l'expose pas aux utilisateurs comme produit : les CRDs `Tenant` et `ApiKey` sont l'interface, l'opérateur synchronise LiteLLM (par son API d'administration ; le mécanisme exact est laissé au constructeur).

- Les humains s'authentifient par SSO sur Keycloak (OIDC). `jazo.yaml` peut déclarer un IdP amont que Keycloak fédère (optionnel en v1 ; AD/Entra ID en Phase 5). Keycloak reste l'émetteur pour la console, Grafana et `jazo-api`.
- Les applications s'authentifient par clé.
- Un nom logique (`chat-default`) pointe vers le modèle du moment ; on bascule sans changer les applications.
- Routage multi-modèles : le locataire ne voit que ses `allowedModels`.
- Exposition HTTP : Envoy Gateway (Gateway API) sur les trois profils, TLS par cert-manager.

### 5.5 Audit

Chaque appel produit une entrée : horodatage, locataire, clé (nom, pas la valeur), modèle demandé et modèle servi, tokens entrée/sortie, latence, statut. **Ni prompt ni réponse par défaut** ; `Tenant.spec.storePrompts` l'active pour un locataire.

Le flux : LiteLLM → OpenTelemetry Collector → Loki. Durée de rétention configurable par cluster. Immutabilité v1 : export quotidien du flux d'audit vers un bucket S3 avec verrouillage d'objet (MinIO et Scaleway le supportent) ; Loki sert la consultation. La console et `jazo audit` interrogent Loki ; le droit d'effacement RGPD s'exerce par locataire sur Loki (le bucket verrouillé est le registre de preuve ; l'effacement sélectif y est hors v1, à documenter).

### 5.6 CLI `jazo`

Un binaire statique Go, multi-arch. Commandes v1 :

| Commande | Rôle |
| --- | --- |
| `jazo preflight` | Vérifie Docker/k3d (local) ou kubeconfig, versions, réseau, DNS, stockage, GPU ; **refuse d'installer** si un prérequis manque, en disant lequel |
| `jazo install --profile local\|cloud\|onprem --config jazo.yaml` | Crée le cluster (local), installe Flux, publie l'état désiré (voir ci-dessous), attend que toutes les HelmReleases soient prêtes, crée le locataire `default` et une clé admin, imprime les endpoints et le **temps écoulé** |
| `jazo status` | État des briques, des modèles, des locataires |
| `jazo model list \| deploy \| delete` | Catalogue et `ModelDeployment` |
| `jazo tenant create \| list \| delete` | `Tenant` |
| `jazo key create \| list \| revoke` | `ApiKey` |
| `jazo upgrade --to <version>` | Passe la plateforme à une autre version de `platform-core`, suit l'application |
| `jazo mirror sync` | Remplit le miroir : poids des modèles du catalogue de Hugging Face vers le S3 du cluster avec vérification des checksums, images de la liste de digests vers Harbor (implémentation native en Go, go-containerregistry ; pas de dépendance à un outil externe). Les modèles à accès restreint demandent un jeton Hugging Face fourni par l'opérateur du cluster. Livré en J4 |
| `jazo audit` | Interroge le journal (filtres locataire, modèle, période) |

`jazo.yaml` tient en 20 lignes : nom du cluster, profil, domaine, IdP amont (optionnel), stockage, pool GPU, miroir de modèles, coût GPU-heure.

**Où vit l'état désiré sur le cluster du client** (décision Ayo) : dans un **artefact OCI**, pas dans un dépôt Git du client.

- `jazo install` assemble `platform-core@version` + l'overlay dérivé de `jazo.yaml`, le pousse comme artefact OCI dans le registre du cluster (Harbor ; `registry:2` en local) et Flux le suit par `OCIRepository`.
- Les secrets (mots de passe générés, jetons) sont créés par le CLI directement comme Secrets Kubernetes ; rien ne passe par un dépôt côté client.
- `jazo upgrade --to <version>` assemble et pousse un nouvel artefact, puis suit la réconciliation. L'artefact est signé (cosign) dès J4 pour préparer l'air-gap.
- Aucun prérequis Git chez le client. Le mode Git (`jazo gitops export`) est un non-objectif v1.
- Notre propre `platform-core` reste en Git chez nous et le lab peut suivre ce dépôt directement en développement ; le chemin OCI est celui qu'on teste en e2e, parce que c'est celui du client.

Périmètre d'installation v1 : `local` (k3d) et `cloud` (cluster Kapsule créé par Terraform dans `lab/`, kubeconfig fourni). Pour `onprem`, v1 accepte un cluster RKE2 existant via kubeconfig. Le déroulé de RKE2 par SSH sur un inventaire est reporté après la première démo (mon choix : la démo se fait sur notre lab ou notre station, pas sur des machines vierges du client).

### 5.7 Observabilité et modèle de coût

Prometheus collecte : DCGM (utilisation, mémoire, température, puissance par GPU et par pod), vLLM (tokens/s, time-to-first-token, longueur de file, erreurs), LiteLLM (requêtes et tokens par clé, team et modèle), KAI (files, préemptions), KEDA, kube-state-metrics.

**Modèle de coût** (fichier `cost.yaml` par cluster, lu par des recording rules) : prix d'achat amorti ou loyer des GPU + électricité + licence → coût GPU-heure. Répartition par locataire en deux règles : une instance **dédiée** coûte à son locataire le temps GPU mesuré par DCGM pour ses pods ; une instance **partagée** (namespace `jazo-models`) répartit son temps GPU entre locataires au prorata des tokens servis à chacun (métriques LiteLLM). Coût par token = coût du locataire / tokens servis ; comparaison avec un prix d'API cloud de référence saisi dans la config.

Six vues, provisionnées par Flux (JSON Grafana versionnés) et affichées dans la console (iframe avec SSO Keycloak par défaut, Grafana Scenes si le constructeur le juge mieux ; visibles par `platform-admin` seulement en v1) :

| Vue | Indicateurs | Pour qui |
| --- | --- | --- |
| Capacité GPU | Utilisation par nœud/GPU, mémoire, GPU inactifs, files KAI, préemptions | Infra |
| Coûts (FinOps) | Coût par équipe, par modèle, par token ; GPU-heure amorti vs API cloud ; projection mensuelle | DSI, finance |
| Modèles | Tokens/s, latence p50/p95, taux d'erreur, file vLLM, réplicas, version | Infra, équipes IA |
| Usage métier | Requêtes par application, équipe, jour ; top consommateurs ; quotas restants | DSI, responsables d'équipe |
| Conformité et audit | Journal filtrable, accès admin, versions des composants, état du chiffrement, export PDF mensuel | RSSI, DPO |
| Santé plateforme | Composants à jour ou non, alertes actives, dernière sauvegarde, certificats | Infra |

Alertes par défaut : GPU > 90 % pendant 30 min, modèle en erreur, quota équipe à 80 %, certificat < 15 jours.

Le **rapport mensuel PDF** (coûts + usage + audit) est généré par `jazo-api` (partie fermée) et déclenché par la console ou `jazo report monthly`.

### 5.8 API de contrôle `jazo-api` (fermé)

Go, REST + JSON, authentification par JWT Keycloak. Rôles mappés sur les groupes Keycloak : `platform-admin` (tout), `tenant-admin` et `viewer` (ressources filtrées à leurs locataires ; pas d'accès aux dashboards Grafana en v1). Elle ne possède aucun état propre : elle lit et écrit les CRDs par l'API Kubernetes (server-side apply), interroge Prometheus et Loki, génère les rapports. Ressources : tenants, models, keys, nodes (GPU), audit, metrics (résumés pour la console), reports, compliance (Phase 5). Son contrat OpenAPI est versionné dans le dépôt et évolue avec la console, construite par la même équipe.

### 5.9 Console (Next.js, fermé)

Construite par nous, pas sous-traitée (décision Ayo), avec un périmètre réduit pour tenir J3 :

- **J3 (fin janvier)** : Vue d'ensemble, Locataires, Modèles (catalogue + déployés), Clés API, Journal d'audit, et les 6 vues Grafana intégrées.
- **J4** : Nœuds GPU.
- **Phase 5** : Conformité.

Interface en français. Authentification OIDC Keycloak. Ne parle qu'à `jazo-api`. Chaque action affiche l'équivalent CLI ou YAML (rappel de l'anti-objectif « la console fait plus que le CLI »).

### 5.10 Sécurité de base (v1)

- TLS interne et externe par cert-manager ; Let's Encrypt (DNS-01 Scaleway) sur le lab.
- Secrets de plateforme : jamais en clair dans un dépôt. Côté lab, SOPS + age dans notre Git ; côté client, Secrets Kubernetes créés par le CLI (aucun dépôt). Vault en Phase 5.
- Pod Security Standards `restricted` sur les namespaces locataires, NetworkPolicies default-deny avec les ouvertures nécessaires (gateway → modèles, Prometheus → exporters).
- Images par digest ; vérification de signature cosign en Phase 5 (Kyverno ou policy-controller, au choix du constructeur).
- Aucun appel sortant à l'exécution par défaut : tout ce qui est téléchargé (images, poids) passe par le miroir ; le profil `local` et le lab peuvent autoriser Hugging Face et les registres publics par un flag explicite.
- Aucun composant en fin de vie : ingress-nginx (retiré en mars 2026, sans correctifs) est exclu ; Envoy Gateway le remplace.

Phase 5 (après la démo) : CIS Benchmark RKE2, LUKS, Velero, matrice NIS 2, pentest externe, dossier de preuve généré.

### 5.11 Dépôt et organisation du code

Monorepo privé `IAOrchestrator`, un seul module Go à la racine. Les répertoires marqués [ouvert] partiront dans un dépôt public Apache 2.0 quand ils seront présentables ; rien dans [ouvert] ne doit importer quoi que ce soit de [fermé].

```
IAOrchestrator/
├── docs/                      plan, specs, ADRs (docs/adr/), guides utilisateur (FR)
├── platform-core/             [ouvert] contenu GitOps consommé par Flux
│   ├── clusters/{local,cloud,onprem}/   Kustomizations Flux par profil
│   ├── infrastructure/        namespaces, cert-manager, envoy-gateway, stockage, politiques
│   ├── components/            HelmReleases : keycloak, litellm, kube-prometheus-stack, loki, otel,
│   │                          grafana + dashboards JSON, harbor, minio, kai-scheduler, keda, gpu-operator
│   └── models/catalog.yaml
├── api/v1alpha1/              [ouvert] types des CRDs
├── cmd/jazo/                  [ouvert] CLI
├── cmd/jazo-operator/         [ouvert] opérateur
├── cmd/jazo-api/              [fermé]  API de contrôle
├── internal/                  paquets partagés (install, preflight, flux, catalog, litellm, mirror, cost)
├── console/                   [fermé]  Next.js
├── lab/                       Terraform Scaleway : Kapsule, pool GPU, Object Storage, DNS, VM CPU pour RKE2
├── demo/                      générateur de trafic, fake-dcgm, app métier d'exemple, enregistrement d'install
├── Makefile, go.mod, .github/workflows/
```

### 5.12 Niveau de qualité attendu

- Développement piloté par les tests : tests unitaires pour le CLI et l'opérateur (envtest), tests d'intégration de la synchronisation LiteLLM et Keycloak.
- Un test de bout en bout en CI sur k3d (profil `local`) : install → déploiement d'un modèle → appel API avec clé de locataire → métriques et audit présents. C'est le scénario de démo, automatisé.
- CI GitHub Actions sur le dépôt privé : lint, tests, e2e k3d, `kustomize build` des trois profils, build multi-arch du CLI.
- Conventional commits ; un ADR court dans `docs/adr/` pour chaque choix structurant (le premier : Envoy Gateway plutôt qu'ingress-nginx).
- Versions épinglées ; Renovate plus tard.

## 6. Laissé au constructeur

- Versions précises des charts et images ; vérification de la disponibilité arm64 (KAI, Harbor) pour le profil `local`.
- Structure interne des paquets Go, frameworks de test, outillage de génération des CRDs (kubebuilder ou controller-gen seul).
- Mécanisme de synchronisation vers LiteLLM (API d'administration vs rechargement de config) et gestion de la base de LiteLLM (PostgreSQL dans le cluster).
- Métrique et seuils exacts du ScaledObject KEDA ; priorités et politique de préemption KAI pour le scénario C2.
- Conception de `demo/fake-dcgm` et du générateur de trafic (données réalistes, variées, rejouables).
- Méthode d'intégration de Grafana dans la console (iframe + SSO par défaut).
- Découpage des modules Terraform du lab ; gestion du cycle on/off du pool GPU pour tenir les 300 €/mois (le pool doit être éteint hors sessions de test).
- Détails de validation des CRDs, messages d'erreur, formats de sortie du CLI.
- Choix entre Kyverno et policy-controller pour la Phase 5.

## 7. Jalons

Les jalons suivent le calendrier du plan (2 à 3 jours par semaine). Chaque jalon se termine par une démo interne et une décision explicite avant d'ouvrir le suivant.

| Jalon | Échéance | Ce qui est démontré |
| --- | --- | --- |
| J1 — Socle local | fin novembre 2026 | `jazo install --profile local` sur un Mac vierge : Flux, Envoy Gateway, Keycloak, LiteLLM, monitoring, un modèle llama.cpp ; un `curl` avec clé admin obtient une complétion ; temps < 15 min |
| J2 — Couche produit et lab | fin décembre 2026 | CRDs et opérateur réconcilient ; deux locataires avec quotas ; lab Scaleway (Kapsule, DNS, certificats) créé par Terraform ; même `jazo install --profile cloud` avec vLLM sur GPU ; KEDA + KAI : partage d'un GPU et préemption prouvés (C2) ; temps < 60 min ; `jazo upgrade` par artefact OCI démontré |
| J3 — Pilotage | fin janvier 2027 | `jazo-api` et les 5 écrans de la console (5.9) ; les 6 vues Grafana avec le modèle de coût ; générateur de trafic ; le scénario de démo se déroule depuis la console |
| J4 — Durcissement | fin février 2027 | PSS, NetworkPolicies, digests, artefact OCI signé ; `jazo mirror sync` et miroir Harbor rempli ; écran Nœuds GPU ; audit immuable ; rapport PDF mensuel ; test de fumée `onprem` sur VM CPU ; test de charge C2 rejoué |
| J5 — Démo | mi-mars 2027 | Kit de démo (enregistrement de l'install, cluster chaud, portable) ; scénario 15 min répété et chronométré ; première démo client |

## 8. Décisions prises

| Décision | Choix | Qui |
| --- | --- | --- |
| Premier livrable | Socle GitOps testable en local (k3d) | Ayo |
| Lab GPU | Cloud à l'heure, plafond ≈ 300 €/mois | Ayo |
| Langage couche produit | Go | Ayo |
| Licence | Open-core, monorepo privé au départ | Ayo |
| Air-gap | Préparé en v1, livré en Phase 5 | Ayo |
| Gateway LLM | LiteLLM, habillée par nos CRDs | Ayo |
| Console | Next.js | Ayo |
| Scénario de démo | Les 4 étapes du plan, tel quel | Ayo |
| État désiré chez le client | Artefact OCI suivi par Flux ; secrets créés par le CLI ; pas de Git chez le client en v1 | Ayo |
| Console | Construite par nous, 5 écrans en J3, Nœuds GPU en J4, Conformité en Phase 5 | Ayo |
| Fournisseur du lab | Scaleway (Kapsule avec pool GPU, Terraform mature, Object Storage avec verrouillage, DNS) | mon choix |
| Pool GPU du lab | L4 par défaut, modèles 7B quantifiés AWQ pour que deux instances tiennent sur 24 Go ; H100 pour un test ciblé | mon choix |
| Inférence du profil local | llama.cpp server avec un GGUF ≈ 0,5 B ; vLLM ailleurs ; `spec.runtime` sur la CRD | mon choix |
| Entrée HTTP | Envoy Gateway (Gateway API) sur les trois profils ; ingress-nginx exclu car retiré en mars 2026 | mon choix |
| Autoscaling | KEDA 1→N sur la file vLLM en v1 ; c'est ce qui rend C2 (préemption) démontrable. Scale-to-zero avec réveil hors v1 | mon choix |
| Déroulé de la démo | Install en enregistrement accéléré + cluster chaud ; poids pré-positionnés | mon choix |
| Modèle de coût | Instance dédiée : temps GPU DCGM par pod ; instance partagée : prorata des tokens LiteLLM | mon choix |
| Cloisonnement par locataire | v1 = vue plateforme-admin ; rôles filtrés dans l'API, dashboards admin seulement | mon choix |
| Identité | Keycloak toujours émetteur ; IdP amont fédéré optionnel ; pas de BYO-IdP sans Keycloak | mon choix |
| Profil `onprem` en v1 | Écrit, `kustomize build` en CI, test de fumée sur VM CPU ; GPU Operator sur RKE2 non validé, dit en démo | mon choix |
| Remplissage du miroir | Commande produit `jazo mirror sync` (J4), native Go ; modèles restreints hors démo | mon choix |
| Provisionnement RKE2 par SSH | Après la première démo ; v1 accepte un cluster existant | mon choix |
| Secrets du lab | SOPS + age dans notre Git ; Vault en Phase 5 | mon choix |
| Audit immuable v1 | Loki + export quotidien vers un bucket verrouillé | mon choix |
| Catalogue de modèles | Fichier YAML versionné, pas de CRD en v1 | mon choix |
| Nom de code | « JAZO », CLI `jazo`, groupe d'API `jazo.ai` | provisoire, à confirmer par Ayo |

## 9. Questions ouvertes (hors construction)

- Nom du produit et domaine `.fr`/`.eu` à réserver ; le même domaine sert au lab (DNS Scaleway, Let's Encrypt) dès J2. « JAZO » sert de nom de code en attendant.
- Compte Scaleway : à créer ou à réutiliser ; clés API à fournir au moment du jalon J2.
- Hébergement du dépôt (GitHub privé supposé).
- Persona et prospects (Olfa) : liste de 10 contacts, partenariats hébergeurs, POC co-financé. Hors périmètre de ce document.
