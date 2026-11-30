# ADR 0004 : image de l'opérateur fabriquée par le CLI

## Contexte

En J2a, la couche produit (`Tenant`, `ApiKey`, `ModelDeployment`) est réconciliée par un opérateur Go (`cmd/jazo-operator`) qui tourne dans le cluster. Il lui faut une image de conteneur que le cluster puisse tirer. Il y avait deux façons de la livrer :

- la publier sur un registre externe (ghcr.io). Le dépôt est privé, donc chaque client aurait besoin d'un secret de tirage. Il faudrait aussi un accès réseau sortant, ce qui contredit l'installation hors ligne visée ;
- la fabriquer au moment de l'installation et la pousser dans le registre déjà utilisé pour l'artefact `platform-core` (ADR 0002). Exiger Docker pour construire l'image ajouterait une dépendance et des sources de variation.

## Décision

- Le binaire `jazo` **embarque l'opérateur compilé pour Linux amd64 et arm64**. `make build-operator` produit des binaires statiques (`CGO_ENABLED=0`, `-trimpath`, `-s -w`) dans `internal/opimage/bin`, un dossier ignoré par git. `make build` enchaîne cette cible, puis l'embarquement se fait par `//go:embed all:bin`. Sans binaire embarqué, le CLI se compile quand même, mais l'étape 5 de `jazo install` échoue avec « run make build-operator ».
- À l'étape 5 (« Publication des artefacts »), l'installeur **assemble l'image sans Docker** avec go-containerregistry, pour l'architecture du nœud k3d (`status.nodeInfo.architecture`). C'est une image `scratch` d'une seule couche, avec `/jazo-operator` en mode 0755 et l'utilisateur `65532:65532`, aux types de média OCI. Sa date de création est fixe, donc à binaire identique, le digest est identique.
- L'image est poussée dans le registre du cluster sous `jazo/operator:<étiquette>`, **avec la même étiquette que l'artefact `platform-core`**. Elle est poussée avant l'artefact, qui porte son digest dans l'annotation `ai.jazo.operator.digest`. Sa référence interne (`k3d-jazo-registry:5000/jazo/operator:<étiquette>`) est écrite dans `jazo-cluster-vars` sous `JAZO_OPERATOR_IMAGE`, que Flux substitue dans le Deployment `jazo-product/jazo-operator`.
- Le push en HTTP clair n'est permis que vers un registre en boucle locale (`artifact.IsLoopbackRegistry`, la même règle que pour l'artefact). Tout autre registre exige HTTPS.
- `jazo upgrade` réutilise ce mécanisme : un binaire égale une version de plateforme, opérateur compris (décision D8 du cadrage J2).

## Conséquences

- Aucun registre externe pour l'opérateur et son image, pas de secret de tirage, aucun accès sortant pour les obtenir. Un seul binaire livre la plateforme et son opérateur. L'installation n'est pas encore entièrement hors ligne : les images des composants tiers et les modèles sont encore téléchargés à l'installation, jusqu'au miroir de J4.
- Le binaire `jazo` grossit d'environ 50 Mo (les deux binaires de l'opérateur). Pour compenser en partie, le CLI est compilé sans table de symboles (`-s -w`) ; les traces de pile en cas de panique restent lisibles.
- Comme l'image est reproductible, une mise à niveau sans changement de l'opérateur ne le redémarre pas (« déjà à jour » par digest, ADR 0002).
- Chaque `make build` recompile l'opérateur pour deux architectures, ce qui rallonge le build.
- Pour une image signée et des digests épinglés (J4), il faudra signer l'image à la publication. Le mécanisme ne change pas.

## Alternatives écartées

- **Image publiée sur ghcr.io** : un secret de tirage chez chaque client, et un accès réseau à l'installation.
- **Construction par Docker (`docker build`) au moment de l'installation** : une dépendance de plus, et les digests ne sont pas reproductibles.
- **Binaires compressés (gzip) dans le CLI** : environ 11 Mo par binaire au lieu de 31 à 34 Mo. Cette voie est gardée en réserve si la taille du CLI devient gênante.

## Mesures

Mesures du 8 novembre 2026 (tâche 9 de J2a), `make build` sur un Mac Apple Silicon :

| Fichier | Taille |
|---|---|
| `bin/jazo` avec `-s -w` | 113 951 362 octets (~114 Mo) |
| `bin/jazo` sans `-s -w` | 135 823 442 octets (~136 Mo) |
| CLI sans opérateur embarqué (avec symboles) | 70 221 234 octets |
| `jazo-operator-linux-amd64` (statique, sans symboles) | 33 755 296 octets (~34 Mo) |
| `jazo-operator-linux-arm64` (statique, sans symboles) | 31 326 368 octets (~31 Mo) |

En CI (runner à 2 vCPU), la première installation avec l'opérateur a pris **12 min 42 s** sur le commit `8cc3655` et **10 min 32 s** sur `c11c9e6` (run 42529467187), selon les écarts d'une exécution à l'autre ; la relance a pris 3 s dans les deux cas.
