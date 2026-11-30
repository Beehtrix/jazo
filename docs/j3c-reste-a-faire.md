# J3c — reste à faire et dette connue

Document ouvert par la Tâche 7 de J3c (console). Chaque point dit ce qui n'est pas fait. Ce qui n'a pas été exercé sur un cluster est marqué « non vérifié ».

## Session et jeton

- **Le jeton reste lisible par un script de la page, malgré la CSP.** D36 garde le jeton d'accès et le jeton de renouvellement en mémoire, dans le magasin d'`oidc-client-ts`. Ils ne vont ni dans `localStorage`, ni dans `sessionStorage`, ni dans un cookie. La CSP de D37 n'autorise que les scripts de la console :
  - `script-src 'self'` et les condensats des scripts en ligne ;
  - ni `'unsafe-inline'`, ni `'unsafe-eval'`.

  Un script qui s'exécuterait quand même dans la page, par une faille de la console ou d'une de ses dépendances, lirait ces jetons. Une session côté serveur avec cookie (D24) l'éviterait ; elle reste écartée en v1.
- **Le jeton de renouvellement ne change pas.** Le realm ne révoque pas le jeton de renouvellement à chaque usage (« Revoke Refresh Token » désactivé, réglage par défaut). Un jeton de renouvellement volé reste valable jusqu'à la fin de la session Keycloak.
- **Un rechargement repasse par Keycloak.** Le jeton n'étant qu'en mémoire, recharger la page ou ouvrir un nouvel onglet relance la connexion. Le passage est invisible tant que la session Keycloak vit, sinon la page de connexion revient.
- **Déconnexion et retour arrière (revue finale, I1).** À « Se déconnecter », et à toute redirection après une perte de session, la console vide son écran (plus aucune donnée de la personne dans le document) et jette ses données en mémoire (les écrans, et avec eux les réponses de l'API qu'ils gardent, sont démontés) avant de quitter la page. Une page restaurée depuis le cache avant/arrière (`pageshow` avec `persisted`) est rechargée, et le rechargement repasse par Keycloak. Les pages et `console-config.json` sortent en `Cache-Control: no-store` (`/_next/static/` reste immuable). **Non vérifié dans un vrai navigateur** : Safari, Firefox, et Chrome avec son cache avant/arrière actif. Playwright lance Chromium avec `--disable-back-forward-cache` (relevé dans `playwright-core` `1.65.1`) : le test du banc (« déconnexion depuis le journal d'audit, puis Précédent ») prouve qu'un retour sur `/audit/` après la déconnexion recharge la page sans rien afficher ni relire le journal, et que l'écouteur `pageshow` est dans la console construite ; il ne prouve pas le comportement d'une page restaurée par un navigateur dont ce cache est actif.
- **Retour arrière moins de 30 s après la déconnexion.** Revenir sur la console moins de 30 s après la redirection du retour de déconnexion affiche « Connexion impossible » (garde de boucle de redirection) au lieu de la page de Keycloak ; « Réessayer » relance la connexion. Vu sur le banc ; sans fuite de données.
- **Valeur d'une clé perdue si la session tombe pendant son affichage (revue finale, M4).** La liste des clés est relue toutes les 5 s tant qu'une clé est `Pending` ; si un `401` arrive alors sans renouvellement possible, la console repart vers la connexion et la valeur affichée dans la boîte de création est perdue. Il faut révoquer la clé et en créer une autre.
- **`id_token_hint` dans l'adresse de déconnexion (revue finale, M7).** `signoutRedirect` met le jeton d'identité dans l'adresse de déconnexion de Keycloak, comme le prévoit la norme OIDC : il apparaît dans l'historique du navigateur et dans les journaux d'accès.
- **Rôle lu une fois (revue finale, M8).** `/api/v1/me` n'est lu qu'à la connexion : après un changement de rôle dans Keycloak, les menus restent ceux d'avant jusqu'au rechargement. L'API applique le rôle courant à chaque appel ; rien ne fuit.
- **Écart de vocabulaire.** Un locataire sans quota s'affiche « illimité » dans la CLI (`jazo tenant list`, aide de `--token-quota`) et « sans quota » dans la console.

## Écrans et fonctions absentes

- Pas de thème sombre, pas d'autre langue que le français (hors J3c).
- Pas d'export du journal d'audit depuis la console : ni CSV, ni PDF. L'export quotidien vers un bucket verrouillé est prévu en J4.
- **Pas de `jazo tenant update`.** Après une modification d'équipe, la console affiche « La CLI n'a pas de commande équivalente pour cette modification. »
- La « Commande équivalente » du journal porte `--until`. Recopiée plus tard, elle relit la même fenêtre, et non « la dernière heure à partir de maintenant ». C'est voulu (Tâche 6).
- **« Commande équivalente » et sens d'écriture (relecture du correctif final, M11 partiel).** Les caractères de contrôle sont rendus visibles et la copie garde la commande exacte, mais un caractère de changement de sens d'écriture (U+202E, par exemple) dans une valeur inverserait l'affichage de la suite de la commande. Les valeurs viennent de noms validés par l'API, des filtres saisis par la personne elle-même ou d'un paramètre de l'adresse de la page (un lien fabriqué peut donc en porter un) ; le risque est d'affichage seulement, la copie n'est pas touchée. À traiter avec `printable` (rendre visibles les caractères bidirectionnels).
- **Choix assumés, à confirmer à l'usage :**
  - une équipe peut être créée sans modèle, avec un avertissement : aucune clé ne peut alors être émise ;
  - « Révoquer » est masqué pour la clé `default-admin` et pour la clé `chat` ;
  - un nom d'instance laissé vide est complété par l'API (nom par défaut tiré du catalogue).

## Vues Grafana dans la console

- **Le cadre dépend d'un même site.** `grafana.<domaine>` et `console.<domaine>` sont deux origines du même site. Le cookie `grafana_session` (`SameSite=Lax`) n'est envoyé dans le cadre que pour cette raison. Avec Grafana sur un autre domaine, le cadre resterait sur la page de connexion, et seul le lien « Ouvrir dans Grafana » fonctionnerait.
- **Pas d'attribut `sandbox` sur le cadre.** La question reste ouverte. Le parcours sur cluster vérifie seulement que le cadre affiche la vue et que la fenêtre de la console n'a pas été naviguée.
- **Connexion automatique (`auto_login`).** Se déconnecter de Grafana reconnecte aussitôt, tant que la session Keycloak vit.
- **La session Grafana suit la session Keycloak (revue finale, I2).** Ouvrir « Vues Grafana » crée sans geste une session Grafana (`grafana_session`). Depuis ce correctif (`auth.generic_oauth.use_refresh_token: true`), « Se déconnecter » dans la console, ou une fin de session dans Keycloak, la ferme aussi, **au plus 5 minutes après** : Grafana 13.3.0 vérifie le jeton OAuth de la session à chaque requête (vérification mise en cache jusqu'à l'expiration du jeton moins 10 s) ; une fois le jeton d'accès ou d'identité expiré (5 min, durée par défaut du realm, le client `grafana` n'en a pas de propre), il le renouvelle, et un renouvellement refusé par Keycloak (« Session not active ») révoque la session Grafana : la requête suivante reçoit un `401`, la page repart vers `/login`, donc vers Keycloak, qui demande le mot de passe. Avant, la session Grafana survivait à la déconnexion jusqu'à 7 jours d'inactivité et 30 jours au total (valeurs par défaut de Grafana). Le jeton de renouvellement est ordinaire, lié à la session Keycloak : jamais `offline_access` (ni dans `scopes`, ni sur le client `grafana`, `TestGrafana_sessionFollowsKeycloak`). Conséquences : une session Grafana ne dure plus que ce que dure la session Keycloak (30 min d'inactivité et 10 h au plus, valeurs par défaut du realm ; chaque renouvellement compte comme une activité), et Grafana appelle Keycloak toutes les 5 minutes environ par session active. Établi dans les sources de Grafana `v13.3.0` et de Keycloak `26.8.2` ; contrôle e2e écrit (étape (g2-h) puis `h_grafana_session_end`), **non encore exécuté**. Choix de produit révisable par Ayo (l'autre voie : des durées de session Grafana courtes).
- **Une vue Grafana ouverte entretient la session Keycloak (relecture du correctif final).** Chaque renouvellement de jeton par Grafana compte comme une activité pour Keycloak. Une vue laissée ouverte, qui se rafraîchit seule, garde donc la session Keycloak vivante jusqu'à sa durée maximale (10 h, valeur par défaut du realm) au lieu de la laisser tomber après 30 minutes d'inactivité. Déduit du fonctionnement de Keycloak, non mesuré sur cluster. Sur un poste partagé, la protection reste « Se déconnecter ». Le repli possible : retirer `use_refresh_token` et borner la session Grafana (`login_maximum_inactive_lifetime_duration`, `login_maximum_lifetime_duration`).
- **Réponse produite par Envoy lui-même** (par exemple un `503` quand Grafana est arrêté) : elle peut sortir sans l'en-tête `frame-ancestors` posé par la route. Le navigateur affiche alors la page d'erreur d'Envoy dans le cadre.

## Mise à niveau et exploitation

- `jazo upgrade` publie les artefacts avant d'écrire les variables du cluster. Il existe donc une fenêtre courte où la console livrée précède `JAZO_CONSOLE_ORIGIN`.
- Le certificat du serveur de développement (`.tools/jazo-api-dev`) est cherché relativement au dossier courant. `make console-dev` et `make test-console` le lancent depuis la racine du dépôt ; lancé d'ailleurs, il en crée un nouveau.

## Alerte de purge (D43)

L'alerte `JazoSpendLogPurgeFailed` se déclenche quand la purge quotidienne n'a pas réussi : pendant 15 minutes, la dernière réussite du `CronJob` `jazo-gateway/spend-log-purge` (`kube_cronjob_status_last_successful_time`) date de plus de 26 heures, ou le `CronJob` existe depuis plus de 26 heures (`kube_cronjob_created`) sans aucune réussite. La règle est dans `rules-alerts.yaml` et testée par `test/rules`.

- **Expression du plan remplacée** (tour de correction de la Tâche 7). `kube_job_status_failed{…} > 0` se déclenchait pour une purge réussie à la relance (`backoffLimit: 1` laisse `status.failed = 1`), restait active jusqu'à deux jours après un vrai échec (`failedJobsHistoryLimit: 2`), et ne voyait ni un `CronJob` qui ne tourne pas, ni un cluster neuf où la purge n'a jamais réussi. La nouvelle expression ne déclenche rien sur une relance réussie, s'éteint à la réussite suivante, et compte aussi un Job lancé à la main depuis le `CronJob` (`kubectl create job --from=cronjob/spend-log-purge <nom>`, par sa référence de propriétaire : comportement du contrôleur, non vérifié).
- **Les métriques sont exposées par le `kube-state-metrics` déployé.** Vérifié dans les sources à l'étiquette, sans cluster :
  - `kube_cronjob_created` et `kube_cronjob_status_last_successful_time` sont des familles STABLE d'`internal/store/cronjob.go` à `v2.20.0`, avec les labels `namespace` et `cronjob` ; la seconde n'est émise qu'après une première réussite ;
  - le collecteur `cronjobs` figure dans la liste par défaut du sous-chart `kube-state-metrics` `9.0.0` ;
  - `metricAllowlist` et `metricDenylist` sont vides, et `kube-prometheus-stack.yaml` ne les change pas ;
  - `honorLabels: true` dans le `ServiceMonitor` du chart garde l'espace de noms du `CronJob`.

  L'e2e vérifie que la règle est chargée et inactive (g2-d) : un cluster de moins de 26 heures ne la déclenche pas. Il ne provoque pas d'échec.
- **Poste éteint.** Un poste éteint plus d'un jour déclenche l'alerte au réveil, jusqu'au rattrapage : le contrôleur relance l'exécution manquée en quelques secondes et le `for: 15m` l'absorbe d'ordinaire.
- Le seuil de 26 heures suppose la planification quotidienne de 03 h 17 (UTC, sans `timeZone`) : un changement de planification doit le revoir.
- Sans Alertmanager (J4), l'alerte ne s'envoie nulle part. Elle se lit dans Prometheus et dans « Santé plateforme ».

## Mesures

- **Export statique de la console** : 961 286 octets (0,92 Mio) en 68 fichiers, non compressés, dans `internal/api/ui/dist`. Mesuré le 15 novembre 2026, tête de la Tâche 7. La limite testée est de 8 Mio.
- **`make test-console`** : 44 parcours, mesure de la Tâche 7 dans le rapport de tâche et au §10 de `docs/architecture.md`.
- **Mémoire du pod `jazo-api` pendant l'e2e** : 20 Mi, image de 10,3 Mio (ligne `jazo-api footprint` de l'étape `c11_api_tenant_deletion`, après le parcours dans Chromium), e2e local du 15 novembre 2026 sur la tête `f764e7a`. La limite du pod reste 128 Mio.

## Le parcours sur cluster (`c10_console_browser`)

Joué aussi sur le lab `cloud` dans la nuit du 15 au 16 novembre 2026 (`main` à `12dcec4`) : vert en 44,6 s après correction de la comparaison de l'adresse du cadre, que le port `:443` des adresses publiques du profil `cloud` faisait échouer (`docs/lab.md`, « Vérification J3c »).

Vert sur l'e2e local du 15 novembre 2026 sur la tête `f764e7a` (version avec l'instance dédiée), e2e complet en 1 912 s : étape en 2 min 45 s, dont 2 min 14 s de Playwright ; étapes produit en 18 min 45 s sur 40 ; aucune nouvelle tentative de connexion journalisée. Mesure précédente, sur `5044ebc` (modèle partagé) : 1 min 59 s.

