# JAZO

*[English](README.md) · Français*

Plateforme d'orchestration IA souveraine. Le CLI `jazo` installe sur votre machine une pile complète pilotée en GitOps par Flux : passerelle LLM compatible OpenAI (LiteLLM), modèle local (llama.cpp, mis à l'échelle par KEDA), authentification (Keycloak), supervision (Prometheus, Grafana avec connexion Keycloak et six vues : capacité GPU, coûts, modèles, usage, conformité et audit, santé), journal d'audit de chaque appel (Loki, sans prompt ni réponse) et une couche produit : locataires, clés d'API et modèles décrits par des ressources Kubernetes (`Tenant`, `ApiKey`, `ModelDeployment`) et réconciliés par l'opérateur JAZO.

> **Vous avez reçu une archive `jazo-<version>-….tar.gz` ?** Ce README s'adresse à qui travaille dans le dépôt. Le guide d'un client est [docs/client/guide-installation.md](docs/client/guide-installation.md) (`LISEZMOI.md` dans l'archive), avec les [notes de version](docs/client/notes-de-version.md) et deux configurations d'exemple dans [docs/client/exemples](docs/client/exemples).

## Démarrage rapide (profil `local`)

### Prérequis

- macOS ou Linux, processeur arm64 ou amd64.
- Docker Desktop (ou un démon Docker) avec **au moins 8 Go de mémoire** allouée à la VM pour installer et utiliser la plateforme seule (mesuré en J2d : VM de 7,65 Gio, k3s environ 1,8 Gio et plateforme environ 4,9 Gio ; il ne reste presque rien, fermez les autres conteneurs). Pour la démo, un modèle dédié de locataire, `jazo upgrade` ou `make e2e`, comptez **10 à 12 Go** : à 7,65 Gio, la mémoire d'échange se remplit et l'installation, la mise à niveau ou les appels échouent (délais dépassés, réponses `504`).
- [k3d](https://k3d.io) ≥ 5.6 et Go ≥ 1.27 :

  ```bash
  brew install go k3d
  ```

- Ports libres sur la machine : `8080`, `8443` (entrée HTTP/HTTPS du cluster) et `5111` (registre local). Ces ports ne sont publiés que sur `127.0.0.1` : la plateforme n'est pas joignable depuis le réseau.
- Au moins 20 Go de disque libre et un accès à Internet pour la première installation (`allowInternet: true`, valeur par défaut). Sans miroir de modèles (prévu en J4), le préflight refuse `allowInternet: false`.

### Construire le CLI

```bash
make build        # produit ./bin/jazo (~114 Mo)
```

`make build` compile d'abord l'opérateur pour Linux amd64 et arm64 (`make build-operator`) et l'embarque dans le CLI : `jazo install` en fabrique l'image sans Docker et la pousse dans le registre local (ADR 0004). Sans ces binaires (par exemple un `go build ./cmd/jazo` sur un dépôt neuf), le CLI se compile mais `jazo install` échoue à l'étape 5 avec « run make build-operator ».

### Vérifier la machine

```bash
./bin/jazo preflight
```

Chaque point en échec est accompagné de la correction à appliquer.

### Installer

```bash
./bin/jazo install --profile local
```

La première installation prend **12 à 13 minutes** sur un Mac au repos depuis J3a (journal d'audit et vues ; mesuré par l'e2e du 14 novembre 2026 : 12 min 57 s sur le commit `b0ff3d4`, 12 min 37 s sur `1370811` ; 9 à 10 min 36 s en J1) et télécharge **environ 3 Go d'images** (mesure J1, KEDA s'y ajoute) ainsi que le modèle local. Le CLI enchaîne neuf étapes (vérifications préalables, registre k3d, cluster k3d, installation de Flux, publication des artefacts — image de l'opérateur puis `platform-core` —, secrets et variables, amorçage de Flux, réconciliation, locataire par défaut et clé d'administration) et affiche le temps écoulé à chaque étape.

Options utiles :

- `--config jazo.yaml` : fichier de configuration (nom, domaine, ports, registre) ;
- `--timeout 30m` : délai maximal de réconciliation (20 minutes par défaut) ;
- `--platform-core-dir ./platform-core` : utilise les manifestes du dépôt au lieu de ceux embarqués dans le binaire (développement).

Relancer `jazo install` est sans risque : le registre, le cluster, les secrets et la clé d'administration existants sont conservés (une clé refusée par LiteLLM, par exemple après recréation du cluster, est régénérée) ; les modèles autorisés du locataire `default` sont complétés sans retirer ceux ajoutés par `jazo model deploy`, et son quota n'est pas touché. Une relance attend que la nouvelle révision de `platform-core` soit appliquée par Flux avant de rendre la main.

L'état local est écrit dans `~/.jazo/clusters/jazo/` (ou `$JAZO_HOME/clusters/jazo/`) :

| Fichier | Contenu |
|---|---|
| `kubeconfig` | accès au cluster (`kubectl --kubeconfig …`) |
| `ca.crt` | autorité de certification locale qui signe les certificats HTTPS |
| `admin.key` | clé d'API d'administration du locataire `default` (copie du Secret `tenant-default/default-admin-apikey`) |
| `cluster.yaml` | points d'accès, version installée, durée d'installation, configuration de l'installation et historique des mises à niveau (`upgrades`) |

### Premier appel

```bash
KEY=$(cat ~/.jazo/clusters/jazo/admin.key)
curl --cacert ~/.jazo/clusters/jazo/ca.crt -s https://api.127.0.0.1.sslip.io:8443/v1/chat/completions \
  -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -d '{"model":"chat-default","messages":[{"role":"user","content":"Dis bonjour en un mot."}],"max_tokens":16}'
```

L'API est compatible OpenAI : tout client OpenAI fonctionne avec `base_url=https://api.127.0.0.1.sslip.io:8443/v1` et cette clé.

### Locataires, clés et modèles

Un **locataire** (`Tenant`) regroupe une équipe : un espace de noms `tenant-<nom>`, une équipe LiteLLM, un groupe Keycloak `tenants/<nom>`, une liste de modèles autorisés et un quota mensuel de jetons. L'installation crée le locataire `default` (sans quota, autorisé sur les modèles partagés) et sa clé `default-admin`, celle d'`admin.key`. Les commandes ci-dessous visent le cluster `jazo` ; `--cluster <nom>` en choisit un autre.

#### Locataires

```bash
./bin/jazo tenant create equipe-b --display-name "Équipe B" --token-quota 400 --models chat-default
./bin/jazo tenant list
./bin/jazo tenant delete equipe-b          # demande confirmation (o/N) ; --yes pour s'en passer
```

- `--token-quota N` : jetons par mois (UTC) ; `0` ou absent = illimité. Au dépassement, l'équipe est bloquée par l'opérateur (délai jusqu'à ~2 min, ADR 0005) et toutes ses clés sont refusées ; relever le quota ou le changement de mois la débloque. `tenant list` et `jazo status` affichent l'usage du mois et « bloqué (quota atteint) ».
- `--models a,b` : noms servis ou alias autorisés (ici l'alias `chat-default`). Autres options : `--gpu-quota 1` (ResourceQuota GPU de l'espace), `--oidc-group g` (répétable).
- `tenant delete` supprime d'abord les clés et les modèles du locataire, puis son équipe, son groupe et son espace de noms. Les locataires `default` (clé d'administration) et `chat` (clé de l'interface de chat, recréé par le prochain `jazo install` ou `jazo upgrade`) ne sont supprimés qu'avec `--force`.

Pour modifier un locataire existant (par exemple relever son quota), éditez la ressource :

```bash
kubectl --kubeconfig ~/.jazo/clusters/jazo/kubeconfig patch tenant equipe-b --type merge -p '{"spec":{"tokenQuotaPerMonth":100000}}'
```

#### Clés d'API

```bash
./bin/jazo key create app --tenant equipe-b                 # affiche la clé une seule fois
./bin/jazo key create batch --tenant equipe-b --models chat-default --expires 2026-12-31
./bin/jazo key list --tenant equipe-b
./bin/jazo key revoke app --tenant equipe-b
```

`key create` affiche la clé sur une ligne, suivie de « Conservez cette clé : elle n'est plus affichée ensuite. Secret : tenant-equipe-b/app-apikey ». Elle reste lisible dans ce Secret (clé `api-key`) pour qui a accès au cluster. Sans `--models`, la clé hérite des modèles du locataire ; un modèle non autorisé au locataire est refusé. `--expires` est inclus (fin du jour, UTC).

#### Modèles

```bash
./bin/jazo model list                                       # catalogue et modèles déployés
./bin/jazo model deploy qwen2.5-0.5b-instruct --tenant equipe-b
./bin/jazo model delete qwen2-5-0-5b --tenant equipe-b
```

- `model deploy <entrée>` déploie une entrée du catalogue (`model list`). Sans `--tenant` (ou avec `--shared`), l'instance est **partagée** dans `jazo-models` et servie sous le nom de l'entrée ; avec `--tenant t`, elle est **dédiée** dans `tenant-t` et servie sous **`t/<entrée>`** (par exemple `equipe-b/qwen2.5-0.5b-instruct`), pour que deux locataires ne se partagent jamais une instance. Le nom servi et les alias sont ajoutés aux modèles autorisés du locataire (`default` pour une instance partagée).
- Options : `--name` (nom du `ModelDeployment`, défaut : l'entrée avec des tirets), `--alias a,b`, `--min 1`, `--max 1`, `--queue-target 4` (mise à l'échelle KEDA sur la file d'attente de llama.cpp).
- Un nom servi ou un alias appartient au plus ancien déploiement qui le déclare ; les suivants sont signalés en conflit dans `model list` et `jazo status`.
- `model delete` laisse le nom dans les modèles autorisés du locataire (sans effet, le modèle n'étant plus servi).

Appel avec la clé d'un locataire (`KEY_B` : la clé affichée par `key create`) :

```bash
curl --cacert ~/.jazo/clusters/jazo/ca.crt -s https://api.127.0.0.1.sslip.io:8443/v1/chat/completions \
  -H "Authorization: Bearer $KEY_B" -H 'Content-Type: application/json' \
  -d '{"model":"chat-default","messages":[{"role":"user","content":"Bonjour"}],"max_tokens":16}'
```

#### Journal d'audit

Chaque appel de l'API laisse une entrée (locataire, clé, modèle, jetons, latence, statut, utilisateur final), jamais le prompt ni la réponse. Le CLI (`jazo audit`) est réservé à celui qui détient le kubeconfig du cluster : il joint Loki par un transfert de port Kubernetes. Loki n'est exposé par aucune route de la passerelle ; la lecture passe aussi par `jazo-api` (`GET /api/v1/audit`, voir « API d'administration »), où l'administrateur de la plateforme lit tout, `end_user` compris, et l'administrateur d'un locataire lit les entrées de son locataire sans `end_user`.

```bash
./bin/jazo audit                                         # la dernière heure, 100 entrées, plus récentes d'abord
./bin/jazo audit --tenant equipe-b --since 24h --status failure
./bin/jazo audit --end-user alice@exemple.fr --until 2026-11-12T10:00:00Z -o json
./bin/jazo audit erase --tenant equipe-b                 # demande de taper le nom du locataire ; --yes pour s'en passer
```

- Filtres : `--tenant` (ou `_platform`, appels sans locataire), `--model`, `--status success|failure`, `--end-user`, `--since` (durée, `1h` par défaut), `--until` (date RFC 3339, maintenant par défaut), `--limit` (1 à 5 000). Une valeur invalide est refusée avant toute connexion.
- `audit erase` efface toutes les entrées du locataire **dans le journal d'audit** (droit à l'effacement, limité à ce journal : l'identifiant de l'utilisateur final est aussi conservé dans les journaux de dépenses de LiteLLM, dans PostgreSQL, champ `end_user`, qui servent à l'imputation par utilisateur (ADR 0007) ; `audit erase` ne les atteint pas : voir « Durée de conservation des journaux de dépenses » ci-dessous) : la commande enregistre la demande auprès de Loki, puis force l'écriture sur le disque des entrées encore en mémoire, afin que le compacteur les trouve (toute entrée reçue par Loki avant cette écriture forcée est couverte ; une entrée encore en route à cet instant ne l'est pas : effacez une fois que le locataire n'appelle plus, par exemple une minute après `jazo tenant delete`, ou relancez la commande quelques minutes plus tard). Les entrées disparaissent des consultations en quelques minutes (5 au plus) et du disque en quelques heures : en fonctionnement normal, la demande est traitée par le compacteur de Loki 26 à 41 min après avoir été posée, et les fichiers visés sont supprimés 2 h plus tard (au plus 2 h 45 min environ après la demande). Si l'écriture forcée échoue, la commande le dit et se termine en erreur : relancez-la (sans danger). `jazo tenant delete` n'efface pas le journal.

#### Durée de conservation des journaux de dépenses

LiteLLM garde dans PostgreSQL, table `LiteLLM_SpendLogs`, une ligne par appel avec l'identifiant de l'utilisateur final (`end_user`) et l'adresse du client. Un `CronJob` (`jazo-gateway/spend-log-purge`, chaque jour à 03 h 17) supprime, en une transaction, les lignes plus anciennes que `audit.spendLogRetentionDays` jours dans `jazo.yaml` (**35 par défaut**, de 1 à 3 650 ; variable de cluster `SPEND_LOG_RETENTION`) dans `LiteLLM_SpendLogs` et dans `LiteLLM_DailyEndUserSpend` (une ligne par utilisateur final, jour, clé et modèle), puis les lignes de `LiteLLM_EndUserTable` (créées automatiquement pour chaque utilisateur final, avec sa dépense cumulée) qui n'ont ni restriction ni alias et dont l'identifiant n'apparaît plus dans les deux autres tables. Un changement se prend par `jazo install --config` ; la mise à niveau d'un cluster antérieur à J3b pose les 35 jours. Un utilisateur final actif dans les 35 derniers jours reste dans les trois tables, une ligne de `LiteLLM_EndUserTable` qui porte une restriction ou un alias reste pour toujours, la dépense cumulée des utilisateurs purgés est perdue, et `LiteLLM_DailyTagSpend` et `LiteLLM_ErrorLogs` n'ont pas été examinées (non établi). JAZO n'efface pas les données d'une personne : voir `docs/j3b-reste-a-faire.md` avant de promettre un effacement.

#### Modèle de coût

Le coût d'un locataire est le nombre de GPU réservés pour lui multiplié par le prix horaire d'un GPU (ADR 0010) : un modèle dédié est imputé à son locataire ; un modèle partagé est réparti au prorata des jetons servis à chacun sur la dernière heure (jetons sans locataire : `_platform`) ; un modèle partagé sans trafic apparaît en `_non_attribue`. Les paramètres sont dans la section `cost` de `jazo.yaml` :

```yaml
cost:
  currency: EUR                      # code ISO 4217, EUR par défaut
  gpuHour: 0.79                      # prix d'un GPU pour une heure (ici : L4 chez Scaleway)
  # À défaut de gpuHour, le prix horaire est déduit de :
  # gpu:
  #   purchasePrice: 9000            # prix d'achat, amorti sur…
  #   amortizationYears: 3           # … ce nombre d'années (obligatoire avec un prix d'achat)
  #   powerWatts: 300                # puissance, au prix…
  #   kWhPrice: 0.20                 # … du kWh
  #   licensePerYear: 0              # licence annuelle
  apiReferencePerMillionTokens: 0.75 # prix d'un million de jetons d'une API cloud de référence
```

`0.75` est une **valeur de démonstration** : le prix public de Mistral Large 3 (0,50 $ en entrée et 1,50 $ en sortie par million de jetons, mélange 3:1 entrée:sortie, dollar pris au pair), à remplacer par la référence du client ; à 0, la comparaison affiche « prix de référence non saisi ». Sans section `cost`, les coûts valent 0. Les valeurs négatives sont refusées. Un changement s'applique en relançant `jazo install --config jazo.yaml` (variables du cluster réécrites, prises en compte par Flux à la réconciliation suivante, une minute au plus).

#### Vues Grafana

Dans Grafana, le dossier « JAZO » contient six vues, réservées aux administrateurs de la plateforme (groupe `platform-admins`) :

| Vue | Ce qu'elle montre |
|---|---|
| Capacité GPU | utilisation et mémoire par GPU et par nœud, GPU inactifs, GPU réservés par locataire, files et préemptions KAI (profil `cloud`) ; « métriques simulées (profil local) » sur un portable |
| Coûts (FinOps) | coût par locataire et par modèle, coût horaire, projection mensuelle, coût non attribué, comparaison avec le prix de référence (section `cost` de `jazo.yaml`) |
| Modèles | jetons par seconde, latence p50 et p95, taux d'erreur, file d'attente du moteur, répliques prêtes, révision |
| Usage métier | requêtes par locataire et par clé (application), par jour, dix premières clés consommatrices, quota restant par locataire |
| Conformité et audit | journal d'audit (filtres locataire et statut), entrées par jour, appels en échec, versions des composants |
| Santé plateforme | composants non prêts, alertes actives, état Flux, échéance des certificats, chaîne du journal d'audit (Loki et collecteur) |

Les métriques ne portent aucun identifiant personnel : l'usage se lit par locataire et par clé, jamais par personne ; parmi les données de supervision, l'utilisateur final n'apparaît que dans le journal d'audit (il figure aussi dans les journaux de dépenses de LiteLLM et dans des tables d'agrégats de PostgreSQL, hors de portée de `jazo audit erase`). Six alertes par défaut (GPU saturé, modèle en échec, quota de jetons à 80 %, certificat qui expire dans moins de 15 jours, export du journal d'audit en échec, purge des journaux de dépenses en échec depuis J3c) se lisent dans « Santé plateforme » ; elles ne sont envoyées nulle part (pas d'Alertmanager avant J4). Les panneaux « À venir (J4) » n'ont pas encore de données.

Pour animer les vues pendant une démonstration : `python3 demo/traffic.py --scenario demo/scenarios/demo.json` (voir [`demo/README.md`](demo/README.md)).

### Points d'accès

| Service | URL |
|---|---|
| API LLM (compatible OpenAI) | https://api.127.0.0.1.sslip.io:8443 |
| Keycloak | https://auth.127.0.0.1.sslip.io:8443 |
| Grafana | https://grafana.127.0.0.1.sslip.io:8443 |
| Interface de chat (Open WebUI) | https://chat.127.0.0.1.sslip.io:8443 |
| Console d'administration | https://console.127.0.0.1.sslip.io:8443 |
| API d'administration (`jazo-api`) | https://console.127.0.0.1.sslip.io:8443/api/v1 |

Pour éviter l'avertissement de certificat dans le navigateur, vous pouvez importer `~/.jazo/clusters/jazo/ca.crt` dans le trousseau du système et le marquer comme approuvé.

> **Attention :** cette autorité de certification est réservée au développement local. Sa clé privée est stockée dans le cluster (`Secret` `cert-manager/jazo-local-ca`) : quiconque y accède peut émettre des certificats que votre machine accepterait pour n'importe quel domaine. Préférez `--cacert ~/.jazo/clusters/jazo/ca.crt` (curl) ou l'option équivalente de votre client à une approbation dans tout le système, et retirez-la du trousseau si vous supprimez le cluster.

Grafana envoie directement vers Keycloak (connexion automatique) : utilisez l'utilisateur `admin`. Seuls les membres du groupe Keycloak `platform-admins` (dont `admin`) ouvrent une session Grafana ; un utilisateur du chat, hors de ce groupe, est refusé. Les six vues s'affichent aussi dans la console, écran « Vues Grafana » (administrateurs de la plateforme seulement) ; si le cadre reste vide, le lien « Ouvrir dans Grafana » ouvre la vue dans un onglet. Avec la connexion automatique, se déconnecter de Grafana reconnecte aussitôt tant que la session Keycloak vit (`/login` renvoie vers Keycloak, qui renvoie dans Grafana) : la déconnexion se fait depuis la console (« Se déconnecter », qui termine la session Keycloak) ou depuis Keycloak, et la session Grafana se ferme alors au plus 5 minutes après.

Le compte local de Grafana (Secret `jazo-monitoring/grafana-admin`, accès de secours et seul administrateur de Grafana) ne passe pas par Keycloak : ouvrez `https://grafana.127.0.0.1.sslip.io:8443/login?disableAutoLogin`, qui affiche le formulaire de connexion de Grafana au lieu de la redirection. Son identifiant et son mot de passe se lisent dans le Secret :

```bash
kubectl --kubeconfig ~/.jazo/clusters/jazo/kubeconfig -n jazo-monitoring get secret grafana-admin -o jsonpath='{.data.admin-user}' | base64 -d; echo
kubectl --kubeconfig ~/.jazo/clusters/jazo/kubeconfig -n jazo-monitoring get secret grafana-admin -o jsonpath='{.data.admin-password}' | base64 -d; echo
```

### API d'administration (`jazo-api`)

`jazo install` déploie `jazo-api`, l'API REST qui précède la console : `https://console.127.0.0.1.sslip.io:8443/api/v1` (même domaine et même port que les autres services). Elle n'a pas d'état propre et n'accepte qu'un **jeton d'accès** Keycloak du client public `jazo-console` (code d'autorisation avec PKCE ; ni cookie, ni clé d'API de la passerelle). La description du contrat est servie par `GET /api/v1/openapi.yaml`, la version par `GET /api/v1/version`, l'identité et les rôles de l'appelant par `GET /api/v1/me`.

Le rôle vient des **groupes Keycloak** du jeton, à affecter dans le realm `jazo` (Keycloak, `Groups`, puis l'utilisateur, onglet `Groups`) :

| Groupe | Rôle | Droits |
|---|---|---|
| `platform-admins` | administrateur de la plateforme | tout : locataires (création, modification, suppression), modèles, clés, catalogue, journal d'audit avec `end_user`, demandes d'effacement, métriques |
| `tenants/<nom>/<nom>.admins` | administrateur du locataire `<nom>` | lire son locataire, ses modèles, ses métriques ; créer et révoquer ses clés ; lire son journal **sans** `end_user` (et sans pouvoir filtrer dessus) |
| `tenants/<nom>/<nom>.viewers` | lecteur du locataire `<nom>` | lecture seule : locataire, modèles, clés (jamais la valeur), métriques ; pas le journal d'audit |

L'opérateur crée les deux sous-groupes avec le locataire ; il ne met personne dedans. Être membre de `tenants/<nom>` (ce qui suffit à utiliser le chat) ne donne **aucun** droit dans l'API : un tel utilisateur n'obtient que `/me`, `/version` et `/openapi.yaml`. Un locataire hors des droits de l'appelant répond `404`, comme un locataire qui n'existe pas. Chaque écriture répond avec l'équivalent en commande `jazo`, quand il existe. Limites connues (pas de limitation de débit, actions d'administration (une ligne par écriture réussie, sans corps ni valeur) seulement dans les journaux du pod, jeton lisible par un script de la page) : `docs/j3b-reste-a-faire.md` et `docs/j3c-reste-a-faire.md`.

### Console

`https://console.127.0.0.1.sslip.io:8443` ouvre la console d'administration, en français, servie par `jazo-api` (pages statiques, rien d'autre à installer). Elle envoie vers Keycloak : utilisez l'utilisateur `admin` (mot de passe : `./bin/jazo status --show-secrets`) ou tout utilisateur du realm `jazo` placé dans un des groupes du tableau ci-dessus. Menus et boutons suivent le rôle :

| Rôle | Écrans |
|---|---|
| administrateur de la plateforme (`platform-admins`) | « Vue d'ensemble » (chiffres de la plateforme), « Locataires » (création, modification, suppression), « Modèles » (déploiement et retrait), « Clés API », « Journal d'audit » (avec l'utilisateur final et les demandes d'effacement), « Vues Grafana » (les six vues dans un cadre, lien « Ouvrir dans Grafana » en repli) |
| administrateur d'un locataire (`tenants/<nom>/<nom>.admins`) | ses locataires seulement, en lecture ; création et révocation de leurs clés ; leur journal, sans l'utilisateur final ; pas de « Vues Grafana » |
| lecteur d'un locataire (`tenants/<nom>/<nom>.viewers`) | lecture seule de ses locataires, modèles et clés (jamais la valeur) ; ni journal, ni vues |

Chaque écriture affiche la commande `jazo` équivalente, quand elle existe (la modification d'une équipe n'en a pas), dans un encadré « Commande équivalente » à copier ; chaque écran de lecture affiche la sienne. La console ne fait rien que le CLI ne fasse : elle affiche `jazo audit erase` sans l'exécuter. La valeur d'une clé s'affiche une seule fois, dans la boîte de création. Le jeton reste en mémoire : recharger la page ou ouvrir un onglet repasse par Keycloak (sans formulaire tant que sa session vit). « Se déconnecter » vide l'écran puis termine la session Keycloak ; la session Grafana ouverte par « Vues Grafana » se ferme au plus 5 minutes après (à l'expiration de son jeton, Grafana demande à Keycloak de le renouveler, ce que Keycloak refuse une fois la session terminée). Limites connues : [`docs/j3c-reste-a-faire.md`](docs/j3c-reste-a-faire.md).

Pour regarder ou développer la console sans cluster : `make console-dev` construit la console et lance `bin/jazo-api-dev` (jamais livré) sur `http://127.0.0.1:8787`, avec de fausses données et un émetteur factice sur `https://127.0.0.1:8788` (certificat autosigné à accepter une fois) qui propose quatre personnes : administrateur de la plateforme, administrateur et lecteur de `equipe-a`, et un utilisateur sans rôle (`sans-role`). Node.js `24.22.3` est téléchargé et vérifié dans `.tools/` du dépôt, rien n'est installé sur le système.

### Interface de chat

https://chat.127.0.0.1.sslip.io:8443 sert Open WebUI, l'interface de chat des utilisateurs qui n'écrivent pas de code. La connexion passe uniquement par Keycloak : choisissez « Continuer avec JAZO » (« Continue with JAZO » en anglais), puis utilisez l'utilisateur `admin` (mot de passe : `./bin/jazo status --show-secrets`). Il n'y a ni formulaire de connexion locale ni inscription.

- **Rôles** : les membres du groupe Keycloak `platform-admins` (dont `admin`) sont administrateurs d'Open WebUI ; tout autre utilisateur du realm `jazo` est simple utilisateur. Un compte local d'amorçage, inutilisable, occupe la place du « premier compte » (ADR 0007).
- **Modèles** : ceux du locataire `chat`, créé par `jazo install`, préfixés par `chat.` (par exemple `chat.chat-default`). Les modèles d'embeddings n'apparaissent pas dans la liste. Open WebUI appelle LiteLLM avec la clé de ce locataire (`ApiKey` `tenant-chat/chat`, copiée dans `jazo-chat/chat-chat-key`) : tous les utilisateurs du chat partagent son quota et ses modèles, et ne peuvent jamais utiliser ceux d'un autre locataire. Chaque appel est en outre attribué à l'utilisateur, par son adresse e-mail (en-tête `x-litellm-customer-id`, visible dans les journaux de dépenses de LiteLLM).
- **Documents** : un PDF ou un document Office déposé dans une conversation est découpé dans le pod, vectorisé par `embed-default` à travers LiteLLM et stocké dans PostgreSQL (pgvector, base `jazo-chat/openwebui-db`).
- **Outils MCP** : le serveur en lecture seule `jazo-platform` (locataires, modèles déployés, usage du mois, santé de la plateforme), servi par l'opérateur, est proposé aux administrateurs. Activez-le dans une conversation par le bouton des outils. D'autres serveurs MCP s'ajoutent par le CLI ; les jetons ne sont jamais affichés :

```bash
./bin/jazo chat tool list
GITLAB_TOKEN=… ./bin/jazo chat tool add gitlab --url https://gitlab.exemple.fr/api/v4/mcp --auth bearer --token-env GITLAB_TOKEN
./bin/jazo chat tool remove gitlab
```

Un serveur ajouté n'est proposé par défaut qu'aux administrateurs (`platform-admins`). L'option `--groups '*'` l'ouvre à tous les utilisateurs du chat ; il n'existe pas d'accès par équipe (ADR 0008), et `jazo-platform` reste réservé aux administrateurs.

Chaque commande provoque un redémarrage d'Open WebUI par l'opérateur (une minute environ). Le guide [`docs/chat-outils-mcp.md`](docs/chat-outils-mcp.md) détaille les modes d'authentification et les règles de sécurité.

La configuration d'Open WebUI vient de Git à chaque démarrage (`ENABLE_PERSISTENT_CONFIG=False`) : un réglage de configuration changé dans son administration est perdu au redémarrage suivant. Les données (comptes, conversations, réglages par modèle comme le rallumage des outils intégrés, coupés par défaut — ADR 0007) sont en base et restent. Limites connues (une seule connexion, clé lisible par un administrateur d'Open WebUI) : [ADR 0007](docs/adr/0007-interface-chat-open-webui.md) et [ADR 0008](docs/adr/0008-outils-mcp-du-chat.md).

### État de la plateforme

```bash
./bin/jazo status                  # ressources Flux, modèles, locataires et modèles déployés
./bin/jazo status --show-secrets   # affiche en plus le mot de passe admin de Keycloak
./bin/jazo status --cluster autre  # un autre cluster (--name reste accepté mais est obsolète)
```

La section « Locataires » indique le quota, l'usage du mois et « bloqué (quota atteint) » ; « Modèles déployés » la phase, les réplicas et les conflits d'alias. Sur un cluster installé par une version J1 (sans les CRDs `jazo.ai`), ces sections sont signalées indisponibles.

### Vérifier l'installation

```bash
./bin/jazo verify                              # quinze contrôles, verdict en dernière ligne
./bin/jazo verify --report recette.json        # écrit aussi le rapport en JSON
./bin/jazo verify --model <nom> --cluster autre
./bin/jazo verify --full                       # joue aussi l'aller-retour d'un client
```

`jazo verify` joue la recette de la plateforme depuis votre poste : état local, API Kubernetes, Flux, certificats, opérateur, modèles, load balancer (profil `cloud`), certificat TLS, un court appel au modèle, Keycloak, Grafana et sa connexion unique, interface de chat, console, puis la présence de cet appel dans le journal d'audit. Chaque ligne porte `OK`, `AVERT`, `ÉCHEC` ou `IGNORÉ` ; un échec est suivi de sa correction.

```text
OK      api-chat       chat-default a répondu : « Bonjour ! » (2,4 s)
ÉCHEC   grafana        GET https://grafana.exemple.fr/api/health → HTTP 503
        correction : lire « jazo status »
```

La dernière ligne est « Plateforme recevable. » ou « Plateforme non recevable : N contrôle(s) en échec. » ; dans le second cas le code de sortie est 1. Les avertissements (certificat de staging, certificat proche de son expiration, modèle hors service à côté d'un modèle en service) et les contrôles ignorés ne refusent pas la plateforme.

Rien n'est modifié sur la plateforme : la seule trace est l'appel au modèle, que vous retrouvez dans `jazo audit`. La clé d'administration n'apparaît ni à l'écran ni dans le rapport. La vérification dure de quelques secondes à deux minutes (le contrôle `audit` attend l'entrée jusqu'à 90 s) ; `--timeout` (3 min par défaut) la borne.

`--full` joue en plus l'aller-retour d'un client, six contrôles de plus : la commande crée un locataire temporaire `verify-<suffixe>` (quota de 10 000 jetons par mois) et une clé, appelle le modèle avec cette clé, la révoque, vérifie que l'API la refuse, puis supprime le locataire, y compris après un échec ou un Ctrl-C (un second Ctrl-C arrête tout de suite, sans nettoyage). La clé temporaire n'est jamais affichée. Les entrées d'audit de ce locataire restent dans le journal : elles prouvent la recette. Si un locataire `verify-*` reste malgré tout sur la plateforme, la commande le nomme, avec la commande qui le supprime (`jazo tenant delete <nom>`), et la vérification suivante le signale par un avertissement. Avec `--full`, la vérification dure plus longtemps (elle attend l'opérateur à chaque étape) ; `--timeout` vaut alors 6 min par défaut.

### Mise à niveau

```bash
./bin/jazo upgrade             # met le cluster à la version de ce binaire
```

`jazo upgrade` republie l'image de l'opérateur et `platform-core` embarqués dans le binaire, réamorce Flux sur la nouvelle étiquette, attend que toutes les couches aient appliqué la nouvelle révision, puis vérifie que `admin.key` est toujours acceptée (sur un cluster déjà J2a, aucune clé ni aucun locataire n'est modifié). La commande affiche « Révision : <précédente> → <nouvelle> » et la durée ; l'historique est ajouté à `cluster.yaml` (`upgrades`).

- Si la plateforme est déjà à cette version (même digest), elle affiche « plateforme déjà à jour (…) : vérification de la réconciliation… » et se contente d'attendre la réconciliation.
- `--to <version>` n'est accepté que s'il vaut la version du binaire : pour une autre version, téléchargez le CLI correspondant. Autres options : `--timeout 20m`, `--platform-core-dir` (développement), `--cluster`.
- Un binaire plus ancien n'est pas refusé, mais le retour arrière n'est pas garanti (ADR 0002).

**Mettre à niveau un cluster J1.** Un cluster installé avant la couche produit (J1) n'a ni `Tenant` ni `ApiKey`, et son `admin.key` est une clé créée avec la clé maître de LiteLLM. Après la réconciliation, `jazo upgrade` exécute alors l'étape 9 de l'installation : il crée le locataire `default`, attend qu'il soit prêt (90 s au plus, sinon il renvoie aux journaux de l'opérateur), applique l'`ApiKey` `tenant-default/default-admin`, écrit la nouvelle clé dans `admin.key` (« clé J1 remplacée par la clé gérée default-admin ») et révoque l'ancienne clé J1 (alias `default-admin`). **La clé J1 cesse donc de fonctionner** : relisez `admin.key` (ou `jazo status --show-secrets`) après la mise à niveau. Le modèle partagé est aussi **téléchargé à nouveau** : en J1, son cache s'appelait `model-cache` ; Flux supprime cet ancien PVC et l'opérateur crée `qwen2-5-0-5b-model-cache` à sa place. Prévoyez quelques minutes et un accès Internet (`allowInternet: true`) ; sans accès, le modèle reste en échec jusqu'à ce que le fichier soit fourni. Relancer `jazo install` sur un cluster J1 fait la même migration de clé.

### Détruire

Pour supprimer entièrement l'installation locale (cluster, registre et état local) :

```bash
k3d cluster delete jazo && k3d registry delete k3d-jazo-registry
rm -rf ~/.jazo/clusters/jazo
```

k3d peut signaler qu'il n'a pas pu supprimer le réseau `k3d-jazo` (le registre y était encore attaché) : `docker network rm k3d-jazo` le supprime ensuite.

C'est la manière normale de libérer les ports et la mémoire Docker ; une nouvelle installation repart de zéro.

Pour essayer la plateforme pas à pas (parcours, appels des deux API, aide-mémoire des commandes) : [`docs/guide-de-test.md`](docs/guide-de-test.md).

## Développement

```bash
make lint   # golangci-lint
make test   # tests unitaires
make test-operator  # tests de l'opérateur sur envtest (télécharge kube-apiserver et etcd)
make test-integration  # tests avec Docker (push OCI, filtre du collecteur d'audit, règles de coût et d'alerte)
make test-demo  # générateur de trafic de la démo (Python 3 et httpx, sans réseau ; hors de make test, la CI n'installe pas httpx)
make console-check  # console : ESLint, TypeScript, Vitest, puis l'export statique (Node.js de .tools/)
make console-dev    # console sur des faux (http://127.0.0.1:8787), sans cluster
make test-console   # tests de la console dans Chromium contre jazo-api-dev (local, hors CI ; Chromium téléchargé une fois dans .tools/ par make console-browsers)
make e2e    # installation complète sur k3d, interface de chat (SSO, Open WebUI, outil MCP), API et parcours de démonstration de la console dans Chromium, deux locataires, quota, journal d'audit et effacement, vues Grafana, mise à niveau (70 minutes maximum, E2E_TIMEOUT)
```

Le test e2e crée le cluster `jazo-e2e` et ne peut pas coexister avec un cluster `jazo` en cours d'exécution (mêmes ports hôte 8080/8443). `E2E_KEEP=1` conserve le cluster après le test ; en cas d'échec, les diagnostics sont écrits dans `e2e-diag/` (ou `E2E_DIAG_DIR`).

Les décisions d'architecture sont consignées dans [`docs/adr/`](docs/adr/).
