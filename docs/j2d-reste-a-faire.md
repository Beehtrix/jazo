# J2d — reste à faire et points reportés

État au 10 novembre 2026, branche `j2d-interface-chat`, Tâches 1 à 6 terminées et correctifs de la revue finale appliqués.

**Porte de fusion : pas encore franchie.** Le dernier e2e complet et vert est le run CI 42842399144, sur `7e5d54a` (avant les correctifs de revue de la Tâche 6 et de la revue finale). Aucun e2e vert n'existe depuis sur la branche ; la fusion dans `main` attend une exécution verte de `gh workflow run ci --ref j2d-interface-chat` sur la tête finale, à consigner ici (règle de `CLAUDE.md`).

Exécutions depuis `7e5d54a` :

- run CI 42867593498 (`8001b27`) : rouge à l'étape (d) seulement, modèle dédié `qwen-b` de `demo-b` en `Pending` (mémoire insuffisante, Open WebUI à 768 Mio) ; première installation 13 min 05 s ;
- `make e2e` en local sur `64f97b1` (Open WebUI à 768 Mio) : même échec, et `jazo upgrade` au-delà de 7 min ;
- `make e2e` en local sur `98a21ca` (704 Mio) : première installation 12 min 23 s, puis réponses `504` de LiteLLM et de Keycloak (charge du Mac de 11 à 18) et `jazo upgrade` au-delà de 7 min ;
- run `workflow_dispatch` 42902208143 sur `53decb4` (budget mémoire recalculé) : en cours au moment de la revue finale, résultat non consigné ; il ne porte pas les correctifs de la revue finale.

Cause mesurée des échecs locaux : la VM Docker du Mac fait 7,65 Gio ; k3s y occupe environ 1,8 Gio et la plateforme environ 4,9 Gio, si bien que la mémoire d'échange se remplit (99 Mio libres) dès qu'un déploiement progressif ou un modèle dédié s'ajoute. Le Mac de développement ne peut donc pas servir de porte de fusion : `make e2e` en local exige au moins 10 Gio pour Docker (README, prérequis).

## Vérifié par l'e2e (Tâche 6, 10 novembre 2026)

`make e2e` en CI, run 42842399144 (commit `7e5d54a`, tentative 3) : toutes les étapes vertes, e2e complet en 25 min 10 s. Les tentatives 1 et 2 ont échoué pendant l'installation (nœud `NotReady` et sondes en échec, puis apiserver indisponible à l'étape 4) : cause non établie, le diagnostic collecte désormais l'état du nœud et du runner. Les constats ci-dessous viennent de ce run ; les étapes ajoutées depuis (utilisateur SSO non administrateur, I3 de la revue finale) n'ont pas encore tourné sur cluster. Détail dans l'ADR 0007 (« Constats sur cluster ») et au §10 de `docs/architecture.md`.

