# Guide de test de la plateforme (après J3 et le livrable client)

État décrit : le livrable client « connecté », fusionné dans `main` le 19 novembre 2026 (`d50cf31`, étiquette `v0.3.0`) : `main` à `1825dad` plus la commande `jazo verify` et la chaîne de livraison (`make release`). Les parcours A à I valent aussi pour `1825dad` ; le parcours J et `jazo verify` demandent `main` à `d50cf31` ou après (`make build`). Les commandes, options, cibles `make` et routes de ce guide ont été confrontées au code ce jour-là : aide de chaque commande du CLI, `Makefile`, table des routes et des rôles de `jazo-api`, contrat OpenAPI. Ce guide rassemble les parcours à faire soi-même, la documentation des deux API et un aide-mémoire des commandes. Chaque parcours indique sa durée, son coût et ce qu'on doit voir.

| Parcours | Ce qu'il montre | Durée | Coût |
|---|---|---|---|
| [A. Console sur de fausses données](#a-console-sur-de-fausses-données-sans-cluster) | les six écrans et les trois rôles, sans cluster | 10 min | aucun |
| [B. Plateforme locale](#b-plateforme-locale--installer-démarrer-arrêter) | installation, premier appel | 15 à 20 min | aucun |
| [C. Équipes, clés et quota](#c-équipes-clés-et-quota-au-cli) | cloisonnement et blocage au quota | 10 min | aucun |
| [D. Console sur le cluster](#d-console-sur-le-cluster) | le parcours de la démo, en vrai | 15 min | aucun |
| [E. Rôles](#e-rôles-dans-la-console) | ce qu'un administrateur d'équipe ne voit pas | 10 min | aucun |
| [F. Interface de chat](#f-interface-de-chat) | SSO, correctif du 16 novembre, documents, outil MCP | 10 min | aucun |
| [G. Journal d'audit](#g-journal-daudit-et-effacement) | trace des appels, effacement | 5 min | aucun |
| [H. Vues Grafana et scénario](#h-vues-grafana-et-scénario-de-démo) | les six vues animées, l'alerte de quota | 20 min | aucun |
| [I. Modèles GPU sur le lab](#i-modèles-gpu-sur-le-lab-payant) | vLLM, valeurs par défaut, chat sur GPU | 1 h à 1 h 30 | 3 à 5 € HT |
| [J. Recette comme un client](#j-recette-comme-un-client--archive-et-jazo-verify) | l'archive remise au client, son guide, `jazo verify` | 40 min | aucun |

Ordre conseillé : A (immédiat), puis B à H sur une demi-journée, puis I sur rendez-vous. J se joue à part, cluster de démo arrêté : c'est ce que vivra un client.

## Avant de commencer

- **Le cluster de démo `jazo` est ancien.** Il a été installé le 8 novembre 2026 à la version `c406ae5` (fin de J1) et n'a jamais été mis à niveau : il n'a ni console, ni chat, ni journal d'audit. Deux façons de le mettre à jour :
  - **Réinstaller à neuf (conseillé)** : c'est le chemin que l'e2e vérifie à chaque fusion (première installation en 12 à 13 minutes machine au repos). Tout ce que contient le cluster actuel est perdu.

    ```bash
    k3d cluster delete jazo && k3d registry delete k3d-jazo-registry
    rm -rf ~/.jazo/clusters/jazo
    ./bin/jazo preflight
    ./bin/jazo install --profile local --timeout 30m
    ```

  - **Mettre à niveau** : `k3d cluster start jazo`, puis `./bin/jazo upgrade --timeout 30m`. Le README décrit ce cas (« Mettre à niveau un cluster J1 »), mais il n'existe aucune mesure d'un saut direct de J1 à J3c.
- **Débit.** La première installation télécharge plus de 5,5 Go d'images. À 5 à 6 Mo/s, elle a dépassé 17 minutes deux fois le 16 novembre : d'où `--timeout 30m` (20 minutes par défaut).
- **Mémoire.** Docker dispose de 9,7 Gio, la plateforme en demande 10 à 12 pour la démo ou un second modèle. Fermer les autres conteneurs et le simulateur iOS avant d'installer.
- **`kubectl`.** L'installation peut changer le contexte courant. Vérifier avec `kubectl config current-context` et revenir au contexte habituel (`kubectl config use-context hypercut`). Pour JAZO, toujours passer `--kubeconfig ~/.jazo/clusters/jazo/kubeconfig`.
- **Arrêter après usage** : `k3d cluster stop jazo` (le cluster et ses données restent, la mémoire est rendue). Redémarrer : `k3d cluster start jazo`, puis attendre que `./bin/jazo status` soit vert (quelques minutes).

## A. Console sur de fausses données (sans cluster)

```bash
make console-dev        # Ctrl-C pour arrêter
```

1. Ouvrir `https://127.0.0.1:8788` et accepter une fois le certificat autosigné de l'émetteur factice.
2. Ouvrir `http://127.0.0.1:8787` : la page de connexion propose quatre personnes, sans mot de passe.
3. Avec `admin` (administrateur de la plateforme), parcourir les six écrans : « Vue d'ensemble », « Locataires », « Modèles », « Clés API », « Journal d'audit », « Vues Grafana ».
4. Créer un locataire, créer une clé (la valeur ne s'affiche qu'une fois), révoquer la clé, supprimer le locataire (il faut retaper son nom). Chaque écriture affiche l'encadré « Commande équivalente ».
5. Se déconnecter, puis revenir avec `chef-a` (administrateur de `equipe-a`) : un seul locataire, pas de « Vues Grafana », pas de colonne « Utilisateur final ».
6. Avec `lecteur-a` : lecture seule, ni journal ni vues. Avec `sans-role` : aucun écran de données.

Les données sont fausses et reviennent à l'état initial à chaque lancement. Le journal contient exprès des entrées au contenu hostile (`<script>…`) : elles doivent s'afficher comme du texte.

## B. Plateforme locale : installer, démarrer, arrêter

Après l'installation (voir « Avant de commencer ») :

```bash
./bin/jazo status                      # tout doit être prêt
./bin/jazo verify                      # recette : quinze contrôles, puis « Plateforme recevable. »
KEY=$(cat ~/.jazo/clusters/jazo/admin.key)
curl --cacert ~/.jazo/clusters/jazo/ca.crt -s https://api.127.0.0.1.sslip.io:8443/v1/chat/completions \
  -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -d '{"model":"chat-default","messages":[{"role":"user","content":"Dis bonjour en un mot."}],"max_tokens":16}'
python3 demo/chat.py "Explique en deux phrases ce qu'est un quota."     # réponse en flux (pip install openai)
```

À vérifier :

- `./bin/jazo verify` se termine par « Plateforme recevable. » (code de sortie 0) ; `./bin/jazo verify --full` ajoute six contrôles en créant puis en supprimant une équipe temporaire `verify-…` ; le détail est au [parcours J](#j-recette-comme-un-client--archive-et-jazo-verify) ;
- la réponse JSON contient `choices[0].message.content` et `usage` ;
- sans `max_tokens`, la réponse du modèle local s'arrête au plus tard à 1 024 jetons (`finish_reason: length` si elle y arrive) : c'est la valeur par défaut du catalogue (ADR 0013) ;
- relancer `./bin/jazo install --profile local` ne casse rien et se termine bien plus vite que la première fois.

## C. Équipes, clés et quota (au CLI)

```bash
./bin/jazo tenant create equipe-b --display-name "Équipe B" --token-quota 400 --models chat-default
./bin/jazo key create app --tenant equipe-b          # la clé s'affiche une seule fois
read -rs KEY_B                                       # coller la clé, elle ne s'affiche pas
./bin/jazo tenant list
```

1. Appeler l'API avec `KEY_B` (même `curl` qu'en B) : la réponse arrive.
2. Demander un modèle non autorisé (`"model":"qwen2.5-0.5b-instruct"`) : refus (code 400 ou plus).
3. Répéter l'appel jusqu'à dépasser 400 jetons, attendre jusqu'à 2 minutes : `./bin/jazo tenant list` affiche « oui (quota atteint) » dans la colonne « BLOQUÉ » et la clé est refusée.
4. Relever le quota, puis vérifier que la clé repasse :

   ```bash
   kubectl --kubeconfig ~/.jazo/clusters/jazo/kubeconfig patch tenant equipe-b --type merge -p '{"spec":{"tokenQuotaPerMonth":100000}}'
   ```

5. Révoquer : `./bin/jazo key revoke app --tenant equipe-b`, la clé est refusée.
6. Facultatif, si la mémoire le permet : `./bin/jazo model deploy qwen2.5-0.5b-instruct --tenant equipe-b` (environ 500 Mo à télécharger). Le modèle est servi sous `equipe-b/qwen2.5-0.5b-instruct`, pour cette équipe seulement. Retirer : `./bin/jazo model delete qwen2-5-0-5b --tenant equipe-b`.
7. Nettoyer : `./bin/jazo tenant delete equipe-b` (demande confirmation ; `--yes` pour s'en passer).

## D. Console sur le cluster

Ouvrir `https://console.127.0.0.1.sslip.io:8443`, utilisateur `admin` (mot de passe : `./bin/jazo status --show-secrets`). Sans import de `~/.jazo/clusters/jazo/ca.crt` dans le trousseau, le navigateur avertit sur le certificat, y compris dans le cadre des vues.

1. « Vue d'ensemble » : coût horaire, GPU alloués (simulés en local), jetons par heure.
2. « Locataires » : créer `equipe-c`, « Équipe Achats », quota `100000`, modèle `chat-default`. L'état passe de « En préparation » à « Prêt » en quelques secondes.
3. « Modèles » : le catalogue, l'instance partagée « En service ». Ouvrir « Déployer » sur une entrée GPU, regarder les champs, annuler.
4. « Clés API » : locataire `equipe-c`, créer `achats-web`, copier la valeur. Dans un terminal :

   ```bash
   read -rs JAZO_API_KEY && export JAZO_API_KEY
   python3 demo/chat.py --max-tokens 48 "Propose trois critères de choix d'un fournisseur de papier."
   ```

5. « Journal d'audit » : filtre sur `equipe-c`, « Actualiser » : l'appel est là (clé, modèle, jetons, latence, statut), sans le prompt ni la réponse.
6. « Vues Grafana » : « Santé plateforme » s'affiche dans le cadre, sans nouvelle connexion.
7. Recharger la page : retour par Keycloak sans formulaire. « Se déconnecter » : retour à la page de connexion.
8. Supprimer `equipe-c` depuis la console.

Le déroulé commenté de la démonstration de 15 minutes (`script-demo-j3.md`) fait partie des documents commerciaux gardés hors du dépôt public (ADR 0015). Il n'a pas encore été répété en direct : chronométrage, lisibilité à 125 %, collage de la clé au terminal.

## E. Rôles dans la console

1. Créer `equipe-a` : `./bin/jazo tenant create equipe-a --display-name "Équipe A" --models chat-default`.
2. Dans Keycloak (`https://auth.127.0.0.1.sslip.io:8443`, realm `jazo`), créer l'utilisateur `chef-a` avec un mot de passe et le placer dans le groupe `tenants/equipe-a/equipe-a.admins` (`Groups`, puis l'utilisateur, onglet `Groups`). L'opérateur a créé le groupe avec le locataire.
3. Dans une fenêtre de navigation privée, ouvrir la console avec `chef-a`.

À vérifier : il ne voit que `equipe-a` ; ni « Vues Grafana » ni colonne « Utilisateur final » ; il crée et révoque les clés de son équipe, rien d'autre ; l'adresse d'un autre locataire affiche « Introuvable ». Même essai avec un utilisateur du groupe `tenants/equipe-a/equipe-a.viewers` : lecture seule.

## F. Interface de chat

Ouvrir `https://chat.127.0.0.1.sslip.io:8443`, « Continuer avec JAZO », utilisateur `admin`.

1. **Correctif du 16 novembre.** Choisir `chat.chat-default` et envoyer « Bonjour » : une réponse arrive. Avant le correctif, tout message envoyé depuis la page était refusé par le modèle CPU, à cause des outils intégrés d'Open WebUI ; ils sont désormais coupés par défaut (ADR 0007). Ce point n'a été vérifié que par l'e2e, pas dans un vrai navigateur.
2. **Document.** Déposer un PDF court dans la conversation et poser une question dessus.
3. **Outil MCP.** Activer `jazo-platform` par le bouton des outils et demander « Quels locataires existent ? ». Le petit modèle CPU ne choisit pas toujours l'outil : un échec ici n'est pas un défaut de la plateforme.
4. **Utilisateur ordinaire.** Créer dans Keycloak un utilisateur du realm `jazo` hors de `platform-admins`, se connecter au chat en fenêtre privée : il discute, ne voit pas l'administration, et son adresse e-mail apparaît dans le journal d'audit (colonne « Utilisateur final », administrateur de la plateforme seulement).
5. **Attribution.** `./bin/jazo audit --tenant chat --since 1h` : les messages du chat sont au nom du locataire `chat`.

Commandes des outils : `./bin/jazo chat tool list`, `add`, `remove` (guide [`chat-outils-mcp.md`](chat-outils-mcp.md)). Chacune redémarre Open WebUI, une minute environ.

## G. Journal d'audit et effacement

```bash
./bin/jazo audit                                         # dernière heure, 100 entrées
./bin/jazo audit --tenant equipe-b --since 24h --status failure
./bin/jazo audit --end-user alice@exemple.fr -o json
./bin/jazo audit erasures                                # demandes d'effacement
./bin/jazo audit erase --tenant equipe-b                 # demande de taper le nom du locataire
```

Pour voir un utilisateur final hors du chat, ajouter l'en-tête `x-litellm-customer-id: alice@exemple.fr` à un appel de l'API, puis le chercher avec `--end-user`.

À vérifier : chaque appel de B, C et D a son entrée ; aucun prompt, aucune réponse ; après `audit erase`, les entrées du locataire disparaissent (délai de quelques minutes) et la demande figure dans `audit erasures` et dans la console. Les journaux de dépenses de LiteLLM suivent une autre règle : une purge quotidienne après 35 jours (README, « Locataires, clés et modèles »).

## H. Vues Grafana et scénario de démo

Préparer les deux équipes et leurs clés (jamais commitées, `*.key` est ignoré par Git) :

```bash
./bin/jazo tenant create equipe-a --display-name "Équipe A" --token-quota 3800 --models chat-default
./bin/jazo tenant create equipe-b --display-name "Équipe B" --models chat-default
(umask 077 && ./bin/jazo key create facturation --tenant equipe-a | sed -n 1p > demo/scenarios/equipe-a.key)
(umask 077 && ./bin/jazo key create support --tenant equipe-b | sed -n 1p > demo/scenarios/equipe-b.key)
python3 demo/traffic.py --scenario demo/scenarios/demo.json --tolerate-errors     # 15 minutes
```

Pendant le scénario, ouvrir « Vues Grafana » dans la console (ou `https://grafana.127.0.0.1.sslip.io:8443`, dossier « JAZO ») :

- **Usage métier** : les requêtes par locataire, le quota de l'équipe A qui fond ;
- **Coûts (FinOps)** : coût par locataire, projection mensuelle (GPU simulé en local, il faut la section `cost` de `jazo.yaml` pour des montants non nuls) ;
- **Modèles** : latence et file d'attente pendant la phase « pointe-equipe-a » (5e à 10e minute) ;
- **Conformité et audit** : le journal et les appels en échec ;
- **Santé plateforme** : l'alerte `JazoTenantQuotaNearLimit` apparaît vers la 11e minute ;
- **Capacité GPU** : « métriques simulées (profil local) ».

Après : Ctrl-C, `rm demo/scenarios/*.key`, `./bin/jazo tenant delete equipe-a --yes`, `./bin/jazo tenant delete equipe-b --yes`.

## I. Modèles GPU sur le lab (payant)

Une session crée des ressources facturées dans le projet Scaleway `jazo-lab` : H100 à 0,0478 € HT la minute, soit 3 à 5 € HT pour 1 h à 1 h 30 (la session du 16 novembre a coûté environ 1,9 €). Elle se termine toujours par la destruction du lab et `make lab-verify-empty`.

```bash
make lab-apply && make build
( set -a; . ~/.jazo/lab/app-credentials; set +a; ./bin/jazo preflight --config lab/out/jazo.yaml )
make lab-install                                    # environ 15 minutes
TF_VAR_gpu_node_type=H100-1-80G make lab-gpu-on     # GPU disponible 3 minutes après
./bin/jazo model deploy gpt-oss-20b --cluster jazo-lab
./bin/jazo model list --cluster jazo-lab            # attendre « Running » (2 à 5 minutes)
# pour le voir dans le chat : l'ajouter aux modèles du locataire « chat » (aucune commande jazo ne le fait)
kubectl --kubeconfig "$PWD/lab/out/kubeconfig" patch tenant chat --type json \
  -p '[{"op":"add","path":"/spec/allowedModels/-","value":"gpt-oss-20b"}]'
# … tests …
make lab-destroy && make lab-verify-empty           # doit afficher « Aucune ressource facturable »
```

Adresses : `https://api.lab.jazo-groupe.fr`, `https://console.lab.jazo-groupe.fr`, `https://chat.lab.jazo-groupe.fr`. Les certificats viennent de l'environnement de test de Let's Encrypt : le navigateur avertit (avec curl : `--cacert ~/.jazo/clusters/jazo-lab/ca.crt`). Le correctif `kubectl patch` ci-dessus redémarre Open WebUI, une minute environ ; sa forme exacte n'a pas été rejouée pour ce guide.

À tester, modèle par modèle (un H100 porte `gpt-oss-120b` seul, ou `gpt-oss-20b` avec `qwen2.5-7b-instruct-awq`) :

| Modèle | Longueur par défaut | À observer |
|---|---|---|
| `qwen2.5-7b-instruct-awq` | 2 048 jetons | pas de raisonnement |
| `mistral-small-3.2-24b-instruct` | 4 096 jetons | pas de raisonnement ; une réponse de 4 096 jetons prend près de 2 minutes |
| `gpt-oss-20b` | 8 192 jetons, effort `low` | un paragraphe de 150 mots en 2 à 5 s ; `"reasoning_effort":"high"` dans l'appel le ralentit |
| `gpt-oss-120b` | 8 192 jetons, effort du moteur | juste mais lent : environ 50 s pour un paragraphe de 150 mots |
| `qwen3.8-27b` | 8 192 jetons, effort du moteur | même arbitrage |

1. **Dans le chat** : chaque modèle répond à un message envoyé depuis la page (c'est ce qui échouait le 16 novembre).
2. **À l'API** : un appel sans `max_tokens` renvoie une réponse complète, et `usage.completion_tokens` ne dépasse pas la valeur du tableau.
3. **Décision à prendre** : la lenteur de `gpt-oss-120b` et de `qwen3.8-27b` est-elle acceptable pour un utilisateur du chat ? Sinon, abaisser leur effort par défaut (plus rapide, mais ils se sont trompés sur la question de logique).
4. **Outils intégrés** : dans l'administration d'Open WebUI, les rallumer sur un gros modèle et voir si le chat reste utilisable.

Mesures de référence : [`lab.md`](lab.md), « Valeurs par défaut des modèles GPU », et ADR 0013.

## J. Recette comme un client : archive et `jazo verify`

Ce parcours part de l'archive remise au client, pas du dépôt : c'est la recette du livrable « connecté ». Il a été joué le 18 novembre 2026 sur trois candidats ([compte rendu](client/recette-2026-11.md)) : première installation en 17 minutes sur une machine chargée, `jazo verify --full` recevable en 28 s.

Il installe une seconde plateforme locale, `jazo-recette`, avec ses ports et son registre : le cluster de démo `jazo` n'est pas modifié, mais il doit être arrêté (la mémoire ne suffit pas pour deux).

**1. Construire un candidat.** L'arbre de travail doit être propre (`git status` vide), et une version déjà présente dans `dist/` est refusée : prendre le numéro suivant. `RELEASE_UNSIGNED=1` dispense de la clé de signature et marque la version comme réservée aux tests.

```bash
RELEASE_VERSION=v0.3.0-rc.4 RELEASE_UNSIGNED=1 make release
ls dist/v0.3.0-rc.4/        # quatre archives (darwin et linux, amd64 et arm64) et SHA256SUMS
make build                  # remet les binaires embarqués à la version du dépôt
```

**2. Se mettre à la place du client** : un dossier vide, hors du dépôt, avec l'archive et `SHA256SUMS`.

```bash
mkdir ~/recette-jazo && cd ~/recette-jazo
cp ~/Projects/IAOrchestrator/dist/v0.3.0-rc.4/{jazo-v0.3.0-rc.4-darwin-arm64.tar.gz,SHA256SUMS} .
shasum -a 256 --ignore-missing -c SHA256SUMS       # l'archive doit répondre OK
tar -xzf jazo-v0.3.0-rc.4-darwin-arm64.tar.gz && cd jazo-v0.3.0-rc.4
./jazo version                                      # v0.3.0-rc.4
```

Le dossier contient huit fichiers (sept dans les candidats jusqu'à `rc.4`, construits avant l'ajout d'`openapi.yaml`). À partir d'ici, `LISEZMOI.md` (le guide du client, [`client/guide-installation.md`](client/guide-installation.md) dans le dépôt) est le seul mode d'emploi : le but est de voir s'il suffit.

**3. Installer sans toucher au cluster de démo.** Copier `exemples/jazo.local.yaml` sous le nom `jazo.yaml` et y changer cinq valeurs :

```yaml
name: jazo-recette
ports:
  http: 9080
  https: 9443
registry:
  name: jazo-recette-registry
  port: 5112
```

```bash
./jazo preflight --config jazo.yaml                 # 8 contrôles verts
./jazo install --config jazo.yaml --timeout 30m
./jazo status --cluster jazo-recette
```

**4. Vérifier.**

```bash
./jazo verify --cluster jazo-recette
./jazo verify --cluster jazo-recette --full --report recette.json
```

À vérifier :

- quinze lignes, puis « Plateforme recevable. » et un code de sortie 0 ; en local, le contrôle `load-balancer` est `IGNORÉ` (sans objet hors du profil `cloud`) ;
- avec `--full`, six contrôles de plus (`leftovers`, `tenant-create`, `key-create`, `key-call`, `key-revoke`, `tenant-delete`), soit 21 ; ensuite `./jazo tenant list --cluster jazo-recette` ne montre aucune équipe `verify-…` ;
- `recette.json` reprend le même résultat et ne contient aucune clé : `grep -c 'sk-' recette.json` répond `0` ;
- un contrôle en échec est suivi de sa correction, le verdict devient « Plateforme non recevable », le code de sortie vaut 1 ;
- les adresses sont celles de ce guide avec le port 9443 (`https://console.127.0.0.1.sslip.io:9443`…) ; les commandes `jazo` des autres parcours s'y adressent avec `--cluster jazo-recette`.

**5. Désinstaller**, avec les quatre commandes du guide, aux noms de cette installation :

```bash
k3d cluster delete jazo-recette
k3d registry delete k3d-jazo-recette-registry
docker network rm k3d-jazo-recette
rm -rf ~/.jazo/clusters/jazo-recette
kubectl config use-context hypercut                 # l'installation a pu changer le contexte courant
```

Ce que ce parcours ne montre pas : la signature (un candidat n'est pas signé ; la clé réelle, créée le 19 novembre, ne signe que les versions remises), le profil `cloud` (recette payante, jouée à part le 18 novembre 2026 sur `v0.3.0-rc.4`, voir le [compte rendu](client/recette-2026-11.md)) et les trois autres archives, que personne n'a installées. Le détail est dans [`livrable-reste-a-faire.md`](livrable-reste-a-faire.md).

## Documentation des API

### API des modèles (compatible OpenAI)

- **Adresse** : `https://api.127.0.0.1.sslip.io:8443/v1` (lab : `https://api.lab.jazo-groupe.fr/v1`).
- **Authentification** : `Authorization: Bearer <clé>`, une clé de locataire (`jazo key create`) ou `admin.key`.
- **Client** : tout client OpenAI, avec `base_url` sur cette adresse et la clé ; en local, lui donner `~/.jazo/clusters/jazo/ca.crt` comme autorité.

| Route | Usage |
|---|---|
| `POST /v1/chat/completions` | conversation ; `"stream": true` pour une réponse en flux |
| `GET /v1/models` | modèles que la clé peut appeler |
| `POST /v1/embeddings` | vecteurs, modèle `embed-default` (pour une clé qui y est autorisée) |

- **Noms de modèles** : le nom servi (`qwen2.5-0.5b-instruct`), un alias (`chat-default`), ou `<locataire>/<entrée>` pour un modèle dédié.
- **Valeurs par défaut** : sans `max_tokens`, la longueur du catalogue s'applique ; sans `reasoning_effort`, l'effort du catalogue (ADR 0013). Le raisonnement compte dans `max_tokens`.
- **Utilisateur final** : en-tête `x-litellm-customer-id`, repris dans le journal d'audit.
- **Refus** (code 400 ou plus) : clé inconnue ou révoquée, modèle non autorisé, équipe bloquée par son quota (le message contient « blocked »).

```bash
curl --cacert ~/.jazo/clusters/jazo/ca.crt -s https://api.127.0.0.1.sslip.io:8443/v1/models -H "Authorization: Bearer $KEY"
```

### API d'administration (`jazo-api`)

- **Adresse** : `https://console.127.0.0.1.sslip.io:8443/api/v1`.
- **Contrat OpenAPI 3.1** : [`internal/api/openapi.yaml`](../internal/api/openapi.yaml) dans le dépôt, servi par `GET /api/v1/openapi.yaml`. C'est la référence complète : paramètres, corps, codes d'erreur. Cette route exige elle aussi un jeton ; le même fichier est joint à l'archive remise au client sous le nom `openapi.yaml` (décision d'Ayo du 18 novembre) : le client peut le lire sans se connecter.
- **Authentification** : un jeton d'accès Keycloak du client `jazo-console`, rien d'autre (ni clé d'API, ni cookie). Sans jeton, toute route répond `401`.
- **Rôles** : voir le README, « API d'administration ». Un locataire hors des droits de l'appelant répond `404`.

| Route | Méthodes | Rôle minimal |
|---|---|---|
| `/api/v1/me`, `/version`, `/openapi.yaml` | `GET` | tout utilisateur connecté |
| `/api/v1/tenants` | `GET`, `POST` | lecteur (les siens) ; création : administrateur de la plateforme |
| `/api/v1/tenants/{tenant}` | `GET`, `PATCH`, `DELETE` | lecteur ; écriture : administrateur de la plateforme |
| `/api/v1/catalog` | `GET` | lecteur |
| `/api/v1/models`, `/models/{name}` | `GET`, `POST`, `DELETE` | lecteur ; écriture : administrateur de la plateforme |
| `/api/v1/tenants/{tenant}/models`, `…/{name}` | `GET`, `POST`, `DELETE` | lecteur ; écriture : administrateur de la plateforme |
| `/api/v1/tenants/{tenant}/keys`, `…/{key}` | `GET`, `POST`, `DELETE` | lecteur ; écriture : administrateur du locataire |
| `/api/v1/audit` | `GET` | administrateur du locataire (sans `end_user`) |
| `/api/v1/audit/erasures` | `GET` | administrateur de la plateforme |
| `/api/v1/tenants/{tenant}/metrics` | `GET` | lecteur |
| `/api/v1/metrics/overview` | `GET` | administrateur de la plateforme |

**Essayer l'API sans cluster.** Avec `make console-dev` lancé dans un autre terminal, ce script obtient un jeton de l'émetteur factice (vérifié le 18 novembre 2026) ; `PERSONA` vaut `admin`, `chef-a`, `lecteur-a` ou `sans-role` :

```bash
PERSONA=admin
EP=https://127.0.0.1:8788/realms/jazo/protocol/openid-connect
CB=http://127.0.0.1:8787/auth/callback/
V=$(printf 'v%.0s' $(seq 1 43))
C=$(printf '%s' "$V" | openssl dgst -sha256 -binary | openssl base64 -A | tr '+/' '-_' | tr -d '=')
CODE=$(curl -sk -o /dev/null -D - "$EP/auth" --data-urlencode response_type=code --data-urlencode client_id=jazo-console \
  --data-urlencode redirect_uri=$CB --data-urlencode scope=openid --data-urlencode state=s --data-urlencode code_challenge=$C \
  --data-urlencode code_challenge_method=S256 --data-urlencode persona=$PERSONA | tr -d '\r' | sed -n 's/^[Ll]ocation:.*[?&]code=\([^&]*\).*/\1/p')
TOKEN=$(curl -sk "$EP/token" --data-urlencode grant_type=authorization_code --data-urlencode client_id=jazo-console \
  --data-urlencode code=$CODE --data-urlencode redirect_uri=$CB --data-urlencode code_verifier=$V \
  | python3 -c 'import sys,json; print(json.load(sys.stdin)["access_token"])')
API=http://127.0.0.1:8787/api/v1; AUTH="Authorization: Bearer $TOKEN"; JSON='Content-Type: application/json'

curl -s $API/me -H "$AUTH"
curl -s $API/tenants -H "$AUTH"
curl -s $API/catalog -H "$AUTH"
curl -s "$API/audit?tenant=equipe-a&limit=5" -H "$AUTH"
curl -s $API/metrics/overview -H "$AUTH"
curl -s -X POST $API/tenants -H "$AUTH" -H "$JSON" \
  -d '{"name":"equipe-c","displayName":"Équipe Achats","tokenQuotaPerMonth":100000,"allowedModels":["chat-default"]}'
curl -s -X PATCH $API/tenants/equipe-c -H "$AUTH" -H "$JSON" -d '{"tokenQuotaPerMonth":200000}'
curl -s -X POST $API/tenants/equipe-c/keys -H "$AUTH" -H "$JSON" -d '{"name":"achats-web"}'     # affiche la valeur, une seule fois
curl -s -X DELETE $API/tenants/equipe-c/keys/achats-web -H "$AUTH"
curl -s -X DELETE $API/tenants/equipe-c -H "$AUTH" -H "$JSON" -d '{"confirm":"equipe-c"}'
```

Résultats constatés en rejouant ce script tel quel : tout répond `200`, les deux créations `201` avec la commande `jazo` équivalente (`equivalent.cli`). Par personne :

| Route (`GET`) | `admin` | `chef-a` | `lecteur-a` | `sans-role` |
|---|---|---|---|---|
| `/me` | 200 | 200 | 200 | 200 |
| `/tenants`, `/catalog`, `/models` | 200 | 200 (seulement `equipe-a`) | 200 | 403 |
| `/tenants/equipe-a`, `…/models`, `…/keys`, `…/metrics` | 200 | 200 | 200 | 403 |
| `/tenants/equipe-b` | 200 | 404 | 404 | 403 |
| `/audit?tenant=equipe-a` | 200 | 200, sans `end_user` | 403 | 403 |
| `/audit/erasures`, `/metrics/overview` | 200 | 403 | 403 | 403 |

Sans jeton : `401`. Une suppression de locataire sans le corps `{"confirm":"<nom>"}` répond `400`.

**Sur un cluster.** Keycloak n'accepte pas de connexion par mot de passe en ligne de commande pour ce client. Se connecter à la console, ouvrir les outils de développement du navigateur, onglet réseau, et copier l'en-tête `Authorization` d'une requête vers `/api/v1/`. Le jeton vit 5 minutes. Ce chemin n'a pas été rejoué pour ce guide.

## Aide-mémoire des commandes

| Besoin | Commande |
|---|---|
| Construire le CLI | `make build` |
| Vérifier la machine | `./bin/jazo preflight` |
| Installer, ou réappliquer | `./bin/jazo install --profile local [--config jazo.yaml] [--timeout 30m]` |
| Mettre à niveau | `./bin/jazo upgrade` |
| État, mot de passe `admin` | `./bin/jazo status`, `./bin/jazo status --show-secrets` |
| Recette de la plateforme | `./bin/jazo verify`, `./bin/jazo verify --full --report recette.json` (`--timeout`, 3 minutes par défaut et 6 avec `--full` ; `--model`) |
| Locataires | `./bin/jazo tenant create\|list\|delete` |
| Clés | `./bin/jazo key create\|list\|revoke --tenant <équipe>` |
| Modèles | `./bin/jazo model list\|deploy\|delete` |
| Journal | `./bin/jazo audit`, `audit erase --tenant <équipe>`, `audit erasures` |
| Outils du chat | `./bin/jazo chat tool list\|add\|remove` |
| Autre cluster | ajouter `--cluster jazo-lab` (toutes les commandes, sauf `install` et `preflight`, qui lisent `name` dans `--config`) |
| Démarrer, arrêter le cluster | `k3d cluster start jazo`, `k3d cluster stop jazo` |
| Tout supprimer | `k3d cluster delete jazo && k3d registry delete k3d-jazo-registry && docker network rm k3d-jazo && rm -rf ~/.jazo/clusters/jazo` |
| Regarder le cluster | `kubectl --kubeconfig ~/.jazo/clusters/jazo/kubeconfig get pods -A` |
| Journaux de l'opérateur | `kubectl --kubeconfig ~/.jazo/clusters/jazo/kubeconfig -n jazo-product logs deploy/jazo-operator` |
| Question en flux | `python3 demo/chat.py "…"` |
| Trafic | `python3 demo/traffic.py --rps 0.1 --duration 300`, ou `--scenario demo/scenarios/demo.json` |
| Console sans cluster | `make console-dev` |
| Tests rapides | `make lint`, `make test`, `make console-check`, `make test-console` |
| Tests longs | `make test-integration`, `make e2e` (cluster `jazo` arrêté) |
| Version à remettre | `RELEASE_VERSION=v0.3.0-rc.4 RELEASE_UNSIGNED=1 make release` (candidat non signé, dans `dist/`) ; signée : sans `RELEASE_UNSIGNED`, une fois la clé créée par `make release-key` |
| Chaîne de livraison | `make test-release` (seize contrôles, 1 min 30, arbre de travail propre, jamais en CI) |
| Lab | `make lab-apply`, `lab-install`, `lab-gpu-on`, `lab-gpu-off`, `lab-upgrade`, `lab-destroy`, `lab-verify-empty` |

Adresses locales : API `https://api.127.0.0.1.sslip.io:8443`, console `https://console.127.0.0.1.sslip.io:8443`, chat `https://chat.127.0.0.1.sslip.io:8443`, Grafana `https://grafana.127.0.0.1.sslip.io:8443`, Keycloak `https://auth.127.0.0.1.sslip.io:8443`.

## Ce qui n'est pas un défaut

- Avertissement de certificat tant que `ca.crt` n'est pas importé ; cadre des vues vide pour la même raison (lien « Ouvrir dans Grafana »).
- Recharger la console repasse par Keycloak : le jeton n'est gardé qu'en mémoire.
- Blocage au quota jusqu'à 2 minutes après le dépassement.
- Un nouveau locataire ou une clé met quelques secondes à devenir « Prêt ».
- Le petit modèle CPU répond lentement (0,15 à 0,2 requête par seconde) et mal aux questions difficiles.
- Un réglage changé dans l'administration d'Open WebUI est perdu au redémarrage, sauf les réglages par modèle.
- GPU simulés en local : les vues « Capacité GPU » et « Coûts » n'y montrent pas de vraies mesures.
- « en cours » dans la première table de `jazo status` : un composant que la plateforme revérifie, ce n'est pas une panne ; s'il dure plus de quelques minutes, `jazo verify` tranche.
- `IGNORÉ  load-balancer` dans `jazo verify` en local : ce contrôle ne vaut que pour le profil `cloud`.

## Ce qui reste à décider après les tests

1. Effort de raisonnement par défaut de `gpt-oss-120b` et `qwen3.8-27b` : justesse (aujourd'hui) ou rapidité.
2. Outils intégrés d'Open WebUI : coupés partout (aujourd'hui) ou rallumés sur les gros modèles.
3. Serveurs MCP ajoutés : réservés aux administrateurs (aujourd'hui) ou ouverts à tous par défaut.
4. Session Grafana ouverte depuis la console : une vue laissée ouverte garde la session Keycloak vivante jusqu'à 10 h au lieu de 30 minutes d'inactivité (aujourd'hui, déduit et non mesuré), ou session bornée plus court.
5. Lancement du plan de J4 (durcissement).
6. Livrable client : sauvegarde de la clé de signature (créée le 19 novembre, une seule copie, sur le poste d'Ayo), et valeur par défaut de `tls.mode` en profil `cloud` après `v0.3.0` : `http01` aujourd'hui, alors que sa première installation peut échouer (décisions des 18 et 19 novembre : la `v0.3.0` part avec ce défaut documenté, `dns01` recommandé, et la valeur par défaut inchangée).

Le reste de la dette connue est dans [`j3c-reste-a-faire.md`](j3c-reste-a-faire.md) et, pour le livrable client, dans [`livrable-reste-a-faire.md`](livrable-reste-a-faire.md).
