# ADR 0007 : interface de chat Open WebUI, une seule connexion LiteLLM

Date : 10 novembre 2026 (jalon J2d, Tâche 4).

## Contexte

L'interface de chat de J2d est Open WebUI (chart `open-webui` 18.0.0, image `v0.13.3`), sans fork et configurée par variables d'environnement seulement (`ENABLE_PERSISTENT_CONFIG=False` : Git fait foi). Tout appel de modèle passe par LiteLLM avec une clé d'API gérée par l'opérateur, jamais la clé maître.

Le plan prévoyait **une connexion Open WebUI par locataire** activé pour le chat : la clé de son `ApiKey` `chat`, un `prefix_id` égal au nom du locataire, et l'accès aux modèles de cette connexion réservé aux membres du groupe Keycloak du locataire. Les quotas, l'équipe LiteLLM et les modèles autorisés de chaque locataire auraient ainsi été conservés dans le chat.

Le plan exigeait aussi (Review Focus 1) qu'un utilisateur du locataire A ne puisse ni voir ni appeler un modèle du locataire B, et que sa consommation ne soit jamais imputée à B. Il demandait de vérifier sur une instance réelle que la restriction par groupe se déclare, faute de quoi on se replie sur **une seule connexion, avec la clé d'un locataire `chat` dédié**.

## Vérification sur une instance réelle

Le 10 novembre 2026, on a lancé l'image épinglée `ghcr.io/open-webui/open-webui:v0.13.3@sha256:46b5…2f14` (Docker, arm64), avec :

- PostgreSQL 17 et pgvector ;
- un faux amont compatible OpenAI, qui journalise la clé et l'en-tête `x-litellm-customer-id` de chaque requête : la clé `key-acme` voit `qwen-acme`, `bge-m3` et `embed-default`, la clé `key-beta` voit `qwen-beta` ;
- deux connexions, l'une par locataire : `OPENAI_API_BASE_URLS`, `OPENAI_API_KEYS`, `OPENAI_API_CONFIGS` avec `prefix_id` `acme` et `beta`, l'en-tête `{{USER_EMAIL}}`, et dans `config.access_grants` une restriction vers un principal inexistant ;
- un administrateur et une utilisatrice `alice` (rôle `user`), créés par l'API.

Nous avons aussi lu le code de la version publiée (`v0.13.3`, `backend/open_webui/routers/openai.py`, `utils/models.py`, `utils/access_control/__init__.py`). Résultats :

1. **Sans réglage, un utilisateur ne voit aucun modèle de connexion.**
   - `GET /api/models` en tant qu'`alice` renvoie `[]`, et un appel à `acme.qwen-acme` répond `400 Model not found`.
   - L'administrateur voit `acme.bge-m3`, `acme.embed-default`, `acme.qwen-acme` et `beta.qwen-beta`.
   - Cause dans le code : `get_filtered_models` ne garde, pour un non-administrateur, que les modèles qui ont une entrée en base (table `model`) avec un droit de lecture (`access_grants`) pour lui ou l'un de ses groupes. Pour un modèle sans entrée, `check_model_access` refuse.
2. **`config.access_grants` d'une connexion n'est pas lu pour les connexions de modèles.** `has_connection_access` n'est utilisé que pour les serveurs d'outils et les terminaux. Il est importé dans `routers/openai.py` mais jamais appelé.
3. **`BYPASS_MODEL_ACCESS_CONTROL=True` ouvre toutes les connexions à tous.**
   - `alice` voit les quatre modèles et appelle `beta.qwen-beta`, malgré la restriction `access_grants` de la connexion `beta`.
   - Le faux amont reçoit alors `key-beta` avec `x-litellm-customer-id: alice@example.org` : la consommation d'`alice` est imputée au locataire B.
