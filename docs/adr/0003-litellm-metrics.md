# ADR 0003 : métriques Prometheus de LiteLLM

## Contexte

La supervision de la plateforme (Prometheus et Grafana, livrés par `kube-prometheus-stack`) doit couvrir la passerelle LiteLLM : volumes de requêtes, latences, jetons consommés et coûts par clé et par modèle. Deux voies étaient envisagées :

- les métriques Prometheus natives de LiteLLM (callback `prometheus`, endpoint `/metrics`), à condition qu'elles soient disponibles dans l'image open source ;
- à défaut, un exporter lisant la table `LiteLLM_SpendLogs` dans la base de LiteLLM.

Vérification faite sur k3d (tâche 9) avec l'image open source `ghcr.io/berriai/litellm:v1.108.2-lts` (chart `litellm-helm` `1.108.2`) et `callbacks: [prometheus]` :

- `/metrics` répond avec des séries `litellm_*` (311 lignes après quelques requêtes, 54 noms de séries distincts) ;
- l'endpoint exige une clé du proxy : sans clé, la réponse est `401` ; avec la clé maîtresse, les métriques sont servies.

## Décision

- Le callback `prometheus` est conservé dans la configuration de LiteLLM.
- Prometheus collecte `/metrics` via le `ServiceMonitor` `jazo-gateway/litellm`, qui s'authentifie par un en-tête `Authorization: Bearer` alimenté par la clé maîtresse (`Secret` `jazo-gateway/litellm-secrets`, clé `LITELLM_MASTER_KEY`, créé par le CLI). Prometheus Operator lit ce `Secret` dans l'espace de noms du `ServiceMonitor`, qui vit donc dans `jazo-gateway`.
- En J4 (durcissement), la clé maîtresse est remplacée par une clé dédiée, en lecture seule, réservée à la collecte des métriques.
- L'exporter `LiteLLM_SpendLogs` n'est pas nécessaire et n'est pas développé.

## Conséquences

- Les métriques d'usage et de coût de LiteLLM sont disponibles dans Prometheus dès la v1, sans composant supplémentaire.
- En v1, Prometheus détient la clé maîtresse de LiteLLM : quiconque peut lire la configuration de collecte de Prometheus (ou le `Secret` monté) obtient un accès administrateur au proxy. Ce risque est accepté pour le socle local et levé en J4 par la clé dédiée.
- Une rotation de la clé maîtresse est prise en compte par Prometheus Operator sans modification des manifestes.

Confirmé sur l'installation réelle du 7 novembre 2026 : 151 séries litellm_ dans Prometheus (cible `jazo-gateway/litellm` à `up` = 1 ; `/metrics` répond 401 sans clé, et 155 lignes `litellm_*` pour 54 noms de séries avec la clé maîtresse).
