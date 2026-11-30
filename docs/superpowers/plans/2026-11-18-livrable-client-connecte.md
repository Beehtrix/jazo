# Livrable client « connecté » — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Un client reçoit une archive signée par plateforme, la vérifie, installe JAZO sur son cluster avec le seul binaire `jazo` et un guide, puis lance `jazo verify` qui lui dit, contrôle par contrôle, si la plateforme est recevable ; nous rejouons ce parcours nous-mêmes depuis un dossier vide, sans le dépôt ni `make`.

**Architecture:** Trois pièces. (1) Une commande `jazo verify` (paquet `internal/verify`), qui porte en Go les contrôles de `scripts/lab-e2e.sh` et s'exécute sur les profils `local` et `cloud` à partir de l'état local du cluster. (2) Une cible `make release` (`scripts/release.sh`) qui compile `jazo` en statique pour quatre plateformes, assemble une archive par plateforme et signe la liste des sommes SHA-256. (3) Une documentation client (`docs/client/`) recopiée dans l'archive. Rien n'est publié automatiquement : les archives restent dans `dist/`.

**Tech Stack:** Go `1.27.0` (cobra, client-go, bibliothèque standard : `net/http`, `crypto/tls`, `encoding/json`), aucune dépendance Go nouvelle ; `bash`, `tar`, `shasum`, `ssh-keygen -Y` (OpenSSH ≥ 8.1, présent sur macOS et Linux) ; aucun outil à installer, ni chez nous ni chez le client.

**Spec:** `docs/superpowers/specs/2026-11-07-jazo-platform-design.md` §5.1 (CLI : « un binaire statique Go, multi-arch »), §5.2 (état désiré en artefact OCI, pas de prérequis Git chez le client), C4 et O6 (hors ligne préparé, pas livré). Source des contrôles : `scripts/lab-e2e.sh`. Constats repris : `docs/j3c-reste-a-faire.md` (branche `docs-test-guide`), `docs/j3b-reste-a-faire.md` (effacement). Décisions D50 à D57 ci-dessous.

## Décisions du constructeur (à relire par Ayo ; révisables avant fusion)

