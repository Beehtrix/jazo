# ADR 0006 : TLS du lab sur `lab.jazo-groupe.fr`, DNS-01 joker par défaut

## Contexte

Le profil `cloud` (J2b) expose la plateforme sur Internet par le load balancer Scaleway d'Envoy Gateway, sur une IP flexible réservée par `lab/main`. Les trois hôtes (`api.`, `auth.`, `grafana.`) doivent présenter des certificats émis par une autorité publique : le CLI, les scripts de démo et un navigateur doivent pouvoir les vérifier sans CA privée à distribuer.

Le plan initial (D9 première version) prévoyait `<ip>.sslip.io` et un défi HTTP-01 par hôte. Deux limites :

- `sslip.io` est un domaine partagé : la limite de Let's Encrypt de 50 certificats par domaine enregistré et par semaine est commune à tous ses utilisateurs, et un lab détruit puis recréé redemande trois certificats à chaque session ;
- les URL `api.51-159-…sslip.io` ne sont pas présentables en démonstration.

Le 8 novembre 2026, Ayo a confirmé que la zone `jazo-groupe.fr` est hébergée chez Scaleway Domains and DNS (D9 révisée du [cadrage J2](../superpowers/plans/2026-11-08-j2-overview.md)).

## Décision

- **Domaine du lab** : `lab.jazo-groupe.fr`. `lab/main` crée les enregistrements `A` `lab` et `*.lab` de la zone `jazo-groupe.fr` (TTL 300) vers l'IP réservée, et les détruit avec le lab.
- **Mode `dns01` par défaut** (`tls.mode`, sortie `tls_mode` de `lab/main`) : un seul `Certificate` joker `jazo-gateway/jazo-wildcard` pour `*.lab.jazo-groupe.fr` et `lab.jazo-groupe.fr`, secret `jazo-wildcard-tls` partagé par les trois écouteurs HTTPS. Le défi DNS-01 est posé dans la zone par le webhook cert-manager de Scaleway (`scaleway-certmanager-webhook`, installé seulement dans ce mode). La clé de l'application IAM dédiée `jazo-lab-dns` (droit `DomainsDNSFullAccess` sur le projet de la zone, rien d'autre) est copiée par `jazo install` dans le Secret `cert-manager/scaleway-dns` depuis `~/.jazo/lab/dns-credentials` (`dns.credentialsFile`) ; elle n'est jamais dans Git ni dans `jazo.yaml`.
- **Mode `http01` en repli** : sans domaine (`TF_VAR_domain=""`), le domaine devient `<ip>.sslip.io` et chaque hôte a son `Certificate`, défi HTTP-01 servi par l'écouteur `http` de la `Gateway`. Forçable par `TF_VAR_tls_mode=http01`. Ce repli est couvert par les tests de manifestes et de configuration mais **non validé en conditions réelles** (toutes les sessions mesurées étaient en DNS-01).
- **Émetteur de staging par défaut** (`tls.issuer: staging`) : pas de limite de débit gênante pendant le développement. Le CLI ne fait alors confiance qu'aux racines de staging de Let's Encrypt embarquées (`internal/installer/letsencrypt-staging.pem`, copiées dans `~/.jazo/clusters/<nom>/ca.crt`), jamais à l'ensemble des racines du système. `tls.issuer: prod` (`TF_VAR_tls_issuer=prod`) est une bascule explicite, pour une démonstration.
- `jazo install` ne crée aucune ressource Scaleway : il reçoit le domaine, l'IP et la clé DNS, vérifie que `api.<domaine>` résout vers l'IP réservée (préflight) et que le Service d'Envoy l'obtient (étape 8).

## Conséquences

- Un seul certificat par session au lieu de trois, sur un domaine qui nous est propre : la limite de débit n'est plus partagée. Le port 80 n'est plus nécessaire à l'émission.
- Trois clés IAM distinctes (révision du 9 novembre 2026) : `jazo-lab` (OpenTofu et poussées d'images, poste local seulement), `jazo-lab-dns` (DNS-01, Secret `cert-manager/scaleway-dns`) et `jazo-lab-pull` (`ContainerRegistryReadOnly`, Secrets `jazo-registry`). Seules les deux dernières vivent dans le cluster tant que le lab existe. `DomainsDNSFullAccess` de `jazo-lab-dns` porte sur tout le projet de la zone (risque consigné dans `lab/README.md`, à réduire en isolant la zone dans un projet dédié).
- Les certificats de staging ne sont pas reconnus par les navigateurs : `curl --cacert ~/.jazo/clusters/jazo-lab/ca.crt`, ou une exception manuelle dans le navigateur.
- Let's Encrypt fait évoluer sa hiérarchie de staging : si la chaîne servie ne remonte plus aux racines embarquées, l'étape 9 de `jazo install` échoue sur une erreur de vérification TLS ; le fichier PEM se met à jour (source et date en en-tête).

## Mesures

Première installation réelle, 9 novembre 2026 ([`docs/lab.md`](../lab.md)) :

- certificat joker de staging pour `*.lab.jazo-groupe.fr` et `lab.jazo-groupe.fr` émis en ~3 min après le début de la réconciliation : un `Order`, deux défis TXT sur `_acme-challenge.lab.jazo-groupe.fr` (joker puis apex, sérialisés par cert-manager), enregistrements supprimés ensuite ;
- chaîne servie « (STAGING) Baloney Bulgur YE2 » ← « Yearning Yucca Root YE » ← signature croisée « Bogus Broccoli X2 » ← « Pretend Pear X1 » : vérifiée par les racines embarquées sans modification ;
- installation complète en 12 min 33 s, appel chat public en HTTP 200 avec `--cacert`, Grafana et Keycloak joignables en HTTPS, redirection HTTP → HTTPS en 301 ;
- effet de bord observé : le webhook a ramené le TTL de l'enregistrement `*.lab` à 60 s pendant le défi (rétabli à 300 s par le `make lab-apply` suivant).

## Alternatives écartées

- **`sslip.io` + HTTP-01 comme défaut** : limite de débit partagée, URL peu présentables ; conservé comme repli (testé hors ligne, non validé en conditions réelles).
- **Certificats auto-signés (CA locale du profil `local`)** : à distribuer à chaque client, contraire à l'objectif d'une plateforme joignable publiquement.
- **Émetteur de production par défaut** : un lab recréé plusieurs fois par semaine consommerait la limite de 5 certificats identiques par semaine.
