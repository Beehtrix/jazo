# Recette « comme un client » — novembre 2026

Compte rendu de la Tâche 6 du [plan du livrable](../superpowers/plans/2026-11-18-livrable-client-connecte.md) (ADR 0014). Ce document n'est pas remis au client : il n'est pas copié dans l'archive.

État au 18 novembre 2026 : la recette `local` est jouée, sur trois candidats successifs ; la recette `cloud` l'est sur un quatrième, `v0.3.0-rc.4`, pendant une session payante du lab. Les sections « Cadre », « Déroulé » et « Écarts » décrivent la recette `local` ; la recette `cloud` a la sienne ensuite.

## Cadre

- **Méthode.** Un dossier vide hors du dépôt, avec la seule archive `darwin-arm64` et `SHA256SUMS`. Seul `LISEZMOI.md` a servi de mode d'emploi ; aucune commande du dépôt n'a été utilisée pour installer, vérifier ou désinstaller.
- **Qui.** La recette a été jouée par l'auteur du guide, pas par une personne extérieure au projet. Elle montre que le guide suffit à qui le suit à la lettre ; elle ne montre pas qu'il se comprend sans connaître le produit.
- **Poste.** Mac arm64 de 16 Go, Docker 29.1.5 avec 9,7 Gio, k3d v5.9.0. La machine était chargée : une dizaine d'autres conteneurs en service, mémoire d'échange presque pleine (9 à 11,5 Go utilisés). Les durées s'en ressentent.
- **Configuration.** Profil `local`, `name: jazo-recette`, ports 9080 et 9443, registre `jazo-recette-registry` sur le port 5112, domaine `127.0.0.1.sslip.io`. Tout est distinct du cluster de démonstration `jazo`, resté arrêté.
- **Candidats.** Tous construits par `make release` avec `RELEASE_UNSIGNED=1`, donc non signés : `v0.3.0-rc.1` (commit `d0758b8`), `v0.3.0-rc.2` (`fb7ee3f`, après les deux premières corrections), `v0.3.0-rc.3` (`171e052`, après les deux suivantes).

## Déroulé

| Étape du guide | Candidat | Résultat | Durée |
|---|---|---|---|
| Somme de contrôle (`shasum -a 256 --ignore-missing -c SHA256SUMS`) | rc.1, rc.3 | archive `OK` | — |
| Signature de `SHA256SUMS`, empreinte de la clé | — | **non jouée** : candidats non signés, `jazo-release.pub` n'est qu'un commentaire | — |
| Extraction, `jazo version` | rc.1, rc.3 | sept fichiers, version du candidat | — |
| `jazo preflight --config jazo.yaml` | rc.1, rc.3 | 8 contrôles verts | quelques secondes |
| `jazo install --config jazo.yaml` | rc.1 | succès | 18 min 01 s |
| | rc.3 | succès, « Open WebUI en service avec la clé du locataire chat » | 17 min 12 s |
| `jazo verify` aussitôt après l'installation | rc.1 | **« non recevable »** sur une plateforme saine (écarts 1 et 2) | — |
| `jazo verify --full --report recette.json` aussitôt après l'installation | rc.3 | 21 contrôles, 0 avertissement, 0 échec, 1 ignoré (`load-balancer`, sans objet en `local`) : « Plateforme recevable. » ; rapport en 0600, sans aucune clé | 28 s |
| Premiers pas (§8) : équipe, clé, appel, listes, modèles, adresses web, `jazo audit`, révocation, effacement, `jazo status` | rc.1 | tous joués ; la clé révoquée est refusée (401) aussitôt ; l'effacement du journal d'une équipe est constaté quelques minutes après | — |
| `jazo model deploy` | — | **non joué** : pas de GPU sur le poste | — |
| `jazo upgrade`, de rc.1 à rc.2 | rc.2 | « Révision : rc.1 → rc.2 », équipes et clés conservées | 2 min 48 s |
| `jazo verify` aussitôt après la mise à niveau | rc.2 | 15 contrôles, 0 échec | 8 s |
| `jazo upgrade` à version égale | rc.2 | **réconciliation rejouée** au lieu de « déjà à jour » (écart 4) | 3 min 03 s |
| | rc.3 | « plateforme déjà à jour », révision inchangée ; installation faite sous umask 077, mise à niveau sous umask 022 | 38 s |
| `jazo status` | rc.3 | colonne `PRÊT` : « oui » ou « en cours », jamais « non » ; aucun secret | — |
| Désinstallation `local` (§10) | rc.2, rc.3 | cluster, registre et état local supprimés ; un réseau Docker vide restait (écart 11) | moins d'une minute |

