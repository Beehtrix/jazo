# ADR 0010 : modèle de coût sur le GPU réservé, paramètres dans `jazo.yaml`

Date : 12 novembre 2026 (jalon J3a, Tâche 5 ; décisions D18 et D19 du cadrage J3).

## Contexte

La vue « Coûts » de J3 doit montrer le coût de chaque locataire, de chaque modèle et du jeton, et le comparer au prix d'une API cloud de référence. La spécification (§5.7) prévoit :

- un **fichier `cost.yaml`** par cluster, lu par des règles d'enregistrement Prometheus (prix d'achat amorti ou loyer des GPU, électricité, licence → coût GPU-heure) ;
- une instance **dédiée** facturée à son locataire au **temps GPU mesuré par DCGM** pour ses pods ; une instance **partagée** (`jazo-models`) répartie entre locataires au prorata des jetons servis à chacun (métriques LiteLLM).

Deux constats de J2c rendent ce schéma inapplicable tel quel :

- **DCGM ne voit pas le pod du locataire avec les fractions KAI** (ADR 0009, `docs/j2c-reste-a-faire.md`) : le kubelet attribue le GPU au pod de réservation de KAI ; les labels de l'exportateur sont `namespace="kai-resource-reservation"`, `pod="gpu-reservation-…"`, jamais le pod qui calcule. Une attribution par les labels DCGM est donc fausse dès qu'un GPU est partagé.
- **Le GPU coûte qu'il calcule ou non** : un GPU réservé par une instance inactive n'est pas disponible pour un autre locataire. Facturer le seul temps mesuré laisserait une part du coût réel hors de toute équipe.

Par ailleurs `jazo.yaml` est déjà le fichier « par cluster » : la spécification (§5.6) y place le coût GPU-heure, l'installateur le lit et écrit déjà les variables de cluster (`jazo-cluster-vars`) que Flux substitue dans les manifestes.

## Décision

1. **Le coût porte sur le GPU réservé** (D18). L'opérateur publie `jazo_modeldeployment_gpu_allocated{namespace,name,tenant,shared}` = part de GPU d'une réplique × répliques prêtes (Tâche 4 ; 0,5 GPU simulé par réplique dans le profil `local`, D20). Les règles d'enregistrement `jazo-cost` (`PrometheusRule` `jazo-monitoring/jazo-cost`, `components/monitoring/configs/rules-cost.yaml`, une évaluation par minute) en déduisent :
   - **instance dédiée** : toute sa réservation va à son locataire ;
   - **instance partagée** : la part d'un locataire est le rapport de ses jetons servis sur la dernière heure (`rate(litellm_total_tokens_metric_total[1h])`, label `team` = nom du locataire, joint par `model_id` aux identifiants que l'opérateur publie dans `jazo_modeldeployment_litellm_model`) au total de l'instance ; les jetons sans équipe (`team` absent ou `None`) vont au locataire technique `_platform` ;
   - **instance partagée sans trafic** sur l'heure : sa réservation va à `_non_attribue`, jamais divisée par zéro.
   Tout GPU réservé est ainsi imputé une et une seule fois : `sum(jazo:gpu_allocated:tenant)` = `sum(jazo_modeldeployment_gpu_allocated)`. Le coût horaire est ce nombre de GPU × `jazo:cost:gpu_hour`.