**Ce qu'il couvre** :
- la connexion par la page de Keycloak ;
- les quatre étapes de la démo dans la console : équipe, instance de `qwen2.5-0.5b-instruct` dédiée à l'équipe et servie de bout en bout (« En service », sans conflit d'alias, complétion de `equipe-demo/qwen2.5-0.5b-instruct` avec la clé créée dans la console), appel dans le journal avec ce modèle demandé ;
- un panneau de la vue « Coûts (FinOps) » dans le cadre ;
- aucune requête hors des origines de la console, de Keycloak et de Grafana, et aucun refus de CSP ;
- la déconnexion ;
- l'administrateur de `equipe-e2e`, limité à son locataire, sans les vues ni l'utilisateur final.

**Ce qu'il ne couvre pas** :
- le déploiement d'un modèle **partagé** depuis la console : couvert par les tests de `internal/api` et `make test-console`, contre des faux ; pas sur cluster. Tout second déploiement partagé d'une entrée déjà servie (`qwen2-5-0-5b`, `embed-default`) est en conflit d'alias et ne sert rien, par conception ;
- le lecteur d'une équipe (couvert par `make test-console` et l'étape `c9` de l'API) ;
- la modification d'une équipe et la révocation d'une clé dans un vrai navigateur ;
- l'expiration du jeton et son renouvellement contre Keycloak : le banc les teste contre l'émetteur factice, avec un jeton de 20 secondes ;
- les cinq autres vues dans le cadre ;
- le presse-papiers ;
- un rechargement ;
- une dépendance arrêtée (Loki, Prometheus, Keycloak) ;
- la mise à niveau d'un cluster J3b vers J3c dans un navigateur (`afterUpgradeAPI` la vérifie sans navigateur) ;
- le profil `cloud`.