Détail de l'installation de rc.3 : registre et cluster en 20 s, Flux en 27 s, artefacts publiés à 0 min 50 s, réconciliation de la plateforme jusqu'à 15 min 18 s (dont cinq minutes pour la seule interface de chat), puis locataires et attente du chat jusqu'à 17 min 12 s.

## Écarts

Un écart est un endroit où le guide ne suffisait pas, ou où le produit ne faisait pas ce que le guide annonce.

| N° | Constat | Traitement |
|---|---|---|
| 1 | `jazo verify`, lancé juste après l'installation, refusait une plateforme saine : son contrôle `flux` comptait en échec les objets que Flux revérifie chaque minute. | **Corrigé** (`fb7ee3f`) : le contrôle patiente 60 s au plus. Rejoué sur rc.3 : recevable dès la fin de l'installation. |
| 2 | `jazo install` rendait la main avant que l'interface de chat ait redémarré avec sa clé : le chat ne répondait pas pendant une à quatre minutes. | **Corrigé** (`fb7ee3f`) : la dernière étape attend le chat, six minutes au plus. Rejoué sur rc.3 : `chat-ui` répond 200 aussitôt. |
| 3 | `jazo status` affichait « non » avec la raison `DependencyNotReady` pour des composants sains. | **Corrigé** (`171e052`) : « en cours ». Rejoué sur rc.3. |
| 4 | Une seconde `jazo upgrade` à version égale rejouait la réconciliation : le digest de l'artefact suivait l'umask du terminal (mêmes 130 fichiers, modes 0600 et 0700 contre 0644 et 0755). | **Corrigé** (`171e052`) : modes fixés. Rejoué sur rc.3 sous deux umask : même digest, « déjà à jour ». |
| 5 | L'adresse de la description OpenAPI de l'API d'administration répond 401 : elle demande le jeton d'un compte connecté à la console. Le guide la donnait comme une simple adresse. | **Guide corrigé.** Décision d'Ayo du 18 novembre : la description est jointe à l'archive (`openapi.yaml`, huitième fichier, à partir du candidat qui suit `rc.4`) ; la route garde son jeton. |
| 6 | Les deux commandes de vérification de la signature (§2) ne sont pas jouables sur un candidat non signé. | Attend la clé de signature réelle ; `make test-release` les joue avec une clé jetable. |
| 7 | Le guide demande que le port du registre soit libre ; `jazo preflight` contrôle les ports HTTP et HTTPS, pas celui-là. | Consigné. |
| 8 | L'adresse de la console n'est ni dans le résumé de fin d'installation ni dans `jazo status`. | **Guide corrigé** (il renvoie à son tableau des adresses). Consigné pour le produit. |
| 9 | Installation en 17 à 18 minutes, pour « 12 à 13 minutes » annoncées. | **Guide corrigé** : la durée d'un poste chargé est donnée. La limite de 15 min de l'e2e est à surveiller à la porte de fusion. |
| 10 | L'installation `local` change le contexte courant de `kubectl` sans le dire. | **Guide corrigé.** |
| 11 | Désinstallation : les trois commandes portent les noms de l'exemple, et laissent le réseau Docker `k3d-<nom>`, vide. | **Guide corrigé** : noms à adapter, quatrième commande. Vérifié : après elle, il ne reste ni conteneur, ni volume, ni réseau, ni état local, ni contexte `kubectl`. |
| 12 | Plateforme au repos, `jazo status` relevé toutes les six secondes : au moins un objet « en cours » dans 32 relevés sur 38. Sur un poste chargé, la chaîne des treize `Kustomization` (intervalle d'une minute, attente de la santé) ne s'arrête presque jamais. | Consigné. Ce n'est pas une panne, mais « en cours » y est l'état habituel ; allonger l'intervalle serait un choix d'architecture. |
| 13 | Au premier `jazo verify` sur rc.1, le contrôle `sso` a dépassé ses 10 s une fois ; pas reproduit ensuite. | Observation, attribuée à la charge du poste. |
| 14 | `jazo audit erase`, annulé à la confirmation, affiche « Effacement annulé. » et rend le code 0. | Observation, consignée. |
| 15 | Le commentaire de l'exemple `local` nomme le dossier d'état `~/.jazo/clusters/jazo` ; il suit en réalité `name`. | Observation ; le guide le dit à la désinstallation. |

## Recette `cloud` (candidat `v0.3.0-rc.4`)

Jouée le 18 novembre 2026 au soir, pendant une session payante du lab accordée par Ayo ([journal de la session](../lab.md#recette-cloud-du-livrable-client-18-novembre-2026)).

### Cadre

- **Méthode.** La même : un dossier vide hors du dépôt, l'archive `darwin-arm64` et `SHA256SUMS`, `LISEZMOI.md` pour seul mode d'emploi. Le dépôt n'a servi qu'à tenir le rôle de l'équipe d'infrastructure du client (`make lab-apply` : cluster, registre, adresse IP, enregistrements DNS, clés), puis à tout détruire. `make lab-install` n'a pas été utilisé.
- **Candidat.** `v0.3.0-rc.4` (commit `c295bec`), non signé.
- **Infrastructure.** Projet Scaleway `jazo-lab` : Kapsule en Kubernetes v1.37.1, deux nœuds `POP2-2C-8G`, aucun GPU, domaine `lab.jazo-groupe.fr`, load balancer sur une adresse réservée.
- **Configuration.** `exemples/jazo.cloud.yaml` copié sous le nom `jazo.yaml`, neuf valeurs changées à la main : nom, domaine, kubeconfig, espace de noms du registre, fichier de la clé de tirage, adresse du load balancer, adresse de contact, `tls.mode: http01`, section `dns` retirée. `tls.issuer: staging` au départ.
- **Ce qui avait été annoncé à Ayo** : `http01` d'abord ; en cas d'échec, le consigner et finir en `dns01`. `http01` a échoué à la première installation ; la cause a été cherchée et levée sur place, et la recette s'est poursuivie en `http01` (écart 20).

### Déroulé

| Étape du guide | Résultat | Durée |
|---|---|---|
| Somme de contrôle, extraction, `jazo version` | archive `OK`, sept fichiers, `v0.3.0-rc.4` | — |
| `jazo preflight --config jazo.yaml` | 8 contrôles verts, un avertissement attendu (aucun nœud GPU) | quelques secondes |
| `jazo install --config jazo.yaml` (`http01`, `staging`) | **échec à l'étape 8** : « délai de 20m0s dépassé, ressources Flux non prêtes », douze `Kustomization` en attente derrière `infra-configs` ; les cinq certificats n'étaient pas émis (écart 16) | 20 min 42 s |
| Suppression des cinq certificats avec `kubectl`, réconciliation d'`infra-configs` demandée | cinq certificats prêts | 30 s environ |
| `jazo install --config jazo.yaml`, relancé | succès, « Open WebUI en service avec la clé du locataire chat » | 8 min 55 s |
| `jazo status` | 11 `HelmRelease` et 15 `Kustomization` prêtes, deux modèles CPU en service, aucun secret | — |
| `jazo verify --full --report recette-cloud.json` | 21 contrôles : 18 `OK`, 1 avertissement (certificat de staging, attendu), **2 échecs à tort** (`sso` et `console`, écart 17) : « non recevable » sur une plateforme saine ; rapport sans aucune clé, aucune équipe `verify-…` laissée | 14 s |
| `jazo audit` | trois entrées : l'appel du contrôle `api-chat`, celui de l'équipe temporaire, le refus de la clé révoquée ; ni utilisateur final, ni clé, ni texte | — |
| `tls.issuer: prod` dans `jazo.yaml`, puis `jazo install --config jazo.yaml` | cinq certificats réémis par Let's Encrypt (production), valides jusqu'au 16 février 2027, acceptés par le magasin de certificats du système (`https://api.…` et `https://console.…` répondent 200 sans autorité ajoutée) | 1 min 30 s |
| `jazo verify --full` (binaire de l'archive) | `tls` passe à `OK`, plus aucun avertissement ; mêmes deux échecs à tort | 22 s |
| `jazo verify --full --report` (binaire construit avec la correction) | 21 contrôles `OK` : « Plateforme recevable. », code de sortie 0 | 20 s |

Les six contrôles de `--full` derrière un vrai load balancer et un vrai certificat : équipe temporaire prête en 2 s, clé émise en 2 s, appel réussi, clé révoquée refusée (401) aussitôt, équipe supprimée en 2 s ; l'appel du contrôle `api-chat` est retrouvé dans le journal d'audit 5 à 7 s après.

La durée d'une première installation `cloud` réussie d'une traite n'a pas été mesurée : la première a échoué, et la relance (8 min 55 s) reprenait une plateforme à moitié réconciliée.

### Écarts

| N° | Constat | Traitement |
|---|---|---|
| 16 | **En `tls.mode: http01`, la première installation échoue.** Les cinq certificats sont demandés une seconde après la création du load balancer ; Let's Encrypt ne joint pas encore le port 80 (« 400 urn:ietf:params:acme:error:connection ») et refuse les cinq demandes vingt secondes plus tard. cert-manager attend alors une heure avant de réessayer : `jazo install` s'arrête à son délai de 20 minutes. Une relance seule, qui ne supprime pas les certificats, n'a pas été essayée. | **Non corrigé.** Manœuvre jouée : vingt minutes plus tard, le port 80 répondait depuis Internet ; les cinq certificats ont été supprimés avec `kubectl`, Flux les a recréés, ils ont été émis en 30 s, et l'installation relancée a abouti. Guide et notes de version corrigés : le défaut et la manœuvre y sont décrits, `dns01` reste recommandé. Décision pour Ayo : corriger et rejouer sur un load balancer neuf (seconde session payante), ou remettre la version ainsi. |
| 17 | **`jazo verify` refusait une plateforme `cloud` saine** : « la connexion de Grafana aboutit sur auth.<domaine>:443, attendu : auth.<domaine> » et « la console annonce l'émetteur https://auth.<domaine>:443/realms/jazo, attendu : https://auth.<domaine>/realms/jazo ». Le profil `cloud` écrit `:443` dans les adresses qu'il donne à Grafana et à la console, Keycloak annonce son émetteur sans port, et les contrôles comparaient les deux écritures caractère par caractère. Invisible en `local`, où le port n'est pas celui par défaut. | **Corrigé** (`e30b387`) : comparaison sous forme canonique, comme le fait déjà `jazo-api`. Rejoué sur la même plateforme avec un binaire construit de la branche : recevable. Le binaire de l'archive rc.4 garde le défaut : il faut un nouveau candidat. |
| 18 | Le message d'échec de l'installation nomme douze `Kustomization` et aucun certificat : rien n'y conduit à la cause. Il a fallu `kubectl get certificate,challenge` et les événements du cluster. | Consigné. Le guide dit maintenant quoi regarder. |
| 19 | Le guide, les notes de version et le commentaire de l'exemple `cloud` disaient `http01` et `prod` jamais joués sur une installation réelle. | **Corrigés** : ils disent ce qui a été joué, et le défaut de l'écart 16. |
| 20 | Écart au déroulé annoncé : après l'échec de `http01`, la recette n'est pas passée en `dns01`. La cause a été cherchée, la manœuvre de l'écart 16 jouée, et la suite s'est faite en `http01`. | Conséquence : `dns01`, le réglage de l'exemple et celui que le guide recommande, n'a pas été joué avec l'archive ; il l'a été par toutes les sessions précédentes du lab, depuis le dépôt. |
| 21 | Le guide annonce qu'aucun `kubectl` n'est nécessaire ; la manœuvre de l'écart 16 en demande un. | **Guide corrigé.** |

## Ce que cette recette ne couvre pas

- La vérification de la signature (écart 6).
- En `cloud` : `tls.mode: dns01` avec l'archive (écart 20) ; une première installation `http01` qui aboutit sans manœuvre (écart 16) ; une installation directement en `tls.issuer: prod`, et `prod` avec `dns01` ; la connexion d'une personne à la console, au chat et à Grafana dans un navigateur (dernière vérification de la console les 15 et 16 novembre, depuis le dépôt) ; `jazo upgrade` depuis l'archive ; une restriction de `loadBalancerSourceRanges` ; la désinstallation selon le guide (le lab a été détruit par ses propres commandes) ; GPU et `jazo model deploy`.
- Les trois autres archives (`darwin-amd64`, `linux-amd64`, `linux-arm64`) : construites avec le candidat, jamais installées. `make test-release` ne contrôle que l'archive du poste et celle de `linux-amd64` (contenu, mode, propriétaire, cible du binaire) ; celles de `darwin-amd64` et `linux-arm64` n'ont été ouvertes par personne.
- Une mise à niveau depuis une version réellement remise : il n'y en a pas encore ; seuls les passages de rc.1 à rc.2 et de rc.3 à elle-même ont été joués.
- Un lecteur qui ne connaît pas le produit.

## Conclusion

Sur le candidat `v0.3.0-rc.3`, le parcours `local` du guide se joue de bout en bout depuis la seule archive : installation, `jazo verify --full` recevable aussitôt, mise à niveau « déjà à jour », désinstallation sans reste. Quatre défauts du produit ont été trouvés et corrigés en chemin ; le guide a été corrigé en six endroits (description OpenAPI, adresse de la console, durée, contexte `kubectl`, lecture de `jazo status`, désinstallation). 

Sur le candidat `v0.3.0-rc.4`, le parcours `cloud` se joue depuis la seule archive jusqu'à une plateforme servie sous des certificats reconnus, avec deux réserves. En `tls.mode: http01`, la première installation échoue et demande une manœuvre avec `kubectl` (non corrigé, documenté). `jazo verify` refusait à tort la plateforme (corrigé, pas encore dans une archive). `dns01`, que le guide recommande, n'a pas été rejoué avec l'archive.

Décisions d'Ayo du 18 novembre : la version `v0.3.0` est remise avec l'écart 16 documenté et `dns01` recommandé, sans nouvel essai payant ; la description OpenAPI est jointe à l'archive. Un candidat `v0.3.0-rc.5` est construit le 19 novembre avec la correction de `jazo verify` et la description OpenAPI (huit fichiers) ; il n'a pas été installé. Décisions d'Ayo du 19 novembre : la clé de signature réelle est générée ; l'archive sera remise par un lien à durée limitée vers un bucket privé Scaleway Object Storage, l'empreinte de la clé par un autre canal ; `http01` reste la valeur par défaut de `tls.mode` en profil `cloud` pour `v0.3.0` ([reste à faire](../livrable-reste-a-faire.md)).
