# J2d — Interface de chat (Open WebUI) et outils MCP — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Les utilisateurs non développeurs d'un client disposent d'une interface de chat (`https://chat.<domaine>`) connectée par SSO à l'annuaire, qui interroge les modèles de JAZO à travers la passerelle (quotas et audit par équipe conservés), lit leurs documents (RAG) et peut appeler des outils externes déclarés par l'administrateur via MCP.

**Architecture:** Open WebUI (chart officiel, image épinglée par digest) devient un composant de `platform-core`, dans une Kustomization `chat` après `product-operator`. Il s'authentifie par OIDC sur Keycloak, stocke ses données et ses vecteurs dans un cluster CloudNativePG avec pgvector, et appelle LiteLLM avec des clés gérées par l'opérateur : une connexion par locataire activé pour le chat, restreinte aux groupes du locataire, avec l'identité de l'utilisateur transmise à LiteLLM pour l'audit. Les embeddings du RAG viennent d'un `ModelDeployment` d'embeddings. Les serveurs MCP (Streamable HTTP) sont déclarés dans une ConfigMap gérée par `jazo chat tool`, et l'opérateur expose lui-même un serveur MCP en lecture seule sur l'état de la plateforme.

**Tech Stack:** Open WebUI v0.13.3 (image standard, extraction PDF intégrée), chart `open-webui` 18.0.0 (`https://helm.openwebui.com/`), CloudNativePG + pgvector, Keycloak 26.8.2, LiteLLM 1.108 (clés par équipe, en-tête `x-litellm-customer-id`), llama.cpp en mode embeddings, SDK Go MCP officiel.

**Spec:** `docs/superpowers/specs/2026-11-07-jazo-platform-design.md` (§5.4 gateway, §5.5 audit, §5.10 sécurité). Décision d'Ayo du 10 novembre 2026 : ajouter l'interface de chat et MCP. Recherche du 10 novembre 2026 : versions, variables d'environnement et limites vérifiées (voir la section « Faits vérifiés »).

## Global Constraints

- Open WebUI reste une brique open source fournie prête à l'emploi : aucun fork, configuration par variables d'environnement et `ENABLE_PERSISTENT_CONFIG=false` pour que Git fasse foi.
- Tout appel de modèle depuis le chat passe par LiteLLM avec une clé d'API gérée par l'opérateur : jamais de clé maître dans Open WebUI, jamais de connexion directe navigateur → LiteLLM.
- Isolation entre locataires : un utilisateur ne peut utiliser que les modèles des locataires dont il est membre (groupes Keycloak) ; si l'isolation par connexion ne peut pas être garantie déclarativement, repli sur une seule connexion d'un locataire `chat` dédié (voir Tâche 4).
- Versions exactes, images multi-arch épinglées par digest, rien au tag `latest` ou `main` (`test/policy`).
- Secrets jamais en clair dans Git, dans les logs ou dans les sorties ; secrets générés une fois par `jazo install` et jamais écrasés.
- Les deux profils (`local`, `cloud`) reçoivent le composant ; `test/policy/layering_test.go` reste vrai (mêmes Kustomizations, différences de chemins et de correctifs uniquement).
- Première installation locale toujours sous 15 min sur un Mac, CI (2 vCPU / 8 Go) sous sa limite relâchée ; mesurer l'impact de l'image (1,6 Go compressé) et le noter.
- Textes en français pour l'utilisateur, code et commits en anglais ; `docs/architecture.md` mis à jour dans chaque commit qui change un composant.

## Review Focus

1. **Un utilisateur du locataire A choisit un modèle du locataire B dans l'interface** : il ne doit pas le voir, ou l'appel doit être refusé, et la consommation ne doit jamais être imputée au quota de B. Test e2e à la Tâche 6.
2. **Redémarrage d'Open WebUI** : la configuration (connexions, OIDC, outils) revient de Git, et les sessions et jetons OAuth restent lisibles (`WEBUI_SECRET_KEY` stable). Test à la Tâche 4.
3. **Keycloak recréé ou realm importé avant l'ajout du client `open-webui`** (cluster J2a mis à niveau) : le client et son mapper de groupes sont créés sans intervention. Test à la Tâche 3.
4. **Serveur MCP injoignable ou jeton refusé** : le chat continue de fonctionner, l'outil apparaît en erreur, aucune donnée sensible dans les journaux. Test à la Tâche 5.
5. **Document volumineux ou format non pris en charge** : l'interface affiche une erreur claire et le pod ne tombe pas (limites mémoire). Vérification manuelle à la Tâche 6.