- **Open WebUI sur k3s** : image de 1,65 Go tirée en 1 min 40 s ; `HelmRelease` et Kustomization `chat` prêts dans les délais ; première installation 12 min 04 s et 15 min 41 s sur deux runs (limite CI 30 min) ; mémoire 670 à 855 Mio (limite 1 536 Mio).
- **SSO de bout en bout** : découverte interne, jeton par le service interne, émetteur externe ; vraie connexion d'`admin` par le formulaire Keycloak, rôle `admin` dans Open WebUI. L'e2e a révélé que l'utilisateur `admin` importé n'avait pas `offline_access` : corrigé (`default-roles-jazo` dans l'import et par le Job).
- **Redémarrage à l'arrivée de la clé du locataire `chat`** : observé, trois révisions du Deployment à la première installation (voir « Reporté »).
- **Review Focus 1** : la clé du chat est refusée en `403` sur les modèles de `demo-b`, qu'Open WebUI ne propose pas ; imputation `team_id` `chat` et `end_user` (en-tête `x-litellm-customer-id`) vérifiée dans les journaux de dépenses de LiteLLM.
- **RAG** : PDF traité en 5 s (embeddings `embed-default`, pgvector).
- **Outils MCP** : Open WebUI découvre les quatre outils de `jazo-platform` à travers la `NetworkPolicy` ; un pod de `jazo-chat` sans les labels d'Open WebUI est refusé sur le port 8090 (connexion refusée par le contrôleur de NetworkPolicy de k3s) et joint toujours le port 8081 des sondes ; `jazo chat tool list` affiche « défini » sans le jeton ; mémoire de l'opérateur 31 à 37 Mio (limite 256 Mio).
- **Mise à niveau** : après `jazo upgrade`, `KeycloakRealmImport` `jazo` reste `Done=True`/`HasErrors=False`, `keycloak-clients` redevient prête, le client `open-webui` accepte toujours la redirection (nouvelle connexion SSO réussie) et l'empreinte `jazo.ai/connections-hash` reste sur le Deployment.

## À vérifier sur cluster

- **Import du realm modifié sur un cluster J2c existant** : l'e2e met à niveau un cluster déjà J2d (spec de l'import inchangée). Reste à observer la mise à niveau du lab J2c → J2d, où la spec du `KeycloakRealmImport` change (placeholder `OPENWEBUI_CLIENT_SECRET`, client `open-webui`, rôles d'`admin`) : pas de nouvel import destructeur, conditions saines, client et rôle d'`admin` ajoutés par le Job.
- **URI de redirection en cloud** : elle porte `:443` explicitement (`:${JAZO_HTTPS_PORT}`, même modèle que Grafana). Reste à observer sur le lab, où le navigateur n'envoie pas `:443` dans l'en-tête `Host`. Le client `jazo-console` (J3c) fait exception : la console envoie l'origine du navigateur, sans `:443`, d'où `${JAZO_CONSOLE_ORIGIN}` pour ses URI.
- **WebSocket d'Open WebUI à travers Envoy Gateway** et délai de 600 s de l'`HTTPRoute` pour les réponses longues : l'e2e n'utilise que l'API sans flux. À vérifier dans un navigateur (répétition de la démo) et sur le lab.
- **Survie de l'empreinte `jazo.ai/connections-hash` à une mise à niveau Helm qui change les valeurs** : conservée à travers les révisions du `HelmRelease` pendant l'installation et après `jazo upgrade`, mais aucune mise à niveau n'a encore changé les valeurs d'Open WebUI. La détection de dérive du `HelmRelease` doit rester désactivée.
- **Outils MCP** : un seul redémarrage d'Open WebUI par `jazo chat tool add` (non mesuré en e2e) ; scrape des métriques de l'opérateur (8080) avec la `NetworkPolicy` (non vérifié explicitement).
- **Première installation locale sur Mac** avec la pile de chat : non remesurée (cluster `jazo` déjà lancé sur le Mac de développement). La contrainte de 15 min reste à confirmer avant la démo.
- **Document volumineux ou format non pris en charge (Review Focus 5)** : vérification manuelle restante (message d'erreur clair, pod qui ne tombe pas sous la limite de 1 536 Mio).
- **Utilisateur SSO ordinaire (I3 de la revue finale)** : étape ajoutée à (c2) (rôle `user`, modèles du chat, pas d'outil `jazo-platform`, complétion imputée à son adresse), pas encore exécutée sur cluster ; en particulier, l'effet de `OAUTH_ALLOWED_ROLES=*` sur un membre d'un groupe de locataire n'est confirmé qu'à son premier run.
- **Appel d'outil par le modèle** : l'e2e vérifie la découverte des outils de `jazo-platform`, pas un appel décidé par le modèle. Le petit modèle CPU ne choisit pas toujours l'outil (script de démo, plans B).

## Limites connues

- **Fréquence de relance du Job `openwebui-oidc-client`** : il se supprime 5 min après sa fin et Flux le recrée à la réconciliation suivante de `keycloak-clients` (intervalle de 5 min). Conséquences :
  - un client supprimé à la main, ou un secret régénéré (Secrets `openwebui-oidc-client` supprimés puis `jazo upgrade`), n'est rétabli dans Keycloak qu'au bout de 10 min environ ;
  - pour aller plus vite : `kubectl -n jazo-auth delete job openwebui-oidc-client`, puis `flux reconcile kustomization keycloak-clients`.
- **Coût de cette relance** : une dizaine de démarrages de JVM `kcadm.sh` toutes les 10 min environ.
  - À remplacer, en J4 au plus tard, par une réconciliation du client dans l'opérateur JAZO, qui a déjà un client d'administration Keycloak, ou par le CRD `KeycloakOIDCClient` de l'opérateur Keycloak quand il sera stable.
- **Statut pendant un passage du Job** : la Kustomization `keycloak-clients` apparaît en cours de réconciliation à chaque passage. Si Keycloak est indisponible, elle reste `Ready=False`, sans bloquer les autres Kustomizations. `jazo status` l'affiche alors comme non prête.

## Reporté (Tâche 4, interface de chat)

- **Une connexion par locataire dans le chat** (ADR 0007). Open WebUI v0.13.3 ne restreint pas une connexion aux groupes d'un locataire de façon déclarative. Le chat utilise donc une seule connexion, avec la clé du locataire `chat`.
  - À réévaluer à chaque version d'Open WebUI : `access_grants` de connexion honoré pour les modèles, ou entrées de modèle déclarables.
  - Contournement possible : l'opérateur écrit les entrées de modèle par l'API d'administration d'Open WebUI. Il faut un compte administrateur de service et la correspondance des groupes.
- **Plafond par utilisateur du chat** : on a l'imputation par l'en-tête `x-litellm-customer-id`, mais aucun budget de client final LiteLLM n'est posé.
- **Premier administrateur d'Open WebUI** : réglé, un compte d'amorçage local et inutilisable (Secret `jazo-chat/openwebui-admin`) occupe la place du premier compte (ADR 0007). Il ne prend effet que sur une base vide : une instance déjà initialisée avant ce correctif garde ses rôles.
- **Rôle d'un utilisateur sans groupe** : sans revendication `groups`, Open WebUI garde le rôle existant. Un ancien membre de `platform-admins` sans autre groupe reste administrateur d'Open WebUI jusqu'à une rétrogradation manuelle (ADR 0007).
- **Clé du chat lisible par un administrateur d'Open WebUI** (`GET /openai/config`), qui peut aussi changer l'URL de la connexion jusqu'au redémarrage. Parades et suite (NetworkPolicy de sortie en J4) dans l'ADR 0007.
- **Trois démarrages d'Open WebUI à la première installation** (mesuré en e2e : trois révisions du Deployment, pod prêt en 40 s une fois l'image en cache) : le Deployment créé par Helm n'a pas d'empreinte, la première pose provoque un `Recreate` pendant l'attente du `HelmRelease`, puis l'arrivée de la clé du locataire `chat` en provoque un autre. Ce dernier a lieu **après** la fin de `jazo install`, qui n'attend pas la clé du chat : l'interface est indisponible environ une minute juste après l'installation. **Corrigé le 18 novembre 2026** (recette du livrable client) : l'étape 9 de `jazo install` et `jazo upgrade` attendent la clé du locataire `chat` et le redéploiement d'Open WebUI (6 min au plus, puis avertissement). Les trois démarrages restent : poser une empreinte initiale dans les valeurs en économiserait un.
- **`jazo model deploy` ne met à jour que les modèles autorisés de `default`** (ou du locataire visé) : un nouveau modèle partagé n'apparaît dans le chat qu'après un `jazo install` ou un `jazo upgrade`, qui réappliquent tous deux les locataires `default` et `chat` (union des `allowedModels` existants et des modèles partagés publiés, rien n'est retiré ; `jazo upgrade` crée aussi le locataire `chat` d'un cluster J2b/J2c, correctif C1 de la revue finale). Contournement : `kubectl patch tenant chat` ; à corriger en ajoutant le modèle partagé aussi au locataire `chat`.
- **`securityContext` d'Open WebUI** : l'image tourne en root. Passage en non root à étudier en J4, avec Pod Security `restricted`.
- **Activer le chat pour un locataire depuis le CLI** : `jazo tenant create` n'a pas d'option `--chat`. Aujourd'hui, `kubectl patch tenant <t> --type merge -p '{"spec":{"chat":{"enabled":true}}}'`. Le plus ancien des locataires qui activent le chat porte la connexion.
- **Noms de locataire longs** : l'`ApiKey` `tenant-<t>/chat` ne peut pas être exportée si `tenant-<t>.chat` dépasse 63 caractères, c'est-à-dire pour un nom de locataire de plus de 51 caractères. Elle passe alors en `ExportFailed` et la connexion reste désactivée.
- **Image standard** : 1,65 Go tirés en 1 min 40 s en CI (contre 200 Mo pour `-slim`), pendant la réconciliation des autres couches. L'image `-slim` exigerait un extracteur de documents externe (Tika ou Docling) pour lire les PDF.
- **Requête mémoire d'Open WebUI** : 832 Mio, dans le budget recalculé de toute la plateforme (§2 de l'architecture). À réévaluer avec l'usage réel (nombre d'utilisateurs, gros documents).
- **Mémoire réelle du profil local sur une machine de 8 Go** (exigence de 10 à 12 Go pour Docker désormais écrite dans le README, M5 de la revue finale ; le choix d'alléger le profil local reste à faire) : la somme des requêtes laisse 1 344 Mio libres, mais l'usage réel du nœud (k3s environ 1,8 Gio, plateforme environ 4,9 Gio, noyau et cache) remplit déjà une VM Docker de 7,65 Gio. Avec d'autres conteneurs sur le Mac, ou pendant un déploiement progressif (deux pods LiteLLM de 520 à 640 Mio), le nœud a utilisé toute sa mémoire d'échange (99 Mio libres, charge de 40). Conséquences : dry-run des CRD Keycloak en délai dépassé, `jazo upgrade` au-delà de 7 min, réponses `504` d'Envoy. Pistes : stratégie `Recreate` ou `maxSurge: 0` pour LiteLLM, moins de workers LiteLLM, Grafana allégé ou facultatif en local, requête pour Grafana et `system-reserved` dans la config k3d. À trancher avant la démo (Ayo).
- **Requête mémoire des modèles llama.cpp** : 640 Mio en dur dans l'opérateur, mesurés sur les deux seules entrées CPU du catalogue. Une entrée CPU plus grosse devra porter sa propre requête dans le catalogue.

## Reporté (Tâche 5, outils MCP)

- **Serveur d'outils réservé à un groupe de locataire** (ADR 0008) : Open WebUI v0.13.3 n'accorde un serveur d'outils à un groupe que par l'identifiant interne du groupe (UUID créé à la première connexion SSO d'un membre). Seuls « administrateurs » (`platform-admins`) et « tous » (`*`) se déclarent ; `jazo chat tool add --groups` refuse le reste.
  - Contournement pour un serveur réservé à une équipe : `--auth oauth`, et le serveur MCP filtre lui-même sur les groupes du jeton Keycloak.
  - Piste : écrire les identifiants des groupes par l'API d'administration d'Open WebUI (compte de service), comme pour l'ADR 0007.
- **Deux redémarrages d'Open WebUI** au remplacement d'un serveur : réglé par les correctifs de revue (clé de jeton par version, une seule écriture qui bascule URL et jeton).
- **Rotation du jeton de `jazo-platform`** : il est lu au démarrage de l'opérateur. Supprimer le Secret `jazo-product/jazo-platform-mcp`, lancer `jazo upgrade` (qui le régénère), puis redémarrer l'opérateur (`kubectl -n jazo-product rollout restart deploy/jazo-operator`). À automatiser (relecture du fichier, ou empreinte du Secret sur le pod de l'opérateur).
- **Identité de l'appelant dans `jazo-platform`** : le serveur ne sait pas quel administrateur l'appelle (jeton partagé). Piste : `ENABLE_FORWARD_USER_INFO_HEADERS` ou l'authentification `oauth` (jeton Keycloak vérifié par l'opérateur) pour journaliser l'appelant.
- **Serveurs MCP `stdio` ou SSE** : non pris en charge directement (Open WebUI ne parle que Streamable HTTP). `mcpo` n'a pas d'étiquette d'image épinglable (seulement `main`/`latest`) : à réévaluer.
- **Jetons visibles des administrateurs d'Open WebUI** (`GET /api/v1/configs/tool_servers`) : limite d'Open WebUI, mêmes parades que pour la clé du chat (ADR 0007, ADR 0008).
- **Contrôle des URL d'outils sans résolution DNS** : seules les adresses littérales de bouclage, lien-local et de métadonnées sont refusées ; les formes IPv4 décimales ou abrégées (`2130706433`, `127.1`), les identifiants de zone IPv6, `100.100.100.200` et les noms qui résolvent vers le bouclage passent. Acceptable pour une commande d'administrateur ; à revoir si l'ajout d'outils s'ouvre à d'autres rôles.
- **Clé de jeton orpheline** : si l'écriture de la déclaration échoue après celle du nouveau jeton, la clé versionnée inutilisée reste dans `jazo-chat/chat-tool-tokens` jusqu'au prochain `add`/`remove` de ce nom.

## Reporté (revue finale de la branche)

- **M4, budget mémoire total du profil local non vérifié** : seul Keycloak a un plafond de politique (`test/policy/keycloak_test.go`). Une requête d'Open WebUI, de LiteLLM ou de Prometheus qui remonte peut remettre le modèle dédié d'un locataire en `Pending` sans qu'aucun test rapide ne le signale. À faire : un test de politique qui additionne les requêtes mémoire rendues du profil local, plus 640 Mio pour un modèle de locataire, et exige au moins 512 Mio de marge sur 7 836 Mio (valeurs du §2 de l'architecture).
- **M6, Job `openwebui-oidc-client` en super-administrateur du realm `master`** : il s'authentifie avec l'administrateur de Keycloak (tous les realms) toutes les 10 min environ, indéfiniment. À remplacer en J4 par un compte de service du realm `jazo` limité à `realm-management/manage-clients` et `manage-users` (ou par la réconciliation du client dans l'opérateur, voir « Limites connues »).

## Relecture des correctifs de la revue finale (10 novembre 2026)

- **Modèles partagés réimposés à chaque `jazo upgrade`** : l'étape « Locataires default et chat » réapplique l'union des modèles partagés et le `displayName` ; un modèle partagé retiré volontairement de `default` ou de `chat` revient à la mise à niveau suivante, et une modification faite entre la lecture et l'application peut être écrasée. À traiter avec une liste d'exclusion ou un champ « géré par jazo » (J3). **Fermé en J3b (Tâche 8, commit `519bb2b`)** : l'installateur note les modèles partagés déjà offerts dans l'annotation `jazo.ai/shared-models-offered` des `Tenant` `default` et `chat` et n'ajoute que les absents ; l'application porte la `resourceVersion` lue (cinq essais au plus), donc une écriture concurrente n'est plus écrasée. Reste : un cluster sans l'annotation reçoit une dernière fois tous les modèles partagés (`docs/j3b-reste-a-faire.md`). Revue finale de J3b : l'API écrit désormais sous son propre gestionnaire de champs (`jazo-api`), sans quoi un `PATCH` sur `default` retirait l'annotation et la fermeture ci-dessus ne valait pas pour la console.
- ~~**Mise à niveau J2b → J2d sans e2e**~~ : rejouée sur le lab le 11 novembre 2026 (8 min 20 s, tout vert après passage des disques CPU à 50 Go ; voir `docs/lab.md`). Reste : la clé `chat` arrive ~30 s après la fin de `jazo upgrade`, qui ne l'attend pas.
- **`ClusterInternal` et IPv6 à zone** : une adresse comme `[2001:db8::1%25.svc]` ou un nom `a..svc` passe le contrôle « service du cluster » (et donc celui du bouclage). Exploitation peu probable (commande d'administrateur) ; refuser les zones IPv6 et les labels vides.
- **File d'attente de la CI sur `main`** : GitHub ne garde qu'une exécution en attente par groupe de `concurrency` ; deux fusions rapprochées peuvent faire sauter une exécution intermédiaire de `main` (la dernière tourne toujours).
- **Nettoyage de l'utilisateur de test (e2e c2)** : l'identifiant est perdu si la création réussit mais la relecture échoue ; le jeton de nettoyage est demandé avec un contexte annulable ; le compte Open WebUI reste si la connexion échoue. Sans effet hors e2e (cluster jetable).