2. **Les paramètres sont dans `jazo.yaml`** (D19), section `cost` : `currency` (`EUR` par défaut, code ISO 4217), `gpuHour` (prix d'un GPU pour une heure) ou, à défaut, `gpu.{purchasePrice, amortizationYears, powerWatts, kWhPrice, licensePerYear}` dont `internal/cost` déduit `purchasePrice / (amortizationYears × 8760) + powerWatts / 1000 × kWhPrice + licensePerYear / 8760`, et `apiReferencePerMillionTokens` (prix d'un million de jetons de l'API de référence). Valeurs négatives, infinies ou `NaN` refusées ; un prix d'achat exige une durée d'amortissement positive. L'installateur écrit `COST_GPU_HOUR`, `COST_API_REFERENCE_PER_MTOK` (nombres décimaux à point, `0` sans section `cost`) et `COST_CURRENCY` dans `jazo-cluster-vars` (aucun manifeste ne lit encore `COST_CURRENCY`, publiée pour la console de J3c ; les vues renvoient en texte à la devise de `cost.currency`) ; les deux constantes des règles (`jazo:cost:gpu_hour`, `jazo:cost:api_reference_per_mtok`) sont les seules lignes substituées par Flux, avec une valeur par défaut `0` (`${COST_GPU_HOUR:=0}`) pour une révision appliquée avant que `jazo upgrade` ait écrit les variables.
3. **Séries enregistrées** (contrat des vues de la Tâche 6) : `jazo:cost:gpu_hour`, `jazo:cost:api_reference_per_mtok`, `jazo:tokens:tenant:rate1h{tenant}` (jetons par seconde sur l'heure), `jazo:gpu_allocated:tenant{tenant}`, `jazo:cost_per_hour:tenant{tenant}`, `jazo:cost_per_hour:model{namespace,name}` ; séries intermédiaires `jazo:tokens:tenant_model_id:rate1h`, `jazo:tokens:tenant_model:rate1h` et `jazo:gpu_allocated:tenant_source{tenant,source}` (`dedicated`, `shared`, `unattributed`).

   Les tableaux de bord, les alertes et `jazo-api` ne lisent que les séries du contrat (`jazo:cost:gpu_hour`, `jazo:cost:api_reference_per_mtok`, `jazo:gpu_allocated:tenant`, `jazo:cost_per_hour:tenant`, `jazo:cost_per_hour:model`, `jazo:tokens:tenant:rate1h`), jamais les séries intermédiaires (par exemple `jazo:gpu_allocated:tenant_source`), qui peuvent changer sans préavis.

Valeurs de démonstration (lab et e2e) : `gpuHour: 0.79` (prix horaire d'un L4 chez Scaleway) et `apiReferencePerMillionTokens: 0.75`, prix public de Mistral Large 3 (0,50 $ en entrée et 1,50 $ en sortie par million de jetons, mélange 3:1 entrée:sortie, dollar pris au pair), à remplacer par la référence du client.

## Conséquences

- **Écart à la spécification §5.7 (mesure)** : une instance dédiée est facturée sur ce qu'elle réserve, pas sur ce qu'elle calcule. **Un GPU réservé mais inactif est imputé** à son locataire (dédié) ou à `_non_attribue` (partagé sans trafic). C'est voulu : le coût suit la capacité immobilisée. Le taux d'utilisation réel reste visible dans la vue « Capacité GPU » (DCGM, par GPU).
- **Écart à la spécification §5.7 (fichier)** : pas de `cost.yaml` ; un changement de prix passe par `jazo.yaml` puis une relance de `jazo install --config jazo.yaml` (étape « Secrets et variables du cluster ») ; `jazo upgrade` réécrit les variables depuis la configuration enregistrée dans `cluster.yaml`.
- **Coût non attribué visible** : `_non_attribue` apparaît comme un locataire dans les séries ; la vue doit le montrer, pas le masquer, puisque c'est le coût d'une capacité partagée inutilisée.
- **Fenêtre d'une heure** : un locataire qui cesse d'appeler une instance partagée en paie une part pendant l'heure qui suit ; une instance partagée dont le trafic s'arrête passe à `_non_attribue` une heure après le dernier appel.
- **Locataire supprimé** : il garde sa part d'une instance partagée pendant au plus une heure après son dernier appel (fenêtre de `rate(...[1h])`). Ses séries de jetons restent ensuite présentes à 0 (LiteLLM garde le compteur, immobile, jusqu'à son redémarrage) : `jazo:tokens:tenant:rate1h` et `jazo:gpu_allocated:tenant` du locataire valent 0 et ne disparaissent pas (testé par `test/rules`).
- **Premier appel d'un locataire** : `rate()` ne voit pas le premier incrément d'une nouvelle série de compteur (la série naît à la valeur des jetons du premier appel) ; les jetons du tout premier appel d'un locataire, ou d'une nouvelle clé, sur une instance ne comptent pas dans sa part.
- **Doublons de l'opérateur** : pendant un déploiement de l'opérateur, l'ancien et le nouveau pod peuvent être lus ensemble ; les règles prennent le `max` par `ModelDeployment` avant toute somme, si bien qu'un modèle n'est compté qu'une fois (testé).
- **Redémarrage de l'opérateur** : pendant ≈ 30 à 60 s, aucune série `jazo_*` n'existe ; aucune série de coût n'est alors enregistrée et ces minutes manquent à une somme sur la période. Ce trou n'est pas comblé par `last_over_time`, qui continuerait de facturer un modèle supprimé : la disparition des séries d'un `ModelDeployment` supprimé doit arrêter son coût (testé par `test/rules`).
- **LiteLLM indisponible ou enregistrement en échec** : les séries `jazo_modeldeployment_litellm_model` du modèle disparaissent (Tâche 4) ; ses jetons ne sont plus joints à l'instance et sa réservation partagée passe à `_non_attribue` jusqu'à la réconciliation réussie suivante.
- **Dépendance aux labels de LiteLLM** : la jointure repose sur `team` et `model_id` de `litellm_total_tokens_metric_total`, vérifiés dans les sources de LiteLLM `v1.108.2` (`litellm/types/integrations/prometheus.py`, liste `litellm_total_tokens_metric` ; `model_id` = `standard_logging_payload["model_id"]`, l'identifiant `md-…` de l'opérateur). Une montée de version de LiteLLM doit revérifier ces labels.
- `kube-prometheus-stack` sélectionne désormais toutes les `PrometheusRule` de tous les espaces de noms (`ruleSelectorNilUsesHelmValues: false`, `ruleNamespaceSelector: {}`), comme les `ServiceMonitor`.

## Alternatives écartées

- **Attribution par les labels de pod DCGM** : fausse avec les fractions KAI (pod de réservation).
- **Temps GPU mesuré, réparti au prorata de l'utilisation** : DCGM mesure par GPU ; répartir l'utilisation d'un GPU entre deux pods fractionnés supposerait une mesure par processus que l'exportateur ne donne pas, et laisserait la capacité inactive hors coût.
- **Fichier `cost.yaml` séparé** : un second fichier par cluster, un second chemin dans l'installateur, pour des paramètres que `jazo.yaml` porte déjà.

## Vérification

- `internal/cost`, `internal/config`, `internal/secrets` : formule, refus des valeurs invalides, variables présentes même sans section `cost`.
- `test/rules` (étiquette `integration`, Docker) : `promtool test rules` de l'image Prometheus épinglée sur `test/rules/testdata/cost_test.yaml` (constantes substituées à 2 et 10) : un modèle dédié de 1 GPU pour `a`, un modèle partagé de 1 GPU servant 300 jetons/s à `a` et 100 à `b`, un modèle partagé de 0,5 GPU sans trafic donnent 1,75, 0,25 et 0,5 GPU (`a`, `b`, `_non_attribue`), soit 3,5, 0,5 et 1 par heure ; la somme égale le total réservé × 2 ; aucune série `NaN` ni infinie ; le modèle dédié supprimé, `a` ne garde que sa part du partagé ; les jetons sans équipe vont à `_platform` ; un modèle exposé par deux pods de l'opérateur compte une fois ; un locataire qui cesse d'appeler garde une part pendant l'heure, puis ses jetons et sa part valent 0.
- e2e, étape (g-cost) : `jazo:cost:gpu_hour` vaut la valeur de `test/e2e/jazo.yaml` et `sum(jazo:gpu_allocated:tenant)` égale `sum(jazo_modeldeployment_gpu_allocated)` ; le locataire `chat`, qui a appelé le modèle partagé, en détient une part positive.