---

### Task 1: Modèle d'embeddings servi par l'opérateur

**Files:** `platform-core/models/catalog.yaml` (entrée d'embeddings multilingue en GGUF, petite, licence ouverte, URL et SHA-256 épinglés ; choisir et vérifier sur Hugging Face), `internal/catalog` (champ `Task: chat|embed`), `internal/operator/modeldeployment/llamacpp.go` (argument `--embeddings` et pas d'alias de chat pour `embed`), `registration.go` (`model_info.mode: embedding`), `platform-core/models/{local,cloud}/embed-default.yaml` (`ModelDeployment` partagé, alias `embed-default`), installeur (les noms d'embeddings ajoutés aux `allowedModels` du locataire `default`), tests (rendu, enregistrement, catalogue, politique), e2e (appel `/v1/embeddings` → vecteur non vide).

**Interfaces:** `catalog.Entry.Task`; alias `embed-default` consommé par la Tâche 4.

- [ ] Tests d'abord, implémentation, `make test test-operator lint kustomize-check`, commit.

### Task 2: Export du Secret d'une `ApiKey` vers un autre espace de noms

**Files:** `api/v1alpha1/apikey_types.go` (`spec.exportTo: []{namespace, name}`, au plus 4, validation CEL des noms), CRD régénérée, `internal/operator/apikey` (copies contrôlées par l'opérateur, mises à jour à chaque réémission ou mise à jour, supprimées au finalizer ; refus si le Secret cible existe et n'appartient pas à l'`ApiKey`), tests envtest.

**Interfaces:** consommé par la Tâche 4 (Open WebUI lit ses clés dans `jazo-chat`).

- [ ] Tests d'abord, implémentation, commit.

### Task 3: Base de données, secrets et client Keycloak

**Files:** `platform-core/components/data/openwebui-db.yaml` (cluster CNPG `jazo-chat/openwebui-db`, extension `vector` activée par `postInitApplicationSQL`, vérifier que l'image PostgreSQL épinglée contient pgvector), espace de noms `jazo-chat`, `internal/secrets` (secrets générés : `jazo-chat/openwebui-secret` avec `WEBUI_SECRET_KEY`, `openwebui-oidc-client` copié dans `jazo-auth` et `jazo-chat`), `platform-core/components/keycloak/` (client `open-webui` confidentiel, redirection `https://chat.${JAZO_DOMAIN}…/oauth/oidc/callback`, mapper « Group Membership » à noms courts, scope `offline_access`) dans l'import du realm pour les nouvelles installations et un `Job` idempotent (`kcadm.sh`, image Keycloak épinglée) pour les clusters existants, tests de politique et d'installeur.

- [ ] Tests d'abord, implémentation, commit.

### Task 4: Composant Open WebUI et connexions par locataire

**Files:** `platform-core/components/chat/` (HelmRepository `open-webui`, HelmRelease chart 18.0.0 avec image `v0.13.3` épinglée par digest, `ollama/pipelines/tika/terminals/websocket.redis` désactivés, `route` Gateway API `chat.${JAZO_DOMAIN}`, persistance via PostgreSQL, variables OIDC, RAG (`RAG_EMBEDDING_ENGINE=openai`, `RAG_EMBEDDING_MODEL=embed-default`, `VECTOR_DB=pgvector`), `ENABLE_PERSISTENT_CONFIG=false`, `ENABLE_LOGIN_FORM=false`, `OFFLINE_MODE=true`, `WEBUI_URL` en https, ressources mesurées), `platform-core/clusters/{local,cloud}/chat.yaml` (Kustomization `chat`, dépend de `product-operator` et `platform-data`), correctifs `cloud` (écouteur et certificat `chat` en HTTP-01 ; le joker couvre déjà le mode DNS-01), opérateur : un réconciliateur `ChatConnections` qui, pour chaque `Tenant` avec `spec.chat.enabled: true`, crée l'`ApiKey` `chat` exportée vers `jazo-chat` et maintient le Secret `jazo-chat/openwebui-connections` (`OPENAI_API_BASE_URLS`, `OPENAI_API_KEYS`, `OPENAI_API_CONFIGS` avec `prefix_id` = locataire, en-tête `x-litellm-customer-id: {{USER_EMAIL}}`), plus une annotation de redéploiement quand il change ; champ `spec.chat.enabled` sur `Tenant` (défaut `true` pour `default`).

**Point à trancher pendant l'exécution (Review Focus 1)** : vérifier sur une instance réelle si l'accès aux modèles d'une connexion peut être restreint aux groupes du locataire de façon déclarative (`OPENAI_API_CONFIGS`, contrôle d'accès des modèles). Si oui, une connexion par locataire. Sinon, repli : une seule connexion avec la clé d'un locataire `chat` dédié (quota propre, audit par utilisateur via l'en-tête) et documentation de la limite ; la décision est consignée dans un ADR.

- [ ] Tests (rendu, politique, envtest du réconciliateur), implémentation, vérification sur cluster, commit.

### Task 5: Outils externes par MCP

**Files:** `platform-core/components/chat/` (ConfigMap `jazo-chat/chat-tool-servers` lue par `TOOL_SERVER_CONNECTIONS` ; schéma JSON d'une entrée MCP Streamable HTTP à vérifier sur la version épinglée), `internal/cli/chat.go` (`jazo chat tool add <nom> --url <url> [--auth none|bearer|session|oauth] [--token-env VAR] [--groups g1,g2]`, `list`, `remove` ; jetons dans le Secret `jazo-chat/chat-tool-tokens`, jamais affichés ; redémarrage contrôlé d'Open WebUI), opérateur : serveur MCP Streamable HTTP en lecture seule `jazo-platform` (locataires, modèles déployés, usage du mois, état de santé), servi sur un port dédié du pod de l'opérateur avec un jeton porteur, déclaré par défaut comme outil réservé au groupe `platform-admins`, tests (CLI avec faux client, serveur MCP avec le SDK Go officiel), `docs/` (guide d'ajout d'un serveur MCP externe, par exemple GitLab ou une base interne, et règles de sécurité).

- [ ] Tests d'abord, implémentation, commit.

### Task 6: e2e, démo et documentation

**Files:** `test/e2e` (Open WebUI prêt, `/health` 200 sur `chat.<domaine>`, redirection OIDC vers Keycloak, appel de chat à travers une clé exportée avec l'en-tête client et imputation vérifiée dans LiteLLM, appel `/v1/embeddings`, Review Focus 1 : la clé du chat d'un locataire refuse un modèle d'un autre locataire), `docs/go-to-market/script-demo-j2.md` (séquence « interface de chat » : connexion SSO, question, document PDF, outil MCP `jazo-platform`), `README.md` (section « Interface de chat »), `docs/architecture.md`, `docs/adr/0007-interface-chat-open-webui.md`, `docs/j2d-reste-a-faire.md`.

- [ ] e2e en CI vert, documentation, commit.

---

## Faits vérifiés (10 novembre 2026)

- Open WebUI v0.13.3 (8 novembre 2026), image multi-arch ; standard ≈ 1,6 Go compressé avec extraction PDF intégrée, `-slim` ≈ 200 Mo sans extraction PDF (Tika ou Docling requis).
- Chart `open-webui` 18.0.0 (appVersion 0.13.0) : bloc `route` Gateway API natif, `WEBUI_URL` à forcer en https, `ENABLE_LOGIN_FORM` via `extraEnvVars`, clé par défaut factice à remplacer.
- OIDC : synchronisation des groupes Keycloak vers les groupes Open WebUI à chaque connexion ; `offline_access` nécessaire pour les fonctions qui utilisent le jeton OAuth (MCP `system_oauth`).
- MCP natif depuis v0.6.31, Streamable HTTP uniquement, ajout par l'administrateur ; déclaration par `TOOL_SERVER_CONNECTIONS` (schéma de l'entrée MCP à vérifier) ; `mcpo` réservé aux serveurs stdio ou SSE.
- LiteLLM 1.108 attribue l'usage à l'équipe par la clé et à l'utilisateur final par `x-litellm-customer-id` ; ne pas activer le libellé Prometheus `end_user` (cardinalité).
