# JAZO — guide d'installation

Ce guide accompagne l'archive `jazo-<version>-<système>-<architecture>.tar.gz`. Il suffit à installer la plateforme, à la vérifier et à faire le premier appel : rien d'autre que l'archive n'est nécessaire, ni dépôt de code, ni outil de construction.

Deux installations sont décrites :

- **`cloud`** : sur un cluster Kubernetes Kapsule de Scaleway, avec ou sans GPU. C'est l'installation d'une équipe ;
- **`local`** : sur un poste, dans Docker, sans GPU. Elle sert à découvrir le produit avant de réserver quoi que ce soit.

Les limites de cette version sont dans [NOTES-DE-VERSION.md](NOTES-DE-VERSION.md) : lisez-les avant de commencer.

## 1. Contenu de l'archive

| Fichier | Rôle |
|---|---|
| `jazo` | l'outil en ligne de commande : il installe, vérifie, administre et met à niveau la plateforme. Il contient les manifestes de la plateforme et les programmes propres à JAZO ; les composants tiers sont téléchargés à l'installation |
| `LISEZMOI.md` | ce guide |
| `NOTES-DE-VERSION.md` | contenu et limites connues de la version |
| `VERSIONS.md` | version exacte de chaque composant installé |
| `exemples/jazo.cloud.yaml` | configuration d'exemple d'une installation `cloud` |
| `exemples/jazo.local.yaml` | configuration d'exemple d'une installation `local` |
| `jazo-release.pub` | clé publique qui a signé la version |
| `LICENSE`, `NOTICE` | licence AGPL-3.0 de JAZO et licences des composants tiers |
| `openapi.yaml` | description OpenAPI de l'API d'administration, celle qu'utilise la console |

À côté de l'archive, vous avez reçu `SHA256SUMS` (la somme de contrôle de chaque archive) et `SHA256SUMS.sig` (sa signature).

## 2. Vérifier l'archive

Faites cette vérification **avant de lancer `jazo`**. Elle demande OpenSSH 8.1 ou plus récent (`ssh -V`) et `shasum` (macOS) ou `sha256sum` (Linux), déjà présents sur ces systèmes.

Placez l'archive, `SHA256SUMS` et `SHA256SUMS.sig` dans un même dossier, sans autre archive JAZO, puis :

```bash
tar -xzf jazo-*.tar.gz
cd jazo-*/
awk '{print $3, $4}' jazo-release.pub | ssh-keygen -lf -
```

La dernière commande affiche l'**empreinte** de la clé publique, de la forme `256 SHA256:… (ED25519)`. Comparez-la à l'empreinte publiée **ailleurs que dans l'archive** : dans le README de https://github.com/jazo-ai/jazo et dans `SECURITY.md` (`SHA256:SIWrmz6iJ+sJXTuMBVGh25RxvRQ3kY52l1eWVGBySfA`), ou celle que votre interlocuteur JAZO vous a communiquée de vive voix. Si elles diffèrent, arrêtez-vous : l'archive ne vient pas de nous. Sans cette comparaison, les deux commandes suivantes ne prouvent rien, puisque la clé publique voyage avec l'archive.

```bash
ssh-keygen -Y verify -f jazo-release.pub -I release@jazo.ai -n jazo-release -s ../SHA256SUMS.sig < ../SHA256SUMS
(cd .. && shasum -a 256 --ignore-missing -c SHA256SUMS)
```

- la première doit répondre `Good "jazo-release" signature for release@jazo.ai …` : `SHA256SUMS` a bien été signé par cette clé ;
- la seconde doit répondre `jazo-…tar.gz: OK` : l'archive est celle que `SHA256SUMS` décrit. Sous Linux, remplacez `shasum -a 256` par `sha256sum`. L'option `--ignore-missing` est nécessaire : `SHA256SUMS` liste les archives de toutes les plateformes et vous n'en avez reçu qu'une.