4. **La seule restriction possible est une entrée de modèle en base, et elle n'est pas déclarative.**
   - Une entrée créée par l'API d'administration (`POST /api/v1/models/create`) pour `acme.qwen-acme`, avec un droit de lecture pour le groupe `acme` (`principal_type: group`, `principal_id: <UUID interne du groupe>`), suffit : `alice`, membre de ce groupe, voit et appelle `acme.qwen-acme`, et `beta.qwen-beta` lui reste refusé.
   - Mais ces entrées vivent en base, hors de toute variable d'environnement. Elles visent des identifiants internes de groupes, créés à la volée à la première connexion SSO (`ENABLE_OAUTH_GROUP_CREATION`). Il en faut une par modèle et par locataire, à recréer à chaque nouveau modèle, et seul un administrateur d'Open WebUI muni d'un jeton peut les écrire.
   - `ENABLE_PERSISTENT_CONFIG` ne les couvre pas. Aucune variable d'environnement ne permet de les déclarer : `DEFAULT_MODEL_METADATA` ne porte pas de droits. Les « modèles d'arène » ont des `access_grants` dans la configuration, mais c'est une fonction d'évaluation à l'aveugle, détournée ici.
5. **Le repli fonctionne comme prévu.** Avec une seule connexion (`prefix_id` `chat`, `model_ids` `["qwen-acme"]`, en-tête `{{USER_EMAIL}}`) et `BYPASS_MODEL_ACCESS_CONTROL=True` :
   - `alice` ne voit que `chat.qwen-acme`, sans les modèles d'embeddings ;
   - l'appel arrive à l'amont avec la clé de la connexion, le nom de modèle sans préfixe et `x-litellm-customer-id: alice@example.org` ;
   - le dépôt d'un PDF déclenche des appels `/v1/embeddings` avec `model: embed-default` et la clé de `RAG_OPENAI_API_KEY`, et les 32 fragments sont écrits dans pgvector.
6. **Une connexion désactivée n'appelle rien.** Avec l'environnement exact rendu par le `HelmRelease` et la connexion désactivée que l'opérateur écrit avant que le locataire `chat` ait sa clé (`{"0": {"enable": false}}`) :
   - Open WebUI démarre et ne liste aucun modèle ;
   - il n'appelle ni l'amont ni `api.openai.com` ;
   - la connexion et l'inscription par mot de passe sont refusées (403) ;
   - `/oauth/oidc/login` redirige vers `https://auth.127.0.0.1.sslip.io:8443/realms/jazo/protocol/openid-connect/auth?…&redirect_uri=https%3A%2F%2Fchat.127.0.0.1.sslip.io%3A8443%2Foauth%2Foidc%2Fcallback&scope=openid+email+profile+offline_access`.
7. Les jetons de session émis avant un redémarrage restent valides après celui-ci : `WEBUI_SECRET_KEY` est stable.

## Décision

On applique le repli.

- **Une seule connexion Open WebUI → LiteLLM**, avec la clé de l'`ApiKey` `chat` du locataire qui active le chat (`Tenant.spec.chat.enabled`).
  - `jazo install` crée ce locataire dédié : le `Tenant` `chat` (« Interface de chat », modèles partagés du profil, sans quota de jetons par défaut). Le locataire `default` n'active pas le chat.
  - Si plusieurs `Tenant` activent le chat, le plus ancien porte la connexion. Les autres reçoivent un événement `ChatTenantIgnored`.