**Coût du parcours** :
- une instance de `qwen2.5-0.5b-instruct` dédiée à `equipe-demo` (`qwen-demo`) démarre sur le CPU du nœud : téléchargement des poids d'environ 500 Mo et requêtes mémoire du moteur pendant l'étape (le second moteur a tenu sur le poste de développement le 15 novembre). L'étape vérifie ensuite l'absence du locataire, de son espace de noms et de ses pods, pour rendre la mémoire avant (d) ;
- le budget des étapes produit passe de 30 à 40 minutes, et `E2E_TIMEOUT` de 55 à 70 minutes. Mesuré le 15 novembre sur `f764e7a` : étapes produit en 18 min 45 s, e2e complet en 1 912 s (31 min 52 s) ; les valeurs peuvent être revues. L'étape finale `h_grafana_session_end` (revue finale, I2) n'attend que ce qui reste de 5 min 30 s après la fin de session Keycloak de (g2-h) : environ 400 s s'écoulent déjà entre `g2_dashboards` et la fin des étapes produit, elle n'ajoute donc pas d'attente notable, et au pire 5 min 30 s ; aucun budget ne change ;
- **délais du job `e2e` de la CI (revue finale, M10)** : ce job, à la demande, fixe encore `E2E_TIMEOUT: 65m` avec `JAZO_E2E_FIRST_MAX: 30m` alors que le `Makefile` passe à 70 min ; le budget des étapes produit y est raccourci et l'étape (c10) n'y réussit plus à coup sûr. `make e2e` y télécharge aussi Chromium (`console-browsers`). De toute façon, l'e2e ne tient plus sur le runner standard depuis J3a (7,6 Gio pour Docker) : l'e2e local est la seule porte de fusion. Le workflow n'est pas modifié.

