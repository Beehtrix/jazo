# J1 — reste à faire et points reportés en J2

État au 8 novembre 2026, branche `j1-socle-local` (revue finale passée, test de bout en bout vert : installation 10 min 36 s, relance 2 min 10 s).

## À faire avec Ayo

- Dépôt GitHub privé créé le 8 novembre 2026 : `ayoubbenmbarek/jazo`, PR n° 1. Les runners standard d'un dépôt privé font 2 vCPU / 8 Go / 14 Go de disque : le job `e2e` libère ~25 Go de disque, relâche la limite de première installation à 30 min (`JAZO_E2E_FIRST_MAX`) et les requêtes CPU du profil local sont dimensionnées pour 2 vCPU. Le critère des 15 minutes reste vérifié en local. Un préflight `cpu` (≥ 2 vCPU alloués à Docker) manque encore.
- Le binaire `flux` installé par Homebrew (`brew install flux`) est celui d'InfluxData, pas Flux CD. `jazo` n'en a pas besoin (manifeste embarqué). Pour avoir le CLI Flux CD : mettre à jour les Xcode Command Line Tools puis `brew install fluxcd/tap/flux`.

## Reporté en J2

- `jazo status` affiche `non / DependencyNotReady` ou `Progressing` pendant la réconciliation périodique de Flux alors que la révision appliquée est à jour : distinguer « réconciliation en cours, révision à jour » d'un vrai échec (J2a).
- Keycloak 26 démarre avec un administrateur temporaire (bandeau « temporary admin user » dans la console) : créer un administrateur permanent à l'installation et supprimer le temporaire (J4, durcissement).

- Port de l'API Kubernetes de k3d publié sur `0.0.0.0` (TLS + certificat client) : passer `--api-port 127.0.0.1:<port>` configurable.
- ~~Le document de découverte OIDC externe de Keycloak omet le port `:8443` (X-Forwarded-Port derrière Envoy) ; Grafana contourne avec des URL explicites. À corriger avant la console.~~ **Fermé (J3b, Tâche 3, 2026-11-15)** : cause réelle, Keycloak (`backchannelDynamic`, `proxy.headers: xforwarded`) construit `token_endpoint`, `jwks_uri` et `userinfo_endpoint` d'après les en-têtes transmis, qu'Envoy ne complète pas par `X-Forwarded-Port` (et laisse passer ceux du client) ; la `HTTPRoute` `auth` fixe désormais `X-Forwarded-Host` à `auth.<domaine>:<port>` et retire `X-Forwarded-Port` et `X-Forwarded-Prefix` ; contrôlé par `TestKeycloak_authRoutePinsForwardedHeaders` et l'étape `c4_console_identity` de l'e2e. Grafana garde ses URL explicites (inoffensif).
- Prometheus détient la clé maître LiteLLM pour `/metrics` : passer à une clé dédiée en lecture seule (J4 au plus tard, voir ADR 0003).
- Pod du modèle sans `fsGroup`/`securityContext` : nécessaire sur les volumes appartenant à root (profils cloud/onprem).
- Mode Git chez le client (`jazo gitops export`), miroir (`jazo mirror sync`), MinIO, KEDA, KAI, Loki/OTel et l'audit : plan J2–J4.
- `nameConstraints` sur la CA locale (fonctionnalité sous feature gate cert-manager) ; en attendant, préférer `--cacert` au certificat de confiance système.

## Dette mineure consignée par les revues (non bloquante)

- Tests : couverture des chemins d'erreur de l'installeur, du préflight (`internet`, `diskFree`), du client k3d (collision de noms), de `WaitReady` (tous les contrôleurs attendus), de `promHasSeries`.
- `internal/kube` : support de `kind: List` et `generateName`, objet cluster-scoped envoyé avec un namespace, attente CRD sensible aux erreurs transitoires, décodeur YAML plutôt que découpage sur `---` dans les tests de politique.
- `internal/config` : contrôle DNS-label sur `name` et `registry.name`, branche `io.EOF` morte.
- CLI : messages d'erreur de bibliothèque en anglais au milieu d'une sortie française ; `HTTPClientWithCA` à sortir de `installer` ; défaut 20 min dupliqué.
- GitOps : étiquettes manquantes sur les objets CNPG/Keycloak/HTTPRoute ; commentaires à ajouter (épinglage 92.22.0, `PROXY_MASTER_KEY`, route Grafana dans `monitoring-configs`) ; URL du modèle à épingler sur une révision Hugging Face plutôt que `main`.
- e2e : erreurs d'écriture des diagnostics ignorées et kubeconfig inclus dans l'artefact ; `up == 1` satisfait par une seule série.
