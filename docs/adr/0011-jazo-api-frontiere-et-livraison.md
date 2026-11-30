# ADR 0011 : `jazo-api`, frontière ouvert / fermé et livraison comme l'opérateur

Date : 15 novembre 2026 (jalon J3b, Tâche 1 ; décisions D23, D25, D29 et D31 des plans J3 et J3b).

> **Mise à jour du 30 novembre 2026 (ADR 0015)** : la partie « fermée » (`cmd/jazo-api`, `internal/api`, `console`) est publiée sous AGPL-3.0 comme le reste. La frontière décrite ici est conservée : elle garde l'API et la console retirables d'un bloc, ce qui laisse possible une édition distincte.

## Contexte

La spécification range `jazo-api` (§5.8) et la console (§5.9) dans la partie **fermée** ; le CLI, l'opérateur, les CRDs et `platform-core` sont **ouverts** et partiront dans un dépôt public Apache 2.0 « quand ils seront présentables » (§5.11) : « rien dans [ouvert] ne doit importer quoi que ce soit de [fermé] ». Jusqu'ici la règle n'était qu'une phrase : rien ne l'empêchait d'être enfreinte par mégarde, et la publication du cœur aurait alors demandé un démêlage.

`jazo-api` est une API REST sans état, devant l'API Kubernetes, Loki et Prometheus. Il faut décider comment elle est livrée et exposée, sans registre externe (ADR 0004) et sans ouvrir à l'API les droits de l'opérateur.

## Décision

1. **Frontière (D25)** : `cmd/jazo-api`, `internal/api/...` et `console/` sont fermés. Aucun fichier Go hors de ces répertoires ne les importe (importation égale à `jazo.ai/platform/internal/api` ou `jazo.ai/platform/cmd/jazo-api`, ou préfixée par l'un d'eux suivi de `/`). Le code fermé importe librement le code ouvert. Un test de `test/policy` (`TestBoundary_openCodeDoesNotImportClosed`) analyse les imports de tous les fichiers Go et échoue sur la moindre infraction.
2. **Points de contact du code ouvert** : trois, plus la variable d'image écrite par l'installateur. `internal/apiimage` (le binaire embarqué ; il ne contient aucun import Go de la partie fermée), `platform-core/product/api/` (manifestes de déploiement) et la Kustomization Flux `product-api`. Le nom de la variable de l'image (`JAZO_API_IMAGE`) n'apparaît dans `platform-core` que sous `product/api/` ; l'installateur (`internal/secrets`, code ouvert) l'écrit dans les variables de cluster, ce qui est un point de contact de plus, étroit, qui disparaît avec la partie fermée (`TestBoundary_apiImageReferencedOnlyByProductAPI`).
3. **Livraison comme l'opérateur (D23)** : le binaire `jazo-api` est compilé pour linux/amd64 et linux/arm64 par `make build-api`, embarqué dans le CLI (`internal/apiimage`), puis assemblé en image `scratch` (uid 65532) par `internal/opimage` à l'installation, sans Docker ni registre externe. `opimage.Build` prend le chemin du binaire (`/jazo-operator` ou `/jazo-api`) ; l'image de l'API et celle de l'opérateur partagent la même base. La console sera un export statique servi par `jazo-api` (J3c).
4. **Exposition (D29)** : hôte `console.<domaine>`, chemin `/api/v1`, espace de noms `jazo-console`, jeton porteur seulement (ni cookie ni CORS). Même origine que la future console (D24) ; `api.<domaine>` est déjà pris par LiteLLM.
5. **Secrets (D31)** : le compte de service `jazo-api` n'a aucun droit sur les Secrets à l'échelle du cluster ; l'opérateur lui pose un `Role` (`get` sur les Secrets) dans chaque espace `tenant-<nom>`. La valeur d'une clé n'est renvoyée que par la réponse de création.
6. **Squelette hors cluster** : le serveur n'utilise que la bibliothèque standard (`net/http`, `log/slog`), à une exception près depuis la Tâche 4 : `github.com/coreos/go-oidc/v3` pour la vérification des jetons (signature, clés distantes, rotation). Toute route de `/api/v1` passe par un vérificateur de jeton (`auth.Verifier`), `auth.NewOIDCVerifier` en production ; `jazo-api` refuse de démarrer sans URL d'émetteur et de clés (`auth.DenyAll` ne sert plus qu'à un gestionnaire construit sans vérificateur). Le contrat `internal/api/openapi.yaml` (OpenAPI 3.1) est embarqué, servi par `GET /api/v1/openapi.yaml` et comparé aux routes par un test.

## Conséquences

- **Pas de build « communauté » en J3** : le retrait de la partie fermée se réduit à la suppression de trois répertoires (`cmd/jazo-api`, `internal/api`, `console`), d'un paquet (`internal/apiimage`) et d'une Kustomization (`product-api` avec son répertoire `platform-core/product/api/`). Un binaire `jazo-api` absent de `internal/apiimage/bin` n'empêche pas de compiler le CLI (même mécanisme que l'opérateur).
- Le test de frontière ne voit que les imports Go et les noms dans `platform-core` ; il ne prouve pas l'absence d'autres liens (documentation, variables Go de l'installateur). La variable d'image est écrite aussi par l'installateur (`internal/secrets`, ouvert) : point de contact accepté, qui disparaît avec la partie fermée.
- Un pod de plus (une réplique, au plus 64 Mio demandés en profil `local`) et une image de plus à construire à chaque `jazo install` ; la gateway n'est pas touchée.
- Tout ce qui est sous `/api/v1` exige d'abord un jeton valide (refus par défaut) : sans jeton, un chemin existant ou non répond `401` avec `WWW-Authenticate: Bearer`, si bien qu'un appelant anonyme ne distingue pas un chemin réel d'un chemin absent ; seul un appelant authentifié reçoit le `404` JSON. Hors `/api/v1`, un chemin inconnu répond `404` JSON.

## Alternatives écartées

- **Séparer les dépôts dès maintenant** : double les PR et les outils de version pour un gain que la publication du cœur n'exige qu'à terme ; le test de frontière donne la même garantie.
- **Image Node.js séparée pour la console** (D23) : un registre ou une construction Docker de plus, et un pod de plus.
- **Hôte `api.<domaine>`** : déjà pris par LiteLLM.
- **Même espace de noms que l'opérateur** : la partie fermée ne tiendrait plus dans un espace de noms et une Kustomization Flux retirables d'un bloc.
- **`ClusterRole` sur les Secrets, comme l'opérateur** : une API exposée sur le réseau pourrait lire la clé maîtresse de LiteLLM et le mot de passe de Keycloak.

## Vérification

- `go test ./test/policy/...` : les deux tests de frontière ; le premier a été vérifié par un import fautif temporaire (échec constaté, puis import retiré).
- `internal/api` : `TestHealthz`, `TestUnknownRouteIsJSON404`, `TestBodyLimit`, `TestHeaders`, `TestRoutes_allHaveAnAction`, `TestOpenAPI_matchesRoutes`.
- `internal/opimage` : image à une couche, uid 65532 et digest reproductible pour les deux entrées (`/jazo-operator`, `/jazo-api`).
