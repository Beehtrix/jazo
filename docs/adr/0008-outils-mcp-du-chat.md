# ADR 0008 : outils MCP de l'interface de chat et serveur MCP `jazo-platform`

Date : 10 novembre 2026 (jalon J2d, Tâche 5).

## Contexte

L'interface de chat (Open WebUI v0.13.3, ADR 0007) doit pouvoir appeler des outils externes déclarés par l'administrateur, par MCP (Model Context Protocol, transport Streamable HTTP, le seul qu'Open WebUI parle nativement). L'opérateur JAZO doit aussi exposer, en lecture seule, l'état de la plateforme aux administrateurs : locataires, modèles déployés, consommation du mois et santé.

Contraintes :

- Git fait foi (`ENABLE_PERSISTENT_CONFIG=False`) : les serveurs d'outils se déclarent par la variable `TOOL_SERVER_CONNECTIONS`, lue à chaque démarrage.
- Cette variable contient les jetons porteurs des serveurs : elle ne doit jamais être dans une ConfigMap, ni dans un journal, ni dans une sortie du CLI.
- Le serveur `jazo-platform` est réservé au groupe Keycloak `platform-admins`.

Le plan laissait trois points à vérifier sur la version épinglée : le schéma exact d'une entrée MCP de `TOOL_SERVER_CONNECTIONS`, le passage du jeton porteur, et la restriction déclarative d'un serveur d'outils à un groupe.

## Vérification sur une instance réelle

Le 10 novembre 2026, sur l'image épinglée `ghcr.io/open-webui/open-webui:v0.13.3@sha256:46b5…2f14` (Docker, arm64, SQLite), avec :

- le vrai serveur `jazo-platform` (`internal/operator/platformmcp`, SDK Go officiel v1.8.0) sur des données factices, joint par `host.docker.internal` ;
- un faux modèle compatible OpenAI qui appelle l'outil `…_list_tenants` quand on lui en propose un, puis recopie le résultat ;
- un administrateur et une utilisatrice `alice` (rôle `user`) ;
- `TOOL_SERVER_CONNECTIONS` rendu par `internal/chattools.Render` : `jazo-platform` (bearer, aucun droit : administrateurs seuls), `platform-public` (même serveur, droit `*`), `wrong-token` (mauvais jeton), `unreachable` (adresse injoignable), puis, au second démarrage, `group-by-name` (droit sur le groupe désigné par son nom `acme`) et `group-by-id` (droit sur l'identifiant interne du même groupe).

Nous avons aussi lu le code de la version publiée (`config.py`, `routers/configs.py`, `routers/tools.py`, `utils/tools.py`, `utils/access_control/__init__.py`, `models/groups.py`).

### Schéma d'une entrée MCP Streamable HTTP

Lu par `GET /api/v1/configs/tool_servers` sur l'instance, et dans `ToolServerConnection` (`routers/configs.py`) et `connect_mcp_server` (`utils/tools.py`) :

```json
{
  "type": "mcp",
  "url": "http://jazo-platform-mcp.jazo-product.svc:8090/mcp",
  "path": "",
  "auth_type": "bearer",
  "key": "<jeton>",
  "config": {
    "enable": true,
    "access_grants": []
  },
  "info": {
    "id": "jazo-platform",
    "name": "jazo-platform",
    "description": "…"
  }
}
```

- `type: "mcp"` choisit le transport Streamable HTTP ; `url` est le point d'accès MCP complet ; `path` et `key` sont obligatoires pour le modèle de l'API d'administration (même vides).
- `auth_type` : `none`, `bearer` (en-tête `Authorization: Bearer <key>`), `session` (jeton de session Open WebUI de l'utilisateur), `system_oauth` (jeton d'accès Keycloak de l'utilisateur), `oauth_2.1` et `oauth_2.1_static` (non utilisés ici). Valeur par défaut du code : `bearer`.
- L'outil est exposé sous l'identifiant `server:mcp:<info.id>` et ses fonctions sous le nom `<info.id>_<outil>` (par exemple `jazo-platform_list_tenants`).
- `config.enable: false` désactive l'entrée ; `config.function_name_filter_list` (non utilisé) filtre les fonctions.

### Résultats

1. **Jeton porteur** : le serveur `jazo-platform` reçoit `Authorization: Bearer <jeton>` ; la découverte (`GET /api/v1/tools/id/server:mcp:jazo-platform/specs`) liste les quatre outils ; un appel de chat réel exécute `jazo-platform_list_tenants` et le résultat revient dans la conversation (`function_call`, puis `function_call_output`). Le serveur fonctionne en mode sans état (`Stateless`) : Open WebUI fait `initialize` puis `tools/list` ou `tools/call`, sans session.
2. **Mauvais jeton** : le serveur répond 401, Open WebUI renvoie `502 Unable to load tools` pour cet outil seul.
3. **Serveur injoignable** : `initialize` expire après 10 s (`MCP_INITIALIZE_TIMEOUT`), la découverte répond `504`, et une conversation qui active à la fois ce serveur et un serveur sain reçoit quand même les outils du second et obtient sa réponse. `/health` reste à 200, le démarrage n'attend aucun serveur d'outils (connexion à la demande). Review Focus 4 respecté.
4. **Aucun jeton dans les journaux** : ni celui de l'opérateur ni le mauvais jeton n'apparaissent dans les journaux d'Open WebUI (deux démarrages, 1 159 lignes pour le premier) ni dans ceux du serveur MCP. Open WebUI journalise en revanche l'URL de chaque requête : un jeton mis dans une URL y figurerait.
5. **Contrôle d'accès** (`has_connection_access`) :
   - `access_grants` vide : administrateurs seuls. `alice` ne voit pas `jazo-platform` dans `GET /api/v1/tools/`, sa découverte répond 404, et une conversation qui demande `tool_ids: ["server:mcp:jazo-platform"]` n'offre aucun outil au modèle. L'administrateur le voit et l'utilise.
   - `{"principal_type": "user", "principal_id": "*", "permission": "read"}` : tous les utilisateurs.
   - Droit sur un groupe désigné par son **nom** (`principal_id: "acme"`, `alice` membre du groupe `acme`) : ignoré, 404. Droit sur l'**identifiant interne** du même groupe : accordé, 200.
   - Les groupes créés à la connexion SSO (`ENABLE_OAUTH_GROUP_CREATION`) reçoivent un identifiant `uuid4` aléatoire (`models/groups.py`) : il n'existe qu'après la première connexion d'un membre et diffère d'une instance à l'autre.
6. **Configuration relue au démarrage** : au second démarrage sur la même base, les nouvelles entrées de `TOOL_SERVER_CONNECTIONS` sont en place (`ENABLE_PERSISTENT_CONFIG=False`).
7. **Protection contre le rebinding DNS du SDK Go** : `StreamableHTTPHandler` refuse (403) une requête arrivée sur une adresse locale de bouclage avec un en-tête `Host` qui n'en est pas une. Dans le cluster, l'adresse locale est celle du pod : rien à régler. L'essai Docker a simulé l'adresse d'un pod dans un programme jetable, sans changer le code livré.

## Décision

- **Déclaration** : ConfigMap `jazo-chat/chat-tool-servers` (clé `servers.json` : nom, URL, authentification, groupes, description ; aucun jeton), créée une fois par Flux (`kustomize.toolkit.fluxcd.io/ssa: IfNotPresent`) puis tenue par `jazo chat tool add|list|remove`. Jetons dans le Secret `jazo-chat/chat-tool-tokens` (une clé par serveur), écrit par le CLI, lu dans une variable d'environnement (`--token-env`), jamais affiché.
- **Rendu** : le réconciliateur `internal/operator/chat` rend `TOOL_SERVER_CONNECTIONS` (schéma ci-dessus, `internal/chattools.Render`) dans le Secret `jazo-chat/openwebui-connections`, déjà chargé par Open WebUI (`extraEnvFrom`). Toute modification de la ConfigMap ou d'un jeton change l'empreinte `jazo.ai/connections-hash` et redémarre Open WebUI une fois, sans boucle (même mécanisme que l'ADR 0007). Entrées refusées : nom, URL ou authentification invalides, doublon ; une entrée `bearer` sans jeton est publiée désactivée.
- **Accès** : seules deux valeurs se déclarent : `platform-admins` (défaut, `access_grants` vide : administrateurs d'Open WebUI, c'est-à-dire les membres de `platform-admins`, ADR 0007) et `*` (tous). Le CLI refuse tout autre groupe ; une ConfigMap modifiée à la main avec un autre groupe est rendue en administrateurs seuls (le plus fermé).
- **Serveur `jazo-platform`** : servi par l'opérateur (`internal/operator/platformmcp`, SDK `github.com/modelcontextprotocol/go-sdk` v1.8.0 épinglé dans `go.mod`), port dédié 8090, chemin `/mcp`, Service `jazo-product/jazo-platform-mcp`, mode sans état et réponses JSON. Quatre outils, tous annotés en lecture seule, qui ne lisent que le cache du manager (`Tenant`, `ModelDeployment`) et `/health/liveliness` de LiteLLM : `list_tenants`, `list_models`, `get_monthly_usage` (statut `usage` des `Tenant`, quota, dépassement), `get_platform_health`. Jeton porteur généré par `jazo install` (`internal/secrets`, `jzmcp-` + 64 hex, Secret `jazo-product/jazo-platform-mcp`, monté par l'opérateur, jamais écrasé), comparé en temps constant (empreintes SHA-256 et `subtle.ConstantTimeCompare`). L'opérateur ne joint son jeton qu'à l'entrée nommée `jazo-platform`, dont l'URL doit être exactement celle de ce Service, toujours réservée aux administrateurs (correctifs de revue). Déclaré par défaut, réservé à `platform-admins`. Sans jeton (cluster pas encore mis à niveau), le serveur ne démarre pas et l'entrée est publiée désactivée.
- **Réseau** : `NetworkPolicy` `jazo-product/jazo-platform-mcp` : seul un pod Open WebUI de `jazo-chat` (`app.kubernetes.io/instance: open-webui`, `app.kubernetes.io/component: open-webui`) atteint le port 8090 ; les ports 8080 (métriques) et 8081 (sondes) restent ouverts comme avant.
- **Ressources** : la requête CPU de l'opérateur reste à 50m (runner de CI à 2 vCPU).

## Correctifs de revue (10 novembre 2026)

- **`jazo-platform` toujours réservé aux administrateurs.** `Render` publie l'entrée nommée `jazo-platform` avec `access_grants: []` quels que soient les groupes déclarés (écart journalisé), ne joint le jeton de l'opérateur qu'à cette entrée, et écarte avec un avertissement une entrée `jazo-platform` d'une autre URL ainsi que toute autre entrée qui vise le Service de l'opérateur (`jazo-platform-mcp.jazo-product[.svc[.cluster.local]]`, quel que soit le port). Le CLI refuse `jazo chat tool add jazo-platform` avec `--groups '*'` (ou tout groupe autre que `platform-admins`), une autre URL ou un autre mode que `bearer`, et tout autre nom pointant vers ce Service. Sans ce correctif, une option suffisait à ouvrir à tous les utilisateurs du chat la liste des locataires, de leurs groupes et de leur consommation.
- **Remplacement sans croisement d'URL et de jeton.** Chaque jeton écrit par le CLI reçoit une nouvelle clé `<nom>.<8 hex aléatoires>` du Secret `chat-tool-tokens`, référencée par le champ `tokenKey` de la déclaration : le CLI écrit le jeton sous cette clé (inutilisée, rendu inchangé), puis la déclaration (URL et jeton basculent ensemble : un seul rendu, un seul redémarrage), puis supprime les anciennes clés du serveur (inutilisées, rendu inchangé). Le nouveau jeton n'est jamais publié avec l'ancienne URL, ni l'inverse. Une `tokenKey` qui n'appartient pas au serveur (`<nom>` ou `<nom>.*`) n'est jamais lue.
- **URL** (`chattools.CheckURL`, appliqué par le CLI avec des messages en français et par le rendu) : `http`/`https` avec un hôte ; refus des identifiants, des paramètres de requête et des fragments, du bouclage (`localhost`, `127.0.0.0/8`, `::1`, `0.0.0.0`), des adresses lien-local et de métadonnées (`169.254.0.0/16`, `fe80::/10`, `metadata.google.internal`) ; un jeton (`bearer`, `session`, `oauth`) n'est accepté en `http` clair que vers un service du cluster (`*.svc`, `*.svc.cluster.local`).
- **Identifiant de l'utilisateur hors du cluster (revue finale J2d, I1)** : `session` transmet le jeton de session Open WebUI de l'utilisateur, `oauth` son jeton d'accès Keycloak ; tous deux permettent d'agir en son nom, administrateurs compris (pour un administrateur, la session d'Open WebUI donne la clé du chat, les jetons d'outils et la réécriture des connexions). `chattools.CheckSession` refuse `session` vers un hôte qui n'est pas un service du cluster (`*.svc`, `*.svc.cluster.local`) sauf si la déclaration porte `allowExternalSession: true`, posé par `jazo chat tool add --allow-external-session` (avertissement en français) ; `Render` applique le même contrôle et écarte l'entrée avec un avertissement journalisé, de sorte qu'une ConfigMap modifiée à la main sans ce champ ne contourne pas le refus. `oauth` vers un hôte externe reste accepté, avec un avertissement du CLI qui explique ce qui est transmis.
- **Serveur `jazo-platform`** : schéma `Bearer` insensible à la casse (RFC 7235), jeton toujours comparé en temps constant ; `ReadTimeout` 30 s et `IdleTimeout` 120 s, sans `WriteTimeout` (réponses JSON sans état, aucun flux long ; un `WriteTimeout` couperait un appel d'outil lent).
- **RBAC** : la lecture des ConfigMaps passe de la `ClusterRole` à un `Role`/`RoleBinding` `jazo-chat/jazo-operator-chat-tools` (le cache de l'opérateur ne garde déjà que les ConfigMaps de `jazo-chat`).

## Conséquences

- **Restriction par groupe non déclarative** : on ne peut pas réserver un serveur d'outils à l'équipe d'un locataire depuis Git. Pour un serveur qui ne doit servir qu'une partie des utilisateurs, déclarer `platform-admins` et faire porter le contrôle par le serveur MCP lui-même (authentification `oauth` : jeton Keycloak de l'utilisateur, donc ses groupes). Piste : un réconciliateur qui écrirait les identifiants internes des groupes par l'API d'administration d'Open WebUI (même contournement que l'ADR 0007), écarté pour J2d.
- **Un administrateur d'Open WebUI voit les jetons** (`GET /api/v1/configs/tool_servers`) et peut modifier les serveurs jusqu'au redémarrage suivant. Mêmes parades que pour la clé du chat (ADR 0007) : rôle `admin` réservé à `platform-admins`, outils de `jazo-platform` en lecture seule, rotation par `jazo chat tool add` (nouveau jeton) ; pour `jazo-platform`, suppression du Secret `jazo-product/jazo-platform-mcp` puis `jazo upgrade` et redémarrage de l'opérateur.
- **Un jeton dans une URL serait journalisé** par Open WebUI : le CLI refuse les URL avec identifiants, paramètres de requête ou fragment (correctif de revue), et le rendu les écarte.
- **Un seul redémarrage par commande**, y compris pour un remplacement qui change l'URL et le jeton (correctif de revue) : voir « Correctifs de revue ».
- **Application de la `NetworkPolicy`** : k3s l'applique (contrôleur intégré), Cilium aussi sur Kapsule. Le jeton reste exigé quoi qu'il en soit.
- Open WebUI propose aussi ses propres outils intégrés (notes, automatisations, recherche dans les conversations…) : hors du périmètre de cet ADR. Depuis le 16 novembre 2026, ils sont coupés par défaut (ADR 0007, « Outils intégrés d'Open WebUI ») ; les serveurs d'outils MCP de cet ADR n'en dépendent pas (lu dans le code d'Open WebUI v0.13.3, non mesuré).
