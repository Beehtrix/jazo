# Scénario C2 : deux locataires sur un GPU

Montre sur le lab GPU (profil `cloud`, KAI Scheduler, vLLM) qu'un GPU est partagé par deux locataires, que KEDA monte un modèle quand sa file s'allonge, et que KAI rend sa part à un locataire qui la redemande. Procédure d'une session (allumage, extinction, destruction, coût) : [`docs/lab.md`](../../docs/lab.md), section « Session GPU ». Décisions : [ADR 0009](../../docs/adr/0009-kai-fractions-non-memory-enforced.md).

```sh
make build
make lab-gpu-on                          # le compteur tourne
demo/c2/scenario.sh --dry-run            # affiche les commandes, ne touche à aucun cluster
demo/c2/scenario.sh                      # exécute
make lab-gpu-off && make lab-destroy && make lab-verify-empty
```

Prérequis : lab installé (`make lab-install`), `./bin/jazo`, `kubectl`, `python3` avec `httpx`, `curl`, `awk`. Variables : `C2_CLUSTER` (`jazo-lab`), `C2_KUBECONFIG` (`lab/out/kubeconfig`), `C2_BASE_URL`, `C2_OUT` (`demo/c2/out`, ignoré par Git), `C2_TRAFFIC_RPS` (6), `C2_MAX_TOKENS` (128, jetons demandés par requête), `C2_WAIT_MAX` (1800 s par attente), `C2_AUTOSCALE_WAIT` (600 s : attente de la montée de KEDA à 2 réplicas, voir l'étape 5), `C2_DEADLINE_SECONDS` (5400 : échéance globale ; au-delà, le script s'arrête en erreur et supprime ses locataires), `C2_KEEP_ON_FAILURE` (`1` : en cas d'échec, les locataires ne sont pas supprimés). `C2_TRAFFIC_SECONDS` n'existe plus : le trafic dure `C2_DEADLINE_SECONDS` et ne s'arrête qu'à l'étape 8 ou au nettoyage, si bien que son arrêt pendant une attente est un vrai plantage (les attentes échouent alors aussitôt) ; les requêtes en erreur pendant une réclamation sont tolérées (`--tolerate-errors`) et comptées (`traffic_errors`).

Une interruption (Ctrl-C), un arrêt du script, un échec, un délai ou l'échéance globale produisent d'abord les diagnostics, dans `demo/c2/out/diag-<horodatage>/` : pods (`-o wide` et `describe`) et événements des deux espaces de locataires, `ModelDeployment` et files KAI en YAML, `ScaledObject` et HPA de `qwen-a`, `describe` des nœuds GPU, 300 dernières lignes des journaux de l'ordonnanceur KAI et de l'opérateur JAZO (aucun Secret) ; puis les deux locataires sont supprimés, sauf avec `C2_KEEP_ON_FAILURE=1` : le script affiche alors ce qui reste en cours et les commandes de suppression. Un échec de suppression est signalé en français avec la commande à lancer à la main, et le code de sortie reste non nul. Les mêmes diagnostics sont relevés une fois en cas de succès, après l'étape 7. Une attente s'arrête aussitôt si le `ModelDeployment` passe en phase `Failed`.

## Étapes

1. Un nœud GPU `Ready` (`nvidia.com/gpu.present=true`).
2. `jazo tenant create equipe-a --gpu-quota 0.5` et `equipe-b` (une file KAI par locataire, `tenant-equipe-a` et `tenant-equipe-b`).
3. `jazo model deploy qwen2.5-7b-instruct-awq --tenant equipe-a --name qwen-a --alias chat-a --gpu-fraction 0.5 --max 2 --queue-target 2`, puis `qwen-b` / `chat-b` (`--max 1`) ; délai jusqu'à `Running`. Le modèle porte `--name` : l'alias `chat-a` reste distinct du nom du `ModelDeployment`.
4. Même GPU : même nœud pour les deux pods, puis processus GPU et mémoire par processus.
5. Trafic sur `chat-a` (`demo/traffic.py`, clé du locataire dans un fichier 0600, 6 requêtes par seconde de 128 jetons) : pour vLLM, `queueTarget` est une cible de requêtes en cours par réplica (2 ici). Si KEDA a demandé 2 réplicas dans `C2_AUTOSCALE_WAIT`, la mesure `autoscale_triggered` vaut `yes` (avec `keda_scale_to_2_seconds`) ; sinon `no`, un avertissement est affiché et le script force 2 réplicas (`jazo model deploy … --min 2 --max 2`, qui met le `ModelDeployment` à jour) pour mesurer quand même les étapes 6 et 7. Le second réplica reste `Pending` (GPU plein) ; débit en jetons par seconde d'une instance (`NA` si les métriques sont illisibles, jamais 0).
6. `jazo model delete qwen-b --tenant equipe-b` : le second réplica de A démarre (hors quota).
7. Redéploiement de `qwen-b` : KAI reprend 0,5 GPU à A (réclamation entre files). Les pods vLLM étant préemptibles (`PriorityClass` `jazo-inference`), le second réplica de A, au-delà de son quota, est évincé. Preuves : réplicas souhaités de `qwen-a` avant et après (doivent rester à 2), réplicas prêts, pod `Pending` de A, pod évincé et lignes d'événements brutes (`reclaim-*` dans le répertoire de diagnostics). `reclaim_valid` vaut `no` si les réplicas souhaités ont baissé (baisse de KEDA ou fin de charge, pas une réclamation) : `reclaim_seconds` n'est alors pas relevé.
8. Latence p95 de `chat-a`, compteurs de jetons par pod, `jazo status` ; suppression des deux locataires (aussi en cas d'échec ou d'interruption).

Mesures : `demo/c2/out/measures-<horodatage>.tsv` (date UTC, clé, valeur), plus `traffic-<horodatage>.log` et `status-<horodatage>.txt`. Aucun secret n'y figure.

## Hypothèses à confirmer sur le lab

Le script n'a pu être vérifié que par `bash -n` et `--dry-run` (aucun GPU hors lab). Les points ci-dessous sont marqués `ASSUMPTION` dans le script :

- **Mémoire par processus** (étape 4) : `nvidia-smi` est cherché dans un pod du nœud GPU, dans l'ordre : DaemonSet `dcgm-exporter` de `jazo-monitoring`, `nvidia-device-plugin-daemonset` puis `nvidia-dcgm-exporter` de `kube-system`. Sans `nvidia-smi`, repli sur les métriques DCGM 4.9.0 (`DCGM_FI_DEV_FB_USED_BYTES`, `DCGM_FI_DEV_FB_FREE_BYTES`, label `hostname`) du Service `jazo-monitoring/dcgm-exporter:9400` ; sinon un message demande de relever la mesure à la main. Dans un conteneur, les identifiants de processus de `nvidia-smi` ne correspondent pas à ceux du pod vLLM : on compte les processus et les UUID de GPU distincts (un seul UUID pour deux processus = même GPU).
- **Débit par instance** : compteur `vllm:generation_tokens_total` lu par le proxy de l'API Kubernetes (`/api/v1/namespaces/<ns>/pods/<pod>:8000/proxy/metrics`), sinon par un `kubectl port-forward` éphémère sur un port local libre ; si les deux échouent, la mesure vaut `NA` (avertissement sur stderr) et le débit n'est calculé que si les deux lectures ont réussi.
- **Pods de l'ordonnanceur KAI** : leurs journaux (diagnostics) sont pris dans l'espace `kai-scheduler` parmi les pods dont le nom contient `scheduler`.
- **Noms** : `qwen-a`, `qwen-b`, clé `c2` du locataire A, label de pod `jazo.ai/model=<nom>`.
- **Latence p95** : 20 appels séquentiels `curl` en fin de scénario, pendant que le trafic de fond tourne encore ; mesure grossière.
- **Usage KAI** de `jazo status` : clé `nvidia.com/gpu` de `status.allocated` des files, à confirmer (`kubectl get queue -o yaml`).
