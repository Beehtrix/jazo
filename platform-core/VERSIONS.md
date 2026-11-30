# Versions épinglées de platform-core

Toutes les versions sont exactes (aucune plage, aucun tag `latest`). Les digests d'images seront ajoutés en J4.

| Brique | Chart | Version de chart | Version d'application | Image(s) |
|---|---|---|---|---|
| cert-manager | `jetstack/cert-manager` (https://charts.jetstack.io) | `v1.21.3` | `v1.21.3` | `quay.io/jetstack/cert-manager-controller:v1.21.3`, `quay.io/jetstack/cert-manager-webhook:v1.21.3`, `quay.io/jetstack/cert-manager-cainjector:v1.21.3`, `quay.io/jetstack/cert-manager-startupapicheck:v1.21.3` |
| Webhook DNS-01 Scaleway de cert-manager (profil `cloud`, mode `dns01` seulement : `infrastructure/configs/cloud-dns01`) | `scaleway/scaleway-certmanager-webhook` (https://helm.scw.cloud/) | `0.4.3` | `v0.1.3` | `docker.io/scaleway/cert-manager-webhook-scaleway:v0.1.3` (image par défaut du chart, `appVersion` ; linux/amd64, linux/arm64, linux/arm/v7, vérifié avec `docker manifest inspect` le 9 novembre 2026) |
| Envoy Gateway | `oci://docker.io/envoyproxy/gateway-helm` | `v1.10.0` | `v1.10.0` | `docker.io/envoyproxy/gateway:v1.10.0` (plan de contrôle), `docker.io/envoyproxy/envoy:distroless-v1.40.2` (plan de données, valeur par défaut d'Envoy Gateway v1.10.0) |
| CRD Gateway API | fournies par le sous-chart `crds` de `gateway-helm` `v1.10.0` (non vendorées) | `v1.10.0` | Gateway API `v1.6.1` (canal experimental, inclut le canal standard) | aucune |
| CloudNativePG | `cnpg/cloudnative-pg` (https://cloudnative-pg.github.io/charts) | `0.29.1` | `1.30.1` | `ghcr.io/cloudnative-pg/cloudnative-pg:1.30.1` |
| Opérateur Keycloak | aucun : YAML officiels vendorés depuis https://github.com/keycloak/keycloak-k8s-resources/tree/26.8.2/kubernetes | sans objet | `26.8.2` | `quay.io/keycloak/keycloak-operator:26.8.2` (opérateur), `quay.io/keycloak/keycloak:26.8.2` (serveur, image par défaut de l'opérateur ; aussi image du Job `jazo-auth/openwebui-oidc-client`, qui exécute `kcadm.sh` ; linux/amd64, linux/arm64, vérifié avec `docker manifest inspect` le 9 novembre 2026) |
| PostgreSQL (bases CNPG `jazo-gateway/litellm-db`, `jazo-auth/keycloak-db`, `jazo-chat/openwebui-db` ; même image pour le client `psql` du `CronJob` `jazo-gateway/spend-log-purge`) | aucun : `Cluster.spec.imageName` | sans objet | PostgreSQL `17.11`, pgvector `0.8.7` | `ghcr.io/cloudnative-pg/postgresql:17.11-standard-trixie` (linux/amd64, linux/arm64 ; l'image `standard` embarque le paquet `postgresql-17-pgvector` `0.8.7-1.pgdg13+1`, vérifié le 9 novembre 2026 dans l'image : `vector.control` et `vector--0.8.7.sql` sous `/usr/share/postgresql/17/extension/`) |
| LiteLLM | `litellm/litellm-helm` (oci://ghcr.io/berriai/litellm-helm) | `1.108.2` | `1.108.2` | `ghcr.io/berriai/litellm:v1.108.2-lts` (même digest que `v1.108.2` : `sha256:d8b4ac356743d647a13bb93f45b941fcd5f5354122cfd205948a1b192790389d` ; linux/amd64, linux/arm64) |
| llama.cpp (serveur des modèles) | aucun : rendu par l'opérateur pour chaque `ModelDeployment` (`--llamacpp-image` de `product/operator/deployment.yaml`) | sans objet | build `b12182` | `ghcr.io/ggml-org/llama.cpp:server-b12182` (linux/amd64, linux/arm64) |
| curl (init container de téléchargement du modèle) | aucun : rendu par l'opérateur (`--curl-image`) | sans objet | `8.23.0` | `curlimages/curl:8.23.0` (linux/amd64, linux/arm64/v8) |
| vLLM (serveur des modèles GPU, runtime `vllm`) | aucun : rendu par l'opérateur pour chaque `ModelDeployment` au runtime `vllm` (`--vllm-image`) | sans objet | `v0.32.0` | `vllm/vllm-openai:v0.32.0` (linux/amd64, linux/arm64, vérifié avec `docker manifest inspect` le 11 novembre 2026 ; point d'entrée `vllm serve`) |
| KEDA | `kedacore/keda` (https://kedacore.github.io/charts) | `2.21.0` | `2.21.0` | `ghcr.io/kedacore/keda:2.21.0`, `ghcr.io/kedacore/keda-metrics-apiserver:2.21.0`, `ghcr.io/kedacore/keda-admission-webhooks:2.21.0` (linux/amd64, linux/arm64, vérifié avec `docker manifest inspect` le 8 novembre 2026) |
| KAI Scheduler (profil `cloud` seulement : `components/kai`, Kustomization `kai`) | `oci://ghcr.io/kai-scheduler/kai-scheduler/kai-scheduler` | `v0.18.7` | `v0.18.7` | `ghcr.io/kai-scheduler/kai-scheduler/operator:v0.18.7`, `ghcr.io/kai-scheduler/kai-scheduler/helm-hooks:v0.18.7` (Jobs de hook), puis les services déployés par l'opérateur KAI : `ghcr.io/kai-scheduler/kai-scheduler/scheduler:v0.18.7`, `ghcr.io/kai-scheduler/kai-scheduler/binder:v0.18.7`, `ghcr.io/kai-scheduler/kai-scheduler/resourcereservation:v0.18.7`, `ghcr.io/kai-scheduler/kai-scheduler/podgrouper:v0.18.7`, `ghcr.io/kai-scheduler/kai-scheduler/podgroupcontroller:v0.18.7`, `ghcr.io/kai-scheduler/kai-scheduler/queuecontroller:v0.18.7`, `ghcr.io/kai-scheduler/kai-scheduler/admission:v0.18.7`, et `ghcr.io/kai-scheduler/kai-scheduler/numa-placement-exporter:v0.18.7` (rendue par le chart, non déployée sans shard qui la demande) ; toutes en linux/amd64 et linux/arm64, vérifiées avec `docker manifest inspect` le 11 novembre 2026 |
| DCGM exporter (profil `cloud` seulement : `components/dcgm`, Kustomization `gpu-metrics`) | `dcgm-exporter/dcgm-exporter` (https://nvidia.github.io/dcgm-exporter/helm-charts) | `4.9.0` | `4.9.0` | `nvcr.io/nvidia/k8s/dcgm-exporter:4.9.0` (étiquette rendue par `helm template` du chart `4.9.0`, linux/amd64 et linux/arm64, vérifiée avec `docker manifest inspect` le 11 novembre 2026) |
| Opérateur JAZO | aucun : `product/operator` (Deployment `jazo-product/jazo-operator`) | sans objet | version du CLI | `jazo/operator:<étiquette>` : construit par `jazo install` à partir des binaires linux/amd64 et linux/arm64 embarqués dans le CLI, pour l'architecture du nœud, poussé dans le registre du cluster ; référence substituée par Flux depuis `JAZO_OPERATOR_IMAGE` |
| Open WebUI (interface de chat, `components/chat`) | `open-webui/open-webui` (https://helm.openwebui.com/) | `18.0.0` | `v0.13.3` (le chart `18.0.0` livre `0.13.0` par défaut : `image.tag` est fixé explicitement) | `ghcr.io/open-webui/open-webui:v0.13.3@sha256:46b59158e6558eeb980bc828e0f1b30238ad24d82ed84d5e5eda1dab2a082f14` (image standard, index multi-arch linux/amd64 et linux/arm64 vérifié avec `docker buildx imagetools inspect` le 10 novembre 2026 ; environ 1,6 Go compressé en amd64, 1,5 Go en arm64) ; aucune autre image : Ollama, Pipelines, Tika, terminals et Redis du chart sont désactivés |
| kube-prometheus-stack | `prometheus-community/kube-prometheus-stack` (https://prometheus-community.github.io/helm-charts) | `92.22.0` | Prometheus Operator `v0.94.2` | `quay.io/prometheus-operator/prometheus-operator:v0.94.2`, `quay.io/prometheus-operator/prometheus-config-reloader:v0.94.2`, `ghcr.io/jkroepke/kube-webhook-certgen:1.11.1` (job du webhook d'admission) |
| Prometheus | fourni par `kube-prometheus-stack` `92.22.0` | sans objet | `v3.16.0` | `quay.io/prometheus/prometheus:v3.16.0-distroless` |
| Grafana | sous-chart `grafana` `14.4.0` (oci://ghcr.io/grafana-community/helm-charts) de `kube-prometheus-stack` `92.22.0` | `14.4.0` | `13.3.0` | `docker.io/grafana/grafana:13.3.0-distroless`, `quay.io/kiwigrid/k8s-sidecar:2.14.3` (sidecar des tableaux de bord) |
| kube-state-metrics | sous-chart `kube-state-metrics` `9.0.0` de `kube-prometheus-stack` `92.22.0` | `9.0.0` | `v2.20.0` | `registry.k8s.io/kube-state-metrics/kube-state-metrics:v2.20.0` |
| node-exporter | sous-chart `prometheus-node-exporter` `5.0.0` de `kube-prometheus-stack` `92.22.0` | `5.0.0` | `v1.12.1` | `quay.io/prometheus/node-exporter:v1.12.1-distroless` |
| OpenTelemetry Collector (collecteur du journal d'audit, `components/audit/otel-collector.yaml`, `HelmRelease` `jazo-monitoring/jazo-audit-collector`, configuration `components/audit/collector-config.yaml`) | `open-telemetry/opentelemetry-collector` (https://open-telemetry.github.io/opentelemetry-helm-charts) | `0.178.3` | `0.163.2` (composants `v0.163.0` : `webhook_event`, `transform`, `filter`, `groupbyattrs`, `otlp_http`, `health_check`) | `otel/opentelemetry-collector-contrib:0.163.2` (distribution contrib, fixée par `image.repository`/`image.tag` et `command.name: otelcol-contrib` ; linux/amd64, linux/arm64, vérifié avec `docker manifest inspect` le 12 novembre 2026) |
| Loki (journal d'audit, `components/audit/loki.yaml`, `HelmRelease` `jazo-monitoring/jazo-audit-loki`) | `grafana-community/loki` (https://grafana-community.github.io/helm-charts) | `21.2.1` | `3.7.9` | `docker.io/grafana/loki:3.7.9` (image par défaut du chart, seule image rendue avec les valeurs de `loki.yaml` : passerelle, caches memcached, canari, tests et sidecar des règles désactivés ; linux/amd64, linux/arm64, vérifié avec `docker manifest inspect` le 12 novembre 2026) |

## Console (`console/`, ADR 0012)

La console est un export statique de Next.js embarqué dans le binaire `jazo-api` : Node.js et les paquets npm ne servent qu'à la construction (`make console-build`), aucun ne tourne dans le cluster. Versions exactes dans `console/package.json` (ni `^`, ni `~`, ni `latest`), arbre complet figé par `console/package-lock.json` (registre `https://registry.npmjs.org/` seul, somme d'intégrité `sha512` pour chaque paquet), installé par `npm ci --ignore-scripts`. Versions relevées sur le registre npm et sur nodejs.org le 15 novembre 2026 ; `test/policy/console_deps_test.go` compare ce tableau à `package.json` et à `console/.node-version`.

| Paquet | Version | Usage |
|---|---|---|
| `node` | `24.22.3` | Node.js LTS, chaîne d'outils locale au dépôt (`console/.node-version`, téléchargée dans `.tools/node` par `scripts/node-toolchain.sh` depuis https://nodejs.org/dist/v24.22.3/ ; SHA-256 `1d64136c8a43d648d1b3bad10797a4c995b1ca032d2bde8799de43b37f058fe5` pour `darwin-arm64.tar.xz`, `4f2b175a6d53a5c617a80dba2676238a0688cef28c6da4eba35c7d844e66fcfb` pour `linux-x64.tar.xz`, `6e51a2ada00f0011cc266f65d98922b403d7ad88f809ca2aa615a5fe1ce6e86c` pour `linux-arm64.tar.xz`, vérifiés contre `SHASUMS256.txt` le 15 novembre 2026) ; npm `11.19.1` fourni avec |
| `next` | `16.4.6` | exécution (embarqué) : App Router, `output: 'export'` |
| `react` | `19.3.1` | exécution (embarqué) |
| `react-dom` | `19.3.1` | exécution (embarqué) |
| `oidc-client-ts` | `3.5.0` | exécution (embarqué) : connexion Keycloak, code d'autorisation avec PKCE |
| `typescript` | `5.9.3` | construction (et non `7.x` : `openapi-typescript` exige `^5`, `typescript-eslint` `<6.1`) |
| `@types/node` | `24.19.2` | construction |
| `@types/react` | `19.3.0` | construction |
| `@types/react-dom` | `19.3.0` | construction |
| `tailwindcss` | `4.3.5` | construction (feuille de style produite à l'export) |
| `@tailwindcss/postcss` | `4.3.5` | construction |
| `eslint` | `10.15.0` | vérification |
| `eslint-config-next` | `16.4.6` | vérification (ses greffons `eslint-plugin-react`, `-import` et `-jsx-a11y` ne déclarent qu'ESLint 9 en pair : `eslint-config-next` les adapte à ESLint 10 par `fixupPluginRules`, avertissement `ERESOLVE` de npm attendu) |
| `vitest` | `5.1.0` | tests de composants |
| `jsdom` | `31.0.1` | tests de composants |
| `@vitejs/plugin-react` | `6.3.0` | tests de composants |
| `@testing-library/react` | `16.3.3` | tests de composants |
| `@testing-library/dom` | `10.4.2` | tests de composants |
| `@testing-library/user-event` | `14.6.10` | tests de composants |
| `@playwright/test` | `1.65.1` | tests de navigateur (local seulement ; Chromium non téléchargé par `npm ci --ignore-scripts`) |
| `openapi-typescript` | `7.13.0` | types TypeScript tirés de `internal/api/openapi.yaml` |

Les binaires natifs de la construction (`@next/swc-*`, `@tailwindcss/oxide-*`, `lightningcss-*`, `@rolldown/binding-*`, `@img/sharp-*`) sont des dépendances optionnelles par plate-forme, figées dans `package-lock.json` pour darwin-arm64, linux-x64 et linux-arm64 entre autres : `npm ci --ignore-scripts` les installe sans exécuter de script.

## Dépôts Helm déclarés (`flux-system`)

| Nom | Type | URL |
|---|---|---|
| `jetstack` | https | https://charts.jetstack.io |
| `cnpg` | https | https://cloudnative-pg.github.io/charts |
| `prometheus-community` | https | https://prometheus-community.github.io/helm-charts |
| `envoy-gateway` | oci | oci://docker.io/envoyproxy |
| `litellm` | oci | oci://ghcr.io/berriai |
| `kedacore` | https | https://kedacore.github.io/charts |
| `kai-scheduler` | oci | oci://ghcr.io/kai-scheduler/kai-scheduler (déclaré par `components/kai/helmrepository.yaml`, appliqué par la Kustomization `kai` du profil `cloud` seulement) |
| `dcgm-exporter` | https | https://nvidia.github.io/dcgm-exporter/helm-charts (déclaré par `components/dcgm/helmrepository.yaml`, appliqué par la Kustomization `gpu-metrics` du profil `cloud` seulement) |
| `open-webui` | https | https://helm.openwebui.com/ (déclaré par `components/chat/helmrepository.yaml`, appliqué par la Kustomization `chat`) |
| `grafana-community` | https | https://grafana-community.github.io/helm-charts (déclaré par `components/audit/helmrepositories.yaml`, appliqué par `platform-apps`) |
| `open-telemetry` | https | https://open-telemetry.github.io/opentelemetry-helm-charts (déclaré par `components/audit/helmrepositories.yaml`, appliqué par `platform-apps`) |
| `scaleway` | https | https://helm.scw.cloud/ (déclaré par `infrastructure/configs/cloud-dns01/scaleway-webhook.yaml`, mode `dns01` seulement ; les profils `local` et `cloud`/`http01` ne contactent jamais ce dépôt) |

## Fichiers vendorés de l'opérateur Keycloak 26.8.2

`infrastructure/controllers/keycloak-operator/crds.yaml` est la concaténation, dans cet ordre, de :

| Fichier amont | SHA-256 |
|---|---|
| `keycloaks.k8s.keycloak.org-v1.yml` | `20c51247cb6cbc6158098caabeaf6b429dc8c016e35829f5ddd9c468b7582667` |
| `keycloakrealmimports.k8s.keycloak.org-v1.yml` | `8d552e1864d78117a07e535479ddb36e16a42b2695726c875f44828e1323edd4` |
| `keycloakoidcclients.k8s.keycloak.org-v1.yml` | `15d9199822d1918438bd1d093eee3ec8406e7f9d0837c4527fd6da99c63b058a` |
| `keycloaksamlclients.k8s.keycloak.org-v1.yml` | `7c69d146f610f3c40acf4466518e89615b6fce7ee2a03d75cd93b7a9a7bf259e` |

Les CRD `KeycloakOIDCClient` et `KeycloakSAMLClient` sont incluses car l'opérateur 26.8.2 démarre des contrôleurs pour ces ressources (voir `kustomization.yml` amont, qui les liste).

`infrastructure/controllers/keycloak-operator/operator.yaml` est `kubernetes.yml` tel quel (SHA-256 `002b5c715398f9bbbc8274eda2eecc3351b98e2f29600ecc2ecc4bc0daae1cae`).

## LiteLLM : tag d'image

LiteLLM ne publie plus de tags `-stable` depuis `v1.83.x` : le canal équivalent est `-lts`. Le chart `1.108.2` utilise par défaut l'image `1.108.2` (son `appVersion`) ; `image.tag` est fixé explicitement à `v1.108.2-lts`, qui pointe vers le même digest.

## Modèles

| Modèle | Fichier | Source | SHA-256 |
|---|---|---|---|
| `qwen2.5-0.5b-instruct` | `qwen2.5-0.5b-instruct-q4_k_m.gguf` (491 400 032 octets) | https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/main/qwen2.5-0.5b-instruct-q4_k_m.gguf | `74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db` |
| `bge-m3` (embeddings, MIT, révision `9eba04c5d75ba5a1595e45de734d36bef4e5cb98`) | `bge-m3-q8_0.gguf` (634 553 760 octets) | https://huggingface.co/ggml-org/bge-m3-Q8_0-GGUF/resolve/9eba04c5d75ba5a1595e45de734d36bef4e5cb98/bge-m3-q8_0.gguf | `aa473d51f451a22f0fcf39ba3330c14bed38a385712b1113440f69df4047a173` |

Le SHA-256 est le `lfs.oid` publié par l'API Hugging Face (`/api/models/Qwen/Qwen2.5-0.5B-Instruct-GGUF/tree/main`, `/api/models/ggml-org/bge-m3-Q8_0-GGUF/tree/9eba04c5d75ba5a1595e45de734d36bef4e5cb98` ; celui de `bge-m3` a aussi été recalculé sur le fichier téléchargé). `bge-m3` (BAAI, multilingue dont le français, 1 024 dimensions) est servi en mode embeddings (`task: embed`) par `models/{local,cloud}/embed-default.yaml`. `models/catalog.yaml` est la seule source des URL et SHA-256 : l'opérateur la lit (ConfigMap `jazo-product/jazo-catalog`, générée depuis ce fichier) et rend l'init container de téléchargement ; `models/local/qwen2-5-0-5b.yaml` est un `ModelDeployment` qui ne référence que le nom du catalogue. `test/policy/catalog_sync_test.go` vérifie que chaque `ModelDeployment` commité nomme une entrée du catalogue et qu'aucun autre manifeste ne répète une URL ou un SHA-256 du catalogue ; les images que l'opérateur rend (`--llamacpp-image`, `--curl-image`, `--vllm-image`) doivent figurer dans le tableau ci-dessus (`test/policy/versions_test.go`).

### Modèles GPU (vLLM)

| Modèle | Quantification | Dépôt Hugging Face | Révision (commit) |
|---|---|---|---|
| `qwen2.5-7b-instruct-awq` (Apache-2.0) | AWQ 4 bits | https://huggingface.co/Qwen/Qwen2.5-7B-Instruct-AWQ | `b25037543e9394b818fdfca67ab2a00ecc7dd641` |
| `mistral-7b-instruct-v0.3-awq` (Apache-2.0, dépôt non officiel de la communauté) | AWQ 4 bits | https://huggingface.co/solidrust/Mistral-7B-Instruct-v0.3-AWQ | `95b1295ddd1a8673117cdc7bd2a4da2a457bb3f7` |
| `gpt-oss-20b` (Apache-2.0, OpenAI) | MXFP4, publiée par l'éditeur | https://huggingface.co/openai/gpt-oss-20b | `6cee5e81ee83917806bbde320786a8fb61efebee` |
| `gpt-oss-120b` (Apache-2.0, OpenAI) | MXFP4, publiée par l'éditeur | https://huggingface.co/openai/gpt-oss-120b | `b5c939de8f754692c1647ca79fbf85e8c1e70f8a` |
| `qwen3.8-27b` (Apache-2.0, Alibaba) | aucune (BF16) | https://huggingface.co/Qwen/Qwen3.8-27B | `37561816e66b5b9153b1b64c10968c18c1e6f4a0` |
| `mistral-small-3.2-24b-instruct` (Apache-2.0, Mistral AI) | aucune (BF16), format Mistral | https://huggingface.co/mistralai/Mistral-Small-3.2-24B-Instruct-2506 | `95a6d26c4bfb886c58daf9d3f7332c857cb27b43` |

Les révisions sont le champ `sha` de `https://huggingface.co/api/models/<dépôt>`, lu le 11 novembre 2026 (les deux entrées AWQ) et le 14 novembre 2026 (les quatre suivantes) ; elles ne suivent jamais `main`. vLLM `v0.32.0` charge ce format : `quant_method: awq` (4 bits, `group_size` 128, `zero_point` vrai, `version` gemm) est pris en charge par `AutoAWQConfig` (`vllm/model_executor/layers/quantization/auto_awq.py` à l'étiquette `v0.32.0`). Les entrées `llama-3.1-8b-instruct` et `gemma-2-9b-it` sont à accès restreint (`gated: true`) : listées, jamais déployables.

Les quatre entrées du 14 novembre 2026 sont des modèles récents à poids ouverts, non restreints (`gated: false` et licence `apache-2.0` lus dans la même API) : `gpt-oss-20b` (12,8 Gio de poids, un L4 de 24 Go selon sa fiche : « within 16GB »), `gpt-oss-120b` (60,8 Gio, un GPU de 80 Go), `qwen3.8-27b` (51,7 Gio) et `mistral-small-3.2-24b-instruct` (44,7 Gio au format Mistral, ~55 Go de mémoire GPU selon sa fiche) ; les trois dernières demandent un H100. Leurs architectures (`GptOssForCausalLM`, `Qwen3_5ForConditionalGeneration`, `Mistral3ForConditionalGeneration`) figurent au registre de vLLM `v0.32.0` (`vllm/model_executor/models/registry.py`), ainsi que les analyseurs de raisonnement `openai_gptoss` et `qwen3` (`vllm/reasoning/__init__.py`) que le catalogue leur donne (`reasoningParser`) ; l'entrée Mistral porte `format: mistral` (`--tokenizer-mode mistral --config-format mistral --load-format mistral`, les options de sa fiche). **Les quatre entrées ont été chargées et appelées sur le lab le 14 novembre 2026** (`docs/lab.md`, « Modèles récents du catalogue »), avec `contextLength` 32 768 et les `minGpuMemoryGiB` et `cacheSizeGiB` du catalogue : `gpt-oss-20b` sur un L4 (19,7 Go de mémoire GPU occupée sur 23, 13 Go de cache), les trois autres sur un H100 (71 à 73 Go occupés sur 81,6 ; cache de 45 Go pour Mistral Small, 61 Go pour `gpt-oss-120b`, 52 Go pour `qwen3.8-27b`, dont le volume de 60 Gi n'offre que 59 Go utiles). Deux réglages en sont sortis : `--ignore-patterns original/*` pour tous les modèles (sans lui, `gpt-oss-20b` téléchargeait ses poids deux fois) et `maxNumSeqs: 64` pour `qwen3.8-27b` (vLLM `v0.32.0` refuse son propre défaut de 1 024 séquences pour ce modèle : 325 blocs d'état tiennent sur un H100). Écartés : `Mistral-Small-4-119B` (deux GPU selon sa fiche), `Mistral-Medium-3.5` (licence non libre), `DeepSeek-V4.1-Flash` (763 milliards de paramètres).

## kube-prometheus-stack

Le chart `92.22.0` (Prometheus Operator `v0.94.2`) est épinglé et non le plus récent, `93.0.0` (opérateur `v0.95.1`) : au 2026-11-07, la liste de manifestes de `quay.io/prometheus-operator/prometheus-operator:v0.95.1` et de `prometheus-config-reloader:v0.95.1` ne déclare que `amd64` (les autres entrées sont étiquetées `amd64` ou `unknown`), si bien que le pod de l'opérateur reste en `ImagePullBackOff` sur arm64 (« no match for platform in manifest », constaté sur k3d). Les `values.yaml` des deux versions sont identiques. Toutes les images listées pour `92.22.0` sont publiées pour linux/amd64 et linux/arm64 (vérifié avec `crane manifest`).

Les images listées sont celles du rendu `helm template` du chart avec les valeurs de `components/monitoring/kube-prometheus-stack.yaml` : ce sont les valeurs par défaut du chart, aucune image n'est surchargée. Alertmanager est désactivé (alertes en J4).

## Appels sortants désactivés

Hors téléchargement du modèle (soumis à `allowInternet`) et tirage des images et charts épinglés ci-dessus, les composants ne contactent pas Internet à l'exécution :

- Grafana : `grafana.ini` `analytics` (`reporting_enabled`, `check_for_updates`, `check_for_plugin_updates`, `feedback_links_enabled` à `false`) dans `components/monitoring/kube-prometheus-stack.yaml`.
- Open WebUI : `OFFLINE_MODE=True` (ni vérification de mise à jour ni téléchargement Hugging Face ; avec `RAG_EMBEDDING_ENGINE=openai`, le modèle d'embeddings local de l'image n'est jamais chargé) et aucune connexion OpenAI par défaut (`openaiBaseApiUrl` et `openaiApiKey` vides : tant que l'opérateur n'a pas écrit la clé du locataire `chat`, la connexion est désactivée et rien n'est appelé, vérifié sur une instance v0.13.3), dans `components/chat/helmrelease.yaml`.
- LiteLLM : `LITELLM_LOCAL_MODEL_COST_MAP=True` (valeur `envVars` du chart) dans `components/litellm/helmrelease.yaml`, pour utiliser la table de coûts embarquée dans l'image au lieu de la télécharger depuis GitHub au démarrage.

## KEDA

Le chart `2.21.0` installe ses CRD par ses modèles (`crds.install: true`, valeur par défaut) ; `install.crds`/`upgrade.crds: CreateReplace` couvre le dossier `crds/` des versions qui l'utiliseraient. Seules les requêtes CPU sont abaissées (25m par pod au lieu de 100m) pour le profil local à 2 vCPU ; les images sont celles du chart, non surchargées.

## KAI Scheduler

Le chart `v0.18.7` est épinglé et non `v0.19.0` (publié, volontairement non retenu). Le dépôt amont est `kai-scheduler/KAI-Scheduler` (anciennement `NVIDIA/KAI-scheduler`) ; le chart est à `oci://ghcr.io/kai-scheduler/kai-scheduler/kai-scheduler`. Vérifié à `v0.18.7` avec `helm show values` et `helm template` : `global.gpuSharingMode` accepte `NonMemoryEnforced`, `HamiCore`, `NvFractions` et `Disabled` (valeur par défaut vide, c'est-à-dire `NonMemoryEnforced`) ; `NonMemoryEnforced` est écrit explicitement. Le sous-chart `gpu-fractioning` (`0.1.8`) n'est tiré que si `global.nvFractions.set` est vrai : il ne l'est pas. Le chart installe les CRD (dossier `crds/` : `Queue`, `PodGroup`, `BindRequest`, `Config`, `SchedulingShard`, `Topology`), les `PriorityClass` `build-preemptible` (75), `build` (100), `inference` (125) et `train` (50), les files par défaut `default-parent-queue` et `default-queue` (laissées telles quelles, `helm.sh/resource-policy: keep`) et le Namespace `kai-resource-reservation`. Le nom d'ordonnanceur est `kai-scheduler` et la clé d'étiquette de file `kai.scheduler/queue` (`queueLabelKey`). La racine `jazo` est une `Queue` `scheduling.run.ai/v2` de `infrastructure/configs/cloud-kai`.

## Journal d'audit (Loki et collecteur)

Vérifié le 12 novembre 2026 aux versions épinglées. **Chart `loki` `21.2.1`** (`helm show values`, `helm template`) : `deploymentMode: Monolithic` est le nom actuel du mode autrefois appelé `SingleBinary` (encore accepté, déprécié) ; `singleBinary.replicas`, `singleBinary.persistence.size`, `singleBinary.resources`, `loki.storage.type: filesystem`, `loki.schemaConfig`, `loki.compactor`, `loki.limits_config`, `loki.analytics`, `gateway.enabled`, `chunksCache.enabled`, `resultsCache.enabled`, `memcached.enabled`, `memcachedExporter.enabled`, `lokiCanary.enabled`, `test.enabled`, `ruler.enabled`, `sidecar.rules.enabled`, `rbac.namespaced`, `defaults.automountServiceAccountToken`, `serviceAccount.automountServiceAccountToken` et `monitoring.{dashboards,rules,serviceMonitor}.enabled` existent ; avec ces valeurs le rendu ne contient ni `ClusterRole` ni `Role` (le chart accorde sinon la lecture des Secrets à Loki pour son sidecar de règles), ni passerelle, ni canari, ni cache : un `StatefulSet` `jazo-audit-loki`, ses Services (`jazo-audit-loki` sur 3100, 9095 et 9096, `-headless`, `-memberlist`) et deux ConfigMaps (`loki`, `jazo-audit-loki-runtime`). **Loki `3.7.9`** : la configuration rendue passe `-verify-config` ; `limits_config.deletion_mode`, `retention_period`, `allow_structured_metadata`, `discover_log_levels` et `otlp_config.resource_attributes.attributes_config` (`action: index_label`), `compactor.retention_enabled`, `delete_request_store` et `delete_request_cancel_period` sont des clés de cette version (`-print-config-stderr`). Avec le collecteur épinglé et sa configuration, les labels d'index observés sont exactement `service_name`, `status` et `tenant` (`/loki/api/v1/labels`) ; Loki ajoute en métadonnées structurées `observed_timestamp`, `scope_name` et `scope_version` (aucune donnée de l'appel). **Chart `opentelemetry-collector` `0.178.3`** (`appVersion` `0.163.2`) : `configMap.create: false` et `configMap.existingName` montent la clé `relay` d'une ConfigMap existante en `/conf/relay.yaml` (`--config=/conf/relay.yaml`) ; `ports.<nom>.enabled` règle les ports du conteneur et du Service (seuls `audit` 8088 et `health` 13133) ; `extraEnvs` porte `JAZO_AUDIT_TOKEN` (`secretKeyRef`). La somme de contrôle `checksum/config` du chart ne couvre pas une ConfigMap existante : une modification de `collector-config.yaml` ne redémarre pas le collecteur d'elle-même.

Effacement (Tâche 8b), lu dans les sources de Loki à l'étiquette `v3.7.9` (commit `d3b4a2f`) le 14 novembre 2026 : la route `/flush` (`GET`, `POST`) est enregistrée par `initIngester` (`pkg/loki/modules.go`), donc présente en mode `Monolithic` (cible `all`) sur le port HTTP 3100 ; `Ingester.FlushHandler` (`pkg/ingester/flush.go`) met en file l'écriture de tous les blocs de tous les flux de tous les locataires Loki et répond 204 sans attendre l'écriture. La tête TSDB de l'ingesteur tourne sur des tranches de 15 min de l'horloge (`defaultRotationPeriod`, vérifiée chaque minute, `head_manager.go`), l'index construit est envoyé dans la minute (`UploadInterval`, `indexshipper/shipper.go`), soit environ 17 min au plus ; le compacteur rafraîchit son cache de listage au début de chaque table (`RefreshIndexTableCache` dans `table.compact`), qui n'ajoute donc rien ; le compacteur ne retient une demande qu'une fois `delete_request_cancel_period` plus une minute écoulés (`filteredRequests`, `pkg/compactor/deletion/delete_requests_manager.go`) et la traite une seule fois, à la passe de rétention où il la charge (`MarkPhaseStarted`, `MarkPhaseFinished`). D'où `delete_request_cancel_period: 25m` (clé déjà vérifiée ci-dessus). Le compteur `loki_ingester_chunks_flushed_total{reason="forced"}` (`pkg/ingester/metrics.go`) est lu par l'étape (e) de l'e2e.

## Webhook DNS-01 Scaleway

Le plan de J2b citait le chart `0.1.3` : c'est la version d'application (`appVersion` `v0.1.3`, image `scaleway/cert-manager-webhook-scaleway:v0.1.3`) ; le chart qui la livre est `0.4.3` (index de https://helm.scw.cloud/ au 9 novembre 2026, aucun chart `0.1.3`). Le dépôt `scaleway` est déclaré à côté du `HelmRelease`, dans `cloud-dns01`, et non dans `infrastructure/controllers` : seul le mode `dns01` en dépend. Les identifiants ne sont jamais dans les valeurs : `secret.accessKey`/`secret.secretKey` restent vides (le chart ne crée alors pas de Secret) et `secret.externalSecretName: scaleway-dns` charge `SCW_ACCESS_KEY` et `SCW_SECRET_KEY` du Secret `cert-manager/scaleway-dns` (créé par `jazo install`) dans l'environnement du webhook ; les `ClusterIssuer` de `cloud-dns01` le référencent aussi (`config.accessKeySecretRef`/`secretKeySecretRef`).

## Open WebUI

Le chart `18.0.0` (dernier publié au 10 novembre 2026, `appVersion` `0.13.0`) est utilisé avec l'image `v0.13.3` épinglée par étiquette et digest (cadence de correctifs rapide : trois versions en cinq jours). L'image standard (et non `-slim`, 200 Mo) est retenue parce qu'elle extrait elle-même le texte des PDF et des documents Office, sans Tika ni Docling ; son poids (1,6 Go compressé) allonge la première installation de la durée du tirage. Mesure sur une instance réelle (Docker, arm64, PostgreSQL 17 avec pgvector, embeddings par une API compatible OpenAI) : démarrage en 40 à 100 s selon la charge CPU, environ 520 Mio au repos, 660 Mio au plus fort de l'indexation d'un PDF ; d'où la requête de 640 Mio et la limite de 1 536 Mio.

## DCGM exporter

Le chart `4.9.0` (application `4.9.0`) est celui de `nvidia.github.io/dcgm-exporter/helm-charts`. Vérifié à `4.9.0` avec `helm show values` et `helm template` : image `nvcr.io/nvidia/k8s/dcgm-exporter:4.9.0` (aucun suffixe de distribution ni de version de DCGM dans l'étiquette rendue), DaemonSet, Service `dcgm-exporter` port `9400` (nom de port `metrics`), `ServiceMonitor` (`serviceMonitor.enabled: true`, chemin `/metrics`, 30 s), ConfigMaps `dcgm-exporter-config` et `dcgm-exporter-metrics` (fichier de compteurs du chart). Le conteneur tourne en racine avec `SYS_ADMIN` (métriques de profilage) et lit `/var/lib/kubelet/pod-resources` ; l'espace `jazo-monitoring` n'impose aucune Pod Security. `nodeSelector` `nvidia.com/gpu.present: "true"` et tolérance `nvidia.com/gpu` (`Exists`) remplacent les valeurs par défaut du chart. **Noms de métriques à `4.9.0`** (le fichier `etc/default-counters.csv` de l'étiquette `4.9.0`) : `DCGM_FI_DEV_GPU_UTIL_RATIO` (rapport de 0 à 1, plus un pourcentage), `DCGM_FI_DEV_FB_USED_BYTES` et `DCGM_FI_DEV_FB_FREE_BYTES` (octets, plus des Mio), `DCGM_FI_DEV_BOARD_POWER_WATTS`, `DCGM_FI_DEV_GPU_TEMP_CELSIUS` ; les anciens noms (`DCGM_FI_DEV_GPU_UTIL`, `DCGM_FI_DEV_FB_USED`, `DCGM_FI_DEV_FB_FREE`, `DCGM_FI_DEV_POWER_USAGE`, `DCGM_FI_DEV_GPU_TEMP`) ne sont pas exposés par défaut. Le profil `local` expose les mêmes noms par `jazo-operator fake-dcgm` (image de l'opérateur, `internal/fakedcgm`) ; `test/policy/dcgm_names_test.go` les compare à `test/policy/testdata/dcgm-4.9.0-sample.txt`.

## Vérification d'une archive de livraison

Aucun outil n'est épinglé ni livré pour vérifier une archive : la signature de `SHA256SUMS` se contrôle avec `ssh-keygen -Y verify`, présent dans OpenSSH depuis la version 8.1, et les sommes avec `shasum -a 256 --ignore-missing -c` ou `sha256sum --ignore-missing -c` (coreutils 8.25 ou plus récent). Chaîne contrôlée avec OpenSSH 10.2p1 (`make test-release`).