**Comptes** : les deux utilisateurs du parcours sont créés par l'étape `c10` dans `platform-admins` et dans `tenants/equipe-e2e/equipe-e2e.admins`. Ceux de `c9` sont supprimés à la fin de leur étape et leurs mots de passe ne sont pas gardés. `equipe-e2e` est supprimée par l'API dans la nouvelle étape `c11_api_tenant_deletion`, après le parcours.

## e2e : `504` de Keycloak au premier formulaire

Une fois sur quatre e2e locaux (15 novembre 2026, tête `5044ebc`), l'étape `c2_chat_interface` a échoué sur `status 504: upstream request timeout` au premier affichage du formulaire de connexion de Keycloak après l'installation, juste après le déploiement d'Open WebUI, sur un poste dont l'espace d'échange était plein à 90 %. Les connexions suivantes (c4, c10, g2, e2) ont réussi. Hypothèse non prouvée : premier rendu du formulaire plus long que le délai de route par défaut d'Envoy (15 s) sous charge.

- **Ce qui a changé, dans l'e2e seulement** : le GET qui mène au formulaire (`ssoLogin`, `grafanaSSOLogin`), sans effet, est réessayé sur `502`, `503` ou `504`, trois essais au plus, avec un pot de cookies neuf, chaque essai raté consigné avec son statut et sa durée. Aucune autre requête n'est réessayée, et le parcours dans Chromium (c10) ne l'est pas.
- **Rien n'a changé dans le produit.** Pistes : un délai plus long sur la route `auth`, un préchauffage de Keycloak à la fin de l'installation.