| N° | Décision | Pourquoi | Alternative écartée |
|---|---|---|---|
| D50 | **Périmètre « connecté »** : le livrable couvre le profil `cloud` tel qu'il existe (cluster Kubernetes ≥ 1.35 fourni par le client **chez Scaleway**, registre Scaleway, sortie Internet du cluster vers les registres publics et Hugging Face) et le profil `local` pour un essai sur un poste. Autres hébergeurs, `onprem` et hors ligne sont hors livrable et consignés | le profil `cloud` lit aujourd'hui des clés Scaleway (registre, DNS-01, zone du load balancer) ; promettre plus serait faux | généraliser le profil `cloud` avant de livrer |
| D51 | **Une archive par plateforme** : `jazo-<version>-<os>-<arch>.tar.gz` pour `darwin-arm64`, `darwin-amd64`, `linux-amd64`, `linux-arm64`, contenant un dossier `jazo-<version>/` avec `jazo`, `LISEZMOI.md`, `NOTES-DE-VERSION.md`, `VERSIONS.md`, `exemples/jazo.cloud.yaml`, `exemples/jazo.local.yaml`, `jazo-release.pub`, et depuis le 18 novembre `openapi.yaml` (décision d'Ayo après la recette). Binaire statique (`CGO_ENABLED=0`, `-trimpath`, `-s -w`). Essai du 18 novembre : les quatre cibles se compilent depuis le Mac, 181 à 186 Mo chacune, 57 Mo compressées | le client ne compile rien et n'a pas accès au dépôt | image de conteneur du CLI ; paquet Homebrew |
| D52 | **Version** : étiquette Git SemVer `vX.Y.Z`, candidats `vX.Y.Z-rc.N`. Première version : `v0.3.0` (J3 et ce livrable). `make release` prend `RELEASE_VERSION`, sinon l'étiquette exacte de `HEAD` ; il refuse un arbre modifié et toute version hors du motif `^v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[0-9]+)?$` | la version du binaire devient l'étiquette de l'artefact OCI ; une version `dev` ou `-dirty` donnerait `dev-<heure>` chez un client | numéro de jalon ; date |
| D53 | **Intégrité et origine** : `SHA256SUMS` (les quatre archives) et `SHA256SUMS.sig`, signature SSH ed25519 (`ssh-keygen -Y sign -n jazo-release`). Le client vérifie avec `ssh-keygen -Y verify` et `shasum -a 256 -c`. Clé privée hors dépôt (`~/.jazo/release/signing-key`, 0600), clé publique dans `docs/client/jazo-release.pub` ; son empreinte est donnée au client par un second canal. `RELEASE_UNSIGNED=1` produit une version sans signature (tests) | rien à installer des deux côtés ; cosign est absent du Mac et reste réservé à l'artefact OCI (spec, J4) | cosign `sign-blob` ; GPG (gestion de trousseau chez le client) |
| D54 | **`jazo verify`, recette intégrée** : sans option, des lectures et un seul appel au modèle (16 jetons, clé d'administration) ; `--full` ajoute un aller-retour produit (locataire temporaire, clé, appel, révocation, suppression). Sortie : une ligne par contrôle (`OK`, `AVERT`, `ÉCHEC`, `IGNORÉ`) avec la correction à appliquer ; `--report <fichier>` écrit un JSON en 0600 ; code de sortie 1 si un contrôle échoue | le client et nous lançons la même recette ; un script `bash` demanderait `jq`, `curl`, `kubectl`, `openssl` chez le client | livrer `scripts/lab-e2e.sh` |
| D55 | **Trois niveaux de test** : tests unitaires de `internal/verify` sur des faux (dans `make test`, donc en CI) ; `make test-release` construit une version non signée puis signée par une clé jetable et vérifie archives, sommes, signature et `jazo version` (local, hors CI : quatre binaires de 180 Mo) ; `make e2e` appelle `jazo verify --full` sur le cluster d'e2e (porte de fusion) | le quota GitHub Actions ; la porte de fusion est déjà locale | `make release` en CI |
| D56 | **Documentation client dans le dépôt** : `docs/client/guide-installation.md` (devient `LISEZMOI.md`), `docs/client/notes-de-version.md`, `docs/client/exemples/`. Un test de politique charge les deux exemples avec `config.Load` et vérifie que chaque commande `jazo …` citée dans le guide existe dans `cli.NewRootCmd` | un guide qui cite une commande disparue est le premier défaut que voit un client | guide hors dépôt (Claude Doc) |
| D57 | **Aucune publication automatique** : pas de workflow de release, pas d'envoi. Le canal de remise au client (release GitHub du dépôt privé, bucket Scaleway, autre) reste à choisir par Ayo | quota ; publier est une action vers l'extérieur | release GitHub à chaque étiquette |

## Global Constraints

- **Rien vers l'extérieur sans l'accord d'Ayo** : ni `git push`, ni étiquette poussée, ni génération de la vraie clé de signature, ni envoi d'archive, ni session de lab payante. Les tests utilisent des clés jetables créées dans un dossier temporaire.
- **Aucun secret en sortie** : ni la clé d'administration, ni une clé temporaire, ni un mot de passe dans la sortie de `jazo verify`, dans son rapport ou dans un message d'erreur ; la réponse du modèle est tronquée à 60 caractères ; aucune adresse d'utilisateur (`end_user`) n'est affichée.
- **`jazo verify` ne modifie rien sans `--full`** ; avec `--full`, tout ce qu'il crée porte le préfixe `verify-` et est supprimé en fin d'exécution, y compris sur échec ou interruption.
- **Frontière ouvert / fermé (D25)** : `internal/verify` est ouvert ; il n'importe ni `internal/api/...` ni `console/`.
- **Langues** : identifiants, noms des contrôles (`kebab-case` anglais) et messages de commit en anglais ; tout texte affiché et toute documentation en français.
- **Aucune dépendance nouvelle**, Go ou outil ; `platform-core/VERSIONS.md` inchangé sauf mention de la version minimale d'OpenSSH pour vérifier une archive.
- **CI inchangée** : aucune étape ajoutée à `.github/workflows/ci.yml`.
- **Architecture vivante** : `docs/architecture.md` reçoit la commande `verify`, une section « Livraison » et une ligne datée au journal, dans le commit qui introduit chacune.
- **Avant tout commit** : `make lint`, `make test`, `make test-operator`, `make kustomize-check`, `go test ./test/policy/...`, `make verify-generated`, `make console-check`, `make test-console`, `go vet -tags e2e ./test/e2e/...`.

## Review Focus

1. **Un point d'accès ne répond pas** (DNS absent, pare-feu, certificat expiré) : chaque contrôle est borné (10 s par requête, `--timeout 3m` au total), un échec n'arrête pas les suivants, le message nomme l'hôte et la correction. → Tâche 2, `TestChecks_unreachableEndpointFailsOnlyItsCheck`.
2. **`--full` interrompu ou en échec à mi-chemin** : le nettoyage s'exécute sur un contexte neuf ; ce qui reste est nommé avec la commande qui le supprime ; un reste `verify-*` d'une exécution précédente est signalé avant d'en créer un autre. → Tâche 3, `TestRoundTrip_cleansUpOnFailure`, `TestRoundTrip_reportsLeftover`.
3. **Fuite d'un secret** : une valeur de clé injectée dans les faux n'apparaît ni sur la sortie, ni dans le rapport, ni dans une erreur renvoyée par un serveur qui la répète. → Tâche 2, `TestReport_neverContainsKeys`.
4. **Archive altérée ou signée par une autre clé** : un octet modifié fait échouer `shasum -c` ; une signature d'une autre clé fait échouer `ssh-keygen -Y verify` ; le guide donne ces deux commandes telles quelles. → Tâche 4, `scripts/release-check.sh`.
5. **État local ancien ou incomplet** (installation d'avant `Config`, sans point d'accès `chat`, fichier `admin.key` absent) : `jazo verify` rend `IGNORÉ` ou `ÉCHEC` avec la correction, jamais une panique. → Tâche 2, `TestChecks_oldStateSkipsNotPanics`.

---

### Task 1: ADR 0014 et moteur de contrôles `internal/verify`

**Files:**
- Create: `docs/adr/0014-livrable-client-archive-signee-et-recette.md`, `internal/verify/{check.go,report.go,check_test.go,report_test.go}`

**Interfaces:**
- Produces:
  - `type Level string` avec `LevelOK = "ok"`, `LevelWarn = "warn"`, `LevelFail = "fail"`, `LevelSkip = "skip"`.
  - `type Result struct { Name string; Level Level; Detail, Fix string; Seconds float64 }` (étiquettes JSON `name`, `level`, `detail`, `fix,omitempty`, `seconds`).
  - `type Check struct { Name string; Run func(ctx context.Context) Result }`.
  - `func Run(ctx context.Context, checks []Check, perCheck time.Duration, progress func(Result)) []Result` : exécute dans l'ordre, borne chaque contrôle, convertit une panique en `LevelFail`, remplit `Name` et `Seconds`, ne s'arrête jamais sur un échec ; après annulation de `ctx`, les contrôles restants sont `LevelSkip` (« interrompu »).
  - `type Report struct { Started time.Time; Seconds float64; Cluster, Profile, Domain, JazoVersion, PlatformCoreVersion, KubernetesVersion string; Results []Result }` ; `func (r Report) OK() bool` (aucun `LevelFail`) ; `func (r Report) WriteJSON(path string) error` (0600, écriture atomique) ; `func (r Report) Print(w io.Writer)` (tableau `OK | AVERT | ÉCHEC | IGNORÉ`, puis une ligne « N contrôles, N avertissements, N échecs »).
  - `func Redact(s string, secrets ...string) string` : remplace chaque secret non vide par `***`.

- [x] **Step 1 : ADR 0014** — contexte (demande d'Ayo du 18 novembre : livrable et recette « comme pour un client final »), décisions D50 à D57, conséquences (version = étiquette ; clé de signature à garder ; Gatekeeper sur macOS), alternatives écartées, ce qui est reporté (hors ligne, autres hébergeurs, cosign, notarisation Apple).
- [x] **Step 2 : tests qui échouent** : `TestRun_continuesAfterFailure`, `TestRun_boundsEachCheck` (un contrôle qui bloque devient `fail` après `perCheck`, le suivant s'exécute), `TestRun_panicBecomesFailure`, `TestRun_cancelSkipsRemaining`, `TestReport_OK`, `TestReport_WriteJSONMode0600`, `TestReport_PrintFrenchLabels`, `TestRedact`.
- [x] **Step 3 : implémenter** le paquet.
- [x] **Step 4 : vérifier** `go test ./internal/verify/... && make lint`. Commit `feat(verify): check engine and report, ADR 0014`.

### Task 2: Contrôles de lecture et commande `jazo verify`

**Files:**
- Create: `internal/verify/{env.go,cluster.go,http.go,cluster_test.go,http_test.go}`, `internal/cli/verify.go`, `internal/cli/verify_test.go`
- Modify: `internal/cli/root.go`, `docs/architecture.md`, `README.md` (section « Vérifier l'installation »), `console/src/cli-hints.json` seulement si un écran doit citer `jazo verify` (sinon inchangé)

**Interfaces:**
- Consumes: Tâche 1 ; `state.Cluster`, `kube.Client`, `flux.ListStatuses`, `audit.Client.Query`, `product.Client`, `st.Config.BaseURL(host)`.
- Produces:
  - `type Env struct { State *state.Cluster; Kube *kube.Client; HTTP *http.Client; AdminKey string; Audit AuditQuerier; Model string; AuditWait time.Duration; Version string }` ; `type AuditQuerier interface { Query(ctx context.Context, f audit.Filter) ([]audit.Entry, error) }`.
  - `func HTTPClient(caCertPath string) (*http.Client, error)` : racines du système, plus le fichier s'il est donné ; délai de 10 s ; ne suit pas plus de 5 redirections.
  - `func ReadChecks(env Env) []Check`, dans cet ordre et sous ces noms :

| Nom | Contrôle | Niveau si non conforme |
|---|---|---|
| `state` | état local lisible, `kubeconfig` et `admin.key` présents, `admin.key` en 0600 | `fail` |
| `kubernetes` | API joignable ; version relevée | `fail` |
| `flux` | toutes les `Kustomization` et `HelmRelease` prêtes ; révision appliquée = `PlatformCoreVersion` de l'état | `fail` |
| `certificates` | tous les `Certificate` de cert-manager `Ready` ; `skip` si la ressource n'existe pas | `fail` |
| `operator` | `jazo-product/jazo-operator` disponible | `fail` |
| `models` | au moins un `ModelDeployment` en `Running` ; chaque autre phase est citée | `fail` si aucun, `warn` sinon |
| `load-balancer` | profil `cloud` : IP du Service Envoy = `loadBalancerIP` ; `skip` en `local` | `fail` |
| `tls` | poignée de main sur l'hôte de l'API vérifiée par les racines retenues ; `warn` si l'émetteur est Let's Encrypt *staging* ou si le certificat expire dans moins de 15 jours | `fail` |
| `api-chat` | `POST /v1/chat/completions` sur `Model` (défaut `chat-default`), `max_tokens: 16` → 200 et contenu non vide | `fail` |
| `auth` | `issuer` du document OIDC du royaume `jazo` = adresse `auth` de l'état | `fail` |
| `grafana` | `/api/health` → 200 | `fail` |
| `sso` | `GET <grafana>/login/generic_oauth` aboutit sur l'hôte `auth` en 200 | `fail` |
| `chat-ui` | `<chat>/health` → 200 ; `skip` si l'état n'a pas de point d'accès `chat` | `fail` |
| `console` | `<console>/console-config.json` → 200 et `issuer` attendu ; `<console>/healthz` → 200 | `fail` |
| `audit` | l'appel de `api-chat` apparaît dans le journal d'audit en moins de `AuditWait` (défaut 90 s), locataire `default` ; `skip` si `api-chat` a échoué | `fail` |

  - Commande `jazo verify [--cluster <nom>] [--model <nom>] [--full] [--report <fichier>] [--timeout 3m]` ; `Short` : « Vérifie qu'une plateforme installée est recevable (recette) ». Dernière ligne : « Plateforme recevable. » ou « Plateforme non recevable : N contrôle(s) en échec. »

- [x] **Step 1 : tests qui échouent** (serveurs `httptest` TLS, client Kubernetes factice comme dans `internal/cli/status_test.go`) : un test nominal et un test d'échec par contrôle ; `TestChecks_unreachableEndpointFailsOnlyItsCheck` ; `TestChecks_oldStateSkipsNotPanics` (état sans `Config`, sans `chat`, sans `admin.key`) ; `TestTLS_warnsOnStagingIssuerAndNearExpiry` ; `TestReport_neverContainsKeys` (la clé `sk-verify-secret-123` renvoyée dans le corps d'une erreur 401 n'apparaît nulle part) ; `TestVerifyCmd_exitCodeAndReportFile` ; `TestVerifyCmd_isRegistered`.
- [x] **Step 2 : implémenter** les contrôles et la commande ; `--full` est accepté mais renvoie « non disponible dans cette version » jusqu'à la Tâche 3.
- [x] **Step 3 : documentation** : `docs/architecture.md` (commande du CLI, flux lus par `jazo verify`, ligne datée au journal), `README.md`.
- [x] **Step 4 : vérifier** la liste « avant tout commit ». Commit `feat(cli): jazo verify, read-only acceptance checks`.

### Task 3: Aller-retour produit `--full`, e2e et script du lab

**Files:**
- Create: `internal/verify/{roundtrip.go,roundtrip_test.go}`, `test/e2e/e2e_verify_test.go`
- Modify: `internal/cli/verify.go`, `scripts/lab-e2e.sh`, `docs/lab.md`, `docs/architecture.md`

**Interfaces:**
- Consumes: `ReadChecks`, `product.Client` (création et suppression de `Tenant` et d'`ApiKey`, comme `jazo tenant create` et `jazo key create`).
- Produces: `type ProductAPI interface` réduite aux quatre opérations utilisées et à la liste des locataires ; `func RoundTripChecks(env Env, p ProductAPI, suffix string) []Check` sous les noms `leftovers` (aucun locataire `verify-*` préexistant, sinon `warn` avec `jazo tenant delete <nom>`), `tenant-create` (`verify-<suffix>`, `Ready` en moins de 60 s), `key-create`, `key-call` (200 avec la clé temporaire), `key-revoke` (401 avec la clé révoquée en moins de 60 s), `tenant-delete` (disparu en moins de 2 min) ; `func Cleanup(ctx context.Context, p ProductAPI, suffix string) error`, appelé par la commande sur un contexte neuf de 2 minutes, y compris après `SIGINT`.

- [x] **Step 1 : tests qui échouent** : `TestRoundTrip_nominal`, `TestRoundTrip_cleansUpOnFailure` (échec à `key-call` : le locataire est supprimé), `TestRoundTrip_reportsLeftover`, `TestRoundTrip_revokedKeyStillAcceptedFails`, `TestRoundTrip_tempKeyNeverPrinted`.
- [x] **Step 2 : implémenter** ; les entrées d'audit du locataire temporaire restent dans le journal (elles prouvent la recette) : le dire dans l'aide de `--full` et dans le guide.
- [x] **Step 3 : e2e** : `e2e_verify_test.go` lance `jazo verify --cluster jazo-e2e --full --report <tmp>` après les parcours existants et exige un code 0, aucun `fail` dans le rapport et aucun locataire `verify-*` restant.
- [x] **Step 4 : `scripts/lab-e2e.sh`** : les fonctions `chat_check`, `https_checks` et `cluster_checks` sont remplacées par `./bin/jazo verify --cluster jazo-lab --full --report "$work/verify.json"`, dont les résultats alimentent `checks` du rapport ; `jq`, `curl` et `openssl` ne sont plus exigés que pour ce qui reste (trafic, rapport). Le script n'est rejoué qu'en Tâche 6 (session payante).
- [x] **Step 5 : vérifier** la liste « avant tout commit ». Commit `feat(verify): product round trip, e2e and lab script use jazo verify`. `make e2e` n'est lancé qu'à la porte de fusion (Tâche 6), par le contrôleur.

### Task 4: `make release`, signature et contrôle des archives

**Files:**
- Create: `scripts/release.sh`, `scripts/release-check.sh`, `test/policy/release_test.go`
- Modify: `Makefile` (cibles `release`, `release-key`, `test-release`), `docs/architecture.md` (section « Livraison »)

**Interfaces:**
- Consumes: `make build-operator`, `make build-api` (binaires et console embarqués), `docs/client/` (Tâche 5 ; d'ici là, des fichiers d'attente d'une ligne).
- Produces:
  - `make release` → `scripts/release.sh` : variables `RELEASE_VERSION`, `RELEASE_KEY` (défaut `~/.jazo/release/signing-key`), `RELEASE_UNSIGNED` (0), `RELEASE_PLATFORMS` (défaut les quatre de D51), `RELEASE_OUT` (défaut `dist`). Refuse : arbre modifié, version hors motif, clé absente sans `RELEASE_UNSIGNED=1`, dossier `dist/<version>/` déjà présent. Produit `dist/<version>/{jazo-<version>-<os>-<arch>.tar.gz ×4, SHA256SUMS, SHA256SUMS.sig}` et affiche tailles, sommes et empreinte de la clé.
  - `make release-key` : crée `~/.jazo/release/signing-key` (ed25519, sans phrase secrète, 0600) seulement s'il n'existe pas, écrit `docs/client/jazo-release.pub` au format `allowed_signers` (`release@jazo.ai namespaces="jazo-release" ssh-ed25519 …`) et affiche l'empreinte. **Lancé par le contrôleur après l'accord d'Ayo, jamais par un sous-agent.**
  - `make test-release` → `scripts/release-check.sh` : clé jetable dans un dossier temporaire ; version `v0.0.0-rc.1` construite pour la plateforme de la machine et pour `linux-amd64` ; vérifie le contenu exact de l'archive (liste de D51), le mode 0755 de `jazo`, `shasum -a 256 -c`, `ssh-keygen -Y verify`, `jazo version` = `v0.0.0-rc.1`, l'échec après modification d'un octet, l'échec avec une autre clé publique, le refus sur arbre modifié et sur version `v1` ; ne laisse rien dans `dist/`.

- [x] **Step 1 : test de politique qui échoue** : `TestRelease_makefileTargets` (les trois cibles existent), `TestRelease_notInCI` (`ci.yml` ne lance ni `make release` ni `make test-release`), `TestRelease_gitignoreDist`.
- [x] **Step 2 : écrire** les deux scripts (`set -euo pipefail`, `bash -n` sans erreur ; `shellcheck` n'est pas installé et ne le sera pas sans accord) et les cibles.
- [x] **Step 3 : vérifier** `make test-release` (noter sa durée : 86 s le 18 novembre 2026, seize contrôles, vert au premier passage) et la liste « avant tout commit ». Commit `feat(release): per-platform archives, checksums and SSH signature`.

### Task 5: Documentation client

**Files:**
- Create: `docs/client/guide-installation.md`, `docs/client/notes-de-version.md`, `docs/client/exemples/{jazo.cloud.yaml,jazo.local.yaml}`, `docs/livrable-reste-a-faire.md`, `test/policy/client_docs_test.go`
- Modify: `scripts/release.sh` (copie réelle des fichiers), `README.md` (lien), `docs/architecture.md`

**Interfaces:**
- Consumes: commandes de `cli.NewRootCmd`, `config.Load`, `lab/main/jazo.cloud.yaml.tftpl` (modèle de l'exemple `cloud`, sans valeur du lab).

- [x] **Step 1 : tests de politique qui échouent** : `TestClientDocs_examplesLoad` (les deux exemples passent `config.Load` ; l'exemple `cloud` ne contient ni domaine, ni IP, ni nom de fichier du lab), `TestClientDocs_commandsExist` (chaque ligne `jazo …` d'un bloc de code du guide désigne une commande et des options existantes), `TestClientDocs_noRepoOnlyCommands` (le guide ne cite ni `make`, ni `./bin/jazo`, ni `scripts/`).
- [x] **Step 2 : guide d'installation**, dans cet ordre : ce que contient l'archive ; vérifier l'archive (les deux commandes, l'empreinte attendue, `xattr -d com.apple.quarantine` sur macOS) ; prérequis du profil `cloud` (cluster, registre et ses deux clés, IP réservée, noms DNS de la plateforme sous le domaine (liste exacte relevée dans `internal/preflight/cloud.go` et sur le lab), sortie Internet et liste des hôtes joints) et du profil `local` ; `jazo preflight` ; `jazo install` et sa durée ; `jazo verify` et lecture de son rapport ; premiers pas (équipe, clé, modèle, premier appel, console, chat, Grafana) ; `jazo upgrade` avec une archive plus récente ; désinstaller ; où sont les secrets sur le poste (`~/.jazo/clusters/<nom>`, à sauvegarder) ; obtenir de l'aide (joindre le rapport de `jazo verify`).
- [x] **Step 3 : notes de version `v0.3.0`** : contenu, versions des composants (renvoi à `VERSIONS.md`), **limites connues** : Scaleway seulement ; pas de mode hors ligne ; aucune sauvegarde intégrée (bases PostgreSQL, volume du chat, journal d'audit) ; l'effacement ne couvre ni une personne seule ni les fichiers et conversations du chat ; pas de commande de désinstallation en profil `cloud` ; certificats *staging* par défaut ; documents numérisés non lus (pas d'OCR) ; bouton « Upload Files » à confirmer ; binaire macOS non notarisé.
- [x] **Step 4 : `docs/livrable-reste-a-faire.md`** : mode hors ligne (étape suivante), autres hébergeurs et `onprem`, notarisation Apple, cosign, canal de remise, licence et conditions d'utilisation à joindre à l'archive, `jazo uninstall`, sauvegarde, poste développeur, autoscaling des nœuds GPU (aujourd'hui seuls les réplicas s'adaptent, via KEDA ; pools de taille fixe, minimum d'un réplica par modèle, pods à fraction de GPU invisibles pour l'autoscaler de nœuds).
- [x] **Step 5 : vérifier** `make test-release` et la liste « avant tout commit ». Commit `docs(client): install guide, release notes, sample configurations`.

### Task 6: Recette « comme un client » et porte de fusion (contrôleur, pas de sous-agent)

**Files:**
- Create: `docs/client/recette-2026-11.md` (déroulé, durées, écarts)
- Modify: `docs/livrable-reste-a-faire.md`, `docs/client/guide-installation.md` (corrections tirées de la recette)

- [x] **Step 1 : candidat** : `RELEASE_VERSION=v0.3.0-rc.1 RELEASE_UNSIGNED=1 make release` (ou signé si Ayo a fait générer la clé).
- [x] **Step 2 : recette locale (gratuite)** : dans un dossier vide hors du dépôt, avec la seule archive `darwin-arm64` et en ne lisant que `LISEZMOI.md` : vérifier, décompresser, `jazo preflight`, `jazo install` (cluster `jazo-recette`, ports distincts de ceux du cluster de démo, qui reste arrêté), `jazo verify --full`, premiers pas du guide, `jazo upgrade` (« déjà à jour »), désinstallation. Chaque endroit où le guide ne suffit pas est un écart : corrigé dans le guide ou consigné.
- [ ] **Step 3 : porte de fusion** : `make test-console`, `make test-integration`, `make e2e` sur la tête finale, un seul travail lourd à la fois, puis contexte `kubectl` remis sur `hypercut`.
- [ ] **Step 4 : recette `cloud` (payante, après l'accord d'Ayo sur la durée et le coût annoncés)** : `make lab-apply` joue l'équipe d'infrastructure du client ; tout le reste se fait depuis l'archive et un `jazo.yaml` écrit à la main à partir de `exemples/jazo.cloud.yaml` ; `jazo verify --full --report` ; lecture du journal d'audit ; `make lab-destroy` puis `make lab-verify-empty`.
- [x] **Step 5 : bilan pour Ayo** : rapport de recette, écarts, décisions D50 à D57 à confirmer, puis demande d'accord pour pousser la branche, fusionner, poser l'étiquette `v0.3.0` et choisir le canal de remise. *Bilan remis le 18 novembre ; réponse d'Ayo : D50 à D57 confirmées, C1 mesuré jusqu'au premier appel au modèle, `v0.3.0` remise avec le défaut `http01` documenté, description OpenAPI jointe à l'archive. Porte de fusion franchie sur `88e8948` et candidat rc.5 construit le 19 novembre ; le même jour, accord d'Ayo pour générer la clé de signature, pousser, fusionner et étiqueter `v0.3.0`, canal de remise choisi (bucket privé Scaleway Object Storage, lien à durée limitée) et valeur par défaut `http01` gardée pour cette version.*
