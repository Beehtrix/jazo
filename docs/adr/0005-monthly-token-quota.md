# ADR 0005 : quota mensuel de jetons et modèles enregistrés par l'opérateur

## Contexte

En J2, chaque locataire (`Tenant`) a un quota de jetons par mois (`spec.tokenQuotaPerMonth`). Il n'appelle que les modèles qui lui sont autorisés (`spec.allowedModels`), et ces modèles sont déclarés par des `ModelDeployment`. La passerelle LiteLLM porte déjà une équipe par locataire et une clé virtuelle par `ApiKey`. Deux questions se posent :

- **Le quota.** LiteLLM n'a pas de limite « jetons par mois ». Il propose des budgets en monnaie (`max_budget`, avec une période de remise à zéro) et des limites par minute (`tpm_limit`, `rpm_limit`). En revanche, ses métriques Prometheus (ADR 0003) comptent déjà les jetons par équipe : `litellm_total_tokens_metric_total{team}`.
- **L'enregistrement des modèles.** En J1, la liste des modèles était statique (`model_list` dans la ConfigMap de LiteLLM). Faire suivre les `ModelDeployment` à cette liste imposerait de régénérer la configuration et de redémarrer LiteLLM à chaque changement.

## Décision

### Quota (décision D3 du cadrage J2)

- C'est l'opérateur qui applique le quota (réconciliateur `Tenant`, `internal/operator/tenant/quota.go`). Il évalue le quota à chaque réconciliation réussie, puis **toutes les 60 s**, avec cette requête Prometheus : `sum(increase(litellm_total_tokens_metric_total{team="<locataire>"}[<fenêtre>]))`. La fenêtre couvre le temps écoulé depuis le 1er du mois (UTC), arrondi à la minute supérieure, avec un minimum de 2 minutes pour toujours couvrir deux collectes. Un résultat vide vaut zéro jeton.
- Le résultat est écrit dans `status.usage` (`month` au format `AAAA-MM`, `tokens`). Quand `spec.tokenQuotaPerMonth` est positif et atteint, l'équipe LiteLLM est bloquée (`/team/block`) et la condition `QuotaExceeded` passe à `True`. Sinon, l'équipe est débloquée (`/team/unblock`) et la condition passe à `False`. Augmenter le quota ou entrer dans un nouveau mois débloque donc l'équipe. Une valeur de `0` signifie illimité.
- Le blocage appartient à l'évaluation du quota. La mise à jour de l'équipe à partir de la spec (nom affiché, modèles) conserve la valeur courante de `Blocked`.
- Si Prometheus est indisponible, l'état de blocage est conservé : la condition passe à `Unknown` (`PrometheusUnavailable`) et le `Tenant` reste `Ready`.
- Des événements ne sont émis que sur les transitions `True` ↔ `False` : « monthly token quota reached (N/Q), team blocked » et « … team unblocked ». Entrer dans `Unknown` ou en sortir ne change pas le blocage et ne produit pas d'événement.
- **Délai** entre le dépassement et le refus effectif : au plus une collecte de LiteLLM par Prometheus (30 s, `ServiceMonitor` `jazo-gateway/litellm`), plus un intervalle d'évaluation (60 s), plus le cache d'authentification des clés de LiteLLM (environ 60 s). Le déblocage subit le même délai. L'e2e accorde 240 s à chacun.

### Modèles (décision D4)