## Non vérifié à ce jour

- La connexion de la console sur un cluster `cloud` avec la chaîne de production de Let's Encrypt et un navigateur qui vérifie le certificat. Le port 443, le parcours complet et les vues dans le cadre sont vérifiés sur le lab (`docs/lab.md`, « Vérification J3c »), avec les certificats de staging et les erreurs de certificat ignorées.
- `kcadm update --merge` sur `post.logout.redirect.uris` lors d'une mise à niveau : sémantique des tableaux, Job `console-client`. Les valeurs sont justes après une installation neuve sur le lab ; la mise à niveau n'y avait rien à appliquer.
- La copie dans le presse-papiers dans un Chrome avec fenêtre. Le banc la vérifie dans la coquille sans interface, avec la permission accordée.
- La restauration d'une page de la console depuis le cache avant/arrière dans Safari, Firefox et Chrome (ce cache actif) : voir « Déconnexion et retour arrière ».
- La survie d'une session Grafana au-delà des 5 minutes de son jeton sur un cluster `cloud`. La fin de la session Grafana après la déconnexion de la console y est mesurée (refus entre 273 et 303 s, `docs/lab.md`, « Vérification J3c »). Dans l'e2e local, les étapes (g2-h) et `h_grafana_session_end` sont vertes depuis la porte de fusion du 15 novembre 2026 sur `3bae82e` (e2e complet en 1 987 s). Elles supposent que `e_upgrade` ne remplace pas le pod Grafana (sa base SQLite est dans le pod : un remplacement fermerait toutes les sessions) ; l'étape finale le vérifie et échoue en le disant s'il a changé.

## Valeurs par défaut des modèles (ADR 0013)