- L'opérateur (`internal/operator/chat`) :
  - émet l'`ApiKey` `tenant-chat/chat` et l'exporte en `jazo-chat/chat-chat-key` ;
  - écrit le Secret `jazo-chat/openwebui-connections`. Il contient `OPENAI_API_BASE_URLS`, `OPENAI_API_KEYS`, `OPENAI_API_CONFIGS` et `RAG_OPENAI_API_KEY`. La configuration de la connexion porte `prefix_id` (le nom du locataire), `model_ids` (les modèles du locataire sans les modèles d'embeddings) et l'en-tête `x-litellm-customer-id: {{USER_EMAIL}}` ;
  - redémarre Open WebUI par une empreinte posée sur le modèle de pod quand ce Secret change.
- `BYPASS_MODEL_ACCESS_CONTROL=True` : sans ce réglage, aucun utilisateur ne verrait de modèle. La liste est bornée par `model_ids`, et LiteLLM n'accepte de la clé que les modèles du locataire `chat`.
- Le champ `spec.chat.enabled` et le préfixe par locataire restent en place. Ils préparent le passage à une connexion par locataire le jour où Open WebUI saura restreindre une connexion de façon déclarative. Comme le préfixe ne change pas, les conversations existantes, qui référencent `chat.<modèle>`, resteront valides.

## Conséquences

- **Isolation entre locataires dans le chat** : un utilisateur ne peut appeler que les modèles du locataire `chat`. Il ne peut jamais consommer le quota d'un autre locataire : la clé de la connexion est celle de `chat`. Review Focus 1 est respecté par construction.
- **Pas de quota ni de modèles par locataire dans le chat.** Tous les utilisateurs SSO partagent le quota, l'équipe LiteLLM et les modèles du locataire `chat`. L'imputation par utilisateur passe par l'en-tête `x-litellm-customer-id` (utilisateur final LiteLLM, journaux de dépenses).
  - Cet en-tête est déclaratif : seul Open WebUI détient la clé. Un administrateur d'Open WebUI peut modifier les en-têtes jusqu'au redémarrage suivant.
  - Un plafond par utilisateur passerait par les budgets de clients finaux de LiteLLM : reporté.
- `BYPASS_MODEL_ACCESS_CONTROL=True` rend visibles à tous les modèles personnalisés créés dans l'administration d'Open WebUI. Par défaut, les utilisateurs ne peuvent pas en créer.
- **Premier compte administrateur** : sur une base vide, Open WebUI fait administrateur le premier compte créé, et le reste tant qu'il est seul. Sans parade, le premier utilisateur SSO venu deviendrait administrateur quels que soient ses groupes. Parade (correctif de revue) : Open WebUI crée au premier démarrage un administrateur local depuis `WEBUI_ADMIN_EMAIL`/`WEBUI_ADMIN_PASSWORD` (Secret `jazo-chat/openwebui-admin`, généré par `jazo install`, jamais affiché). Ce compte occupe la place du premier compte mais ne peut pas se connecter, la connexion par mot de passe étant désactivée. Vérifié sur une instance v0.13.3 avec base vide :
  - le compte `openwebui-bootstrap@jazo.local` est créé avec le rôle `admin`, sans mot de passe dans les journaux ;
  - sa connexion par mot de passe est refusée (403) ;
  - `get_user_role` d'Open WebUI donne `user` à un nouvel utilisateur SSO de groupe `acme`, sans revendication `groups` ou avec `groups: []`, et `admin` à un membre de `platform-admins`.
- **Revendication `groups` vide** : quand le jeton ne porte aucun groupe, Open WebUI garde le rôle existant de l'utilisateur (`DEFAULT_USER_ROLE=user` pour un nouveau compte). Un utilisateur retiré de `platform-admins` qui n'appartient à aucun autre groupe reste donc administrateur d'Open WebUI. Parade : le rétrograder dans l'administration d'Open WebUI (le rôle est en base, pas dans la configuration), ou le laisser dans au moins un groupe (par exemple celui de son locataire) pour que la revendication soit lue à sa prochaine connexion.
- **Un administrateur d'Open WebUI voit la clé du locataire `chat`** (`GET /openai/config` renvoie `OPENAI_API_KEYS`) et peut changer l'URL de la connexion (`POST /openai/config/update`), donc envoyer la clé vers un autre hôte, jusqu'au redémarrage suivant (`ENABLE_PERSISTENT_CONFIG=False` remet la configuration de Git). Parades :
  - le rôle `admin` est réservé à `platform-admins`, le compte d'amorçage ne peut pas se connecter ;
  - la clé ne vaut que pour les modèles et le quota du locataire `chat` ;
  - rotation en supprimant l'`ApiKey` `tenant-chat/chat` (l'opérateur en émet une nouvelle et redémarre Open WebUI) ;
  - J4 : NetworkPolicy de sortie de `jazo-chat` limitée à LiteLLM, Keycloak et PostgreSQL.
- **Pistes pour une connexion par locataire**, à réévaluer à chaque version d'Open WebUI : un `access_grants` de connexion honoré pour les modèles, ou des entrées de modèle déclarables par l'environnement. Le contournement possible aujourd'hui consiste à faire écrire par l'opérateur les entrées de modèle par l'API d'administration d'Open WebUI : il faudrait un compte administrateur de service et la correspondance groupe Keycloak → identifiant de groupe Open WebUI. Il est écarté pour J2d.
- Le test e2e de la Tâche 6 vérifie qu'un utilisateur du chat ne peut pas utiliser la clé du chat pour un modèle hors du locataire `chat` (voir les constats sur cluster ci-dessous).