- LiteLLM tourne avec `store_model_in_db: true` et n'a plus de `model_list` statique. Le réconciliateur `ModelDeployment` enregistre les modèles par l'API d'administration (`/model/new`, `/model/info`, `/model/delete`). Les `ModelDeployment` sont la seule source de vérité, et LiteLLM ne redémarre jamais.
- Chaque nom servi possédé (le nom du modèle puis chaque alias) devient une entrée. Son ID est déterministe : `md-` suivi des 20 premiers chiffres hexadécimaux du SHA-256 de `<espace>\0<nom>\0<nom servi>`. Deux couples espace/nom différents ne peuvent pas produire le même ID, donc un locataire ne peut ni rediriger ni supprimer l'entrée d'un autre. Les entrées déjà en place ne sont pas réécrites. Celles d'un nom qui n'est plus servi sont supprimées, et le finalizer supprime toutes les entrées de l'objet.
- **Noms servis par locataire.** LiteLLM répartit la charge entre toutes les entrées de même `model_name`. Une instance dédiée à un locataire `t` est donc servie sous `<t>/<modèle>`, et une instance partagée (`jazo-models`) sous `<modèle>`. Les alias ne peuvent pas contenir `/` (règle CEL de la CRD), pour ne pas squatter un nom de locataire.
- **Propriété des noms dans tout le cluster.** Le nom du modèle et chaque alias appartiennent au plus ancien `ModelDeployment` qui les déclare (`creationTimestamp`, puis espace et nom). Les autres déclarants portent la condition `AliasConflict=True`, ne s'enregistrent pas et restent `Ready`. Quand le propriétaire disparaît, le plus ancien des déclarants restants reprend le nom. C'est la décision D5 : pas de webhook d'admission en J2.

## Conséquences

- Le quota est mensuel, en jetons, et visible dans `kubectl get tenant -o yaml`, dans `jazo tenant list` et dans `jazo status` (« bloqué (quota atteint) »). Le suivi des coûts en monnaie reste libre pour J3.
- Le quota est **approximatif** : un locataire peut dépasser son quota pendant le délai ci-dessus. L'ordre de grandeur est d'environ deux minutes de trafic. `increase()` ignore aussi les jetons consommés avant la première collecte d'une nouvelle série. Pour une facturation stricte, il faudrait un compteur côté passerelle.
- Le quota dépend de Prometheus. Une panne gèle l'état (ni blocage ni déblocage) au lieu d'ouvrir ou de fermer l'accès. Une perte des données de Prometheus (rétention de 7 jours sur 5 Gi en local) ramènerait l'usage du mois à la partie encore conservée.
- Ajouter, retirer ou renommer un modèle ne touche pas à la configuration de LiteLLM. En revanche, les modèles vivent dans sa base PostgreSQL, qui fait désormais partie de l'état à préserver.
- Un locataire supprimé puis recréé avec le même nom dans le même mois hérite de l'usage du mois : la requête compte par nom d'équipe depuis le 1er. Correctif possible : un identifiant d'équipe distinct du nom.
- Supprimer un modèle (`jazo model delete`) laisse son nom dans les `allowedModels` des locataires. C'est sans effet, puisque le modèle n'est plus servi, mais la liste n'est pas nettoyée.

## Alternatives écartées

- **Budget LiteLLM en monnaie avec un prix fictif d'une unité par jeton** : cela détournerait le suivi des coûts que J3 doit afficher, et mélangerait les jetons d'entrée et de sortie avec la table de prix.
- **Limites `tpm_limit` / `rpm_limit`** : elles bornent un débit, pas un volume mensuel.
- **Régénération de la `model_list` de la ConfigMap avec redémarrage de LiteLLM** : il faudrait redémarrer la passerelle à chaque changement, et deux sources de vérité coexisteraient.

## Vérification

La logique est couverte par des tests envtest avec un Prometheus factice (blocage, déblocage, panne, changement de mois). L'e2e prouve en CI le blocage puis le déblocage sur une vraie installation (8 novembre 2026, run 42529467187, commit `c11c9e6`, runner à 2 vCPU, étape (d), locataire `demo-b` avec 400 jetons) : 412 jetons consommés, équipe bloquée **34 s** après le trafic (réponse `401` « Authentication Error, Team=demo-b is blocked. Update via `/team/unblock` if you're an admin. »), « bloqué (quota atteint) » dans `jazo status`, puis déblocage **1 min 01 s** après le relèvement du quota à 100 000 par `kubectl patch`. Ces délais restent bien en deçà du pire cas de 240 s accordé par l'e2e.