Livré le 16 novembre 2026 : `defaultMaxTokens` et `defaultReasoningEffort` dans le catalogue, appliqués par la passerelle ; puis, le même jour, les valeurs des entrées GPU d'après une session de mesure sur un H100 du lab (`docs/lab.md`, « Valeurs par défaut des modèles GPU ») : `qwen2.5-7b-instruct-awq` et `mistral-7b-instruct-v0.3-awq` 2 048, `gpt-oss-20b` 8 192 avec l'effort `low`, `gpt-oss-120b` et `qwen3.8-27b` 8 192, `mistral-small-3.2-24b-instruct` 4 096, CPU 1 024.

Mesuré pendant cette session : le défaut de longueur s'applique avec vLLM et la valeur de l'appelant l'emporte ; un défaut de longueur ne raccourcit pas le prompt accepté (la borne du catalogue est passée de la moitié du contexte au contexte) ; les efforts admis par modèle ; la priorité de l'appelant pour `reasoning_effort`, pas pour `thinking` ; un raisonnement qui prend toute la longueur donne une réponse vide.

Reste à mesurer ou à trancher :

- **Arbitrage rapidité contre justesse, à la main d'Ayo.** `gpt-oss-120b` et `qwen3.8-27b` gardent le raisonnement de leur moteur : justes sur la question de logique, mais lents (un paragraphe de 150 mots : 50 s pour `gpt-oss-120b` ; `qwen3.8-27b` y a épuisé 4 096 jetons de raisonnement en 153 à 170 s sans rien répondre). Avec `low` (`gpt-oss-120b`, 5 à 10 s) et `none` (`qwen3.8-27b`, 10 à 28 s), le même paragraphe sort vite, et la question de logique est fausse. Une seule question de logique, une seule exécution : à refaire avec un jeu de questions avant de conclure.
- `qwen3.8-27b` à l'effort de son moteur (vLLM le nomme `xhigh`) avec 8 192 jetons : non mesuré, ni sur le paragraphe qui épuisait 4 096, ni sur les questions longues (4 833 jetons à `low`). S'il ne répond toujours pas, ou en plusieurs minutes, le défaut `none` ou un effort intermédiaire s'impose pour le chat.
- Le catalogue admet un effort que l'analyseur du modèle refuse (`none` sur `gpt-oss-*`, `high` sur `qwen3.8-27b`) : il se charge, puis chaque appel échoue en `400`. Garde-fou possible : un ensemble d'efforts par `reasoningParser` (`openai_gptoss` : `low`, `medium`, `high` ; `qwen3` : `none`, `low`, `medium`, `xhigh`, ce dernier absent des valeurs admises aujourd'hui).
- Dispersion : une seule exécution par cas, et la même question à configuration égale a pris de 1 026 à 3 017 jetons sur `gpt-oss-120b`. Les valeurs retenues sont des ordres de grandeur.
- `mistral-7b-instruct-v0.3-awq` : non déployé pendant la session ; sa valeur (2 048) est celle de l'autre modèle 7B, par analogie.
- Les valeurs livrées n'ont pas été relues dans la passerelle d'un cluster GPU (la session tournait avec un catalogue provisoire) : à faire à la prochaine session GPU.
- Les valeurs de `reasoning_effort` dépendent du modèle (`none` refusé par `gpt-oss-*`, `high` refusé par `qwen3.8-27b`) : un appelant qui change de modèle peut recevoir un `400`. Ni la passerelle ni la documentation destinée aux appelants ne le disent.
- Un appelant qui exprime l'effort par `thinking` reçoit l'effort par défaut du modèle (mesuré) : sans effet aujourd'hui sur `gpt-oss-120b` et `qwen3.8-27b`, qui n'ont pas de défaut ; sur `gpt-oss-20b`, il reçoit `low`.

Reports :

- Les défauts ne sont affichés ni par `jazo model list`, ni par `GET /api/v1/catalog`, ni par la console : un appelant dont la réponse est coupée ne voit que `finish_reason: length`.
- Pas de réglage par locataire ni par instance (D45) ; pas de plafond imposé à l'appelant (un appel peut demander plus que le défaut).
- `--default-chat-template-kwargs` rendu par l'opérateur (D46) : sans objet, le défaut de la passerelle atteint le gabarit de vLLM (mesuré).

## Interface de chat : constats du lab du 16 novembre 2026

Ayo a essayé le chat du lab pendant la session de mesure (`docs/lab.md`, « Valeurs par défaut des modèles GPU », « Défauts trouvés »).

- **Corrigé** : le chat refusait tout message envoyé depuis la page web au modèle CPU, à cause des outils intégrés d'Open WebUI (ADR 0007, « Outils intégrés d'Open WebUI ») ; ils sont coupés par défaut. Vérifié dans un vrai navigateur le 18 novembre 2026, sur `gpt-oss-120b`. **À trancher par Ayo** : les garder coupés pour tous les modèles (défaut livré), ou les rallumer sur les gros modèles (réglage par modèle dans l'administration d'Open WebUI, non scripté).
- **Un modèle déployé avec `--shared` n'apparaît pas dans le chat** : il faut l'ajouter aux `allowedModels` du locataire `chat`, et aucune commande ne le fait (`jazo tenant update` n'existe pas ; sur le lab : `kubectl patch`). Le changement redémarre Open WebUI pendant une minute environ.
- **« Invalid model name »** : le chat propose tous les noms permis au locataire `chat`, y compris ceux dont aucun modèle n'est déployé. À voir : ne lister que les noms servis.
- **`llama-server` partage son contexte entre quatre emplacements** (`n_slots = 4`, `n_ctx_slot = 4096` dans ses journaux ; `serverArgs` dans `internal/operator/modeldeployment/llamacpp.go`) : seize prompts longs en parallèle sur le modèle CPU ont donné des `500` « Context size has been exceeded ». Non creusé : quel contexte par emplacement est réellement garanti, et ce que le catalogue devrait annoncer.
- **Outil `jazo-platform` du chat** : c'est le serveur MCP en lecture seule de l'opérateur (ADR 0008), visible des seuls `platform-admins`. Son nom dans l'écran du chat n'explique pas ce qu'il fait.
- **« 500: Internal Error » sur `/admin`** du chat du lab, vu une fois : cause non établie, non reproduit.
- Ayo n'avait pas pu essayer le chat sur les modèles GPU pendant la session du 16 novembre : fait le 18 novembre, voir la section suivante.

## Interface de chat : constats du lab du 18 novembre 2026

Ayo a essayé le chat du lab sur `gpt-oss-120b` puis sur `mistral-small-3.2-24b-instruct` (`docs/lab.md`, « Essais d'Ayo dans le chat sur de gros modèles »). Rien n'est corrigé à ce jour.

- **Modèle par défaut du chat** : chaque conversation s'ouvre sur `chat.chat-default`, le petit modèle CPU, même quand un modèle GPU est servi. Ayo a testé le petit modèle sans le voir pendant toute une session. À faire : un réglage du modèle par défaut du chat (aujourd'hui `DEFAULT_MODELS` d'Open WebUI n'est pas piloté par JAZO).
- **Modèle proposé avant d'être prêt, erreur brute** : « Cannot connect to host gpt-oss-120b.jazo-models.svc:8000 » s'affiche dans le chat pendant le chargement du modèle, avec le nom de service interne. À voir avec « Invalid model name » ci-dessus : ne lister que les modèles `Running`, et un message en français.
- **`jazo model delete` laisse le modèle dans les `allowedModels` du locataire `chat`** (il ne le retire que du locataire `default`). S'ajoute au manque de `jazo tenant update`.
- **Documents scannés** : un PDF sans couche de texte est refusé (« The content provided is empty »), sans explication utile. Aucune reconnaissance de caractères. Limite sérieuse pour les mutuelles et les hôpitaux, dont les documents sont surtout des scans. À étudier : un moteur d'extraction avec reconnaissance de caractères pour Open WebUI, ou l'envoi de la page comme image à un modèle qui lit les images.
- **Images** : `mistral-small-3.2-24b-instruct` les lit (API et chat, vérifié à la main) ; `chat-default`, modèle de texte, répond par une erreur brute (« image input is not supported »). Le catalogue ne déclare pas quels modèles lisent les images, le chat propose donc d'en joindre à tous. À faire : une capacité « images » dans le catalogue, reportée au chat ; un test automatique.
- **« Upload Files » n'ouvre pas le choix de fichier** dans le navigateur d'Ayo (Chrome 157, macOS), le glisser-déposer fonctionne. Rien ne bloque côté serveur d'après le code de la page, les rôles et les en-têtes. Cause non établie : à reprendre avec Ayo (bulle au survol, autre navigateur) lors d'une prochaine session.
- **`jazo status` pendant une installation** : échoue avec « aucune installation trouvée » tant que `jazo install` n'a pas fini. À voir : dire qu'une installation est en cours.

## e2e : la porte de fusion dépend du débit de la liaison

- **Constat (16 novembre 2026).** L'e2e exige une première installation en moins de 15 minutes (critère C1, `defaultFirstMax`). Elle télécharge plus de 5,5 Go d'images : à 5 à 6 Mo/s, elle a dépassé 17 minutes deux fois ce jour-là, sans défaut du produit. La porte de `31461d5` a été passée une fois avec `JAZO_E2E_FIRST_MAX=25m`, avec l'accord d'Ayo pour cette tête seulement.
- **À faire.** Pré-charger les images dans le registre local avant de lancer le chronomètre de l'e2e (ou un cache de tirage persistant entre deux e2e), pour que C1 mesure l'installation et non la liaison. Rien n'est écrit ; ne pas relever `JAZO_E2E_FIRST_MAX` par défaut à la place.
- **Pour un essai à la main** : `./bin/jazo install --profile local --timeout 30m` (voir [`guide-de-test.md`](guide-de-test.md)).

## Mineurs de test laissés

- `KeyList` n'a pas de test propre de la perte de droits.
- Le test du `404` ne détecte pas le retrait de la garde `!gone`.
- `pollingArmed` attend n'importe quel minuteur.
- **Fenêtre d'une tâche à la fermeture native de la boîte de création de clé.** La clé est créée mais sa valeur n'est pas affichée : il faut la révoquer et en créer une autre.

## Pistes à regarder après la démo

- **Agents de code en bac à sable branchés sur JAZO** (piste notée le 16 novembre 2026, à la demande d'Ayo ; rien n'est testé). Des environnements d'exécution comme NVIDIA OpenShell (open source, Apache 2.0) enferment un agent de code (Claude Code, Codex, OpenCode, GitHub Copilot CLI, OpenClaw) dans un bac à sable avec des règles sur les fichiers, le réseau et les identifiants, et un journal des décisions. L'agent reste isolé, mais il appelle par défaut le modèle de son éditeur dans le cloud : les prompts et le code sortent de l'entreprise. Branché sur l'API compatible OpenAI de JAZO, avec un modèle ouvert servi sur place, plus rien ne sortirait, et les appels passeraient par les clés, les quotas et le journal d'audit de la plateforme. À vérifier avant toute promesse : quels agents acceptent un point d'accès compatible OpenAI autre que celui de leur éditeur, la qualité des modèles du catalogue sur des tâches de code avec appels d'outils, la fenêtre de contexte nécessaire (voir l'entrée de catalogue à long contexte, laissée en l'état), et le matériel exigé par OpenShell. Sources : <https://docs.nvidia.com/openshell/about/supported-agents.md>, <https://www.nvidia.com/en-us/solutions/ai/agent-safety/>.
- **Poste développeur : un agent de code en terminal branché sur JAZO** (demande d'Ayo du 18 novembre 2026 : « like claude-code for jazo » ; à faire après le livrable client, rien n'est testé). L'idée : brancher un agent de terminal open source existant (OpenCode, Aider, Codex CLI) sur l'API compatible OpenAI de JAZO plutôt que d'en écrire un. Ce qui manque aujourd'hui : l'appel d'outils n'est pas activé sur les serveurs vLLM (`vllmArgs()` ne passe ni `--enable-auto-tool-choice` ni `--tool-call-parser`), le contexte des modèles du catalogue est de 32 768 jetons au plus, le catalogue n'a aucun modèle de code (Devstral est un candidat à étudier, non vérifié), et aucun parcours développeur n'est documenté. Aucun de ces agents n'est installé sur le Mac de développement.
