# Lab Scaleway : installation `cloud` mesurée

Ce document décrit la procédure de bout en bout sur le lab Scaleway (profil `cloud`, jalon J2b) et consigne les mesures de la première installation réelle, le 9 novembre 2026. L'infrastructure (OpenTofu, secrets, coûts unitaires) est décrite dans [`lab/README.md`](../lab/README.md) ; le choix TLS dans l'[ADR 0006](adr/0006-lab-tls-dns01.md).

## Procédure

Prérequis : `make lab-bootstrap` déjà fait une fois (projet `jazo-lab`, trois applications IAM et leurs clés dans `~/.jazo/lab/app-credentials`, `dns-credentials` et `pull-credentials`, bucket d'état ; voir le partage des clés dans [`lab/README.md`](../lab/README.md)), `tofu`, `scw`, `kubectl`, `jq` et un `python3` avec `httpx` (scripts de `demo/`) ; `curl` et `openssl` ne servent plus qu'aux contrôles manuels de ce document.

### En une commande

```sh
make lab-e2e            # LAB_E2E_KEEP=1 pour garder le lab allumé à la fin
```

`scripts/lab-e2e.sh` enchaîne, en chronométrant chaque étape :

1. `make lab-apply` (cluster, 2 nœuds CPU, registre, IP réservée, DNS) ;
2. `make build` ;
3. `./bin/jazo preflight --config lab/out/jazo.yaml` (identifiants de l'application chargés dans un sous-shell) ;
4. `make lab-install` (`jazo install` sur `lab/out/jazo.yaml`) ;
5. `jazo status --cluster jazo-lab` ;
6. `./bin/jazo verify --cluster jazo-lab --full --report <fichier>` : la recette qu'un client joue après son installation. Ses quinze contrôles de lecture couvrent ce que le script vérifiait à la main jusqu'au 18 novembre 2026 (appel chat public avec les racines de staging de `~/.jazo/clusters/jazo-lab/ca.crt`, Grafana, émetteur OIDC de Keycloak, page de connexion SSO, interface de chat, chaîne TLS, `Certificate` prêts, IP réservée du répartiteur, opérateur, modèles en service) et y ajoutent Flux, la console et le journal d'audit ; `--full` joue en plus l'aller-retour d'un client (locataire temporaire `verify-<suffixe>`, clé, appel, révocation, refus, suppression). Chaque contrôle devient une entrée de `checks` dans le rapport (`ok` à faux pour un échec seulement : avertissements et contrôles ignorés passent, par exemple l'avertissement du certificat de staging) ; le rapport de la commande est gardé dans `lab/out/verify.json` (0600). Un contrôle en échec n'arrête pas le parcours : trafic et mise à niveau sont joués, et le script échoue à la fin ;
7. `demo/traffic.py --base-url https://api.lab.jazo-groupe.fr/v1 --duration 60` ;
8. `make lab-upgrade` (`./bin/jazo upgrade --cluster jazo-lab`, attendu : « déjà à jour ») ;
9. rapport `lab/out/report.json` (durées, versions, révision de `platform-core`, image de l'opérateur ; aucun secret, 0600) ;
10. `make lab-destroy` puis `make lab-verify-empty`, en succès comme en échec (`trap`), sauf `LAB_E2E_KEEP=1`. `make lab-destroy` déplace l'état local du cluster dans `~/.jazo/clusters/jazo-lab.destroyed-<horodatage>` : le parcours suivant repart d'un état vide (le script échoue si l'état n'a pas été déplacé).

La clé d'administration n'est jamais affichée : `jazo verify` ne l'affiche pas plus que la clé temporaire de son aller-retour, et le générateur de trafic la reçoit par son environnement.

Cette version du script (étape 6) date du 18 novembre 2026 et n'a pas encore été rejouée sur le lab : les mesures plus bas viennent de la version précédente, dont les contrôles s'appelaient `chat`, `grafana`, `chat-health`, `keycloak-issuer`, `sso-login-page`, `staging-chain`, `certificates`, `lb-ip`, `operator` et `modeldeployment`.

### Pas à pas

```sh
make lab-apply && make build
( set -a; . ~/.jazo/lab/app-credentials; set +a; ./bin/jazo preflight --config lab/out/jazo.yaml )
make lab-install
export KUBECONFIG=$PWD/lab/out/kubeconfig
curl --cacert ~/.jazo/clusters/jazo-lab/ca.crt https://api.lab.jazo-groupe.fr/v1/chat/completions \
  -H "Authorization: Bearer $(cat ~/.jazo/clusters/jazo-lab/admin.key)" -H 'Content-Type: application/json' \
  -d '{"model":"chat-default","messages":[{"role":"user","content":"Dis bonjour en un mot."}],"max_tokens":16}'
./bin/jazo status --cluster jazo-lab
./bin/jazo verify --cluster jazo-lab --full
python3 demo/traffic.py --cluster jazo-lab --base-url https://api.lab.jazo-groupe.fr/v1 --duration 60
make lab-upgrade
make lab-destroy && make lab-verify-empty
```

Le cluster ne reçoit que la clé de tirage (lecture seule du registre) et la clé DNS-01 ; la clé `jazo-lab` (OpenTofu, poussées) reste sur le poste. Les mesures du 9 novembre (premier passage et premier parcours scripté) datent d'avant ce partage des clés (une seule clé copiée dans les trois Secrets) ; le second parcours scripté (« Parcours avec clés séparées ») l'a validé en conditions réelles.

Session GPU (facultative) : `make lab-gpu-on` (pool `L4-1-24G`, 1 nœud) ; en cas de rupture de stock, `TF_VAR_gpu_node_type=H100-1-80G make lab-gpu-on`. Fin de session : `make lab-gpu-off`, ou directement `make lab-destroy`. Procédure complète d'une session GPU (scénario C2) : section « Session GPU » plus bas.

## Mesures du 9 novembre 2026

### Parcours scripté (`make lab-e2e`, lab neuf, état local vide)

Lancé à 17:40 UTC depuis `09c3c03` (arbre de travail modifié par la documentation : version `09c3c03-dirty`, d'où l'étiquette d'artefact `dev-<horodatage>` ; lancer depuis un arbre propre pour une étiquette de commit). Tous les contrôles verts, rapport `lab/out/report.json` :

| Étape | Durée |
|---|---|
| `make lab-apply` (2 nœuds CPU) | 190 s |
| `make build` | 22 s |
| `jazo preflight` | 2 s |
| **`make lab-install` (première installation)** | **754 s (12 min 33 s)**, objectif < 60 min (cible interne < 20 min) atteint |
| appel chat public (HTTP 200) | 1 s |
| Grafana, émetteur Keycloak, page SSO, chaîne de staging | 1 s |
| `jazo status`, certificats, IP du LB, opérateur, `ModelDeployment` `Running` | 1 s |
| `demo/traffic.py` 60 s | 61 s : 30 requêtes, 0 erreur, 2 732 jetons |
| `jazo upgrade` (« déjà à jour ») | 3 s |
| `make lab-destroy` | 90 s |
| `make lab-verify-empty` | vide |
| **total** | **18 min 50 s** (17:40 → 17:59 UTC) |

Dans l'installation : Flux ~30 s, publication des artefacts ~6 s, certificat joker de staging ~3 min après le début de la réconciliation, le reste étant le démarrage de CloudNativePG, Keycloak, LiteLLM, kube-prometheus-stack, de l'opérateur et le téléchargement du modèle (~400 Mo).

### Premier passage manuel (diagnostic)

| Étape | Durée | Résultat |
|---|---|---|
| `make lab-apply` (1 nœud CPU) | 174 s | 9 ressources ; nœud `Ready` à la fin de l'apply |
| `jazo preflight` | < 1 s | 8 contrôles verts (dont registre : jeton `push` pour `nologin`) |
| `make lab-install` n° 1 | 17 min (échec étape 8) | Flux 29 s, artefacts poussés en 6 s, certificat joker émis en ~3 min, LB sur l'IP réservée ; puis Keycloak bloqué (« Insufficient memory ») et téléchargement du modèle impossible (DNS) |
| pool CPU 1 → 2 nœuds (`make lab-apply`) | 77 s | mise à jour en place, 2e nœud `Ready` 26 s après |
| relances n° 2 à 4 | 9 s, 102 s, 101 s | trois défauts corrigés (ci-dessous) |
| relance n° 5 | 2 min 48 s | installation terminée |
| appel chat public | 1,3 s | HTTP 200 |
| `traffic.py` 60 s | 60 s | 30 requêtes, 0 erreur, 2 588 jetons |
| `jazo upgrade` | 2 s | « déjà à jour », révision inchangée |
| `make lab-gpu-on` (L4) | 103 s | **échec : `L4-1-24G` en rupture de stock** (fr-par-1, fr-par-2, pl-waw-2) |
| `make lab-gpu-on` (H100-1-80G) | 93 s | pool créé ; nœud `Ready` à 105 s, `nvidia.com/gpu: 1` allouable à 167 s |
| `make lab-destroy` (nœud GPU + LB présents) | 104 s | 10 ressources détruites du premier coup |
| `make lab-verify-empty` | 10 s | vide |

### Contrôles explicites

| Contrôle | Résultat |
|---|---|
| Registre : `Ping` avec le droit `push` pour `nologin` | OK (préflight « rg.fr-par.scw.cloud/jazo-lab joignable, identifiants acceptés » ; l'échange de jeton demande `repository:jazo-lab/jazo/platform-core:push,pull`) |
| Service d'Envoy trouvé par étiquettes, IP du LB = IP réservée | OK : `envoy-gateway-system/envoy-jazo-gateway-jazo-<hash>`, `LoadBalancer`, `51.159.139.204` = `loadBalancerIP` ; ports 80 seul tant que le secret TLS manque, puis 80 et 443 |
| URL Keycloak / Grafana rendues avec `:443` | `root_url = https://grafana.lab.jazo-groupe.fr:443`, `auth_url = https://auth.lab.jazo-groupe.fr:443/realms/jazo/…` ; `GET /login/generic_oauth` aboutit (200) sur la page de connexion Keycloak. L'émetteur publié par Keycloak est `https://auth.lab.jazo-groupe.fr/realms/jazo` (sans `:443`) : sans effet tant que Grafana ne compare pas l'émetteur ; à surveiller si la validation de l'`id_token` est activée |
| Chaîne Let's Encrypt de staging vs racines embarquées | OK : feuille `*.lab.jazo-groupe.fr` ← « (STAGING) Baloney Bulgur YE2 » ← « (STAGING) Yearning Yucca Root YE » (nouvelle génération Y) ← signature croisée « (STAGING) Bogus Broccoli X2 » ← « (STAGING) Pretend Pear X1 » ; `openssl s_client -CAfile letsencrypt-staging.pem` : `Verify return code: 0`. Aucune racine ajoutée ; si Let's Encrypt retire la signature croisée, ajouter les racines « Yearning Yucca Root YE/YR » de staging au PEM |
| Défis TXT apex + joker | OK : un `Order`, deux `Challenge` sur le même nom `_acme-challenge.lab.jazo-groupe.fr` (joker puis apex : cert-manager les sérialise), certificat émis pour `*.lab.jazo-groupe.fr` et `lab.jazo-groupe.fr` en ~3 min ; enregistrements TXT supprimés ensuite |
| Secret du webhook erroné | non provoqué (coût, temps) ; le diagnostic attendu est celui de la Tâche 3 (« certificat refusé par Let's Encrypt … » sur `errored`/`invalid` avec unauthorized/forbidden) |

Observation : pendant le défi, le webhook Scaleway a ramené le TTL de l'enregistrement `*.lab` de 300 à 60 s ; le `make lab-apply` suivant l'a remis à 300. Sans effet fonctionnel.

### GPU (Review Focus 3)

- Quota accordé (`L4-1-24G`, `H100-1-80G` en fr-par-2), mais **L4 en rupture de stock** le 9 novembre (API `instance server-type list` : `shortage` dans toutes les zones ; `H100-1-80G` et `L40S-1-48G` « scarce » en fr-par-2). Le pool passe en `warning`, le nœud en `creation_error` (« Resource L4-1-24G is out of stock ») et `tofu apply` échoue (« pool … has state warning, wants ready ») ; un nouvel `apply` avec `TF_VAR_gpu_node_type=H100-1-80G` remplace le pool fautif.
- Nœud H100 : `Ready` 105 s après le début de l'apply, `nvidia.com/gpu: 1` allouable 62 s plus tard (167 s). Aucun taint sur le nœud GPU (des pods non GPU peuvent s'y placer ; décision J2c : pas de taint, voir « Points ouverts »).
- Composants installés par Kapsule dans `kube-system` (NVIDIA GPU Operator géré par Scaleway) : `nvidia-gpu-operator-node-feature-discovery-worker` (tous les nœuds), `nvidia-container-toolkit-daemonset`, `nvidia-device-plugin-daemonset`, `gpu-feature-discovery`, `nvidia-dcgm-exporter`, `nvidia-mig-manager`, `nvidia-operator-validator` ; `nvidia-driver-daemonset` à 0 (pilote préinstallé dans l'image : `nvidia.com/gpu.deploy.driver=pre-installed`, pilote 595.91.07, CUDA 13.2), MIG désactivé (`all-disabled`), partage `none`. Kapsule fournit donc déjà un exportateur DCGM ; JAZO garde néanmoins le sien, épinglé (`components/dcgm`, décision R19 : mêmes noms de métriques sur tous les clusters, y compris ceux d'un client), voir « Session GPU ».
- `make lab-destroy` directement avec le nœud GPU et le load balancer d'Envoy sur l'IP réservée : **réussi du premier coup** en 104 s (pools 1 min 16 s, cluster 15 s, IP 0 s, réseau privé 3 s) ; `make lab-verify-empty` : vide (ni LB, ni IP, ni volume). Aucun correctif nécessaire : `delete_additional_resources = true` supprime le LB avec le cluster avant la libération de l'IP (dépendance `cluster → IP`).

## Parcours avec clés séparées (9 novembre 2026, 19:18 UTC)

Second `make lab-e2e`, depuis `b6475e9` (arbre propre : étiquette d'artefact `b6475e9`), lab neuf, état local vide, sans GPU, lancé avec `LAB_E2E_KEEP=1` pour les contrôles explicites ci-dessous, puis `make lab-destroy && make lab-verify-empty` à la main. Tous les contrôles du script verts (rapport `lab/out/report.json`) :

| Étape | Durée |
|---|---|
| `make lab-apply` (2 nœuds CPU) | 198 s |
| `make build` | 2 s |
| `jazo preflight` | 4 s |
| **`make lab-install`** | **668 s (11 min 8 s)**, < 60 min ; Flux prêt en 32 s, défi DNS-01 validé à 5 min 54 s de l'étape 8 |
| appel chat public (HTTP 200, « Bonjour! ») | 1 s |
| Grafana, émetteur Keycloak, page SSO, chaîne de staging | 1 s |
| `jazo status`, certificats, IP du LB, opérateur, `ModelDeployment` `Running` | 1 s |
| `demo/traffic.py` 60 s | 61 s : 30 requêtes, 0 erreur, 2 636 jetons |
| `jazo upgrade` (« déjà à jour ») | 7 s |
| **total du script (sans destruction)** | **944 s (15 min 44 s)** |
| `make lab-destroy` | 96 s (9 ressources) ; état local déplacé dans `jazo-lab.destroyed-20261109-203607` |
| `make lab-verify-empty` | vide (3 applications IAM et bucket d'état attendus) |

Contrôles explicites du partage des clés (empreintes SHA-1 tronquées des clés secrètes comparées, aucune valeur affichée) :

| Contrôle | Résultat |
|---|---|
| `OCIRepository flux-system/jazo-platform-core` | `Ready=True` (`Succeeded`), `oci://rg.fr-par.scw.cloud/jazo-lab/jazo/platform-core`, révision `b6475e9@sha256:a674ac08…`, `secretRef: jazo-registry` |
| Secrets `jazo-registry` (`flux-system`, `jazo-product`) | utilisateur `nologin`, mot de passe = clé de `pull-credentials` (`jazo-lab-pull`, `ContainerRegistryReadOnly`) ; différent de la clé `app-credentials` |
| Opérateur | `jazo-operator` `Running`, prêt, 0 redémarrage, image `rg.fr-par.scw.cloud/jazo-lab/jazo/operator:b6475e9` tirée (`imageID` `…@sha256:6c8b6c25…`) avec `imagePullSecrets: jazo-registry` ; aucun événement `ImagePullBackOff`/`Failed` |
| `Certificate jazo-gateway/jazo-wildcard` | `Ready=True`, `*.lab.jazo-groupe.fr` + `lab.jazo-groupe.fr`, `ClusterIssuer letsencrypt-staging`, solveur DNS-01 webhook `acme.scaleway.com` ; `Order` `valid` |
| Secret `cert-manager/scaleway-dns` | clé de `dns-credentials` (`jazo-lab-dns`, `DomainsDNSFullAccess` seul) ; différente des deux autres |
| Service d'Envoy | `envoy-gateway-system/envoy-jazo-gateway-jazo-<hash>`, `LoadBalancer`, `loadBalancerSourceRanges: ["0.0.0.0/0"]`, IP `78.232.3.47` = `loadBalancerIP` réservée ; annotation `scw-loadbalancer-zone: fr-par-2` (`loadBalancerZone` de `jazo.yaml`) |

Bilan : le cluster fonctionne de bout en bout sans la clé `jazo-lab` (OpenTofu, poussées), qui n'a servi que sur le poste (apply, préflight, poussée des artefacts, upgrade). Restreindre les sources à une `/32` reste à valider en conditions réelles.

## Défauts trouvés et correctifs

| # | Symptôme | Cause | Correctif |
|---|---|---|---|
| 1 | Pod d'import du realm Keycloak `Pending`, « Insufficient memory » | un `POP2-2C-8G` offre 6,15 Gio allouables ; demandes à 82 % avant Keycloak (1 700 Mi) et son import de realm (1 700 Mi) | `cpu_pool_size = 2` (commit `76107f6`) |
| 2 | `fetch-model` : « Could not resolve host: huggingface.co » | la NetworkPolicy `<modèle>-download` (créée avec `allowInternet: true`) isole la sortie du pod sur 443/80 : DNS bloqué ; en local `allowInternet` est faux, d'où un défaut invisible | règle UDP/TCP 53 vers `kube-system` (commit `6585529`) |
| 3 | Relance : « .spec.ref.tag: expected string » | version `6585529` faite de chiffres, rendue en entier YAML dans l'`OCIRepository` | étiquette entre guillemets (commit `da5d69b`) |
| 4 | `fetch-model` : « curl: (23) client returned ERROR on write » | `curlimages/curl` tourne en uid 100 ; le volume bloc Scaleway est à root (en k3d, `local-path` est en 0777) | `fsGroup: 101`, `OnRootMismatch` sur le pod du modèle (commit `3588efe`) |
| 5 | Relance arrêtée sur l'ancienne erreur du pod de modèle | le délai de grâce de 90 s partait du début de l'étape 8, avant que Flux ait déployé le nouvel opérateur | délai compté à partir de `product-operator` `Ready` sur la révision publiée (commit `09c3c03`) |

Chaque correctif a son test (`make test`, `make test-operator`, `go test -tags lab ./test/lab/`).

## Mise à niveau J2b → J2d (11 novembre 2026)

Rejeu de la mise à niveau d'un cluster J2b vers J2d sur le lab, avant la démo.

### Procédure

```sh
# 1. Binaire J2b dans une copie de travail séparée (le dépôt reste sur main)
git worktree add --detach ../jazo-j2b 624366c && (cd ../jazo-j2b && make build)
# 2. Lab et installation de J2b avec le binaire J2b
make lab-apply
( set -a; . ~/.jazo/lab/app-credentials; set +a; ../jazo-j2b/bin/jazo install --config lab/out/jazo.yaml )
# 3. Mise à niveau vers J2d avec le binaire de main
make build && make lab-upgrade
# 4. Contrôles (chat, SSO, clé du chat, embeddings), puis destruction
curl --cacert ~/.jazo/clusters/jazo-lab/ca.crt https://chat.lab.jazo-groupe.fr/health
make lab-destroy && make lab-verify-empty
git worktree remove ../jazo-j2b
```

### Résultats

| Étape | Durée |
|---|---|
| `make lab-apply` (disques CPU de 50 Go) | 2 min 48 s |
| Installation J2b (`624366c`) | 12 min 56 s |
| `jazo upgrade` vers J2d (`6c64d67`) | 8 min 20 s |

Après la mise à niveau : locataire `chat` créé et `embed-default` ajouté à `default` par l'étape « Locataires default et chat » ; clé `chat` exportée dans `jazo-chat` environ 30 s après la fin de `jazo upgrade`, puis redémarrage d'Open WebUI ; `https://chat.lab.jazo-groupe.fr/health` 200 ; redirection OIDC vers Keycloak acceptée (`redirect_uri` `https://chat.lab.jazo-groupe.fr:443/oauth/oidc/callback`) ; complétion par la clé du chat avec l'en-tête `x-litellm-customer-id` ; embeddings de dimension 1 024 ; `jazo chat tool list` montre `jazo-platform` (jeton « défini », réservé à `platform-admins`) ; aucun nœud en `DiskPressure`, aucune éviction.

### Défaut trouvé : disque des nœuds CPU

Premier essai avec le disque système par défaut des `POP2-2C-8G` (~16 Go allouables en stockage éphémère) : après la mise à niveau, les deux nœuds passent en `DiskPressure` et évincent Keycloak, LiteLLM, les bases CNPG et Open WebUI (image de 1,65 Go, modèle d'embeddings, seconde base) ; Open WebUI boucle sur « Connection refused » vers `openwebui-db-rw`. Correctif : `root_volume_size_in_gb = var.cpu_root_volume_size_gb` sur le pool CPU (défaut 50 Go, ~42 Go allouables). Le navigateur affiche `ERR_SSL_PROTOCOL_ERROR` sur `chat.lab.jazo-groupe.fr` tant que le cluster est en J2b (pas d'écouteur `chat`), puis un avertissement de certificat (racines Let's Encrypt de staging) une fois en J2d.

## Session GPU (J2c, scénario C2)

Une session GPU est facturée à l'heure : elle est courte, préparée, et le lab est détruit à la fin. Budget de J2c : au plus 15 h de L4 (≈ 12 €) et 2 h de H100 (≈ 6 €), soit environ 18 € ; tarifs approximatifs, à relire dans la grille Scaleway.

| Pool | Prix approximatif | Usage |
|---|---|---|
| `L4-1-24G` | ≈ 0,80 €/h | scénario C2 (deux demi-parts de 12 Go) |
| `H100-1-80G` | ≈ 3 €/h | repli en cas de rupture de stock L4 (`TF_VAR_gpu_node_type=H100-1-80G`) |

Procédure :

1. **Avant d'allumer** : tout ce qui se règle sans GPU est fait (`make lint test kustomize-check`, `go test ./test/policy/...`), le binaire est construit **depuis le commit à installer** (`make build`, puis `./bin/jazo version` : `platform-core` est embarqué dans le binaire et `make lab-install` ne le reconstruit pas) et `demo/c2/scenario.sh --dry-run` s'exécute sans erreur.
2. **Lab de base** : `make lab-apply && make lab-install` (ou `make lab-e2e` avec `LAB_E2E_KEEP=1`), puis `./bin/jazo preflight --config lab/out/jazo.yaml` : la ligne `gpu` est un avertissement (« aucun nœud GPU : les modèles vLLM resteront en attente »), jamais un échec, tant que le pool est éteint.
3. **Allumage** : `make lab-gpu-on` (L4 ; `TF_VAR_gpu_node_type=H100-1-80G make lab-gpu-on` en rupture de stock). Le nœud est prêt et `nvidia.com/gpu` allouable environ 2 min 30 s après la commande (11 novembre : demandé à 21:23:49, pool appliqué à 21:25:02, contrôle « nœud GPU prêt » du scénario passé à 21:26:26). Vérifier : `./bin/jazo status --cluster jazo-lab` affiche « GPU : 1 nœud(s) GPU » et les files KAI. **Le compteur tourne à partir de cet instant.**
4. **Scénario** : `demo/c2/scenario.sh` (voir [`demo/c2/README.md`](../demo/c2/README.md)) ; durée mesurée 10 à 13 min (11 novembre ; le tirage de l'image vLLM de 9,2 Go sur un nœud neuf et le chargement du modèle dominent). Les mesures sont dans `demo/c2/out/measures-<horodatage>.tsv`.
5. **Extinction** : `make lab-gpu-off` dès la fin des mesures, même si le scénario a échoué ; vérifier qu'aucun nœud GPU ne reste (`kubectl get nodes -l nvidia.com/gpu.present=true`).
6. **Destruction** : `make lab-destroy && make lab-verify-empty`. Le lab est détruit après chaque session (le pool éteint coûte peu, le reste coûte en continu).
7. **Coût** : relever la durée allumée du pool GPU (de l'étape 3 à l'étape 5) × le tarif horaire, et l'ajouter à « Coûts constatés » ci-dessous.

Points à vérifier pendant la session :

- **Reconnaissance de la mémoire GPU** (avant de déployer) : lire le label `nvidia.com/gpu.memory` du nœud (`kubectl get nodes -l nvidia.com/gpu.present=true -o jsonpath='{.items[0].metadata.labels.nvidia\.com/gpu\.memory}'`) et comparer `label × fraction × 0,9` (en Gio) au `minGpuMemoryGiB` de l'entrée du catalogue : sur un L4, 23034 Mio × 0,5 × 0,9 ≈ 10,1 Gio pour 10 Gio requis, soit une marge de 1,2 % ; un label un peu plus bas fait refuser le déploiement (`InsufficientGPUMemory`).
- **Deux exportateurs DCGM** : Kapsule installe `nvidia-dcgm-exporter` dans `kube-system` et JAZO le sien (`gpu-metrics`, `jazo-monitoring`) ; le nôtre tourne avec `runtimeClassName: nvidia` et sans les champs `DCGM_FI_PROF_*` (`1/1 Running`, sans redémarrage au relevé du 11 novembre) ; vérifier que les pods des deux sont en `Running`. S'il boucle en erreur, repli : suspendre la Kustomization `gpu-metrics` (`flux suspend kustomization gpu-metrics -n flux-system`) et consigner l'écart.
- **Échec du scénario** : les diagnostics sont dans `demo/c2/out/diag-<horodatage>/` avant le nettoyage ; `C2_KEEP_ON_FAILURE=1` conserve les locataires pour les examiner (le script affiche alors les commandes de suppression, à lancer ensuite).

Si le scénario est interrompu (Ctrl-C), il supprime ses deux locataires (`equipe-a`, `equipe-b`) avant de sortir ; l'extinction du pool reste à faire à la main.

## Vérification J3a (14 novembre 2026)

Contrôle sur de vrais GPU des vues, alertes, du journal d'audit et du cloisonnement de J3a (Tâche 8 du plan J3a), branche `j3a-observability` à `8c52586`. Lab créé à 02:34 UTC, détruit à 04:23 UTC, `make lab-verify-empty` vide.

### Déroulé

| Étape | Mesure |
|---|---|
| Installation de J2c depuis `main` (`7107c39`) | 14 min 42 s |
| `make lab-upgrade` vers `8c52586` | 4 min 22 s ; Secret du jeton d'audit créé avant le pod LiteLLM, aucun redémarrage |
| `make lab-install` avec le `jazo.yaml` de J3a (bloc `cost`) | 25 s ; `COST_GPU_HOUR` 0,79 et `COST_API_REFERENCE_PER_MTOK` 0,75 (ils valaient 0 après la seule mise à niveau) |
| Continuité (remplacement) : `rollout restart` de LiteLLM sous 1 requête par seconde | 114 appels réussis, 0 erreur |
| `make lab-gpu-on` (L4) | demandé à 03:01:54, pool appliqué à 03:04:29, GPU allouable vers 03:05 |
| Deux `qwen2.5-7b-instruct-awq` à 0,5 GPU (`equipe-a`, `equipe-b`) | déployés à 03:05:13, tous deux `Running` à 03:14:44 (9 min 31 s) |
| Scénario `demo/traffic.py --scenario` (10 min) | 03:15:07 → 03:25:03 : 906 requêtes, 906 réussies, 0 erreur, 0 sautée, 78 029 jetons ; latence p50 ≈ 2,7 à 3,2 s, p95 ≈ 4,8 s ; 172 jetons par seconde sur un modèle à la pointe |
| `make lab-gpu-off` | demandé à 03:25:41, pool détruit à 03:27:06 : **25 min de L4** |

La continuité pendant la mise à niveau elle-même n'est pas mesurée : le trafic lancé à ce moment-là partait sans `--base-url` vers l'adresse locale (`traffic.py --cluster` ne déduit pas l'adresse de l'API).

### Résultats

- **Capacité GPU** : source réelle (exportateur DCGM de JAZO, `modelName="NVIDIA L4"`, aucun `DCGM_*` venu de l'exportateur de Kapsule), utilisation à 1 et mémoire à 19,3 Go (0,81) à la pointe.
- **KAI** : cibles `kai-scheduler` et `kai-queue-controller` actives ; `kai_queue_allocated_gpus` : 7 files, `jazo` à 1, `tenant-equipe-a` et `tenant-equipe-b` à 0,5 ; aucune préemption.
- **Coûts** : 0,5 GPU réservé et 0,395 €/h par locataire, somme 0,79 €/h ; 0,079 € imputés à chacun pour 12 min de modèle `Running`, alors que le L4 a été payé 25 min (le GPU allumé mais non réservé n'est pas dans la vue) ; 12 à 53 € par million de jetons à cette charge, pour une référence à 0,75 €.
- **Alertes** : aucune règle en erreur ; `JazoTenantQuotaNearLimit` déclenchée pour `equipe-a` (80,4 % d'un quota de 65 000 jetons) ; `JazoGPUSaturated` en attente à la pointe (30 min non attendues).
- **Journal d'audit** : 987 entrées reçues, 987 écrites, aucun export en échec ; `jazo audit` : 607 entrées pour `equipe-a`, 301 pour `equipe-b`, statut `success`, utilisateurs finaux fictifs en `example.org`.
- **Effacement** (`jazo audit erase --tenant equipe-b`, 03:25:30) : consultations vides au bout d'environ 4 min 50 s, `equipe-a` (607) et `default` (114) intacts. Demande traitée à 03:50:20 **sans rien retirer du disque** : les 301 entrées, encore en mémoire de l'ingesteur de Loki, n'ont été écrites qu'à 03:55:08 et la passe de rétention de 04:05:20 ne les a pas touchées. Seconde demande à 04:07:22 : bloc supprimé en entier à 04:20:20. Troisième demande à 04:08:12 suivie d'un `POST /flush` (204) : les 6 entrées écrites 16 s plus tôt sont supprimées à 04:20:20. Défaut et correctif : [`j3a-reste-a-faire.md`](j3a-reste-a-faire.md), « Délais de l'effacement ».
- **Cloisonnement (Cilium)** : depuis un pod ordinaire (`curlimages/curl:8.11.0`) de `jazo-monitoring` et de `tenant-equipe-a`, aucune connexion à Loki (3100) ni au collecteur (8088) ; Prometheus (9090) joignable depuis son seul espace de noms. Par le mandataire de sources de Grafana, sur la source provisionnée `jazo-loki` : lecture de Loki 200, écriture et suppression 403 (« non allow-listed POSTs not allowed on proxied loki datasource »). Les six vues de JAZO sont provisionnées.
- **Séries de LiteLLM** (617) : aucun label ni valeur portant un utilisateur, une adresse e-mail ou une adresse IP.
- **Mémoire** : collecteur 74 → 115 Mio, Loki 85 → 124 Mio, pod Grafana 596 à 700 Mio, LiteLLM 724 à 759 Mio, Prometheus 543 Mio ; aucun redémarrage.

## Modèles récents du catalogue (14 novembre 2026)

Essai des quatre entrées ajoutées au catalogue après J3a (`gpt-oss-20b`, `gpt-oss-120b`, `qwen3.8-27b`, `mistral-small-3.2-24b-instruct`), branche `models-performant-catalogue`. Lab créé à 19:47 UTC, détruit à 21:17 UTC, `make lab-verify-empty` vide. Chaque modèle est déployé seul en instance partagée (`jazo model deploy <entrée> --shared`, un GPU entier), appelé par la passerelle (`https://api.lab.jazo-groupe.fr/v1/chat/completions`, clé d'administration), puis supprimé.

### Déroulé

| Étape | Mesure |
|---|---|
| `make lab-install` depuis la branche (`697f53e`) | 14 min 58 s |
| `make lab-gpu-on` (L4) | demandé à 20:05:15, pool appliqué à 20:06:26, GPU allouable à 20:08:01 |
| `gpt-oss-20b`, premier essai | `Failed` après 316 s : « No space left on device » sur le cache de 20 Gi (poids téléchargés deux fois, voir « Défauts » ci-dessous) |
| `make lab-upgrade` vers `dc6e6ce` | 2 min 42 s |
| `gpt-oss-20b`, second essai | `Running` en 123 s |
| Remplacement du L4 par un H100 (`LAB_GPU_TYPE`) | demandé à 20:30:00, pool appliqué à 20:33:13, GPU allouable à 20:34:00 (`NVIDIA H100 PCIe`, 81 559 Mio) : **25 min de L4** |
| `mistral-small-3.2-24b-instruct` | `Running` en 286 s (tirage de l'image vLLM sur le nouveau nœud compris) |
| `qwen3.8-27b`, premier essai | `Failed` après 411 s : « max_num_seqs (1024) exceeds available Mamba cache blocks (325) » |
| `gpt-oss-120b` | `Running` en 221 s |
| `make lab-upgrade` avec `maxNumSeqs: 64` | 2 min 45 s ; `qwen3.8-27b` de nouveau `Failed` (413 s), `--max-num-seqs` absent des arguments : l'opérateur était resté sur l'ancien catalogue |
| `make lab-upgrade` avec la ConfigMap du catalogue à empreinte | 2 min 38 s ; opérateur redémarré sur `jazo-catalog-574gb9c27h`, ancienne ConfigMap retirée |
| `qwen3.8-27b`, troisième essai | `Running` en 175 s, `--max-num-seqs 64` rendu |
| `make lab-gpu-off` | demandé à 21:14:34, pool détruit à 21:15:59 : **43 min de H100** |

### Résultats

| Entrée | GPU | Mémoire GPU occupée | Poids chargés | Cache KV (jetons, contextes de 32 768 en parallèle) | Volume de cache | 8 appels en parallèle |
|---|---|---|---|---|---|---|
| `gpt-oss-20b` | L4 | 19 650 / 23 034 Mio | 13,8 Gio | 4,03 Gio (156 076 ; 4,76) | 13 Go sur 20 | 5 600 jetons en 21,6 s (~259 jetons/s), 0 erreur |
| `mistral-small-3.2-24b-instruct` | H100 | 71 385 / 81 559 Mio | 44,76 Gio | 22,79 Gio (149 376 ; 4,56) | 45 Go sur 55 | 1 914 jetons en 7,3 s (~262 jetons/s), 0 erreur |
| `gpt-oss-120b` | H100 | 72 799 / 81 559 Mio | 61,43 Gio | 6,79 Gio (131 497 ; 4,01) | 61 Go sur 70 | 5 600 jetons en 7,3 s (~767 jetons/s), 0 erreur |
| `qwen3.8-27b` | H100 | 71 547 / 81 559 Mio | 51,01 Gio | 17,69 Gio (251 904 ; 7,69) | 52 Go sur 60 (59 utiles) | 5 600 jetons en 23,4 s (~240 jetons/s), 0 erreur |

- **Réponses** : les quatre modèles répondent « 391 » à « Combien font 17 × 23 ? » et en français à une question sur le RGPD à l'hôpital, par la passerelle (HTTP 200).
- **Raisonnement** : pour `gpt-oss-20b`, `gpt-oss-120b` et `qwen3.8-27b`, le raisonnement sort de la réponse : champ `reasoning` dans la réponse de vLLM, `reasoning_content` à la passerelle, jetons comptés dans `completion_tokens_details.reasoning_tokens`. vLLM journalise pour `gpt-oss` « Auto-initialization of reasoning token IDs failed », sans effet constaté.
- **Le raisonnement consomme `max_tokens`** : dans les 8 appels en parallèle (« Rédige un paragraphe de 150 mots… », `max_tokens` 700), les trois modèles à raisonnement ont dépensé les 700 jetons à raisonner (ils comptent les mots un par un) et renvoyé une réponse vide, `finish_reason: length` ; `qwen3.8-27b` a fait de même sur la question du RGPD avec `max_tokens` 900. Les débits du tableau mesurent donc la génération, pas des réponses utiles ; Mistral Small, sans raisonnement, a répondu aux 8 appels.
- **Débit à un seul appel** : `qwen3.8-27b` ~30 jetons/s (journal de vLLM) ; non relevé pour les autres.

### Défauts trouvés et correctifs

- **Poids téléchargés deux fois** (`gpt-oss-20b`) : avec une révision épinglée, vLLM `v0.32.0` ne restreint pas le téléchargement aux fichiers de l'index safetensors, et son motif d'exclusion par défaut (`original/**/*`) laisse passer `original/model.safetensors` (13,8 Go). Correctif : `--ignore-patterns original/*` pour toutes les entrées `vllm` (commit `dc6e6ce`).
- **`qwen3.8-27b` ne démarre pas avec le défaut de vLLM** : 1 024 séquences en parallèle demandées, 325 blocs d'état disponibles sur un H100. Correctif : champ `maxNumSeqs` du catalogue, 64 pour cette entrée (commit `1d3f28d`).
- **Catalogue modifié ignoré après une mise à niveau** : le Deployment de l'opérateur a été appliqué à 20:55:18, la ConfigMap du catalogue à 20:56:54 ; l'opérateur, qui lit le catalogue une fois au démarrage, est resté sur l'ancien. Correctif : nom de ConfigMap à empreinte de contenu (commit `8bb180a`), vérifié par la mise à niveau suivante.

## Vérification J3c (nuit du 15 au 16 novembre 2026)

Contrôle de la console sur le profil `cloud`, `main` à `12dcec4`, cluster CPU seul (deux `POP2-2C-8G`, aucun GPU). Lab créé à 23:35 UTC, détruit à 00:05 UTC, `make lab-verify-empty` vide.

### Déroulé

| Étape | Mesure |
|---|---|
| `LAB_E2E_KEEP=1 make lab-e2e` (lab neuf, installation de `main`) | terminé en 19 min, tous les contrôles verts ; installation en 833 s ; trafic : 30 appels réussis, 0 erreur ; mise à niveau : « déjà à jour » |
| En-têtes publics (`curl` avec l'AC du lab) | console : `Cache-Control: no-store` sur `/` et sur `/console-config.json`, CSP avec `frame-ancestors 'none'` et `frame-src` limité à Grafana et à Keycloak ; Grafana : `Content-Security-Policy: frame-ancestors https://console.lab.jazo-groupe.fr` sur `/login` et `/api/health` |
| Client Keycloak `jazo-console` (API d'administration) | `redirectUris` : `https://console.lab.jazo-groupe.fr/auth/callback/` ; `webOrigins` : `https://console.lab.jazo-groupe.fr` ; `post.logout.redirect.uris` : `https://console.lab.jazo-groupe.fr/` |
| Parcours `console/e2e-cluster/demo.spec.ts`, premier passage | arrêté à l'écran des vues, sur un défaut du test (voir « Défaut trouvé ») |
| Fin de la session Grafana (contrôle temporaire, non versionné) | vue « Coûts (FinOps) » chargée dans le cadre (`/api/user` : 200) ; après « Se déconnecter » dans la console, `/api/user` répond 200 jusqu'à 273 s et 401 à 303 s |
| Parcours `demo.spec.ts`, second passage, test corrigé | 2 tests verts en 44,6 s : démonstration complète de l'administrateur de la plateforme (41,3 s, instance dédiée `qwen-demo` comprise) et cloisonnement de l'administrateur de `equipe-e2e` (1,9 s) |
| Défaut de `max_tokens` par modèle dans LiteLLM `1.108.2` (entrée temporaire à `litellm_params.max_tokens: 5` sur le modèle CPU, supprimée ensuite) | sans `max_tokens` : 5 jetons, `finish_reason: length` ; avec `max_tokens: 40` : 14 jetons, `stop` ; avec `max_completion_tokens: 40` : 40 jetons, `length` |

Le parcours s'est connecté par la page de Keycloak avec deux comptes de test créés pour la session par l'API d'administration (un dans `platform-admins`, un administrateur de `equipe-e2e`) et supprimés à la fin. Chromium sans interface, erreurs de certificat ignorées : le lab émet ses certificats par l'environnement de staging de Let's Encrypt.

### Résultats

- **Connexion de la console sur le profil `cloud`** : vérifiée sur le port 443, avec PKCE, retour sur `/auth/callback/` et déconnexion par Keycloak. Les adresses publiques de `/console-config.json` portent le port (`https://auth.lab.jazo-groupe.fr:443/realms/jazo`, `https://grafana.lab.jazo-groupe.fr:443/`).
- **Vues Grafana dans le cadre** : la vue s'affiche sans seconde connexion, la fenêtre de la console n'est pas naviguée.
- **Fin de la session Grafana** : refusée au plus 5 minutes après la fin de la session Keycloak (mesuré : entre 273 et 303 s), comme le prévoit `use_refresh_token: true`.
- **Défaut de longueur de réponse par modèle** : une valeur posée dans `litellm_params` s'applique quand le client ne demande rien, et la valeur du client l'emporte (`max_tokens` comme `max_completion_tokens`). C'est le mécanisme retenu pour le champ de catalogue à venir.
- **Non vérifié pendant cette session** : `kcadm update --merge` sur `post.logout.redirect.uris` (la mise à niveau n'avait rien à appliquer) ; la chaîne de production de Let's Encrypt ; un navigateur avec fenêtre.

### Défaut trouvé

- **Le parcours comparait l'adresse du cadre caractère par caractère** : il attendait `https://grafana.lab.jazo-groupe.fr/d/jazo-costs?kiosk`, la console affiche `https://grafana.lab.jazo-groupe.fr:443/d/jazo-costs?kiosk` (même page, port écrit). L'e2e local ne le voyait pas : ses adresses n'écrivent pas de port par défaut. Correctif : comparaison des adresses analysées, dans `demo.spec.ts`. Rien ne change dans le produit.

## Valeurs par défaut des modèles GPU (16 novembre 2026)

Mesure, sur un H100, de la longueur de réponse et de l'effort de raisonnement à donner par défaut à chaque modèle GPU du catalogue (ADR 0013), `main` à `d3182d0` installé avec un catalogue provisoire (valeurs d'essai sur les entrées GPU). Lab créé à 12:55 UTC, détruit à 13:58 UTC, `make lab-verify-empty` vide ; H100 allumé de 13:22 à 13:56 UTC (34 min).

### Déroulé

| Étape | Mesure |
|---|---|
| `make lab-apply` | 2 min 58 s |
| `make lab-install` (lab neuf, CPU seul) | 15 min 11 s |
| `TF_VAR_gpu_node_type=H100-1-80G make lab-gpu-on` | 2 min 17 s ; `nvidia.com/gpu: 1` allouable 3 min 14 s après la commande, mémoire reconnue 81 559 Mio |
| `qwen3.8-27b` | `Running` 5 min 9 s après son déploiement ; mesures en 5 min 31 s |
| `gpt-oss-120b` | `Running` en 3 min 45 s ; mesures en 3 min 48 s |
| `gpt-oss-20b` et `qwen2.5-7b-instruct-awq` (ensemble sur le GPU) | `Running` en 2 min 34 s et 3 min 36 s ; mesures en 2 min 54 s |
| `mistral-small-3.2-24b-instruct` | `Running` en 2 min 28 s ; mesures en 1 min 56 s |
| `make lab-gpu-off`, `make lab-destroy`, `make lab-verify-empty` | 1 min 25 s, 1 min 32 s, vide |

Méthode : un script (non versionné) déploie chaque modèle par `jazo model deploy`, crée dans LiteLLM des entrées d'essai à côté de celle de l'opérateur (même serveur, autres `litellm_params` : sans défaut, défaut `max_tokens` de 5, 8 192 ou 16 384, défaut `reasoning_effort` de chaque valeur), appelle la passerelle avec la clé d'administration, et le serveur vLLM directement pour comparer, puis supprime ses entrées. 262 relevés. Six questions en français, de la plus courte à la plus longue (un calcul, un paragraphe de 150 mots, une question de logique à trois personnes, une note de 600 mots, une fonction Python avec ses tests, une explication détaillée), plus une énumération sans fin pour toucher la limite ; une exécution par cas, graine fixe (`seed: 7`) : des ordres de grandeur, pas des statistiques. `mistral-7b-instruct-v0.3-awq` n'a pas été déployé.

### Résultats

- **Le défaut de la passerelle s'applique avec vLLM**, sur les cinq modèles : défaut `max_tokens` 5 et appel sans longueur → 5 jetons, `finish_reason: length` ; appel avec `max_tokens: 40` ou `max_completion_tokens: 40` → 40 jetons. L'entrée enregistrée par l'opérateur porte bien les valeurs du catalogue (`/model/info`), et un appel sans longueur s'arrête à cette valeur (`qwen2.5-7b-instruct-awq` : 2 048 jetons ; `mistral-small-3.2-24b-instruct` : 4 096 jetons en 113 s).
- **Un défaut de longueur ne raccourcit pas le prompt accepté** : contexte de 32 768, défaut de 8 192, prompt de 24 950 jetons → `200` ; défaut de 16 384, prompt de 16 770 jetons → `200` ; même résultat en appel direct de vLLM avec `max_tokens: 8192`, et sur le contexte de 8 192 de `qwen2.5-7b-instruct-awq` (défaut 2 048, prompt de 6 519 jetons). Les réponses de ces essais étaient courtes (2 à 99 jetons) : le cas d'une réponse plus longue que ce qui reste du contexte n'a pas été provoqué. Seul un prompt plus long que le contexte est refusé : `400`, « Input length (33156) exceeds model's maximum context length ». La borne du catalogue, d'abord la moitié du contexte sur une lecture des sources de vLLM, devient le contexte.
- **Efforts de raisonnement admis** (défaut de la passerelle ou valeur de l'appel, même résultat ; toute autre valeur : `400` à chaque appel) :

  | Modèle | Admis | Refusés |
  |---|---|---|
  | `gpt-oss-20b`, `gpt-oss-120b` | `low`, `medium`, `high` | `none`, `minimal`, `xhigh` (« Supported values are: high, medium, low ») |
  | `qwen3.8-27b` | `none`, `low`, `medium`, `xhigh` | `minimal`, `high` |

- **Priorité de l'appelant** : son `reasoning_effort` l'emporte sur le défaut (sur `gpt-oss-*`, défaut `high`, appel `low` → 7 à 10 jetons de raisonnement). Son `thinking` (style Anthropic) ne l'emporte pas : `thinking: disabled` face à un défaut `high` raisonne à `high`, `thinking: enabled` face à un défaut `none` ne raisonne pas ; sans défaut, `thinking: disabled` n'empêche pas non plus le raisonnement de ces modèles.
- **Le raisonnement compte dans la longueur et peut la prendre toute** : réponse vide, `finish_reason: length`.
- **Par modèle** (jetons de réponse, raisonnement compris ; durée de l'appel par la passerelle) :

  | Modèle | Paragraphe de 150 mots | Question de logique | Plus longue réponse utile |
  |---|---|---|---|
  | `gpt-oss-20b`, effort du moteur (`medium`) | 4 096 jetons dont 4 013 de raisonnement, coupée, 38 s | juste | 4 721 jetons, 39 s (limite à 8 192) |
  | `gpt-oss-20b`, `high` | 3 963 jetons, 37 s | juste | 6 031 jetons, 44 s |
  | `gpt-oss-20b`, `low` | 249 jetons, 5 s | juste | 2 507 jetons, 22 s |
  | `gpt-oss-120b`, effort du moteur (`medium`) | 2 341 jetons, 50 s | juste | 3 906 jetons, 68 s |
  | `gpt-oss-120b`, `low` | 259 à 303 jetons, 5 à 10 s | **fausse** | 3 325 jetons, 61 s |
  | `gpt-oss-120b`, `high` | 2 746 jetons, 58 s | juste | 8 192 atteints, coupée, 96 s |
  | `qwen3.8-27b`, effort du moteur (vLLM le nomme `xhigh`), `low` ou `medium` | 4 096 jetons de raisonnement, **réponse vide**, 153 à 170 s | juste | 4 833 jetons, 179 s à `low`, limite à 8 192 ; effort du moteur non mesuré sur les réponses longues |
  | `qwen3.8-27b`, `none` | 266 à 306 jetons, 10 à 28 s | **fausse** | 2 319 jetons, 88 s |
  | `qwen2.5-7b-instruct-awq` | 212 jetons, 8 s | non posée | 1 192 jetons, 14 s |
  | `mistral-small-3.2-24b-instruct` | 311 jetons, 13 s | non posée | 1 306 jetons, 39 s |

  En appel direct de vLLM, `qwen3.8-27b` a répondu une fois au paragraphe avec l'effort `xhigh` (3 239 jetons dont 3 027 de raisonnement, 121 s), alors que sans effort fixé, que vLLM dit équivalent, il n'a rien répondu. Dispersion constatée à configuration égale : `gpt-oss-120b` à l'effort `medium`, même paragraphe, même graine, a pris de 1 026 à 3 017 jetons selon l'appel (passerelle ou direct, limite demandée). Les chiffres du tableau sont un relevé, pas une moyenne.
- **Valeurs retenues** (ADR 0013, D48) : `qwen2.5-7b-instruct-awq` et `mistral-7b-instruct-v0.3-awq` 2 048 ; `gpt-oss-20b` 8 192 et effort `low` (8 192 et non 4 096 : un appelant qui relève l'effort a besoin de 4 721 à 6 031 jetons sur la question la plus longue) ; `gpt-oss-120b` 8 192 ; `qwen3.8-27b` 8 192 (sur une mesure à `low`, pas à l'effort du moteur) ; `mistral-small-3.2-24b-instruct` 4 096. Arbitrage révisable : `gpt-oss-120b` et `qwen3.8-27b` gardent le raisonnement de leur moteur (lent, juste sur la question de logique) plutôt que `low` et `none` (rapides, faux sur cette question).
- **Non mesuré** : `mistral-7b-instruct-v0.3-awq` ; `qwen3.8-27b` à l'effort de son moteur avec 8 192 jetons, sur le paragraphe qui épuisait 4 096 (répond-il, et en combien de temps) comme sur les questions longues ; les valeurs retenues relues dans la passerelle avec le catalogue livré ; plus d'une exécution par cas.

### Défauts trouvés

Ayo a essayé le chat du lab pendant la session ; ses essais et les relevés ont montré :

- **Le chat refusait tout message envoyé depuis la page web au modèle CPU** : Open WebUI ajoute ses outils intégrés à ces messages, 7 085 jetons de prompt pour une question courte, contexte de 4 096 (`litellm.ContextWindowExceededError`). Correctif : outils intégrés coupés par défaut (`DEFAULT_MODEL_METADATA`, ADR 0007, « Outils intégrés d'Open WebUI »), contrôle ajouté à l'e2e. Non revérifié sur le lab.
- **Un modèle déployé par `jazo model deploy --shared` n'est pas proposé dans le chat** : le locataire `chat` n'a que ses `allowedModels` d'origine. Ajoutés à la main sur le lab (`kubectl patch tenant chat`), ce qui a redémarré Open WebUI pendant une minute environ. Pas de commande `jazo tenant update` : report.
- **« Invalid model name »** dans le chat : le nom reste proposé (il est dans les `allowedModels`) alors que le modèle n'est plus déployé, le script de mesure déployant les modèles l'un après l'autre. Report : ne proposer que les modèles servis.
- **`llama-server` partage son contexte entre ses emplacements** (`n_slots = 4`, `n_ctx_slot = 4096` dans ses journaux) : seize prompts longs en parallèle sur le modèle CPU ont donné des `500` « Context size has been exceeded ». Non creusé.
- **Connexion refusée à une adresse Gmail** sur le chat : attendu, le chat n'accepte que les comptes du realm Keycloak (`admin` sur le lab).
- Une erreur « 500: Internal Error » vue une fois sur `https://chat.lab.jazo-groupe.fr/admin` : cause non établie.

## Essais d'Ayo dans le chat sur de gros modèles (18 novembre 2026)

Deux sessions le même jour, `main` à `1825dad`, pour qu'Ayo essaie lui-même le chat du lab sur un modèle GPU, ce qui n'avait pas pu être fait le 16 novembre. Aucun script de mesure : les commandes de la procédure, puis des essais à la main dans un navigateur (Chrome 157 sur macOS).

### Déroulé

| Étape | Session 1 (10:03 à 10:40 UTC) | Session 2 (10:53 à 11:35 UTC) |
|---|---|---|
| `make lab-apply` | 3 min 4 s | ~3 min |
| `make lab-install` (lab neuf, CPU seul) | 15 min 20 s | ~14 min |
| `TF_VAR_gpu_node_type=H100-1-80G make lab-gpu-on` | 2 min 15 s | ~2 min |
| `jazo model deploy gpt-oss-120b` | `Running` 7 min 48 s après la commande (image `vllm/vllm-openai` tirée en 2 min 13 s) | `Running` ~8 min après la commande |
| Premier appel par l'API (question d'une phrase) | `200` en 2,08 s | `200` en 0,66 s |
| `jazo model delete gpt-oss-120b` puis `jazo model deploy mistral-small-3.2-24b-instruct` | — | `Running` moins de 2 min 40 s après la commande |
| `make lab-destroy`, `make lab-verify-empty` | 1 min 49 s, vide | 1 min 47 s, vide |

Le modèle est ajouté au chat par `kubectl patch tenant chat` (`add` sur `/spec/allowedModels/-`, ou `replace` pour changer de modèle) : vérifié, le nom apparaît dans la liste du chat sous la forme `chat.<modèle>` après le redémarrage d'Open WebUI (environ une minute).

### Résultats

- **Le chat répond sur un gros modèle dans un vrai navigateur** : `chat.gpt-oss-120b` affiche son raisonnement replié, un tableau et des blocs de code. C'est la première vérification dans un navigateur du correctif du 16 novembre (outils intégrés d'Open WebUI coupés).
- **Lecture d'images** : `mistral-small-3.2-24b-instruct` lit les images, par l'API (image de test de 64 × 64 pixels, moitié rouge, moitié bleue : couleurs et côtés justes, `200` en 0,65 s) et dans le chat (texte d'une capture d'écran relu par le modèle). Premier essai d'images sur JAZO ; aucun test automatique ne le couvre.
- **Journal d'audit de la session 2** (`jazo audit --cluster jazo-lab --since 1h`) : 13 appels. Locataire `chat` : `gpt-oss-120b` 4 réussis et 2 échoués (20 228 jetons), `mistral-small-3.2-24b-instruct` 2 réussis (15 421 jetons), `chat-default` 1 réussi et 1 échoué. Locataire `default` : les appels de contrôle par l'API.

### Défauts trouvés

- **Le chat ouvre chaque conversation sur le petit modèle CPU** (`chat.chat-default`). À la session 1, Ayo a posé ses questions sans voir qu'il n'était pas sur le gros modèle, et le lab a été détruit sans que le journal d'audit ait été relu : la session 2 a été ouverte pour refaire l'essai. Report : pouvoir choisir le modèle par défaut du chat ; relire le journal d'audit avant de détruire un lab d'essai.
- **Un modèle est proposé dans le chat avant d'être prêt**, et l'erreur affichée est brute : « Hosted_vllmException - Cannot connect to host gpt-oss-120b.jazo-models.svc:8000 », qui montre un nom de service interne. Même famille que le « Invalid model name » du 16 novembre.
- **`jazo model delete` retire le modèle des `allowedModels` du locataire `default`, pas de ceux du locataire `chat`** : le nom reste proposé dans le chat tant qu'il n'est pas retiré à la main.
- **Un PDF scanné est refusé au dépôt** : « The content provided is empty » (une page, aucun caractère de texte, une image). Open WebUI n'extrait que le texte ; aucune reconnaissance de caractères n'est configurée. Le message, en anglais, ne dit pas pourquoi, et le fichier disparaît de la zone de saisie.
- **Une image envoyée à un modèle de texte** donne « image input is not supported - hint: if this is unexpected, you may need to provide the mmproj » (`chat-default`). Le chat propose de joindre une image quel que soit le modèle : le catalogue ne dit pas quels modèles lisent les images.
- **« Upload Files » n'ouvre pas la fenêtre de choix de fichier** dans le navigateur d'Ayo, alors que le glisser-déposer fonctionne. Vu côté serveur : le clic appelle bien le champ de fichier caché de la page, les deux comptes du chat sont administrateurs, aucun modèle n'est marqué comme refusant les fichiers, la page ne porte aucun en-tête qui l'interdirait. Cause non établie, non reproduit ailleurs.
- **`jazo status --cluster jazo-lab` échoue pendant `make lab-install`** (« aucune installation « jazo-lab » trouvée ») : `cluster.yaml` n'est écrit qu'à la fin de l'installation. Le message ne dit pas qu'une installation est en cours.
- La console Scaleway affiche la consommation avec plusieurs heures de retard : elle ne permet pas de contrôler le coût d'une session pendant qu'elle tourne.

## Recette `cloud` du livrable client (18 novembre 2026)

Session du soir, branche `client-deliverable` à `c295bec`, pour jouer la recette « comme un client » du livrable sur le profil `cloud` : candidat non signé `v0.3.0-rc.4`, installé depuis la seule archive avec un `jazo.yaml` écrit à la main, en `tls.mode: http01`. Lab CPU seul (deux `POP2-2C-8G`, Kubernetes v1.37.1, aucun GPU), créé à 20:55 UTC, détruit à 21:39 UTC, `make lab-verify-empty` vide. `make lab-install` n'a pas servi. Le compte rendu côté client est dans [`client/recette-2026-11.md`](client/recette-2026-11.md).

### Déroulé

| Étape | Début (UTC) | Résultat | Durée |
|---|---|---|---|
| `make lab-apply` | 20:55:28 | cluster, registre, IP, DNS, clés | 2 min 48 s |
| `jazo preflight` | 20:58 | 8 contrôles verts, avertissement « aucun nœud GPU » | — |
| `jazo install` (`http01`, `staging`) | 20:58:39 | **échec**, étape 8, délai de 20 min | 20 min 42 s |
| Suppression des cinq `Certificate` de `jazo-gateway`, annotation `reconcile.fluxcd.io/requestedAt` sur `infra-configs` | vers 21:22 | cinq certificats prêts à 21:23:01 | ~30 s |
| `jazo install`, relancé | 21:23:07 | succès | 8 min 55 s |
| `jazo verify --full --report` (rc.4) | 21:32:13 | 18 `OK`, 1 avertissement (staging), 2 échecs à tort (`sso`, `console`) | 14 s |
| `jazo audit -o json` | vers 21:33 | 3 entrées | — |
| `tls.issuer: prod`, `jazo install` relancé | 21:33:37 | cinq certificats réémis par `letsencrypt-prod` | 1 min 30 s |
| `jazo verify --full` (rc.4) | 21:36:22 | `tls` `OK`, mêmes deux échecs à tort | 22 s |
| `jazo verify --full` (branche, avec la correction) | 21:36:47 | 21 `OK`, « Plateforme recevable. » | 20 s |
| `make lab-destroy` | 21:37:51 | 9 ressources détruites | 1 min 32 s |
| `make lab-verify-empty` | 21:39:26 | aucune ressource facturable | — |

### Résultats

- **`tls.mode: http01` joué pour la première fois en conditions réelles**, sur le domaine du lab (pas sur `<ip>.sslip.io`) : cinq `Certificate`, un par nom (`jazo-api`, `jazo-auth`, `jazo-chat`, `jazo-console`, `jazo-grafana`), défi servi par l'écouteur `http` de la `Gateway`. Il aboutit, mais pas à la première installation (voir les défauts).
- **`tls.issuer: prod` joué pour la première fois** : changer `issuer` dans `jazo.yaml` et relancer `jazo install` suffit. cert-manager constate « IncorrectIssuer », réémet les cinq certificats (Let's Encrypt YE1 et YE2, valides jusqu'au 16 février 2027) ; `https://api.lab.jazo-groupe.fr` et `https://console.lab.jazo-groupe.fr` répondent 200 avec le seul magasin de certificats du système. Chaque nom a ainsi consommé une des cinq émissions identiques que Let's Encrypt accorde par semaine en production : à garder en tête avant de rejouer `prod` sur le lab la même semaine.
- **`jazo verify --full` joué pour la première fois derrière un vrai load balancer** : contrôle `load-balancer` vert (adresse réservée annoncée par le Service d'Envoy), 26 objets Flux prêts, équipe temporaire prête en 2 à 4 s, clé révoquée refusée (401) aussitôt, appel retrouvé dans le journal d'audit en 5 à 7 s. Rapport sans clé ; aucune équipe `verify-…` laissée.
- **Journal d'audit relu avant la destruction** : trois entrées après la première vérification (locataire `default` sur `chat-default`, équipe temporaire, refus de la clé révoquée au nom de `_platform`), sans utilisateur final, sans clé, sans texte de requête.

### Défauts trouvés

- **Course entre la demande de certificats et le load balancer, en `http01`.** Événements (UTC) : `SyncLoadBalancerFailed: loadbalancer is not ready` à 21:01:25, `EnsuredLoadBalancer` à 21:01:32, les cinq défis créés à 21:01:32 et présentés à 21:01:33, refusés à 21:01:53 par Let's Encrypt (« 400 urn:ietf:params:acme:error:connection », « Error getting validation data »). cert-manager n'y revient qu'une heure plus tard ; `jazo install` s'arrête avant, à son délai de 20 minutes. À 21:20, le port 80 répondait depuis l'extérieur (404) : les certificats supprimés puis recréés par Flux ont été émis en 30 s. Une relance de `jazo install` sans cette suppression n'a pas été essayée : elle réapplique les mêmes `Certificate`, ce qui ne devrait pas relancer la demande avant l'heure. Non essayé non plus : la suppression sans l'annotation (une relance de `jazo install` demande elle-même une réconciliation). Non établi : pourquoi le contrôle préalable de cert-manager (il interroge lui-même l'adresse du défi avant de prévenir Let's Encrypt) a laissé partir la demande ; hypothèse non vérifiée : depuis le cluster, l'adresse du load balancer est servie sans passer par lui. Le journal conservé de cert-manager ne montre aucun échec de ce contrôle. Non corrigé.
- **`jazo verify` refusait la plateforme** sur ses contrôles `sso` et `console` : il comparait caractère par caractère `https://auth.lab.jazo-groupe.fr:443` (écrit par le profil `cloud` pour Grafana et la console) et `https://auth.lab.jazo-groupe.fr` (annoncé par Keycloak). Corrigé sur la branche (`e30b387`) et rejoué sur ce lab avant sa destruction.
- **Le message d'échec de `jazo install` ne nomme pas les certificats** : il liste douze `Kustomization`, dont `infra-configs` « Reconciliation in progress ».

### Non joué

`tls.mode: dns01` avec l'archive, la connexion d'une personne dans un navigateur (console, chat, Grafana), `jazo upgrade` depuis l'archive, une plage `loadBalancerSourceRanges` restreinte, les trois autres archives, tout modèle GPU.

## Coûts constatés

`scw billing consumption list` ne reflète la consommation qu'avec plusieurs heures de retard (le soir du 9 novembre, seules 4 minutes de `POP2-2C-8G` et 115 Go·h de volumes du projet `jazo-lab` y figuraient). Estimation durée × prix (HT) pour les deux sessions du 9 novembre (manuelle 16:53 → 17:39 UTC, scriptée 17:40 → 17:59 UTC) :

| Ressource | Durée | Prix | Coût |
|---|---|---|---|
| `POP2-2C-8G` | ~1,9 nœud·h (1 nœud 45 min + 1 nœud 31 min, puis 2 × 17 min) | 0,0735 €/h | ~0,14 € |
| `H100-1-80G` (porte GPU) | ~5 min | 0,0478 €/min | ~0,24 € |
| `L4-1-24G` | 0 (nœud jamais démarré : rupture de stock) | — | 0 € |
| LB-S + IP flexible | ~50 min | ~20 €/mois | ~0,03 € |
| Volumes bloc, registre | ~115 Go·h | — | ~0,03 € |
| Plan de contrôle Kapsule, DNS, bucket | — | gratuit / ~0 | 0 € |
| **Total** | | | **~0,45 €** |

Une session CPU seule (`make lab-e2e`, ~19 min) coûte ~0,06 €. Le nœud H100 représente plus de la moitié de la journée pour 5 minutes : les sessions GPU doivent rester courtes et finir par `make lab-gpu-off` ou `make lab-destroy`.

### Sessions GPU du 11 novembre 2026 (J2c, scénario C2)

Deux labs créés puis détruits (20:07 → 21:04 : diagnostic et essais 1 à 3 ; vers 21:05 → 21:42 : lab neuf et essai 4), `make lab-verify-empty` vide après chacun. Estimation durée × prix (HT), détail et mesures dans [`c2-rapport.md`](c2-rapport.md) :

| Ressource | Durée | Prix | Coût |
|---|---|---|---|
| `L4-1-24G` | 53 min (36 + 17) | 0,7875 €/h | ~0,70 € |
| `POP2-2C-8G` | ~3,1 nœud·h (2 nœuds × 57 min, puis 2 nœuds × 37 min) | 0,0735 €/h | ~0,23 € |
| LB-S, IP flexible, volumes bloc, registre | ~1 h 35 | — | ~0,10 € |
| **Total** | | | **~1,0 €** |

Une session C2 complète sur un lab neuf (installation, scénario, destruction) tient en 45 minutes, dont environ 20 minutes de GPU.

### Session du 14 novembre 2026 (J3a, vérification des vues et du journal)

Un lab créé à 02:34 UTC et détruit à 04:23 UTC (1 h 49), `make lab-verify-empty` vide. La session a duré une vingtaine de minutes de plus que prévu, sur le cluster CPU seul, pour suivre l'effacement jusqu'au disque. Estimation durée × prix (HT) :

| Ressource | Durée | Prix | Coût |
|---|---|---|---|
| `L4-1-24G` | 25 min | 0,7875 €/h | ~0,33 € |
| `POP2-2C-8G` | ~3,6 nœud·h (2 nœuds × 1 h 49) | 0,0735 €/h | ~0,27 € |
| LB-S, IP flexible, volumes bloc, registre | ~1 h 49 | — | ~0,10 € |
| **Total** | | | **~0,70 €** |

### Session du 14 novembre 2026 (modèles récents du catalogue)

Un lab créé à 19:47 UTC et détruit à 21:17 UTC (1 h 31), `make lab-verify-empty` vide. Annoncé : ~2 h et 4 à 4,50 € HT. Estimation durée × prix (HT) :

| Ressource | Durée | Prix | Coût |
|---|---|---|---|
| `H100-1-80G` | 43 min | 0,0478 €/min | ~2,05 € |
| `L4-1-24G` | 25 min | 0,7875 €/h | ~0,33 € |
| `POP2-2C-8G` | ~2,9 nœud·h (2 nœuds × 1 h 28) | 0,0735 €/h | ~0,22 € |
| LB-S, IP flexible, volumes bloc (caches de 20 à 70 Gi), registre | ~1 h 30 | — | ~0,10 € |
| **Total** | | | **~2,70 €** |

Sur les 43 min de H100, une vingtaine ont servi aux deux essais manqués de `qwen3.8-27b` et aux deux mises à niveau correctives.

### Session du 15 au 16 novembre 2026 (J3c, console sur le profil `cloud`)

Un lab créé à 23:35 UTC et détruit à 00:05 UTC (30 min), `make lab-verify-empty` vide. Annoncé : ~1 h et ~0,40 € HT. Estimation durée × prix (HT) :

| Ressource | Durée | Prix | Coût |
|---|---|---|---|
| `POP2-2C-8G` | ~1 nœud·h (2 nœuds × 30 min) | 0,0735 €/h | ~0,07 € |
| LB-S, IP flexible, volumes bloc, registre | ~30 min | — | ~0,05 € |
| **Total** | | | **~0,12 €** |

### Session du 16 novembre 2026 (valeurs par défaut des modèles GPU)

Un lab créé à 12:55 UTC et détruit à 13:58 UTC (63 min), `make lab-verify-empty` vide. Annoncé : 1 h à 1 h 30 et 3 à 5 € HT. Estimation durée × prix (HT) :

| Ressource | Durée | Prix | Coût |
|---|---|---|---|
| `H100-1-80G` | 34 min | 0,0478 €/min | ~1,63 € |
| `POP2-2C-8G` | ~2,1 nœud·h (2 nœuds × 63 min) | 0,0735 €/h | ~0,15 € |
| LB-S, IP flexible, volumes bloc (dont les caches des modèles), registre | ~1 h | — | ~0,10 € |
| **Total** | | | **~1,9 €** |

### Sessions du 18 novembre 2026 (essais d'Ayo dans le chat)

Deux labs, chacun détruit en fin de session, `make lab-verify-empty` vide. Annoncé : 1 h 45 de GPU au plus et ~5,50 € HT pour la première, 1 h d'essai et ~3,50 € HT pour la seconde. Estimation durée × prix (HT) :

| Ressource | Durée | Prix | Coût |
|---|---|---|---|
| `H100-1-80G`, session 1 | ~16 min | 0,0478 €/min | ~0,76 € |
| `H100-1-80G`, session 2 | ~25 min | 0,0478 €/min | ~1,20 € |
| `POP2-2C-8G` | ~2,6 nœud·h (2 nœuds × 36 min, puis 2 nœuds × 42 min) | 0,0735 €/h | ~0,19 € |
| LB-S, IP flexible, volumes bloc (dont les caches des modèles), registre | ~1 h 20 | — | ~0,15 € |
| **Total** | | | **~2,3 €** |

### Session du 18 novembre 2026 (recette `cloud` du livrable)

Un lab CPU seul de 44 minutes (20:55 à 21:39 UTC), détruit en fin de session, `make lab-verify-empty` vide. Annoncé : 1 h à 1 h 30, moins de 1 € HT. Estimation durée × prix (HT) :

| Ressource | Durée | Prix | Coût |
|---|---|---|---|
| `POP2-2C-8G` | ~1,5 nœud·h (2 nœuds × 44 min) | 0,0735 €/h | ~0,11 € |
| LB-S, IP flexible, volumes bloc, registre | ~44 min | — | ~0,05 € |
| **Total** | | | **~0,15 €** |

## Captures (texte)

```
$ ./bin/jazo preflight --config lab/out/jazo.yaml
✔ kubeconfig       API joignable (…/lab/out/kubeconfig)
✔ k8s-version      Kubernetes v1.37.1
✔ nodes            1 nœud(s) Ready
✔ storage-class    classe par défaut sbs-default
✔ cluster-admin    droits cluster-admin
✔ dns              api.lab.jazo-groupe.fr → 51.159.139.204
✔ registry         rg.fr-par.scw.cloud/jazo-lab joignable, identifiants acceptés
✔ dns-credentials  identifiants DNS-01 lus dans ~/.jazo/lab/app-credentials   (avant le partage des clés ; désormais ~/.jazo/lab/dns-credentials)
```

```
$ kubectl get certificate,order,challenge -n jazo-gateway     (pendant l'émission)
certificate.cert-manager.io/jazo-wildcard   False   jazo-wildcard-tls
order.acme.cert-manager.io/jazo-wildcard-1-537914872   pending
challenge…-900531541    pending   lab.jazo-groupe.fr   (wildcard=true, « Waiting for DNS-01 challenge propagation »)
challenge…-3087165568             lab.jazo-groupe.fr   (wildcard=false, en attente du premier)
```

```
$ openssl s_client -connect 51.159.139.204:443 -servername api.lab.jazo-groupe.fr -showcerts
 0 s:CN=*.lab.jazo-groupe.fr                         i:(STAGING) Baloney Bulgur YE2
 1 s:(STAGING) Baloney Bulgur YE2                    i:(STAGING) Yearning Yucca Root YE
 2 s:(STAGING) Yearning Yucca Root YE                i:(STAGING) Bogus Broccoli X2
 3 s:(STAGING) Bogus Broccoli X2                     i:(STAGING) Pretend Pear X1
X509v3 Subject Alternative Name: DNS:*.lab.jazo-groupe.fr, DNS:lab.jazo-groupe.fr
```

```
$ ./bin/jazo status --cluster jazo-lab
Cluster jazo-lab (profil cloud, platform-core 09c3c03)
  domaine  lab.jazo-groupe.fr, registre rg.fr-par.scw.cloud/jazo-lab
  api      https://api.lab.jazo-groupe.fr
  auth     https://auth.lab.jazo-groupe.fr
  grafana  https://grafana.lab.jazo-groupe.fr
…
Locataires
NOM      PRÊT  QUOTA     USAGE  BLOQUÉ
default  oui   illimité  0      non

Modèles déployés
NOM           ESPACE       PHASE    RÉPLICAS  ALIAS         CONFLIT
qwen2-5-0-5b  jazo-models  Running  1/1       chat-default  non
```

```
$ ./bin/jazo upgrade --cluster jazo-lab
…
[5/6] Locataire par défaut et clé d'administration : ignorée (déjà à jour)
[6/6] Vérification de la clé d'administration (00:01)
  clé d'administration acceptée par LiteLLM
Révision : 09c3c03@sha256:4ea4ad6a0d66… (inchangée)
Mise à niveau terminée en 0m01s
```

```
$ make lab-verify-empty
Projet « jazo-lab » (…)
  vide    clusters Kapsule
  vide    instances
  vide    load balancers
  vide    IP flexibles (LB)
  vide    IP flexibles (instances)
  vide    volumes (instances)
  vide    volumes (Block Storage)
  vide    espaces de registre
  vide    réseaux privés
  vide    DNS jazo-groupe.fr (lab, *.lab)
Attendu (lab/bootstrap, coût ~0) :
  attendu application IAM : jazo-lab
  attendu bucket d'état : jazo-lab-tfstate-…
Aucune ressource facturable dans « jazo-lab ».
```

Depuis le 19 novembre 2026, le projet `jazo-lab` porte aussi le bucket de remise des versions, `jazo-releases-b5822960` (privé, 228 Mo, de l'ordre du centime par mois ; voir [`livrable-reste-a-faire.md`](livrable-reste-a-faire.md)). Il est créé hors d'OpenTofu : `make lab-destroy` n'y touche pas, `make lab-verify-empty` ne le liste pas, et il faudra le vider et le supprimer avant `make lab-destroy-all` (non éprouvé).

## Exposition publique

`api.`, `auth.` et `grafana.lab.jazo-groupe.fr` sont joignables depuis tout Internet sur l'IP du load balancer, y compris l'interface d'administration de LiteLLM (`/ui`), la console d'administration de Keycloak (`/admin`) et Grafana. Ils sont protégés par les identifiants générés à l'installation (clé maître LiteLLM, mot de passe administrateur Keycloak, SSO Grafana), aucun n'est un mot de passe par défaut. Pour le lab, restreindre les sources au poste de travail : `TF_VAR_lb_source_ranges='["<ip>/32"]' make lab-apply && make lab-install` (`loadBalancerSourceRanges` de `jazo.yaml`, ACL du load balancer Scaleway ; non validé en conditions réelles ; `dns01` seulement, HTTP-01 exigeant que Let's Encrypt joigne le port 80).

## Points ouverts

- Rupture de stock L4 : prévoir `H100-1-80G` ou `L40S-1-48G` en repli pour les sessions GPU de J2c, ou réserver la capacité.
- Nœud GPU sans taint : décision de J2c, aucun taint sur le pool GPU (les pods système de Kapsule et le débordement de pods CPU peuvent utiliser le nœud) ; le projet d'ajouter `nvidia.com/gpu=present:NoSchedule` est abandonné. Les pods vLLM tolèrent déjà la clé `nvidia.com/gpu`, au cas où un cluster client en poserait un.
- Émetteur OIDC sans `:443` alors que Grafana et le realm utilisent `:443` : à vérifier par une connexion SSO complète (navigateur) avant la démonstration. Le 18 novembre 2026, `jazo verify` a buté sur cette différence d'écriture (deux échecs à tort, corrigés par une comparaison canonique) ; la plateforme, elle, n'était pas en cause.
- Racines de staging : surveiller le retrait de la signature croisée de la génération Y.
- Repli HTTP-01 : `tls.mode: http01` a été joué en conditions réelles le 18 novembre 2026, sur le domaine du lab et avec un `jazo.yaml` écrit à la main (voir la session). Il aboutit, mais la première installation échoue sur une course avec le load balancer, non corrigée. Le repli sans domaine (`<ip>.sslip.io`, `TF_VAR_domain=""`) et `TF_VAR_tls_mode=http01` par `make lab-install` restent **non validés en conditions réelles**.
- Partage des clés (`jazo-lab-dns`, `jazo-lab-pull`) et `loadBalancerSourceRanges: ["0.0.0.0/0"]` : validés en conditions réelles (parcours du 9 novembre, 19:18 UTC) ; une plage restreinte (`<ip>/32`) reste à valider.
