# ADR 0014 : livrable client « connecté » — une archive signée par plateforme et une recette intégrée au CLI

Date : 18 novembre 2026 (après J3c ; décisions D50 à D57 du plan `docs/superpowers/plans/2026-11-18-livrable-client-connecte.md`, relues par Ayo le même jour et confirmées par lui après la recette, révisables avant fusion).

## Contexte

Jusqu'ici, JAZO ne s'installe que depuis le dépôt : `make build`, puis `./bin/jazo install`. Un client n'a ni le dépôt, ni Go, ni Node.js. Demande d'Ayo du 18 novembre 2026, après l'essai du chat sur le lab : préparer un livrable et le tester « comme pour un client final ».

Constats qui cadrent la décision :

- Le binaire `jazo` embarque déjà tout ce qu'il pousse : l'état désiré (`platform-core`), l'image de l'opérateur et celle de `jazo-api` avec la console (ADR 0004, 0011, 0012). Il n'a besoin ni de Docker pour ces images ni d'un accès à un dépôt Git chez le client (spécification, §5.1 et §5.2).
- Il se compile en statique pour quatre plateformes depuis le Mac (essai du 18 novembre : `CGO_ENABLED=0`, `-trimpath`, `-s -w` ; 181 à 186 Mo par binaire, 57 Mo une fois compressé ; la version `darwin-arm64` s'exécute).
- La version du binaire devient l'étiquette de l'artefact OCI et de l'image de l'opérateur ; une version `dev` ou `-dirty` donne `dev-<heure>` (`internal/installer`). Le dépôt n'a aujourd'hui aucune étiquette Git.
- Le profil `cloud` est écrit pour Scaleway : clés du registre Scaleway, webhook DNS-01 Scaleway, zone du load balancer.
- La recette d'une installation existe, mais en `bash` (`scripts/lab-e2e.sh`), avec `jq`, `curl`, `openssl` et `kubectl`, et des chemins du lab.
- Sur le poste de construction, `cosign` et `minisign` sont absents ; `ssh-keygen` (OpenSSH 10.2) et `shasum` sont présents, comme sur tout macOS et toute distribution Linux récente.
- La CI n'exécute que les tests rapides (2 000 minutes par mois) ; la porte de fusion est locale.

## Décision

1. **Périmètre « connecté » (D50)** : le livrable couvre le profil `cloud` tel qu'il existe — cluster Kubernetes ≥ 1.35 fourni par le client chez Scaleway, registre Scaleway, sortie Internet du cluster vers les registres publics et Hugging Face — et le profil `local` pour un essai sur un poste. Les autres hébergeurs, le profil `onprem` et le mode hors ligne n'en font pas partie.
2. **Une archive par plateforme (D51)** : `jazo-<version>-<os>-<arch>.tar.gz` pour `darwin-arm64`, `darwin-amd64`, `linux-amd64` et `linux-arm64`. Chacune contient un dossier `jazo-<version>/` avec le binaire `jazo` (statique), `LISEZMOI.md` (guide d'installation), `NOTES-DE-VERSION.md`, `VERSIONS.md`, `exemples/jazo.cloud.yaml`, `exemples/jazo.local.yaml`, `jazo-release.pub` et `openapi.yaml` (description de l'API d'administration, jointe le 18 novembre 2026 après la recette : la route qui la sert exige un jeton). Le client ne compile rien.
3. **Version (D52)** : étiquette Git SemVer `vX.Y.Z`, candidats `vX.Y.Z-rc.N` ; première version `v0.3.0`. `make release` refuse un arbre modifié et toute version hors de ce motif.
4. **Intégrité et origine (D53)** : `SHA256SUMS` liste les quatre archives ; `SHA256SUMS.sig` en est la signature SSH ed25519 (`ssh-keygen -Y sign`, espace de noms `jazo-release`). Le client vérifie avec `ssh-keygen -Y verify` puis `shasum -a 256 -c`, sans rien installer. La clé privée reste hors du dépôt (`~/.jazo/release/signing-key`, 0600) ; la clé publique est versionnée (`docs/client/jazo-release.pub`) et son empreinte est transmise au client par un second canal. `cosign` reste réservé à la signature de l'artefact OCI (spécification, J4).
5. **Recette intégrée : `jazo verify` (D54)** : la commande porte en Go les contrôles de `scripts/lab-e2e.sh` et s'exécute sur `local` comme sur `cloud` à partir de l'état local du cluster. Sans option, elle ne fait que lire et envoie un seul appel au modèle (16 jetons) ; `--full` ajoute un aller-retour produit (locataire temporaire, clé, appel, révocation, suppression) dont tout ce qui est créé porte le préfixe `verify-` et est supprimé. Chaque contrôle est borné dans le temps, un échec n'arrête pas les suivants, et chaque ligne donne la correction à appliquer. `--report` écrit un JSON en 0600, sans secret. Code de sortie 1 si un contrôle échoue ; un avertissement ne refuse pas la plateforme.
6. **Trois niveaux de test (D55)** : tests unitaires de `internal/verify` sur des faux, dans `make test` (donc en CI) ; `make test-release`, local, construit une version avec une clé jetable et vérifie archives, sommes et signature ; `make e2e` appelle `jazo verify --full` sur le cluster d'e2e, à la porte de fusion. S'y ajoute une recette manuelle depuis un dossier vide, avec la seule archive et son guide.
7. **Documentation client versionnée (D56)** : `docs/client/` (guide d'installation, notes de version avec les limites connues, exemples de `jazo.yaml`), recopiée dans l'archive. Un test de politique charge les exemples et vérifie que chaque commande `jazo` citée par le guide existe.
8. **Aucune publication automatique (D57)** : `make release` écrit dans `dist/` et s'arrête là. Aucun workflow de release ; le canal de remise au client est choisi par Ayo.

## Conséquences

- **La version devient un engagement** : une archive remise à un client porte une étiquette Git qui ne bouge plus. `jazo upgrade` chez un client suppose une archive plus récente, donc un nouveau binaire.
- **Une clé à garder** : qui détient `~/.jazo/release/signing-key` peut signer une archive au nom de JAZO. La perdre oblige à diffuser une nouvelle clé publique à chaque client ; elle n'a pas de phrase secrète tant qu'elle ne quitte pas le poste de construction, ce qui est à revoir avant une remise à plus d'un client.
- **macOS** : le binaire n'est ni signé par un certificat Apple ni notarisé. Téléchargé par un navigateur, il est mis en quarantaine par Gatekeeper ; le guide donne la commande qui lève la quarantaine après vérification de la signature de l'archive.
- **Une seule recette** : le client, l'e2e local et le script du lab lancent le même `jazo verify`. Un contrôle ajouté profite aux trois ; un contrôle faux les trompe tous les trois, d'où des tests d'échec pour chaque contrôle.
- **`jazo verify --full` écrit dans le journal d'audit** : les appels du locataire temporaire y restent après sa suppression. C'est voulu (ils prouvent la recette) et dit dans l'aide de la commande.
- **Archives lourdes** : quatre fois 57 Mo par version ; `make release` et `make test-release` ne tournent pas en CI.
- **Ce que le livrable ne promet pas** est écrit dans les notes de version : un seul hébergeur, pas de mode hors ligne, aucune sauvegarde intégrée, effacement qui ne couvre ni une personne seule ni les fichiers et conversations du chat, pas de désinstallation en profil `cloud`.

## Alternatives écartées

- **Livrer `scripts/lab-e2e.sh` comme recette** : demande quatre outils chez le client et connaît les chemins du lab.
- **Image de conteneur du CLI, paquet Homebrew** : un prérequis de plus (Docker) ou un canal public, pour un produit remis à quelques clients.
- **`cosign sign-blob` ou GPG pour les archives** : un outil à installer des deux côtés, ou un trousseau à gérer chez le client. `cosign` garde son rôle prévu pour l'artefact OCI.
- **Généraliser le profil `cloud` à d'autres hébergeurs avant de livrer** : un chantier en soi, non mesuré ; le livrable dit ce qui est vrai aujourd'hui.
- **Release GitHub automatique à chaque étiquette** : consomme le quota de CI et publie vers l'extérieur sans décision.

## Reporté

Mode hors ligne (étape suivante, spécification C4 et O6), autres hébergeurs et `onprem`, signature `cosign` de l'artefact OCI (J4), notarisation Apple, `jazo uninstall`, sauvegarde, autoscaling des nœuds GPU : consignés dans `docs/livrable-reste-a-faire.md`.

## Vérification

- `go test ./internal/verify/...` : moteur de contrôles (ordre, borne de temps, panique, interruption), rapport (0600, écriture atomique, libellés français), puis un test nominal et un test d'échec par contrôle.
- `make test-release` : contenu exact de l'archive, sommes, signature valide, échec sur un octet modifié et sur une autre clé.
- `make e2e` : `jazo verify --full` rend 0 et ne laisse aucun locataire `verify-*`.
- Recette depuis un dossier vide : `docs/client/recette-2026-11.md`.
