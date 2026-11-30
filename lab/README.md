# Lab Scaleway (OpenTofu)

Cluster Kapsule de développement de JAZO pour le profil `cloud` (jalon J2b) :
réseau privé, cluster Kapsule 1.37.1 (Cilium, plan de contrôle mutualisé
gratuit), pool CPU `POP2-2C-8G` (2 nœuds amd64 : un seul ne loge pas la plateforme), pool GPU `L4-1-24G` **éteint
par défaut**, espace privé du Scaleway Container Registry, IP flexible réservée
pour le load balancer d'Envoy Gateway et enregistrements DNS
`lab.jazo-groupe.fr` / `*.lab.jazo-groupe.fr`.

> **Règle : toujours éteindre.** Chaque session se termine par
> `make lab-destroy && make lab-verify-empty`. Coût d'un oubli : pool CPU
> (2 × `POP2-2C-8G`) ~107 €/mois, nœud L4 ~575 €/mois, nœud H100 (repli
> quand le L4 est en rupture) ~2,87 €/h ≈ 2 100 €/mois.

## Alerte de budget (à poser une fois)

Les alertes de facturation sont un réglage du compte Scaleway, hors
OpenTofu : les poser à la main, une fois, depuis la console
(**Billing → Budget alerts** / « Facturation → Alertes de budget » ; chemin
relevé en novembre 2026, il peut bouger). Réglage recommandé :

- seuil **100 €/mois** sur la consommation du compte ;
- notifications à **50 %** (50 €) et **90 %** (90 €), par courriel.

Ordre de grandeur : un pool CPU oublié atteint 50 € en ~2 semaines, un nœud
L4 en ~2 jours et demi, un nœud H100 en moins d'une journée. L'alerte ne
remplace pas `make lab-verify-empty` en fin de session.

## Deux racines

| Racine | Clé utilisée | État | Contenu |
|---|---|---|---|
| `lab/bootstrap` | clé personnelle (profil `scw`) | local, chiffré, `~/.jazo/lab/bootstrap.tfstate` | projet `jazo-lab`, applications IAM `jazo-lab`, `jazo-lab-dns`, `jazo-lab-pull`, leurs politiques et clés API, bucket d'état `jazo-lab-tfstate-<suffixe>` (versionné) |
| `lab/main` | clé de l'application `jazo-lab` | bucket S3 du bootstrap, chiffré côté client | réseau privé, cluster, pools, registre, IP, DNS, `lab/out/kubeconfig`, `lab/out/jazo.yaml` |

Trois applications IAM, une clé API chacune, chacune limitée à son usage :

| Application | Droits | Fichier (0600) | Utilisée par | Entre dans le cluster ? |
|---|---|---|---|---|
| `jazo-lab` | projet `jazo-lab` : `BlockStorageFullAccess`, `ContainerRegistryFullAccess`, `IPAMFullAccess`, `InstancesFullAccess`, `KubernetesFullAccess`, `LoadBalancersFullAccess`, `ObjectStorageFullAccess`, `PrivateNetworksFullAccess`, `VPCFullAccess` ; projet de la zone : `DomainsDNSFullAccess` (enregistrements A du lab) | `~/.jazo/lab/app-credentials` | OpenTofu `lab/main`, poussée des images (`registry.auth`, mot de passe lu dans `SCW_SECRET_KEY`) | **non** |
| `jazo-lab-dns` | projet de la zone : `DomainsDNSFullAccess` seulement | `~/.jazo/lab/dns-credentials` | webhook DNS-01 de cert-manager (`dns.credentialsFile`) | oui : `cert-manager/scaleway-dns` |
| `jazo-lab-pull` | projet `jazo-lab` : `ContainerRegistryReadOnly` seulement | `~/.jazo/lab/pull-credentials` | tirages de Flux et de l'opérateur (`registry.pullAuth.credentialsFile`) | oui : `flux-system/jazo-registry`, `jazo-product/jazo-registry` |

Le projet de la zone est le projet par défaut de la clé personnelle, ou la
variable `dns_project_id`.

### Risque résiduel

