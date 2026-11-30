# J3a — Observabilité et audit — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Sur les trois profils, chaque appel à la gateway laisse une entrée d'audit sans prompt ni réponse, consultable et effaçable par locataire avec `jazo audit` ; le coût de chaque locataire est calculé à partir des GPU qui lui sont réservés ; Grafana affiche les six vues de la spec §5.7 et les quatre alertes par défaut ; un générateur de trafic à scénario alimente le tout pendant une démonstration.

**Architecture:** LiteLLM envoie l'objet de journalisation de chaque appel à un OpenTelemetry Collector de `jazo-monitoring` par son rappel `generic_api` ; le collecteur ne garde qu'une liste fermée de champs et écrit dans un Loki à binaire unique (volume local, rétention et suppression par le compacteur). Le CLI lit et efface dans Loki par un transfert de port de l'API Kubernetes. L'opérateur publie des métriques Prometheus (GPU réservés par `ModelDeployment`, quotas et consommation par locataire, phase des modèles) ; des règles d'enregistrement en tirent le coût par locataire avec les paramètres de `jazo.yaml`. Les vues sont des fichiers JSON versionnés, chargés par le sidecar de Grafana.

**Tech Stack:** Loki `3.7.9` (chart `grafana-community/loki` `21.2.1`, mode `SingleBinary`), OpenTelemetry Collector contrib `0.163.2` (chart `open-telemetry/opentelemetry-collector` `0.178.3`, image `otel/opentelemetry-collector-contrib`) — versions relevées le 12 novembre 2026, à confirmer à l'étiquette avant de les épingler ; LiteLLM `v1.108.2` (rappel `generic_api`, déjà épinglé) ; kube-prometheus-stack `92.22.0`, Grafana `13.3.0`, Prometheus `v3.16.0` (déjà épinglés) ; Go (`client-go` pour le transfert de port, registre de métriques de controller-runtime) ; Python 3 et `httpx` pour `demo/traffic.py`.

**Spec:** `docs/superpowers/specs/2026-11-07-jazo-platform-design.md` §5.5 (audit), §5.7 (observabilité et modèle de coût), §5.6 (`jazo audit`), §7 (J3). Décisions D15 à D22 de `docs/superpowers/plans/2026-11-12-j3-overview.md`. Reports repris : `docs/j2c-reste-a-faire.md` (vue « Capacité GPU », GPU par locataire tiré des allocations), ADR 0005 (coûts en monnaie).

## Global Constraints

- **Ni prompt ni réponse dans le journal, par construction** : le collecteur applique une liste fermée de champs (`audit.Fields`, Tâche 1). Aucune tâche n'ajoute un champ à cette liste sans le dire dans son rapport ; le texte libre d'une erreur (`error_str`), les paramètres d'appel, les en-têtes et l'adresse IP de l'appelant n'y entrent jamais. `Tenant.spec.storePrompts` n'a aucun effet en J3a (D16).
- Entrée d'audit (spec §5.5 et D15), clés JSON exactes : `time`, `id`, `tenant`, `key`, `model`, `served_model`, `backend`, `call_type`, `prompt_tokens`, `completion_tokens`, `latency_ms`, `status` (`success` ou `failure`), `error_code`, `error_class`, `end_user`. `tenant` vaut l'identifiant d'équipe LiteLLM (égal au nom du `Tenant`), ou `_platform` quand l'appel n'a pas d'équipe.
- Labels Loki : `tenant`, `status` et `service_name="jazo-audit"`, rien d'autre (D17). Loki et le collecteur ne sont exposés par aucune `HTTPRoute`.
- Aucune dépense de lab et aucun GPU pour les Tâches 1 à 7. La Tâche 8 (lab) ne démarre qu'avec l'accord d'Ayo donné pour cette session. Le cluster de démonstration `jazo` n'est modifié par aucune tâche : les vérifications sur cluster passent par l'e2e (`make e2e`, `E2E_KEEP=1` pour garder le cluster et l'inspecter), jamais en parallèle d'un autre travail lourd.
- Versions exactes dans `platform-core/VERSIONS.md` (aucune plage, aucun `latest`), images en amd64 et arm64 vérifiées par `docker manifest inspect`. Avant d'écrire une valeur de chart, une clé de configuration du collecteur ou de Loki, ou un nom de métrique, la vérifier à l'étiquette épinglée (`helm show values`, sources, sortie réelle) et noter la vérification dans le rapport : ces versions sont postérieures aux connaissances du modèle.
- Substitution Flux : toute chaîne `${NOM}` d'un manifeste de `platform-core` doit être une clé de `secrets.Vars` ; ce qui doit atteindre le cluster tel quel s'écrit `$${...}` (cas de `$${env:NOM}` dans la configuration du collecteur). Les fichiers JSON des vues portent l'annotation `kustomize.toolkit.fluxcd.io/substitute: disabled`.
- Mise à niveau : un cluster installé avant J3a doit passer à J3a par `jazo upgrade` sans interruption de la gateway. Tout Secret ou variable ajouté est créé par l'étape « Secrets et variables du cluster », qui précède la publication de l'artefact.
- Profil `local` : au plus 512 Mio de mémoire demandée en plus au total (Loki, collecteur, Grafana) ; les valeurs mesurées vont dans le tableau de dimensionnement (Tâche 7).
- `docs/architecture.md` (sections touchées et ligne datée au journal) mis à jour dans le commit de chaque tâche. Code, identifiants, messages de commit et noms de fichiers en anglais ; textes du CLI, titres des vues, annotations des alertes et documents en français.
- Avant chaque commit : `make lint`, `make test`, `make kustomize-check`, `go test ./test/policy/...` ; `make test-integration` (Docker requis) pour les Tâches 1 et 5. `make test-integration` est ajouté au job `e2e` de la CI (qui ne tourne que sur `main` et à la demande), pas au job des PR.