## Constats sur cluster (Tâche 6, 10 novembre 2026)

`make e2e` en CI (runner GitHub à 2 vCPU et 8 Go, k3s, run 42842399144, commit `7e5d54a`, tentative 3 ; les tentatives 1 et 2 ont échoué pendant l'installation, nœud `NotReady` puis apiserver indisponible, cause non établie) confirme la décision sur un cluster réel :

- **Review Focus 1** : pendant que le modèle dédié de `demo-b` tourne, la clé du locataire `chat` (celle que détient Open WebUI) est refusée en `403 key_model_access_denied` sur `chat-b` et sur `demo-b/qwen2.5-0.5b-instruct`, et Open WebUI ne propose aucun de ces modèles. Le refus vient du contrôle des modèles de la clé dans LiteLLM ; l'e2e ne relit pas les dépenses de `demo-b` après ce refus.
- **Imputation** : un appel avec la clé exportée et `x-litellm-customer-id: e2e-chat@jazo.local`, puis une complétion faite par Open WebUI pour `admin`, apparaissent dans les journaux de dépenses de LiteLLM avec `team_id` `chat` et `end_user` respectivement `e2e-chat@jazo.local` et `admin@jazo.local` (écrits en 10 s environ). L'en-tête `{{USER_EMAIL}}` est donc bien rempli par Open WebUI v0.13.3.
- **Modèles proposés** : `chat.chat-default` et `chat.qwen2.5-0.5b-instruct`, sans `embed-default` ni `bge-m3`.
- **SSO de bout en bout** : la connexion réelle d'`admin` par le formulaire Keycloak donne une session Open WebUI avec le rôle `admin` (groupe `platform-admins`), avant et après `jazo upgrade`. La découverte interne, l'échange du code par le service interne et l'émetteur externe fonctionnent ensemble.
- **Correctif trouvé par l'e2e** : l'utilisateur `admin` créé par l'import du realm n'avait pas les rôles par défaut du realm, et Keycloak refusait le scope `offline_access` (« Offline tokens not allowed for the user or client »). L'import lui donne désormais `default-roles-jazo`, et le Job `openwebui-oidc-client` l'accorde aux realms existants. Un utilisateur créé ensuite dans Keycloak reçoit ces rôles de lui-même.
- **RAG** : un PDF d'une page déposé par l'API d'Open WebUI est traité en 5 s (texte, embeddings `embed-default` par LiteLLM avec la clé du chat, vecteurs dans pgvector).
- **Ressources** : image standard de 1,65 Go tirée en 1 min 40 s. Mémoire mesurée par metrics-server : 852 à 855 Mio juste après le démarrage, 707 Mio après les vérifications, 670 Mio au repos, sous la limite de 1 536 Mio. La requête de 640 Mio était donc dépassée en permanence, au repos comme au démarrage : un pod qui dépasse sa requête est le premier expulsé sous pression mémoire. Elle passe à 832 Mio (usage au repos + 25 %), dans un budget de requêtes recalculé pour toute la plateforme à partir des mesures (`docs/architecture.md`, §2, « Dimensionnement mémoire du profil local ») : le modèle dédié d'un second locataire laisse alors 1 344 Mio non demandés sur le nœud de 8 Go.
- **Déploiements à la première installation** : trois révisions du Deployment (création par Helm, première pose de l'empreinte par l'opérateur, arrivée de la clé du locataire `chat`). La troisième a lieu juste après la fin de `jazo install` (clé exportée 15 s après, pod prêt 1 min 02 s après) : l'interface est indisponible environ une minute après l'installation. **Corrigé le 18 novembre 2026** (recette du livrable client : 3 min 49 s d'indisponibilité sur un Mac chargé, et `jazo verify` refusait la plateforme) : l'étape 9 de `jazo install` attend la clé du locataire `chat` dans le Secret de connexion, la pose de l'empreinte et la fin du redéploiement d'Open WebUI, 6 min au plus, puis avertit sans échouer (`docs/architecture.md`, §3).


## Outils intégrés d'Open WebUI coupés par défaut (16 novembre 2026)

**Défaut constaté.** Pendant la session du lab du 16 novembre 2026, une question courte posée par Ayo dans la page de chat au modèle CPU (`chat-default`) a été refusée : `litellm.ContextWindowExceededError`, 7 085 jetons de prompt pour un contexte de 4 096. Depuis le navigateur, le chat ne répondait donc à aucun message avec le modèle CPU, le seul des profils sans GPU. Le défaut date vraisemblablement de l'arrivée du chat (J2d) ; il n'a pas été reproduit sur une version antérieure.

**Cause.** Open WebUI v0.13.3 ajoute à la requête les définitions de ses outils intégrés (heure, bases de connaissances, notes, tâches, automatisations, calendrier, recherche dans les conversations, mémoire…) quand la requête porte un `session_id` — ce que fait sa page web, et elle seule —, que l'appel de fonctions n'est pas en mode `legacy` et que la capacité `builtin_tools` du modèle est vraie, ce qui est son défaut (`utils/middleware.py`). Un appel de l'API d'Open WebUI sans `session_id`, comme en faisait l'e2e, ne les reçoit pas : c'est pourquoi aucun test ne l'a vu.

**Mesure** (conteneur local de l'image livrée, faux serveur de modèles en amont qui enregistre ce qu'il reçoit) :

| Requête à `/api/chat/completions` | Outils transmis au modèle | Taille de la requête en amont |
|---|---|---|
| comme la page (`session_id` et `chat_id`), réglage d'origine | 30 | 21 965 octets |
| `session_id` seul, sans flux, réglage d'origine | 28 | 20 782 octets |
| sans `session_id` (appelant de l'API) | 0 | 86 octets |
| les deux premières, avec `DEFAULT_MODEL_METADATA={"capabilities":{"builtin_tools":false}}` | 0 | 85 et 102 octets |

**Décision (révisable).** Le `HelmRelease` pose `DEFAULT_MODEL_METADATA={"capabilities":{"builtin_tools":false}}` : aucun outil intégré par défaut, pour tous les modèles de la connexion. Open WebUI fusionne ce défaut dans les métadonnées de chaque modèle, et un réglage enregistré pour un modèle l'emporte (`utils/models.py`) : un administrateur rallume les outils intégrés modèle par modèle (Admin > Modèles, capacité « Builtin Tools ») ; ce réglage est une donnée, conservée en base, pas une configuration que `ENABLE_PERSISTENT_CONFIG=False` écraserait. Le défaut vaut aussi pour les modèles GPU, dont le contexte (8 192 ou 32 768) supporterait ces 7 000 jetons : sur un modèle 7B ils prendraient presque tout le contexte, et sur les autres ils s'ajoutent aux jetons facturés de chaque message. L'autre voie, ne couper que pour le modèle CPU, demande une entrée de modèle en base par l'API d'administration, ce que cet ADR écarte déjà pour la connexion.

**Conséquences.**

- Le chat n'offre plus, par défaut, les outils intégrés d'Open WebUI : l'assistant ne peut plus de lui-même chercher dans les conversations passées, lire ou écrire des notes, créer des tâches ou des automatisations, interroger une base de connaissances comme un outil. La création de « skills » par le modèle est coupée avec eux (lu dans le code).
- Ne dépendent pas de ce réglage, d'après le code (non mesuré) : les documents joints à un message (RAG, pgvector) ; les serveurs d'outils MCP (ADR 0008) ; la mémoire, qui retombe sur son injection dans le contexte.
- Mise à niveau d'un cluster existant : `ENABLE_PERSISTENT_CONFIG=False` fait relire l'environnement à chaque démarrage, le défaut s'applique au redémarrage d'Open WebUI que provoque la mise à niveau. Un modèle dont un administrateur a déjà enregistré les réglages dans Open WebUI garde les siens.
- Vérifié : la présence et la forme du réglage (`TestChat_openWebUIConfiguration`, `test/policy`) ; dans l'e2e, une complétion envoyée comme la page (`session_id`) par `admin` puis par un utilisateur ordinaire, à l'étape (c2), doit répondre avec au plus 500 jetons de prompt (`pageChatCompletion`). Non vérifié : le chat dans un vrai navigateur après ce correctif (l'e2e n'en lance pas pour Open WebUI) ; le rallumage par modèle dans l'écran d'administration.
