# ADR 0009 : fractions de GPU KAI sans isolation de mémoire, réclamation entre files, exportateur DCGM factice

Date : 11 novembre 2026 (jalon J2c, Tâche 5).

## Contexte

Le jalon J2c fait servir des modèles par vLLM sur des GPU partagés entre locataires. Le scénario C2 doit montrer deux locataires sur un seul GPU de 24 Go (L4), chacun avec une demi-part, et un locataire qui récupère sa part quand l'autre l'occupait.

La spécification prévoyait le partage par DRA (Dynamic Resource Allocation) et une préemption stricte. Trois points demandaient un choix :

- **Comment partager un GPU** entre deux pods : DRA, MIG, ou les fractions de KAI Scheduler.
- **Comment borner la mémoire** de chaque instance vLLM, puisque rien ne l'isole.
- **Comment rendre sa part à un locataire** : préemption stricte ou réclamation entre files.

À cela s'ajoute le profil `local`, sans GPU : les tableaux de bord et les requêtes de métriques GPU (J3) doivent pouvoir se tester sans matériel.

## Décision

1. **Fractions KAI en mode `NonMemoryEnforced`** (`global.gpuSharingMode`, chart v0.18.7). Un pod demande `0.5` par l'annotation `gpu-fraction` ; KAI le place avec d'autres pods sur le même GPU, sans cloisonner la mémoire. Ce choix est le seul qui fonctionne sans MIG (les L4 ne le proposent pas) et sans étape d'administration du pilote ; l'isolation de calcul et de mémoire est donc absente et assumée.
2. **`--gpu-memory-utilization` de vLLM = fraction × 0,9** (0,9 pour un GPU entier). Puisque rien n'impose la limite, c'est vLLM qui se la donne : deux instances à 0,5 prennent chacune 45 % de la mémoire (≈ 10,8 Go sur 24 Go) et tiennent ensemble avec une marge de 10 % pour le contexte CUDA et les pics. L'opérateur refuse avant de créer le Deployment une fraction dont le budget est inférieur à `minGpuMemoryGiB` de l'entrée du catalogue (`InsufficientGPUMemory`).
3. **DRA écarté.** Scaleway ne documente pas DRA sur Kapsule, et son activation entrerait probablement en conflit avec le device plugin NVIDIA préinstallé par Kapsule (les deux géreraient les mêmes GPU). L'écart avec la spécification est assumé ; à reconsidérer quand Scaleway documente DRA.
4. **Réclamation entre files plutôt que préemption stricte.** Chaque locataire a une file KAI `tenant-<nom>` (nommée comme son espace de noms, pour qu'aucun nom de locataire n'entre en collision avec les files de la plateforme : `jazo`, `default-queue`…), fille de la racine `jazo`, dont le quota GPU est `spec.gpuQuota`. Un locataire qui dépasse son quota (second réplica de A quand B est absent) occupe une part « hors quota » ; quand le propriétaire de la part la redemande, KAI la reprend à la file qui dépasse son quota (réclamation, `reclaim`), jamais à une file qui reste dans le sien. Il n'y a ni priorité absolue entre locataires ni préemption d'une file dans son quota. La reprise n'est pas instantanée : l'instance évincée est arrêtée, puis celle du propriétaire démarre (chargement des poids compris). Le délai est mesuré par le scénario (`reclaim_seconds`, relevé seulement si les réplicas souhaités de A sont restés à 2 : sinon la baisse vient de KEDA, pas de KAI).
   **Les pods vLLM sont préemptibles au sens de KAI.** KAI traite une `PriorityClass` de valeur 100 ou plus comme non préemptible : un tel pod ne peut consommer que dans le quota de sa file, jamais au-delà, et une file de quota 0 ne l'ordonnance jamais. La classe `inference` du chart (125) interdisait donc à la fois le dépassement et la réclamation (revue finale de J2c, C1). Les pods vLLM utilisent la `PriorityClass` `jazo-inference` (valeur 75, `globalDefault: false`, politique de préemption par défaut), livrée par `infrastructure/configs/cloud-kai` ; `test/policy` vérifie qu'elle existe avec une valeur inférieure à 100 et que l'opérateur la nomme. Conséquence : un pod dans le quota de sa file n'est jamais repris par une autre file ; un pod au-delà de son quota l'est.
5. **Exportateur DCGM factice dans le binaire de l'opérateur** (`jazo-operator fake-dcgm`, `internal/fakedcgm`). Il expose, sur le profil `local`, les mêmes noms et labels que DCGM exporter 4.9.0 (`DCGM_FI_DEV_GPU_UTIL_RATIO`, `DCGM_FI_DEV_FB_USED_BYTES`, `DCGM_FI_DEV_FB_FREE_BYTES`, `DCGM_FI_DEV_BOARD_POWER_WATTS`, `DCGM_FI_DEV_GPU_TEMP_CELSIUS`, label `hostname`), pour que les requêtes Grafana de J3 soient identiques sur les trois profils. Le mettre dans le binaire de l'opérateur évite une image de plus à construire, à épingler et à publier en amd64 et arm64 ; la Kustomization `gpu-metrics` pointe sur `components/fake-dcgm` en local et sur `components/dcgm` (le vrai exportateur) en cloud.

## Conséquences

- Aucune isolation : un pod qui dépasse sa part de mémoire peut faire échouer le voisin (vLLM réserve sa mémoire au démarrage ; un autre processus du GPU qui en consomme davantage provoque une erreur de mémoire, vue comme `RuntimeCrash`). La marge de 10 % réduit le risque, elle ne l'élimine pas. Acceptable pour une plateforme où les locataires sont de confiance ; à revoir (MIG ou DRA) pour un usage multi-organisation.
- Sans KAI (profil `local`), une fraction est refusée (`UnsupportedRuntime`) ; les modèles llama.cpp ne sont pas concernés.
- `jazo status` affiche les files KAI (quota et usage) et les modèles en attente d'un GPU ; sans KAI il affiche « — ».
- Signal d'autoscaling vLLM : `queueTarget` vaut, pour vLLM, des requêtes en cours par réplica (`vllm:num_requests_running` + `vllm:num_requests_waiting`) et non des requêtes en attente : la jauge d'attente de vLLM reste à 0 tant que le lot (`max_num_seqs`, 256 ou plus par défaut) n'est pas plein, donc elle ne déclenche pas KEDA aux charges d'un L4. llama.cpp garde `llamacpp:requests_deferred`. Une cible par défaut propre à chaque modèle et `--max-num-seqs` sont reportés à J3 (`docs/j2c-reste-a-faire.md`).
- Le choix des fractions et de la réclamation repose sur le comportement de KAI v0.18.7 ; le scénario C2 (`demo/c2/`) le mesure sur le lab (Tâche 6) et les écarts sont consignés dans `docs/j2c-reste-a-faire.md`.