Toute autre réponse (`FAILED`, `Could not verify signature`, aucun fichier vérifié) est un refus : n'utilisez pas l'archive et prévenez-nous.

**macOS.** Le binaire n'est pas notarisé par Apple. S'il a été téléchargé avec un navigateur, macOS refuse de le lancer tant que la marque de quarantaine n'est pas retirée, ce que vous faites une fois la vérification ci-dessus réussie :

```bash
xattr -d com.apple.quarantine jazo
```

(« No such xattr » signifie qu'il n'y avait pas de marque : rien à faire.)

Installez enfin la commande dans un dossier de votre `PATH` et contrôlez sa version :

```bash
sudo install -m 0755 jazo /usr/local/bin/jazo
jazo version
```

La version affichée est celle du nom de l'archive.

## 3. Prérequis de l'installation `cloud`

### Le poste d'où vous installez

- macOS ou Linux, arm64 ou amd64. Ni Docker ni `kubectl` ne sont nécessaires à l'installation (`kubectl` reste utile pour explorer le cluster, et sert à la manœuvre de la section 6 si une installation en `http01` s'arrête sur ses certificats).
- Accès réseau à l'API du cluster, au registre de conteneurs et, une fois la plateforme installée, à ses adresses (`https://api.<domaine>` et les autres).
- Ce poste garde l'état de l'installation (section 11) : c'est depuis lui que vous administrez et mettez à niveau.

### Le cluster

| Élément | Exigence | Ce qui a été éprouvé |
|---|---|---|
| Kubernetes | 1.35 ou plus récent | Kapsule 1.37.1, réseau Cilium |
| Nœuds sans GPU | assez de mémoire pour la plateforme : un seul nœud de 8 Go ne suffit pas | 2 nœuds `POP2-2C-8G` |
| Disque système des nœuds | 50 Go | avec le disque par défaut de ce type de nœud, les nœuds manquent d'espace et évincent la plateforme |
| Stockage | une classe de stockage par défaut | celle de Kapsule |
| Droits | un fichier kubeconfig d'administrateur du cluster | |
| GPU (facultatif) | un pool de nœuds GPU, pilotes NVIDIA fournis par Kapsule | `L4-1-24G` (24 Go) et `H100-1-80G` (80 Go) |

Sans nœud GPU, la plateforme s'installe et sert un petit modèle de démonstration sur processeur (`chat-default`) et le modèle de vectorisation des documents (`embed-default`). Les modèles du catalogue qui demandent un GPU restent en attente tant qu'aucun nœud GPU n'est présent. Le nombre de nœuds GPU ne s'ajuste pas tout seul : vous dimensionnez le pool.

### Le registre de conteneurs

Un espace de noms privé dans le Container Registry de Scaleway (par exemple sur `rg.fr-par.scw.cloud`), et **deux clés d'API** :

- une clé **de poussée** (droits `ContainerRegistryFullAccess` sur le projet), qui reste sur votre poste. Sa clé secrète est lue dans la variable d'environnement `SCW_SECRET_KEY` ;
- une clé **de tirage**, limitée à `ContainerRegistryReadOnly`, qui est copiée dans le cluster. Écrivez-la dans un fichier lisible par vous seul, une valeur par ligne :

```text
SCW_ACCESS_KEY=SCW…
SCW_SECRET_KEY=…
```

Le chemin de ce fichier va dans `registry.pullAuth.credentialsFile`. Sans cette section, c'est la clé de poussée qui est copiée dans le cluster : à éviter.

### L'adresse IP et le DNS

