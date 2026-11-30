# ADR 0001 : Envoy Gateway et Gateway API comme point d'entrée

## Contexte

La plateforme expose ses services (portail, authentification, API de modèles) derrière un point d'entrée HTTP(S) unique sur le cluster. Le contrôleur historique, ingress-nginx, est retiré par le projet Kubernetes : la maintenance s'arrête en mars 2026 et aucun correctif de sécurité n'est publié après cette date (https://kubernetes.io/blog/2025/11/11/ingress-Nginx-retirement/). Une plateforme souveraine destinée à la production ne peut pas reposer sur un composant exposé sur Internet et sans correctifs. L'API `Ingress` elle-même est figée ; son successeur est la Gateway API.

## Décision

- Le point d'entrée est **Envoy Gateway** (chart `gateway-helm` `v1.10.0`) implémentant la **Gateway API** (`gateway.networking.k8s.io/v1`), sur tous les profils (local et au-delà).
- Un `GatewayClass` `jazo` (contrôleur `gateway.envoyproxy.io/gatewayclass-controller`) et un `Gateway` `jazo-gateway/jazo` avec deux listeners : `http` (port 80) et `https` (port 443, hostname `*.${JAZO_DOMAIN}`).
- Le TLS est terminé au niveau du Gateway. Le certificat wildcard `jazo-wildcard-tls` est émis par cert-manager, configuré en mode Gateway API (`enableGatewayAPI: true`), à partir de l'annotation `cert-manager.io/cluster-issuer: jazo-local-ca`.
- Le listener `http` ne sert qu'à rediriger vers HTTPS (`HTTPRoute` `http-redirect`, code 301).
- ingress-nginx n'est utilisé nulle part.

## Conséquences

- Chaque service est publié par une `HTTPRoute` attachée au Gateway `jazo` ; aucun objet `Ingress` n'est écrit.
- cert-manager doit démarrer après l'installation des CRD Gateway API : sa `HelmRelease` dépend de celle d'Envoy Gateway, dont le chart fournit ces CRD.
- Les objets `Gateway` et `GatewayClass` font partie de l'état désiré de `platform-core` (couche `infra-configs`).
- Les applications reçoivent du HTTP en clair derrière le Gateway ; la confiance TLS côté client repose sur la CA locale `jazo-local-ca`.
- La Gateway API offre des fonctions natives (redirections, découpage de trafic, en-têtes) qui exigeaient des annotations propres à ingress-nginx.