## Review Focus

1. **Un champ que la liste ne connaît pas** (en-tête client `litellm-disable-message-redaction`, champ ajouté par une future version de LiteLLM, prompt recopié dans `metadata`) : rien d'autre que les quinze clés n'atteint Loki. Tests : Tâche 1 (charge avec un champ inconnu et des valeurs canaris dans tous les champs non gardés), Tâche 2 (e2e avec l'en-tête).
2. **Cluster installé avant J3a, puis `jazo upgrade`** : le Secret lu par le pod LiteLLM existe avant que Flux n'applique la nouvelle version, sinon la gateway ne redémarre pas. Et **collecteur ou Loki arrêté** : les appels à l'API continuent de répondre 200 ; seules des entrées d'audit sont perdues, et c'est documenté. Tests : Tâche 2 (ordre des étapes de la mise à niveau ; e2e avec le collecteur à zéro réplique).
3. **Valeur hostile dans un filtre** (`jazo audit --tenant 'a"} or {tenant=~".+'`) : refusée avant toute requête, message en français ; jamais interpolée dans LogQL. Test : Tâche 3.
4. **Objet supprimé ou sans trafic** : les séries d'un `ModelDeployment` ou d'un `Tenant` supprimé disparaissent (sinon son coût continue de courir) ; une instance partagée sans trafic donne un coût « non attribué », ni division par zéro ni coût perdu. Tests : Tâches 4 et 5.
5. **Effacement** : `jazo audit erase --tenant a` ne touche pas le locataire `b`, exige une confirmation, réussit pour un locataire sans entrée ; `jazo tenant delete` n'efface pas le journal. Tests : Tâche 3 (unitaires et e2e).

---

### Task 1: Filtre d'audit du collecteur, prouvé hors cluster

**Files:**
- Create: `internal/audit/entry.go`, `internal/audit/entry_test.go`, `platform-core/components/audit/collector-config.yaml` (ConfigMap `jazo-audit-collector-config`, namespace `jazo-monitoring`), `test/audit/collector_integration_test.go` (étiquette de build `integration`), `test/audit/testdata/standard_logging.ndjson`, `test/policy/audit_test.go`
- Modify: `platform-core/VERSIONS.md` (ligne « OpenTelemetry Collector »), `docs/architecture.md`

**Interfaces:**
- Produces (lu par les Tâches 2 et 3) :
  - `audit.Entry` : une structure Go dont les étiquettes JSON sont exactement les quinze clés des Global Constraints (`Time time.Time`, `PromptTokens`, `CompletionTokens`, `LatencyMS` en `int64`, le reste en `string`, `omitempty` sur `error_code`, `error_class`, `end_user`) ; `audit.Fields []string` (les quinze clés, dans l'ordre) ; `audit.PlatformTenant = "_platform"` ; `audit.ServiceName = "jazo-audit"`.
  - ConfigMap `jazo-audit-collector-config`, clé `relay` : récepteur `webhook_event` sur `0.0.0.0:8088`, chemin `/audit`, `split_logs_at_newline: true`, en-tête obligatoire `X-Jazo-Audit-Token` de valeur `$${env:JAZO_AUDIT_TOKEN}` ; exportateur `otlphttp` vers `http://jazo-audit-loki.jazo-monitoring.svc:3100/otlp` ; extension de santé sur `13133`.

- [ ] **Step 1 : charge de référence.** Relever dans l'image LiteLLM épinglée (`ghcr.io/berriai/litellm:v1.108.2-lts`, `docker run --rm --entrypoint cat` sur les sources, sans cluster) la forme exacte de `StandardLoggingPayload` et des chemins utilisés ci-dessous, puis écrire `standard_logging.ndjson` : quatre lignes (succès avec équipe et utilisateur final ; succès sans équipe ; échec avec `error_information` ; succès portant un champ inconnu `future_field`). Chaque champ non gardé de chaque ligne (`messages`, `response`, `error_str`, `model_parameters`, `metadata.requester_metadata`, `hidden_params`, `requester_ip_address`, `request_tags`, `future_field`) contient la chaîne `CANARY-J3A`.
- [ ] **Step 2 : test d'intégration qui échoue.** `TestCollector_keepsOnlyAuditFields` lit `relay` dans le ConfigMap (en remplaçant `$$` par `$`), remplace l'exportateur par un exportateur `file` vers un répertoire temporaire monté, lance l'image du collecteur épinglée avec Docker (test ignoré, `t.Skip`, si Docker est absent), envoie le fichier NDJSON avec l'en-tête, et vérifie : quatre enregistrements ; aucun octet `CANARY-J3A` dans la sortie ; le corps de chaque enregistrement est un objet JSON dont l'ensemble des clés est inclus dans `audit.Fields` et se décode dans `audit.Entry` ; attributs de ressource `tenant` (`equipe-a`, puis `_platform`), `status`, `service.name = "jazo-audit"` ; `latency_ms` = `response_time` × 1000 arrondi ; l'horodatage de l'enregistrement est `endTime`. `TestCollector_rejectsMissingToken` : sans l'en-tête, ou avec une autre valeur, réponse 401 et aucun enregistrement.
- [ ] **Step 3 : configuration du collecteur.** Processeur `transform` (OTTL) : `ParseJSON` du corps, construction d'une table neuve à partir des seuls chemins `id`, `metadata.user_api_key_team_id` → `tenant`, `metadata.user_api_key_alias` → `key`, `model_group` → `model`, `model` → `served_model`, hôte de `api_base` → `backend`, `call_type`, `prompt_tokens`, `completion_tokens`, `response_time` → `latency_ms`, `status`, `error_information.error_code`, `error_information.error_class`, `end_user`, `endTime` → `time` ; le corps est remplacé par cette table sérialisée (jamais le corps d'origine amputé : la liste est fermée). Une ligne qui n'est pas du JSON est rejetée, pas transmise. Puis `groupbyattrs` sur `tenant` et `status` pour en faire des attributs de ressource. Les chemins exacts sont ceux relevés au Step 1 ; tout écart avec la liste ci-dessus est noté dans le rapport.
- [ ] **Step 4 : garde-fous de politique** (`test/policy/audit_test.go`). `TestAudit_collectorKeepsClosedFieldList` : l'ensemble des clés écrites par le `transform` du ConfigMap est exactement `audit.Fields`. `TestAudit_noPromptFieldNamed` : aucune des chaînes `messages`, `response`, `error_str`, `model_parameters`, `hidden_params` n'apparaît comme clé écrite. `TestAudit_collectorTokenFromEnv` : la valeur de l'en-tête obligatoire est `$${env:JAZO_AUDIT_TOKEN}`, jamais un littéral.
- [ ] **Step 5 : vérifier** `make test-integration` (PASS), `go test ./test/policy/...`, puis la suite d'avant commit.
- [ ] **Step 6 : commit** `feat(audit): collector allow-list for audit entries, proven against the pinned image`

---

### Task 2: Loki, câblage de LiteLLM, secrets et cloisonnement réseau

**Files:**
- Create: `platform-core/components/audit/{kustomization,helmrepositories,loki,otel-collector,networkpolicies}.yaml`, `test/e2e/e2e_audit_test.go`
- Modify: `platform-core/components/kustomization.yaml` (ajoute `audit`), `platform-core/components/litellm/{config,helmrelease}.yaml`, `internal/secrets/secrets.go` (+ test), `internal/config/config.go` (+ test), `internal/installer/` (test d'ordre des étapes), `test/policy/` (invariants ci-dessous), `test/e2e/e2e_product_test.go` (enchaînement des étapes), `.github/workflows/ci.yml` (`make test-integration` dans le job `e2e`), `platform-core/VERSIONS.md`, `docs/architecture.md`

**Interfaces:**
- Consumes : ConfigMap `jazo-audit-collector-config` et `audit.Entry` (Tâche 1).
- Produces (lu par les Tâches 3, 6 et 7) :
  - Services `jazo-audit-loki.jazo-monitoring.svc:3100` (pods étiquetés `app.kubernetes.io/name: loki`, `app.kubernetes.io/instance: jazo-audit-loki`) et `jazo-audit-collector.jazo-monitoring.svc:8088` ;
  - `config.Audit{RetentionDays int}` (clé `audit.retentionDays`, 365 par défaut, de 1 à 3650, sinon erreur « audit.retentionDays doit être compris entre 1 et 3650 ») ; variable de cluster `AUDIT_RETENTION` = `<jours × 24>h` dans `secrets.Vars` ;
  - `secrets.ClusterSecrets.AuditIngestToken` (préfixe `jzaud-`, 32 octets), écrit dans `jazo-monitoring/jazo-audit-ingest` (clé `token`) et dans `jazo-gateway/litellm-audit` (clé `GENERIC_LOGGER_HEADERS` = `X-Jazo-Audit-Token=<jeton>`) ; la copie de `jazo-gateway` est toujours dérivée de la valeur en place dans `jazo-monitoring`.

- [ ] **Step 1 : configuration et secrets (tests d'abord).** `config` : valeur par défaut, bornes, message d'erreur. `secrets` : `Vars` contient `AUDIT_RETENTION` (`8760h` sans section `audit`) ; `Ensure` crée les deux Secrets, ne remplace pas un jeton existant, et recrée la copie de `jazo-gateway` à partir de celle de `jazo-monitoring` quand elle manque. `internal/installer` : test que la mise à niveau exécute « Secrets et variables du cluster » avant la publication de l'artefact (Review Focus 2).
- [ ] **Step 2 : Loki** (`loki.yaml`, HelmRelease `jazo-audit-loki`). Mode `SingleBinary`, une réplique, stockage `filesystem` sur un volume de 10 Gi, schéma `tsdb` `v13`, `auth_enabled: false`, compacteur avec rétention et suppression activées (`retention_enabled`, `delete_request_store: filesystem`, `deletion_mode: filter-and-delete`, `delete_request_cancel_period: 10m`), `limits_config.retention_period: ${AUDIT_RETENTION}`, `allow_structured_metadata: true`, attributs de ressource `tenant` et `status` promus en labels d'index par `otlp_config`, statistiques d'usage (`analytics.reporting_enabled`) désactivées ; passerelle, caches memcached, canari, tests du chart et auto-surveillance désactivés. Requêtes : 100m / 192Mi (révisées à la Tâche 7).
- [ ] **Step 3 : collecteur** (`otel-collector.yaml`, HelmRelease `jazo-audit-collector`). Mode `deployment`, une réplique, image contrib épinglée, configuration lue dans le ConfigMap de la Tâche 1 (si le chart ne sait pas lire un ConfigMap existant à cette version, porter la même configuration dans ses valeurs en annulant ses récepteurs par défaut, et faire lire ces valeurs par le test de la Tâche 1), `JAZO_AUDIT_TOKEN` tiré du Secret `jazo-audit-ingest`, seuls les ports 8088 et 13133 ouverts. Requêtes : 50m / 96Mi.
- [ ] **Step 4 : LiteLLM.** Dans `config.yaml` : `litellm_settings.turn_off_message_logging: true`, `success_callback` et `failure_callback` contenant `jazo_audit` (le rappel `prometheus` reste dans `callbacks`), et au premier niveau `callback_settings.jazo_audit` : `callback_type: generic_api`, `endpoint: http://jazo-audit-collector.jazo-monitoring.svc:8088/audit`, `headers: {Content-Type: application/x-ndjson}`, `log_format: ndjson`, `event_types` succès et échec, `max_retries: 3`. Dans `helmrelease.yaml` : `environmentSecrets: [litellm-secrets, litellm-audit]`. Vérifier dans les sources de l'image que le rappel nommé est bien enregistré pour les échecs avec cette écriture ; sinon corriger et le noter.
- [ ] **Step 5 : NetworkPolicies** (`networkpolicies.yaml`, namespace `jazo-monitoring`). Loki : entrées sur 3100 depuis les seuls pods de `jazo-monitoring`. Collecteur : entrées sur 8088 depuis les seuls pods LiteLLM de `jazo-gateway`, sur son port de métriques depuis Prometheus. Les autres pods de `jazo-monitoring` ne sont sélectionnés par aucune de ces politiques.
- [ ] **Step 6 : politique** (`test/policy`). `TestAudit_notExposed` : aucune `HTTPRoute` ne référence un Service `jazo-audit-*`. `TestAudit_lokiLabels` : les labels d'index déclarés sont exactement `tenant` et `status`. `TestAudit_litellmRedactionOn` : `turn_off_message_logging: true` et `store_prompts_in_spend_logs: false`. `TestAudit_networkPoliciesPresent` : une politique d'entrée sélectionne Loki, une autre le collecteur. Pins et dépôts Helm couverts par les tests existants.
- [ ] **Step 7 : e2e** (`e2e_audit_test.go`, étape `g_audit` après `c2_chat_interface`). (a) Un appel de chat avec la clé d'un locataire et l'en-tête `x-litellm-customer-id: e2e@jazo.local` produit en moins de 90 s une entrée dans Loki avec le bon `tenant`, `key`, `model`, des jetons non nuls, `status=success`, `end_user`. (b) Un appel dont le prompt contient `CANARY-E2E-J3A`, envoyé avec l'en-tête `litellm-disable-message-redaction: true`, produit une entrée, et une recherche de `CANARY-E2E-J3A` sur tout Loki ne renvoie rien. (c) Collecteur mis à zéro réplique : un appel de chat répond 200 ; collecteur rétabli. (d) Relever ce que produisent une clé invalide, un modèle inconnu et un appel refusé par le moteur : le rapport et `docs/j3a-reste-a-faire.md` disent lesquels laissent une entrée (`status=failure`) et lesquels n'en laissent pas ; l'e2e vérifie ceux qui en laissent. Loki est joint depuis le test par un transfert de port (`kubectl port-forward`, comme les autres étapes).
- [ ] **Step 8 : vérifier** la suite d'avant commit, puis `make e2e` (cluster de démonstration arrêté pendant l'exécution, redémarré ensuite).
- [ ] **Step 9 : commit** `feat(audit): Loki journal fed by LiteLLM through the filtering collector`

---

### Task 3: `jazo audit` et effacement par locataire

**Files:**
- Create: `internal/kube/portforward.go` (+ test), `internal/audit/loki.go`, `internal/audit/loki_test.go`, `internal/audit/filter.go`, `internal/audit/filter_test.go`, `internal/cli/audit.go`, `internal/cli/audit_test.go`
- Modify: `internal/cli/root.go`, `test/e2e/e2e_audit_test.go`, `README.md` (commandes), `docs/architecture.md`

**Interfaces:**
- Consumes : `audit.Entry`, Service et labels de pods Loki (Tâches 1 et 2).
- Produces (réutilisé par `jazo-api` en J3b) :
  - `func (c *kube.Client) PortForward(ctx context.Context, namespace, labelSelector string, port int) (baseURL string, stop func(), err error)` : premier pod prêt du sélecteur, port local libre choisi par le système ;
  - `type audit.Filter struct { Tenant, Model, Status, EndUser string; Since, Until time.Time; Limit int }` et `func (f Filter) LogQL() (string, error)` ;
  - `type audit.Client struct { BaseURL string; HTTP *http.Client }`, `func (c *Client) Query(ctx context.Context, f Filter) ([]Entry, error)` (plus récentes d'abord), `func (c *Client) Erase(ctx context.Context, tenant string, from, to time.Time) error`.

- [ ] **Step 1 : filtre (tests d'abord).** `LogQL` : sélecteur `{service_name="jazo-audit"}` complété par `tenant` et `status` (labels), puis `| json` et des filtres de champ pour `model` et `end_user`. Validation avant construction : `Tenant` est un nom DNS (`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`) ou `_platform` ; `Status` vaut `success` ou `failure` ; `Model` suit `^[A-Za-z0-9._:/-]{1,128}$` ; `EndUser` suit `^[^"\\{}|\s]{1,254}$` ; `Limit` de 1 à 5000 (100 par défaut). Cas de test : la valeur de Review Focus 3 renvoie une erreur « valeur de --tenant invalide » et aucune chaîne LogQL.
- [ ] **Step 2 : client Loki (tests d'abord, `httptest`).** `Query` appelle `GET /loki/api/v1/query_range` (`direction=backward`, bornes en nanosecondes), décode chaque ligne en `Entry`, ignore en la comptant une ligne indécodable. `Erase` appelle `POST /loki/api/v1/delete` avec `query={service_name="jazo-audit",tenant="<nom>"}`, `start` et `end` ; un code hors 2xx donne une erreur portant le code, pas le corps brut. Vérifier à la version épinglée la forme exacte de l'API de suppression (paramètres, en-tête d'organisation quand `auth_enabled` est faux).
- [ ] **Step 3 : transfert de port.** Avec `client-go` (`tools/portforward`, `transport/spdy`) ; `stop` ferme le transfert ; erreur « aucun pod Loki prêt dans jazo-monitoring » quand le sélecteur ne trouve rien.
- [ ] **Step 4 : CLI (tests d'abord, client simulé).** `jazo audit [--tenant] [--model] [--status] [--end-user] [--since 1h] [--until] [--limit 100] [-o table|json] [--cluster]` : tableau à colonnes HORODATAGE, LOCATAIRE, CLÉ, MODÈLE, JETONS (entrée/sortie), LATENCE, STATUT, UTILISATEUR ; « aucune entrée sur la période » quand le résultat est vide ; `-o json` écrit les `Entry` telles quelles. `jazo audit erase --tenant <nom> [--yes]` : `--tenant` obligatoire, demande de taper le nom du locataire pour confirmer (sauf `--yes`), efface de l'origine à maintenant, puis affiche « Effacement demandé pour « <nom> ». Les entrées disparaissent des consultations en quelques minutes et du disque au prochain passage du compacteur. » `jazo tenant delete` reste inchangé et n'efface rien (test).
- [ ] **Step 5 : e2e.** Dans `e2e_audit_test.go` : `jazo audit --tenant <a> -o json` renvoie l'entrée de l'étape (a) ; après `jazo audit erase --tenant <a> --yes`, la même commande renvoie zéro entrée en moins de 15 min (délai réel noté dans le rapport, et ramené dans le message du CLI s'il diffère), tandis que le locataire `<b>` garde les siennes ; l'effacement d'un locataire sans entrée réussit. La commande fonctionne avec les NetworkPolicies de la Tâche 2 en place.
- [ ] **Step 6 : commit** `feat(cli): jazo audit and per-tenant erasure through a Kubernetes port-forward`

---

### Task 4: Métriques de l'opérateur et signalement de `storePrompts`

**Files:**
- Create: `internal/operator/metrics/metrics.go`, `internal/operator/metrics/metrics_test.go`
- Modify: `internal/operator/modeldeployment/controller.go`, `internal/operator/tenant/` (réconciliateur et quota), `internal/operator/manager.go`, `cmd/jazo-operator/main.go`, `api/v1alpha1/conditions.go` (constantes de condition), `platform-core/clusters/local/product.yaml` (correctif ajoutant l'option au Deployment `jazo-operator`, sur le modèle du correctif de `clusters/cloud/product.yaml`), `internal/cli/tenant.go`, `test/policy/`, `test/e2e/e2e_audit_test.go`, `docs/architecture.md`

**Interfaces:**
- Consumes : `share(gpu)` de `internal/operator/modeldeployment/gpu.go`, `ModelDeploymentStatus.ReadyReplicas`, `TenantStatus.Usage`, `modeldeployment.ModelID`.
- Produces (lu par les Tâches 5 et 6), jauges du registre de controller-runtime :
  - `jazo_modeldeployment_gpu_allocated{namespace,name,tenant,shared}` = part de GPU × répliques prêtes (`shared="true"` et `tenant=""` dans `jazo-models`, sinon `shared="false"` et le nom du locataire) ; 0 pour un modèle sans GPU ;
  - `jazo_modeldeployment_info{namespace,name,tenant,shared,model,runtime,revision}` = 1 ;
  - `jazo_modeldeployment_phase{namespace,name,phase}` = 1 pour la phase courante seulement ;
  - `jazo_modeldeployment_litellm_model{namespace,name,model_id}` = 1 par identifiant LiteLLM enregistré (jointure avec `litellm_total_tokens_metric_total`) ;
  - `jazo_tenant_token_quota{tenant}` (absente sans quota), `jazo_tenant_tokens_used{tenant}` (mois en cours), `jazo_tenant_gpu_quota{tenant}` (absente sans quota) ;
  - option `--simulated-gpu-share` (flottant, 0 par défaut) : part comptée par réplique prête d'un modèle sans GPU ; fixée à `0.5` dans le seul profil `local` ;
  - condition de `Tenant` `PromptStorage` : `v1alpha1.ConditionPromptStorage = "PromptStorage"`, raison `v1alpha1.ReasonNotImplemented = "NotImplemented"`.

- [ ] **Step 1 : tests du paquet `metrics`.** `SetModelDeployment(md, tenant string, shared bool, gpus float64, modelIDs []string, revision string)` puis `DeleteModelDeployment(namespace, name)` : après suppression, aucune série ne porte ce couple (Review Focus 4) ; un changement de phase ne laisse qu'une série `phase` ; un alias retiré retire sa série `litellm_model`. `SetTenant(t)` / `DeleteTenant(name)` de même ; quota à 0 = série absente.
- [ ] **Step 2 : branchement.** Le réconciliateur `ModelDeployment` appelle `SetModelDeployment` à chaque réconciliation réussie et `DeleteModelDeployment` à la suppression ; le réconciliateur `Tenant` fait de même, la consommation venant de `status.usage`. Tests envtest : la jauge suit `readyReplicas` ; avec `--simulated-gpu-share 0.5`, un modèle llama.cpp à une réplique prête vaut 0,5 ; sans l'option il vaut 0.
- [ ] **Step 3 : `storePrompts`.** Un `Tenant` avec `spec.storePrompts: true` reçoit la condition `PromptStorage` à `False`, raison `NotImplemented`, message « L'enregistrement des prompts n'est pas disponible dans cette version : seules les métadonnées des appels sont journalisées. », et un événement `Warning` du même texte, émis une fois par génération ; la condition disparaît quand le champ repasse à faux. `jazo tenant list` l'affiche en note sous le tableau. Le locataire reste `Ready`.
- [ ] **Step 4 : collecte.** Le `ServiceMonitor` `jazo-operator` existant (`platform-core/product/operator/servicemonitor.yaml`, port `metrics`) collecte déjà `/metrics` : aucun moniteur n'est ajouté. e2e (dans `g_audit`) : Prometheus renvoie `jazo_modeldeployment_gpu_allocated` = 0,5 pour le modèle de l'e2e et `jazo_tenant_tokens_used` > 0 pour son locataire. Politique : `TestOperator_simulatedGPUShareLocalOnly` (l'option n'apparaît que sous `clusters/local`).
- [ ] **Step 5 : commit** `feat(operator): allocation, quota and phase metrics; storePrompts reported as not implemented`

---

### Task 5: Modèle de coût

**Files:**
- Create: `internal/cost/cost.go`, `internal/cost/cost_test.go`, `platform-core/components/monitoring/configs/rules-cost.yaml` (PrometheusRule `jazo-cost`), `test/rules/rules_integration_test.go` (étiquette `integration`), `test/rules/testdata/cost_test.yaml`, `docs/adr/0010-modele-de-cout-gpu-alloue.md`
- Modify: `internal/config/config.go` (+ test), `internal/secrets/secrets.go` (`Vars`, + test), `platform-core/components/monitoring/kube-prometheus-stack.yaml` (`ruleSelectorNilUsesHelmValues: false`, de même pour les sélecteurs d'espaces de noms de règles), `platform-core/components/monitoring/configs/kustomization.yaml`, `lab/main/jazo.cloud.yaml.tftpl` et la configuration de l'e2e (section `cost` d'exemple), `README.md`, `docs/architecture.md`

**Interfaces:**
- Consumes : métriques de la Tâche 4 ; `litellm_total_tokens_metric_total{team,model_id}`.
- Produces (lu par la Tâche 6) :
  - `config.Cost{Currency string; GPUHour float64; GPU config.GPUCost; APIReferencePerMillionTokens float64}` et `config.GPUCost{PurchasePrice, AmortizationYears, PowerWatts, KWhPrice, LicensePerYear float64}` (clés `cost.currency` (« EUR » par défaut), `cost.gpuHour`, `cost.gpu.{purchasePrice,amortizationYears,powerWatts,kWhPrice,licensePerYear}`, `cost.apiReferencePerMillionTokens`) ; valeurs négatives refusées ;
  - `func cost.GPUHour(c config.Cost) float64` : `gpuHour` s'il est positif, sinon `purchasePrice / (amortizationYears × 8760) + powerWatts / 1000 × kWhPrice + licensePerYear / 8760`, 0 quand rien n'est renseigné ;
  - variables de cluster `COST_GPU_HOUR`, `COST_API_REFERENCE_PER_MTOK` (décimales, point, `0` par défaut), `COST_CURRENCY` ;
  - séries enregistrées : `jazo:cost:gpu_hour`, `jazo:cost:api_reference_per_mtok` (constantes), `jazo:gpu_allocated:tenant{tenant}` (dédié + part du partagé ; `tenant="_non_attribue"` pour le partagé sans trafic), `jazo:cost_per_hour:tenant{tenant}`, `jazo:cost_per_hour:model{namespace,name}`, `jazo:tokens:tenant:rate1h{tenant}`.

- [ ] **Step 1 : `internal/cost` et configuration (tests d'abord).** Cas : `gpuHour: 0.79` → 0,79 ; achat 9000 sur 3 ans, 300 W à 0,20 par kWh, sans licence → 9000 / 26280 + 0,06 = 0,4025 (à 1e-4 près) ; section absente → 0 ; `amortizationYears: 0` avec un prix d'achat → erreur de configuration « cost.gpu.amortizationYears doit être positif ». `Vars` porte les trois variables, y compris sans section `cost`.
- [ ] **Step 2 : tests de règles qui échouent** (`cost_test.yaml`, exécuté par `promtool test rules` de l'image Prometheus épinglée, lancée avec Docker ; le test Go remplace d'abord `${COST_GPU_HOUR}` par `2` et `${COST_API_REFERENCE_PER_MTOK}` par `10`). Scénario : locataire `a` avec un modèle dédié de 1 GPU ; modèle partagé de 1 GPU servant 300 jetons/s à `a` et 100 à `b` ; second modèle partagé de 0,5 GPU sans trafic. Attendu : `jazo:gpu_allocated:tenant` = 1,75 pour `a`, 0,25 pour `b`, 0,5 pour `_non_attribue` ; `jazo:cost_per_hour:tenant` = 3,5, 0,5 et 1 ; la somme égale le total réservé × 2 ; aucune série `NaN` ni `Inf`. Second scénario : le modèle dédié de `a` est supprimé (séries absentes) → `a` ne garde que sa part du partagé.
- [ ] **Step 3 : règles.** Les deux constantes sont les seules lignes à porter une substitution. La part d'un locataire dans une instance partagée est le rapport de ses jetons sur une heure (`rate(...[1h])`, joints par `model_id` à `jazo_modeldeployment_litellm_model`) au total de l'instance ; les jetons sans équipe vont à `_platform`. Intervalle d'évaluation d'une minute.
- [ ] **Step 4 : ADR 0010** (français) : coût sur le GPU réservé et non sur le GPU mesuré par DCGM (constat J2c sur les fractions KAI), paramètres dans `jazo.yaml` et non dans un `cost.yaml` — deux écarts à la spec §5.7, avec leurs conséquences (un GPU réservé mais inactif est imputé ; coût non attribué visible).
- [ ] **Step 5 : vérifier** `make test-integration`, puis la suite d'avant commit.
- [ ] **Step 6 : commit** `feat(cost): per-tenant cost from allocated GPUs, parameters in jazo.yaml (ADR 0010)`

---

### Task 6: Collecte, alertes par défaut et six vues Grafana

**Files:**
- Create: `platform-core/components/monitoring/configs/{monitors,rules-alerts}.yaml`, `platform-core/components/monitoring/dashboards/{kustomization.yaml,gpu-capacity.json,costs.json,models.json,usage.json,compliance-audit.json,platform-health.json,expect-data-local.txt}`, `test/rules/testdata/alerts_test.yaml`, `test/policy/dashboards_test.go`, `test/e2e/e2e_dashboards_test.go`
- Modify: `platform-core/components/monitoring/kube-prometheus-stack.yaml` (source de données Loki, état des ressources Flux dans kube-state-metrics, dossier « JAZO »), `platform-core/components/monitoring/configs/kustomization.yaml`, `platform-core/components/keda/` et `platform-core/components/kai/` (métriques), `test/rules/rules_integration_test.go`, `docs/architecture.md`

**Interfaces:**
- Consumes : séries des Tâches 4 et 5 ; labels Loki de la Tâche 2 ; noms DCGM de l'exportateur (réel ou factice, identiques).
- Produces (lu par la console en J3c) : identifiants stables des vues `jazo-gpu-capacity`, `jazo-costs`, `jazo-models`, `jazo-usage`, `jazo-compliance-audit`, `jazo-platform-health` (titres « Capacité GPU », « Coûts (FinOps) », « Modèles », « Usage métier », « Conformité et audit », « Santé plateforme ») ; sources de données d'identifiants `prometheus` et `jazo-loki` ; alertes `JazoGPUSaturated`, `JazoModelFailed`, `JazoTenantQuotaNearLimit`, `JazoCertificateExpiringSoon`.

- [ ] **Step 1 : collecte.** Moniteurs pour cert-manager (port `http-metrics`), les contrôleurs Flux (port `http-prom`), KEDA et KAI (valeurs de leurs charts si elles existent à la version épinglée, KAI en profil `cloud` seulement), Loki et le collecteur. État et révision des `Kustomization` et `HelmRelease` exposés par la configuration `customResourceState` de kube-state-metrics, avec les droits de lecture correspondants. Chaque nom de métrique utilisé plus bas est relevé sur un cluster d'e2e gardé (`E2E_KEEP=1`) et noté dans le rapport.
- [ ] **Step 2 : alertes (tests `promtool` d'abord).** `JazoGPUSaturated` : utilisation DCGM d'un GPU > 90 pendant 30 min ; `JazoModelFailed` : `jazo_modeldeployment_phase{phase="Failed"}` pendant 5 min ; `JazoTenantQuotaNearLimit` : consommation ≥ 80 % d'un quota positif ; `JazoCertificateExpiringSoon` : expiration d'un certificat cert-manager dans moins de 15 jours. Chaque test couvre le déclenchement et son absence juste sous le seuil (89 %, 29 min, 79 %, 16 jours ; locataire sans quota : jamais). Annotations `summary` et `description` en français, label `severity`. Sur un cluster qui a deux exportateurs DCGM, la règle ne compte que celui de JAZO.
- [ ] **Step 3 : source Loki et chargement des vues.** Source `jazo-loki` (`http://jazo-audit-loki.jazo-monitoring.svc:3100`) ; un ConfigMap par vue, généré sans suffixe de hachage, étiqueté `grafana_dashboard: "1"`, substitution Flux désactivée.
- [ ] **Step 4 : politique** (`dashboards_test.go`). Pour les six fichiers : JSON valide ; `uid` = `jazo-` + nom du fichier ; titre attendu ; toute source de données référencée est `prometheus` ou `jazo-loki` (aucune variable `${DS_...}`) ; chaque panneau a un titre ; aucun identifiant en double ; le ConfigMap généré porte l'étiquette et l'annotation.
- [ ] **Step 5 : les six vues.** Indicateurs de la spec §5.7, un panneau par indicateur :
  - *Capacité GPU* : utilisation et mémoire par nœud et par GPU, GPU inactifs (utilisation < 5 % sur 15 min), GPU réservés par locataire (`jazo:gpu_allocated:tenant`) face au total, files et préemptions KAI (« sans objet en profil local » quand KAI est absent), mention « métriques simulées » en profil `local` ;
  - *Coûts (FinOps)* : coût par locataire et par modèle sur la période, coût par million de jetons, coût GPU-heure face au prix de référence (texte « prix de référence non saisi » quand il vaut 0, « modèle de coût non configuré » quand le coût GPU-heure vaut 0), projection mensuelle (moyenne sur 7 jours × 730 h), coût non attribué ;
  - *Modèles* : jetons par seconde, latence p50 et p95, taux d'erreur, file d'attente du moteur, répliques prêtes, révision ; variable de filtre par modèle ;
  - *Usage métier* : requêtes par clé (application), par locataire et par jour, dix premiers consommateurs, quota restant par locataire ;
  - *Conformité et audit* : journal filtrable par locataire et statut (source Loki), volume d'entrées par jour, appels en échec, versions des composants ; panneaux texte « à venir (J4) » pour les accès administrateur, l'état du chiffrement et l'export PDF mensuel ;
  - *Santé plateforme* : composants à jour ou non (état Flux), alertes actives, échéance des certificats ; panneau texte « à venir (J4) » pour la dernière sauvegarde.
- [ ] **Step 6 : e2e** (`g2_dashboards`, après `g_audit`). Les six vues existent dans Grafana sous leur identifiant ; chaque requête Prometheus de chaque panneau est acceptée par l'API de Prometheus (aucune erreur) ; les panneaux listés dans `expect-data-local.txt` (un titre par ligne, au moins trois par vue hors panneaux texte et KAI) renvoient des données après les appels des étapes précédentes ; les quatre alertes sont chargées et à l'état inactif.
- [ ] **Step 7 : commit** `feat(monitoring): six Grafana views, default alerts and scrapes of the platform components`

---

### Task 7: Générateur de trafic à scénario, dimensionnement et documents

**Files:**
- Create: `demo/scenarios/demo.json`, `demo/test_traffic.py`, `docs/j3a-reste-a-faire.md`
- Modify: `demo/traffic.py`, `demo/README.md`, `Makefile` (cible `test-demo`), valeurs de requêtes mémoire de Loki, du collecteur et de Grafana, `docs/architecture.md` (réécriture des sections observabilité, audit, coûts, CLI, secrets, espaces de noms ; tableau de dimensionnement ; journal), `README.md`, `docs/go-to-market/` (script de démonstration : étape des vues)

**Interfaces:**
- Consumes : tout ce qui précède.
- Produces : `python3 demo/traffic.py --scenario demo/scenarios/demo.json [--cluster <nom>]` ; les options actuelles (`--rps`, `--duration`, `--key-file`, `--model`, `--tolerate-errors`) gardent leur comportement.

- [ ] **Step 1 : scénario (tests d'abord, `httpx.MockTransport`, `python3 -m unittest`).** Format : `{"phases": [{"name", "duration_s", "streams": [{"key_file", "model", "rps", "max_tokens", "end_user"}]}]}` ; `end_user` facultatif devient l'en-tête `x-litellm-customer-id`. Tests : un flux à 2 requêtes/s pendant 3 s envoie 6 requêtes à ±1 ; deux flux d'une phase tournent ensemble ; le résumé compte requêtes, erreurs et jetons par flux ; fichier de clé absent, phase sans flux ou `rps` ≤ 0 → message d'erreur en français et code de sortie 2 avant tout envoi ; une clé n'apparaît jamais dans la sortie.
- [ ] **Step 2 : `demo.json`.** Trois phases de la démonstration de 15 minutes : régime calme (deux locataires), pointe sur le locataire A (monte vers son quota), reprise ; les fichiers de clés sont ceux que crée le script de démonstration.
- [ ] **Step 3 : dimensionnement.** Sur un cluster d'e2e gardé, après 10 min de `demo.json` : mémoire de travail de Loki, du collecteur et de Grafana ; requêtes fixées à la mesure arrondie au-dessus, limites au double ; total ajouté ≤ 512 Mio, sinon le rapport le dit et propose l'arbitrage. Tableau de dimensionnement mis à jour.
- [ ] **Step 4 : `docs/j3a-reste-a-faire.md`.** Au moins : `storePrompts` (J4) ; export quotidien vers un bucket verrouillé et routage des alertes (J4) ; perte d'un lot d'audit après échec des nouvelles tentatives et à l'arrêt du pod LiteLLM ; appels sans entrée relevés à la Tâche 2 ; effacement par personne (seul l'effacement par locataire existe) et suivi de l'état d'une demande d'effacement ; taille fixe du volume Loki ; panneaux « à venir (J4) » ; ce que la Tâche 8 doit confirmer sur de vrais GPU.
- [ ] **Step 5 : vérifier** la suite d'avant commit, `make test-demo`, `make test-integration`, puis `make e2e` complet.
- [ ] **Step 6 : commit** `feat(demo): scenario traffic generator; J3a sizing and documentation`

---

### Task 8: Vérification sur le lab (sur accord d'Ayo)

Exécutée par le contrôleur de la session (identifiants du lab, dépense réelle), jamais par un sous-agent. Ne démarre qu'après un accord d'Ayo donné pour cette session.

- [ ] **Step 1 :** annoncer à Ayo la durée et le coût prévus (environ 1 h de L4, de l'ordre de 1 € HT) et attendre son accord.
- [ ] **Step 2 :** `make build` puis vérifier `./bin/jazo version` ; lab créé, J2c installé depuis `main`, mis à niveau vers la branche J3a par `jazo upgrade` (Review Focus 2 sur un vrai cluster : la gateway ne s'interrompt pas, le Secret précède le pod).
- [ ] **Step 3 :** pool GPU allumé, deux modèles à 0,5 GPU, `demo.json` pendant 10 min : « Capacité GPU » et « Coûts » montrent des valeurs réelles (DCGM, files KAI, GPU réservés par locataire) ; les règles d'alerte s'évaluent sans erreur sur les labels réels ; `jazo audit` et l'effacement fonctionnent derrière Cilium avec les NetworkPolicies.
- [ ] **Step 4 :** corrections éventuelles committées avec leur test ; constats dans `docs/j3a-reste-a-faire.md`.
- [ ] **Step 5 :** `make lab-gpu-off`, `make lab-destroy && make lab-verify-empty` ; durée et coût réels rapportés à Ayo.