- Une **adresse IP flexible de Load Balancer** réservée chez Scaleway, dans la zone du cluster (`loadBalancerIP`, `loadBalancerZone`). La plateforme crée elle-même le load balancer sur cette adresse.
- Un **domaine réservé à la plateforme**, par exemple `ia.exemple.fr`, dont cinq noms pointent sur cette adresse : `api`, `auth`, `chat`, `console` et `grafana`. Un seul enregistrement générique `*.ia.exemple.fr` convient.
- La **zone DNS de ce domaine gérée chez Scaleway** (Domains and DNS), et une **troisième clé d'API** limitée à `DomainsDNSFullAccess`, dans un fichier du même format que la clé de tirage (`dns.credentialsFile`). Elle est copiée dans le cluster : elle y sert à prouver à Let's Encrypt que le domaine est le vôtre.

### Les certificats

Les certificats viennent de Let's Encrypt. Deux réglages dans la section `tls` :

- `mode: dns01`, celui de l'exemple : un seul certificat pour `*.<domaine>`, validé par un enregistrement que la plateforme écrit dans la zone DNS avec la troisième clé. Le load balancer peut alors être restreint à vos réseaux (`loadBalancerSourceRanges`). L'autre valeur, `http01`, se passe de zone chez Scaleway et de troisième clé : Let's Encrypt joint le port 80 de la plateforme, qui doit rester ouverte à tous (`0.0.0.0/0`), avec un certificat par nom ;
- `issuer: staging` délivre des certificats **de recette**, que les navigateurs signalent comme non reconnus ; `issuer: prod` délivre des certificats reconnus.

**Ce qui a été éprouvé.** Presque toutes nos installations réelles ont été faites en `dns01` avec `staging`. `http01` et `prod` ont été joués une fois, sur une même installation réelle, en novembre 2026. Le passage de `staging` à `prod` (changer `issuer`, relancer `jazo install`) a pris une minute et demie, et les certificats obtenus sont reconnus. En `http01`, en revanche, **la première installation a échoué** : les certificats ont été demandés à l'instant où le load balancer venait d'être créé, Let's Encrypt n'a pas pu joindre le port 80, et la demande suivante n'a lieu qu'une heure plus tard. Ce défaut n'est pas corrigé dans cette version ; la section 6 donne la manœuvre qui a débloqué notre installation. Nous recommandons donc `dns01` : commencez par `dns01` et `staging`, jouez la recette (section 7), puis passez à `prod`. Dites-nous ce que vous observez.

### Les sorties vers Internet

Cette version télécharge ses composants à l'installation : il n'y a pas de mode hors ligne. Les **nœuds du cluster** doivent joindre en HTTPS (port 443) :

| Usage | Hôtes |
|---|---|
| Images de conteneurs | `ghcr.io`, `docker.io`, `quay.io`, `registry.k8s.io`, `nvcr.io`, et les hôtes de stockage vers lesquels ces registres redirigent |
| Charts Helm | `charts.jetstack.io`, `cloudnative-pg.github.io`, `grafana-community.github.io`, `helm.openwebui.com`, `helm.scw.cloud`, `kedacore.github.io`, `nvidia.github.io`, `open-telemetry.github.io`, `prometheus-community.github.io`, ainsi que `ghcr.io` et `docker.io` |
| Modèles | `huggingface.co` et les hôtes de stockage vers lesquels il redirige |
| Certificats | `acme-staging-v02.api.letsencrypt.org` (`staging`), `acme-v02.api.letsencrypt.org` (`prod`) |
| Votre registre | l'hôte de `registry.host` |

Votre poste, lui, ne joint que l'API du cluster, votre registre et la plateforme.

## 4. Prérequis de l'installation `local`