- **Clé `jazo-lab`** (poste local seulement) : sa fuite donne la main sur
  tout le projet `jazo-lab` (créer des nœuds, donc des coûts ; lire et
  détruire le registre et le bucket d'état, chiffré côté client) et sur les
  zones DNS du projet de la zone. Elle ne quitte jamais le poste : ni le
  cluster, ni `jazo.yaml`, ni le dépôt.
- **Clé `jazo-lab-dns`** (Secret `cert-manager/scaleway-dns`, lisible par un
  administrateur du cluster) : sa fuite permet de modifier **toutes** les zones
  DNS du projet de la zone (`DomainsDNSFullAccess` porte sur le projet entier,
  pas sur la seule zone `jazo-groupe.fr`) — détourner `jazo-groupe.fr` ou
  obtenir un certificat pour l'un de ses noms. Aucun droit sur le projet
  `jazo-lab`. Pour réduire ce risque, déplacer la zone dans un projet qui ne
  contient qu'elle et le passer en `dns_project_id`.
- **Clé `jazo-lab-pull`** (Secrets `jazo-registry`, lisibles par un
  administrateur du cluster et par qui peut lire les Secrets de
  `flux-system` ou `jazo-product`) : sa fuite permet seulement de **lire**
  les images du registre `jazo-lab` (plateforme et opérateur, sans secret
  embarqué) : ni poussée, ni suppression, ni autre service.

Rotation des trois clés : `make lab-rotate-key` (voir plus bas).

## Prérequis

- OpenTofu 1.12.1 (`tofu`), provider `scaleway/scaleway` 2.91.0 (registre
  OpenTofu, téléchargé par `tofu init`) ;
- CLI `scw` authentifiée (`scw init`) avec une clé personnelle qui peut créer
  un projet et une application IAM ;
- `kubectl`, `jq`, `openssl`, `dig` ;
- zone DNS `jazo-groupe.fr` existante dans Scaleway Domains and DNS.

## Où vivent les secrets

Rien de secret n'est dans le dépôt ni affiché par le Makefile.

| Fichier | Contenu | Droits |
|---|---|---|
| `~/.jazo/lab/state-passphrase` | phrase de passe de chiffrement des deux états (`openssl rand -hex 32`, générée au premier `make lab-bootstrap`) | 0600 |
| `~/.jazo/lab/app-credentials` | `SCW_ACCESS_KEY`, `SCW_SECRET_KEY`, `SCW_DEFAULT_PROJECT_ID` de l'application `jazo-lab` (poste local seulement) | 0600 |
| `~/.jazo/lab/dns-credentials` | même format, application `jazo-lab-dns` (copiée dans `cert-manager/scaleway-dns`) | 0600 |
| `~/.jazo/lab/pull-credentials` | même format, application `jazo-lab-pull` (copiée dans les Secrets `jazo-registry`) | 0600 |
| `~/.jazo/lab/bootstrap.tfstate` | état chiffré de `lab/bootstrap` | 0600 |
| `lab/out/kubeconfig`, `lab/out/jazo.yaml` | sorties de `lab/main` (ignorées par Git) | 0600 |

Le Makefile lit la clé personnelle avec `scw config get` et la phrase de passe
dans `TF_VAR_state_passphrase`, sans jamais les afficher. Perdre la phrase de
passe rend les états illisibles : la sauvegarder dans le gestionnaire de mots
de passe.

## Procédure

```sh
make lab-bootstrap     # une fois : projet, 3 applications et clés, bucket (~15 s)
make lab-plan          # facultatif : plan en lecture seule
make lab-apply         # cluster + pool CPU + registre + IP + DNS (GPU à 0, ~3 min)
export KUBECONFIG=$PWD/lab/out/kubeconfig
kubectl get nodes -o wide

make lab-gpu-on        # pool GPU à 1 nœud L4 (quota GPU requis)
make lab-gpu-off       # pool GPU à 0 : fin de toute session GPU

make lab-destroy       # détruit lab/main ; le bootstrap reste (coût ~0, ~1 min 30) ;
                       # l'état local ~/.jazo/clusters/jazo-lab est déplacé dans
                       # ~/.jazo/clusters/jazo-lab.destroyed-<horodatage>
make lab-verify-empty  # échoue si une ressource facturable reste
```

`make lab-apply` remet toujours le pool GPU à 0 (sauf `LAB_GPU=1`) : relancer
`make lab-gpu-on` après un `lab-apply` si une session GPU est en cours.

Autres cibles :

- `make lab-validate` : `tofu fmt -check`, `tofu init -backend=false` et
  `tofu validate` sur les deux racines, sans identifiants (aussi en CI, avec
  `go test -tags lab ./test/lab/`) ;
- `make lab-upgrade` : `./bin/jazo upgrade --cluster jazo-lab` avec la clé
  de poussée chargée depuis `~/.jazo/lab/app-credentials` (sans l'afficher) ;
  rafraîchit aussi les Secrets de tirage et DNS-01 ;
- `make lab-destroy-all` : `lab-destroy` puis destruction du bootstrap
  (applications, clés, bucket et ses états, projet), avec confirmation.

## Installer la plateforme sur le lab

Parcours complet chronométré, contrôles et destruction : `make lab-e2e`
(procédure, mesures, défauts corrigés et coûts constatés dans
[`docs/lab.md`](../docs/lab.md)). Pas à pas :

```sh
make lab-apply && make build && make lab-install
```

`make lab-install` exporte les variables de `~/.jazo/lab/app-credentials`
(dont `SCW_SECRET_KEY`, mot de passe de **poussée** du registre, jamais
affiché) puis lance `./bin/jazo install --config lab/out/jazo.yaml`. Ce
fichier, rendu par `lab/main` (`jazo.cloud.yaml.tftpl`), porte le kubeconfig,
le domaine, le registre (`rg.fr-par.scw.cloud/jazo-lab` ; poussées :
utilisateur `nologin`, mot de passe lu dans `SCW_SECRET_KEY` ; tirages :
`registry.pullAuth.credentialsFile: ~/.jazo/lab/pull-credentials`), l'IP
réservée et sa zone (`loadBalancerZone`, sortie `zone` de `lab/main`), les
sources autorisées (`loadBalancerSourceRanges`, variable `lb_source_ranges`,
défaut `["0.0.0.0/0"]`), `tls` (mode `dns01` ou `http01`, issuer `staging`,
courriel ACME `var.acme_email`, défaut `admin@jazo-groupe.fr`) et, en `dns01`,
`dns.credentialsFile: ~/.jazo/lab/dns-credentials`. Aucun secret n'y est
écrit, et la clé `jazo-lab` n'entre pas dans le cluster.

`jazo install` ne crée aucune ressource Scaleway : il vérifie le cluster, le
DNS (`api.<domaine>` → IP réservée) et le registre (`jazo preflight --config
lab/out/jazo.yaml` fait les mêmes contrôles), pousse l'image de l'opérateur
(amd64, architecture des nœuds) et `platform-core`, crée les secrets de tirage
`jazo-registry` (clé de tirage en lecture seule) et, en `dns01`,
`cert-manager/scaleway-dns` (clé DNS), puis attend que
le load balancer porte l'IP réservée. Avec l'issuer `staging`, les
certificats ne sont pas reconnus publiquement : utiliser
`curl --cacert ~/.jazo/clusters/jazo-lab/ca.crt` (racines Let's Encrypt de
staging). Passer en production : `TF_VAR_tls_issuer=prod make lab-apply`
(rend `tls.issuer: prod` dans `jazo.yaml`), puis `make lab-install`.

Après une rotation des clés (ci-dessous), relancer `make lab-install` ou
`make lab-upgrade` : les secrets de tirage et DNS-01 sont mis à jour depuis
les nouveaux fichiers.

### Exposition publique

Le load balancer publie sur son IP les cinq hôtes de la plateforme :
`api.<domaine>` (LiteLLM, dont son interface d'administration `/ui`),
`auth.<domaine>` (Keycloak, dont la console d'administration `/admin`),
`grafana.<domaine>`, `chat.<domaine>` (Open WebUI) et `console.<domaine>`
(API REST de JAZO, jeton porteur Keycloak exigé). Ils sont protégés par les
identifiants générés à l'installation (clé maître LiteLLM, mot de passe
administrateur Keycloak, SSO Grafana et chat), jamais par défaut, mais restent joignables de tout Internet.
Pour le lab, restreindre les sources au poste de travail :

```sh
TF_VAR_lb_source_ranges='["203.0.113.7/32"]' make lab-apply && make lab-install
```

`loadBalancerSourceRanges` de `jazo.yaml` devient la variable
`JAZO_LB_SOURCE_RANGES` du cluster, puis le champ
`loadBalancerSourceRanges` du Service d'Envoy, que le contrôleur Scaleway
traduit en ACL du load balancer (non validé en conditions réelles au
9 novembre 2026). À n'utiliser qu'en `dns01` : en `http01`, Let's Encrypt
doit joindre le port 80 depuis Internet.

### Rotation des clés

```sh
make lab-rotate-key
```

Les trois clés API sont recréées (`-replace` de `scaleway_iam_api_key.lab`,
`.dns` et `.pull`) : les anciennes sont révoquées et `app-credentials`,
`dns-credentials` et `pull-credentials` réécrits. Le cluster existant n'est
pas touché : relancer `make lab-install` (ou `make lab-upgrade`) pour mettre
à jour ses Secrets, et régénérer le kubeconfig par `make lab-apply`.

## Ce qu'on trouve dans le cluster

- Nœuds CPU : 2 × `POP2-2C-8G`, disque système de 50 Go (`cpu_root_volume_size_gb` ; le défaut du type, ~16 Go, sature depuis J2d) (6,15 Gio allouables chacun ; un seul nœud
  ne suffit pas : Keycloak et son import de realm demandent 1,7 Gio chacun,
  voir `docs/lab.md`), architecture **amd64** (le Mac de développement est
  arm64 : les images poussées doivent être amd64).
- Classe de stockage par défaut : `sbs-default` (CSI Scaleway Block Storage,
  `csi.scaleway.com`, `WaitForFirstConsumer`, expansion permise ; aussi
  `sbs-5k`, `sbs-15k`, `scw-bssd` et leurs variantes `-retain`),
  relevée au premier `make lab-apply`.
- Kubeconfig : jeton d'administration propre au cluster (pas la clé IAM),
  renouvelé à chaque `make lab-apply` d'un nouveau cluster.
- `lab/out/jazo.yaml` : configuration complète de `jazo install --profile
  cloud` (voir « Installer la plateforme sur le lab »).

Mesures du 9 novembre 2026 : `lab-apply` 174 s (pool CPU 2 min 37, nœud
`Ready` à la fin de l'apply), `lab-destroy` 90 s (pool 1 min 15), puis
`lab-verify-empty` vide. `api.lab.jazo-groupe.fr` résout vers l'IP réservée
dès la fin de l'apply (TTL 300).

Kapsule refuse un pool de taille 0 sur un cluster mutualisé : le pool GPU
n'existe que si `gpu_pool_size > 0`. Quota GPU accordé (L4-1-24G et
H100-1-80G en fr-par-2), mais le 9 novembre 2026 `L4-1-24G` était en rupture
de stock dans toutes les zones : le pool passe en `warning` et l'apply échoue ;
repli `TF_VAR_gpu_node_type=H100-1-80G make lab-gpu-on` (~2,87 €/h). Kapsule
installe lui-même le NVIDIA GPU Operator (pilote, device plugin, DCGM) ; nœud
GPU `Ready` en ~1 min 45, `nvidia.com/gpu` allouable en ~2 min 45 (voir
[`docs/lab.md`](../docs/lab.md)).

## Certificats

Le lab utilise par défaut le mode TLS `dns01` (sortie `tls_mode` de
`lab/main` : `dns01` dès que `domain` est défini, `http01` sinon, forçable par
`TF_VAR_tls_mode`) :

- **`dns01`** (défaut sur `lab.jazo-groupe.fr`) : un seul certificat Let's
  Encrypt joker `jazo-gateway/jazo-wildcard` pour `*.lab.jazo-groupe.fr` et
  `lab.jazo-groupe.fr` (secret `jazo-wildcard-tls`, partagé par les cinq
  écouteurs HTTPS), défi DNS-01 posé dans la zone `jazo-groupe.fr` par le
  webhook cert-manager de Scaleway (`scaleway-certmanager-webhook`, installé
  seulement dans ce mode). Aucun port 80 n'est nécessaire au défi.
- **`http01`** (repli) : un certificat par hôte (`api`, `auth`, `grafana`),
  défi HTTP-01 servi par l'écouteur `http` de la `Gateway` ; fonctionne avec
  n'importe quel nom qui résout vers l'IP du load balancer (par exemple
  `<ip>.sslip.io`).

L'émetteur est `letsencrypt-staging` par défaut (certificat non reconnu par
les navigateurs, mais sans limite de débit gênante) ; `letsencrypt-prod` est
une bascule explicite (`tls.issuer` de `jazo.yaml`).

Le mode `dns01` attend dans le cluster un Secret que `jazo install --profile
cloud` crée à partir de `~/.jazo/lab/dns-credentials` ;
il n'est jamais dans Git :

| Secret | Clés | Origine |
|---|---|---|
| `cert-manager/scaleway-dns` | `SCW_ACCESS_KEY`, `SCW_SECRET_KEY` | clé de l'application IAM `jazo-lab-dns` (droit `DomainsDNSFullAccess` sur le projet de la zone, rien d'autre) |

Le Secret doit exister avant que l'installation du webhook n'épuise ses
tentatives : le pod du webhook lit ses variables d'environnement dans ce
Secret et reste en `CreateContainerConfigError` tant qu'il manque, et le
`HelmRelease` `cert-manager/scaleway-certmanager-webhook` échoue après trois
tentatives (`install.remediation.retries: 3`). `jazo install` le crée
avant l'amorçage de Flux. Si le `HelmRelease` est déjà
en échec, créer le Secret puis relancer :

```sh
flux reconcile hr -n cert-manager scaleway-certmanager-webhook --force
# sans le CLI flux :
kubectl -n cert-manager annotate --overwrite helmrelease/scaleway-certmanager-webhook \
  reconcile.fluxcd.io/requestedAt="$(date +%s)" \
  reconcile.fluxcd.io/forceAt="$(date +%s)"
```

Pour le créer à la main (diagnostic) : `--from-env-file` lit le fichier sans
que la clé passe par la ligne de commande (visible dans `ps`) ni par
l'historique du shell ; la ligne `SCW_DEFAULT_PROJECT_ID` est ignorée par le
webhook.

```sh
kubectl -n cert-manager create secret generic scaleway-dns \
  --from-env-file="$HOME/.jazo/lab/dns-credentials"
```

`tls.mode` et `tls.issuer` de `lab/out/jazo.yaml` deviennent les variables
`JAZO_TLS_MODE` et `JAZO_TLS_ISSUER` du cluster.

## Coûts (HT, novembre 2026)

| Ressource | Prix | Au repos (après `lab-destroy`) |
|---|---|---|
| Plan de contrôle Kapsule mutualisé | gratuit | — |
| Nœuds CPU `POP2-2C-8G` (×2) | 0,0735 €/h par nœud (~107 €/mois pour 2) | 0 |
| Nœud GPU `L4-1-24G` | 0,79 €/h, facturé à la minute (~575 €/mois) | 0 |
| Nœud GPU `H100-1-80G` (repli) | ~2,87 €/h, facturé à la minute (~2 100 €/mois) | 0 |
| Load balancer LB-S + IP flexible | ~20 €/mois | 0 |
| Registre, disques | ~6 €/mois | 0 |
| Bucket d'état, applications IAM, enregistrements DNS | ~0 | ~0 |

Avec 60 h de L4 par mois et le pool CPU permanent : ~155 €/mois. Avec
`lab-destroy` après chaque session : quelques centimes par heure de session
CPU.