- macOS ou Linux, arm64 ou amd64.
- Docker (Docker Desktop ou un démon Docker) avec **au moins 8 Go de mémoire** ; 10 à 12 Go pour être à l'aise, par exemple pour une mise à niveau.
- [k3d](https://k3d.io) 5.6.0 ou plus récent.
- Les ports `8080`, `8443` et `5111` libres. Ils ne sont publiés que sur `127.0.0.1` : la plateforme n'est pas joignable depuis le réseau.
- 20 Go de disque libre et un accès à Internet (environ 3 Go d'images et un petit modèle sont téléchargés).

## 5. Préparer la configuration et contrôler les prérequis

**`cloud`.** Copiez l'exemple, remplacez chaque valeur (les commentaires du fichier disent laquelle), exportez la clé de poussée du registre, puis lancez le contrôle :

```bash
cp exemples/jazo.cloud.yaml jazo.yaml
chmod 600 jazo.yaml
read -rs SCW_SECRET_KEY && export SCW_SECRET_KEY
jazo preflight --config jazo.yaml
```

(`read -rs` lit la clé sans l'afficher ni la laisser dans l'historique du terminal.)

**`local`.** Aucun fichier n'est nécessaire :

```bash
jazo preflight --profile local
```

`jazo preflight` ne modifie rien. Chaque ligne nomme un contrôle ; un échec est suivi de la correction à apporter. En `cloud`, les contrôles portent sur le kubeconfig, la version de Kubernetes, les nœuds, le GPU (un simple avertissement s'il n'y en a pas), la classe de stockage, vos droits, le DNS (`api.<domaine>` et `console.<domaine>` doivent déjà pointer sur `loadBalancerIP`), le registre et les fichiers de clés. Corrigez jusqu'à ce que tout soit vert : `jazo install` rejoue ces contrôles et s'arrête au premier échec.

## 6. Installer

```bash
jazo install --config jazo.yaml
```

ou, pour l'essai sur un poste :

```bash
jazo install --profile local
```

La commande enchaîne neuf étapes et affiche le temps écoulé à chacune. Durées mesurées : **13 à 14 minutes** en `cloud` sur le cluster décrit plus haut, **12 à 13 minutes** en `local` sur un Mac au repos, 17 à 18 minutes sur un Mac chargé (d'autres conteneurs en service, mémoire presque pleine). La dernière étape attend que l'interface de chat ait redémarré avec sa clé (une à quatre minutes ; si elle n'est pas revenue en six minutes, la commande l'écrit et se termine quand même : la plateforme s'utilise sans le chat). Elle se termine par les adresses de la plateforme et un exemple d'appel ; l'adresse de la console n'y figure pas encore, elle est dans le tableau ci-dessous. En `local`, l'installation fait du nouveau cluster le contexte courant de `kubectl` : si vous utilisez `kubectl` pour autre chose, revenez à votre contexte avec `kubectl config use-context <votre contexte>`.

Relancer `jazo install` est sans risque : ce qui existe est conservé. C'est aussi la façon d'appliquer un changement de `jazo.yaml` (prix du modèle de coût, durées de conservation, émetteur des certificats). Si la réconciliation dépasse le délai (20 minutes par défaut), relancez avec `--timeout 30m`.

**En `tls.mode: http01`, si l'installation s'arrête sur ce délai**, regardez les certificats avant de relancer (il faut `kubectl` et le fichier kubeconfig du cluster) :

```bash
kubectl --kubeconfig ~/.kube/jazo-kapsule.yaml get certificate -n jazo-gateway
curl -sI http://api.ia.exemple.fr/
```

Si les cinq certificats ne sont pas prêts (`READY` à `False`) alors que la seconde commande obtient une réponse, même une erreur 404, la demande de certificats est partie avant que le load balancer soit joignable, et la plateforme ne la refera qu'une heure plus tard. Relancer `jazo install` ne supprime pas ces certificats (nous n'avons pas essayé la relance seule). Supprimez les certificats, demandez à la plateforme de les recréer, puis relancez :

```bash
kubectl --kubeconfig ~/.kube/jazo-kapsule.yaml delete certificate -n jazo-gateway jazo-api jazo-auth jazo-chat jazo-console jazo-grafana
kubectl --kubeconfig ~/.kube/jazo-kapsule.yaml annotate kustomization -n flux-system infra-configs reconcile.fluxcd.io/requestedAt="$(date +%s)" --overwrite
jazo install --config jazo.yaml
```

C'est ce que nous avons fait lors de notre essai : les cinq certificats ont été émis en trente secondes, et l'installation relancée a abouti en neuf minutes. Si la seconde commande n'obtient aucune réponse, le problème est ailleurs : vérifiez que les noms de la plateforme pointent sur `loadBalancerIP` et que `loadBalancerSourceRanges` laisse passer tout Internet, ce que `http01` exige.

Les adresses de la plateforme :

| Service | `cloud` | `local` |
|---|---|---|
| API des modèles (compatible OpenAI) | `https://api.<domaine>` | `https://api.127.0.0.1.sslip.io:8443` |
| Console d'administration | `https://console.<domaine>` | `https://console.127.0.0.1.sslip.io:8443` |
| Interface de chat | `https://chat.<domaine>` | `https://chat.127.0.0.1.sslip.io:8443` |
| Grafana | `https://grafana.<domaine>` | `https://grafana.127.0.0.1.sslip.io:8443` |
| Keycloak (comptes et connexion unique) | `https://auth.<domaine>` | `https://auth.127.0.0.1.sslip.io:8443` |

## 7. Vérifier l'installation

```bash
jazo verify
jazo verify --full --report recette.json
```

`jazo verify` joue la recette de la plateforme depuis votre poste : état local, API Kubernetes, synchronisation des manifestes, certificats, opérateur, modèles, load balancer, certificat TLS, un court appel au modèle, Keycloak, Grafana, interface de chat, console, puis la présence de cet appel dans le journal d'audit. Quinze contrôles, de quelques secondes à trois minutes au plus (le délai par défaut, que `--timeout` relève). Le contrôle de synchronisation patiente jusqu'à une minute quand une réconciliation est en cours ; s'il échoue avec « encore en réconciliation », relancez la commande un peu plus tard.

```text
OK      api-chat       chat-default a répondu : « Bonjour ! » (2,4 s)
ÉCHEC   grafana        GET https://grafana.ia.exemple.fr/api/health → HTTP 503
        correction : lire « jazo status »
```

- chaque ligne porte `OK`, `AVERT`, `ÉCHEC` ou `IGNORÉ` ; un échec est suivi de sa correction ;
- la dernière ligne est le verdict : « Plateforme recevable. » ou « Plateforme non recevable : N contrôle(s) en échec. » (le code de sortie vaut alors 1) ;
- un avertissement ne refuse pas la plateforme. Avec `issuer: staging`, attendez-vous à celui du certificat de recette.

`--full` joue en plus le parcours d'un client, six contrôles de plus : la commande crée une équipe temporaire `verify-…` et une clé, appelle le modèle avec cette clé, la révoque, vérifie qu'elle est refusée, puis supprime l'équipe. Comptez quelques minutes. Si une équipe `verify-…` restait malgré tout, la commande la nomme et donne la commande qui la supprime.

`--report` écrit le même résultat en JSON. **Ce rapport ne contient aucun secret** : c'est la pièce à joindre à une demande d'aide (section 12), et la preuve de recette à conserver.

Hormis l'équipe temporaire de `--full`, la vérification ne modifie rien : sa seule trace est l'appel au modèle, visible dans le journal d'audit.

## 8. Premiers pas

Les commandes ci-dessous visent l'installation nommée `jazo` ; `--cluster <nom>` en vise une autre.

### Une équipe, une clé, un appel

```bash
jazo tenant create equipe-a --display-name "Équipe A" --token-quota 1000000 --models chat-default
jazo key create application --tenant equipe-a
```

Une **équipe** (un « locataire ») a ses modèles autorisés, son quota mensuel de jetons et ses clés. `key create` affiche la clé **une seule fois** : copiez-la aussitôt dans votre gestionnaire de secrets.

L'API est compatible avec celle d'OpenAI : tout client OpenAI fonctionne avec l'adresse `https://api.<domaine>/v1` et cette clé.

```bash
read -rs CLE && export CLE
curl -s https://api.ia.exemple.fr/v1/chat/completions \
  -H "Authorization: Bearer $CLE" -H 'Content-Type: application/json' \
  -d '{"model":"chat-default","messages":[{"role":"user","content":"Dis bonjour en un mot."}],"max_tokens":16}'
```

Avec des certificats de recette (`issuer: staging`) ou en `local`, ajoutez `--cacert ~/.jazo/clusters/jazo/ca.crt` à `curl` ; en `local`, l'adresse est `https://api.127.0.0.1.sslip.io:8443`.

```bash
jazo tenant list
jazo key list --tenant equipe-a
jazo key revoke application --tenant equipe-a
```

Au dépassement du quota, toutes les clés de l'équipe sont refusées, dans un délai qui peut atteindre deux minutes ; le changement de mois ou un quota relevé les rétablit.

### Les modèles

```bash
jazo model list
jazo model deploy gpt-oss-20b
```

`model list` affiche le catalogue, avec la mémoire GPU que chaque modèle demande, et les modèles déployés. `model deploy` déploie une entrée du catalogue pour toutes les équipes ; avec `--tenant equipe-a`, le modèle est réservé à cette équipe. Le premier déploiement d'un modèle sur GPU prend de 10 à 13 minutes (une image de 9 Go, puis les poids du modèle). `gpt-oss-20b` tient sur un GPU de 24 Go ; les plus grands modèles du catalogue demandent 80 Go.

### La console, le chat, Grafana

Le compte d'administration s'appelle `admin`. Son mot de passe s'affiche avec :

```bash
jazo status --show-secrets
```

(`jazo status`, sans option, affiche l'état de la plateforme, des équipes et des modèles, sans aucun secret. Dans sa première table, « en cours » désigne un composant que la plateforme est en train de revérifier, ce qu'elle fait chaque minute : ce n'est pas une panne. « non » en est une. Un composant qui reste « en cours » plus de quelques minutes mérite un `jazo verify`, qui tranche.)

- **Console** (`https://console.<domaine>`) : équipes, modèles, clés, journal d'audit et vues de pilotage. Chaque action y affiche la commande `jazo` équivalente.
- **Chat** (`https://chat.<domaine>`) : choisissez « Continuer avec JAZO ». C'est l'interface des personnes qui n'écrivent pas de code ; elles peuvent y déposer des documents.
- **Grafana** (`https://grafana.<domaine>`) : six vues (capacité GPU, coûts, modèles, usage, conformité et audit, santé de la plateforme), réservées aux administrateurs de la plateforme.

Les comptes se créent dans Keycloak (`https://auth.<domaine>`, royaume `jazo`, compte `admin`). Un compte sans groupe particulier utilise le chat. Le groupe `platform-admins` donne tous les droits ; `tenants/<équipe>/<équipe>.admins` et `tenants/<équipe>/<équipe>.viewers` donnent à la console l'administration ou la lecture d'une seule équipe.

### Le journal d'audit

```bash
jazo audit
jazo audit --tenant equipe-a --since 24h --status failure
jazo audit erase --tenant equipe-a
```

Chaque appel laisse une entrée : équipe, clé, modèle, jetons, durée, statut, et l'adresse e-mail de la personne quand l'appel vient du chat. Jamais la question ni la réponse. `audit erase` efface du journal toutes les entrées d'une équipe ; ce que cet effacement ne couvre pas est décrit dans les notes de version.

### La documentation des API

- API des modèles : celle d'OpenAI (`/v1/chat/completions`, `/v1/embeddings`, `/v1/models`), à l'adresse `https://api.<domaine>/v1`.
- API d'administration, celle qu'utilise la console : sa description OpenAPI est servie par la plateforme, à l'adresse `https://console.<domaine>/api/v1/openapi.yaml`. Comme le reste de cette API, cette adresse n'accepte ni clé d'API ni appel anonyme : elle demande le jeton d'accès d'un compte connecté à la console (en-tête `Authorization: Bearer <jeton>`) et répond 401 sans lui. La même description est jointe à l'archive : [openapi.yaml](openapi.yaml).
- Chaque commande a son aide : `jazo --help`, `jazo tenant create --help`.

## 9. Mettre à niveau

Une nouvelle version arrive sous la forme d'une nouvelle archive. Vérifiez-la (section 2), lisez ses notes de version, remplacez la commande `jazo`, puis :

```bash
jazo version
jazo upgrade
jazo verify
```

En `cloud`, exportez d'abord la clé de poussée du registre, comme pour l'installation. `jazo upgrade` met la plateforme à la version de la commande, attend que tout soit appliqué et affiche « Révision : <précédente> → <nouvelle> ». Les équipes, les clés, les modèles et les données sont conservés. Le retour à une version antérieure n'est pas garanti : faites la mise à niveau sur une plateforme de recette avant celle de production.

## 10. Désinstaller

**`local`.** Quatre commandes suppriment le cluster, le registre, le réseau Docker du cluster et l'état local :

```bash
k3d cluster delete jazo
k3d registry delete k3d-jazo-registry
docker network rm k3d-jazo
rm -rf ~/.jazo/clusters/jazo
```

Ces noms sont ceux de l'exemple. Si votre `jazo.yaml` porte un autre `name` ou un autre `registry.name`, mettez-les à la place de `jazo` et de `jazo-registry` (le registre et le réseau gardent le préfixe `k3d-`). k3d laisse ce réseau, vide, après les deux premières commandes ; si Docker répond qu'il n'existe pas, il n'y a rien à faire.

**`cloud`.** Cette version n'a pas de commande de désinstallation. Pour retirer la plateforme, supprimez chez votre hébergeur : le cluster, avec ses volumes et son load balancer ; les images `jazo/…` de l'espace de noms du registre ; les enregistrements DNS ; l'adresse IP réservée et les clés d'API si elles ne servent plus. Supprimez ensuite `~/.jazo/clusters/jazo` sur votre poste. **Toutes les données sont perdues.**

## 11. Où sont les secrets, que sauvegarder

Sur votre poste, `~/.jazo/clusters/jazo/` contient l'état de l'installation :

| Fichier | Contenu |
|---|---|
| `admin.key` | la clé d'API d'administration de l'équipe `default` |
| `ca.crt` | l'autorité à passer à `curl --cacert` (en `local` et avec des certificats de recette ; absente avec `issuer: prod`) |
| `cluster.yaml` | adresses, version installée, configuration, historique des mises à niveau |
| `kubeconfig` | accès au cluster (`local` seulement ; en `cloud`, c'est votre propre fichier qui est utilisé) |

**À sauvegarder, à l'abri des regards** : ce dossier, votre `jazo.yaml`, le fichier kubeconfig et les fichiers de clés. Ils donnent tous les droits sur la plateforme.

Les autres secrets (mots de passe de Keycloak, de Grafana et des bases de données, clés des équipes) sont dans des `Secret` du cluster : qui administre le cluster les lit. La commande `jazo` ne les affiche jamais, sauf le mot de passe `admin` avec `--show-secrets`.

**Les données de la plateforme ne sont pas sauvegardées par cette version** : bases de données, documents et conversations du chat, journal d'audit. Tant que ce n'est pas le cas, appuyez-vous sur les instantanés de volumes de votre hébergeur.

## 12. Obtenir de l'aide

Joignez à votre demande :

```bash
jazo version
jazo verify --report recette.json
jazo status
```

c'est-à-dire la version, le fichier `recette.json` et la sortie de `jazo status` **sans** `--show-secrets`. Aucun des trois ne contient de secret. N'envoyez jamais `admin.key`, un fichier kubeconfig ni une clé d'API.
