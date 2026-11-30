# C2 — partage d'un GPU, montée en charge et réclamation mesurés sur le lab

Session du 11 novembre 2026 sur le lab Scaleway (`docs/lab.md`), branche `j2c-gpu-vllm-kai`. Le critère C2 du cadrage (deux équipes partagent un même GPU, la charge fait monter le nombre de réplicas, une équipe récupère sa part garantie quand elle revient) est **démontré et mesuré** par `demo/c2/scenario.sh` au périmètre de J2c (ligne de commande et événements de KAI ; la vue « Capacité GPU » du cadrage arrive avec J3), d'abord sur un lab corrigé à chaud (essai 3), puis sur un **lab neuf installé depuis le dépôt corrigé, sans aucun correctif appliqué à la main sur le cluster** (essai 4). Les chiffres de référence sont ceux de l'essai 4.

## Conditions

| Élément | Valeur |
|---|---|
| Cluster | Kapsule 1.37.1 (fr-par-2), 2 nœuds `POP2-2C-8G`, 1 nœud `L4-1-24G` (NVIDIA L4, 23 034 Mio, pilote 595.91.07, GPU Operator v26.3.3 fourni par Kapsule, mode CDI) |
| JAZO | profil `cloud`, `platform-core` `df30d26` (essai 4) ; installation en 11 min 26 s, après un premier lancement interrompu au bout de 2 minutes environ (voir « Binaire et dépôt » plus bas) ; KAI et DCGM y sont à leur première révision Helm |
| Composants GPU | vLLM `v0.32.0`, KAI Scheduler `v0.18.7`, KEDA, `dcgm-exporter` `4.9.0` |
| Modèle | `qwen2.5-7b-instruct-awq`, un déploiement par équipe, `--gpu-fraction 0.5` (11 517 Mio demandés à KAI par réplica) |
| Équipes | `equipe-a` (`qwen-a`, alias `chat-a`, autoscaling 1 à 2 réplicas, `--queue-target 2`) et `equipe-b` (`qwen-b`, alias `chat-b`, 1 réplica) ; files KAI `tenant-equipe-a` et `tenant-equipe-b`, quota 0,5 GPU chacune |
| Trafic | `demo/traffic.py` sur `chat-a`, 6 requêtes/s, 128 tokens au plus par réponse, par l'API publique (`https://api.lab.jazo-groupe.fr/v1`) |

## Reconnaissance du nœud GPU

Relevée à l'arrivée du nœud L4 de la session 1 (20:26 à 20:32, heure de Paris), avant tout déploiement ; la liste de labels est recopiée du relevé de nœud de l'essai 4 (session 2, même type de nœud) :

- **Labels** `nvidia.com/gpu.*` : `product=NVIDIA-L4`, `family=ada-lovelace`, `machine=SCW-L4-1-24G`, `count=1`, `memory=23034`, `present=true`, `replicas=1`, `sharing-strategy=none`, `mode=compute` ; pilote préinstallé (`gpu.deploy.driver=pre-installed`, 595.91.07, CUDA 13.2). Avec une demi-part, 23 034 Mio × 0,5 × 0,9 = 10,12 Gio pour 10 Gio requis par l'entrée du catalogue : le déploiement est accepté, avec 1,2 % de marge.
- **Taints** : aucun sur le nœud GPU.
- **Classes d'exécution** : `nvidia`, `nvidia-cdi` et `nvidia-legacy`, créées par le GPU Operator de Kapsule (`kube-system`), aucune n'étant le défaut de containerd ; NVIDIA Container Toolkit v1.19.1.
- **Device plugin** : `nvidia-device-plugin-daemonset` v0.19.3.
- **Exportateur DCGM de Kapsule** : présent (`nvidia-dcgm-exporter`, `kube-system`, image 4.5.3-4.8.2), avec les anciens noms de métriques ; JAZO garde le sien (4.9.0), ajusté pour tourner à côté (défaut 2 plus bas). Le pod de Kapsule est bien planifié sur le nœud GPU pendant l'essai 4 ; son état de santé à côté du nôtre n'a pas été relevé.

## Mesures

| Mesure | Essai 4 (lab neuf, sans correctif manuel) | Essai 3 (lab corrigé à chaud) |
|---|---|---|
| `jazo model deploy` → `Running`, `qwen-a` | 272 s (dont 160 s de tirage de l'image vLLM, 9,2 Go, sur un nœud neuf) | 111 s (image déjà présente) |
| `jazo model deploy` → `Running`, `qwen-b` | 106 s | 111 s |
| Les deux modèles sur le même nœud GPU | oui (un seul L4, un seul UUID de GPU dans DCGM) | oui |
| KEDA demande un deuxième réplica de `qwen-a` après le début du trafic | 36 s | 16 s |
| GPU plein (A 0,5 + B 0,5) : réplicas de `qwen-a` prêts / en attente | 1 / 1 | 1 / 1 |
| Débit de génération d'un réplica sur un demi-L4 (compteur vLLM) | 513,9 tokens/s | 531,9 tokens/s |
| Suppression de `qwen-b` → deuxième réplica de `qwen-a` prêt (A emprunte la part de B) | 117 s | 116 s |
| Retour de `qwen-b` → `Running` (réclamation de sa part garantie) | 137 s | 138 s |
| Après la réclamation : `qwen-a` prêts / en attente, `qwen-b` prêts | 1 / 1, 1 | 1 / 1, 1 |
| Latence p95 d'un appel court sur `chat-a` (20 appels séquentiels, 32 tokens) | 0,35 s | 0,34 s |
| Trafic : requêtes réussies / en erreur | 2 126 / 0 | 1 996 / 0 |
| Durée du scénario | 12 min 51 s | 9 min 50 s |

La réclamation est attestée par l'événement de KAI sur le groupe de pods de A : « Pod tenant-equipe-a/qwen-a-… was preempted by workload tenant-equipe-b/pg-qwen-b-… ». Le réplica évincé de `qwen-a` repasse `Pending` ; le réplica restant continue de servir le trafic, et le générateur de trafic ne compte aucune requête en erreur sur tout le scénario.

Relevés sous charge (essai 4, exportateur DCGM de JAZO, 21:33:54) : utilisation du GPU 100 %, 18 767 Mio de mémoire GPU utilisés sur 23 034 (deux réplicas chargés), 72 W, 54 °C. Pods vLLM : 3 135 à 3 284 Mio de mémoire résidente ; 208 m de CPU pour le réplica qui sert 6 requêtes/s, 10 m au repos.

Fichiers bruts (non versionnés, `demo/c2/out/`) : `measures-20261111T202626Z.tsv`, `status-20261111T202626Z.txt`, `diag-20261111T202626Z/` (essai 4) ; `measures-20261111T194557Z.tsv` et suivants (essai 3).

## Ce que les mesures disent

- **Partage** : deux déploiements de 7 milliards de paramètres (AWQ) tiennent ensemble sur un L4, chacun dans une demi-part ; un troisième réplica ne passe pas (KAI le laisse `Pending`), ce qui est le comportement voulu.
- **Montée en charge** : KEDA réagit en 16 à 36 s au signal de file de vLLM (requêtes en cours + en attente) ; le délai utile est ensuite celui du démarrage d'un réplica vLLM, 106 à 117 s une fois l'image présente sur le nœud, pour un premier réplica (`qwen-b`, cache de poids vide) comme pour un réplica supplémentaire (`qwen-a`, cache déjà rempli).
- **Réclamation** : une équipe qui revient récupère sa part garantie en 137 s, dont l'essentiel est le démarrage de vLLM ; l'éviction du réplica emprunteur est décidée par KAI en quelques secondes.
- **Démarrage à froid** : sur un nœud GPU neuf, le premier déploiement paie en plus le tirage de l'image vLLM (2 min 40 s pour 9,2 Go) ; compter 4 min 30 s. Un miroir d'images et de modèles (J4) réduira ce délai.

## Défauts trouvés pendant la session et corrigés

Les essais 1 et 2 ont échoué ; les quatre défauts ci-dessous ont été diagnostiqués sur le lab, corrigés dans le dépôt (commits `21432ac`, `914a5b4`, `df30d26`, suivis de `2a07a7c`), relus, puis validés par l'essai 4 sur un lab neuf.

1. **Pods à fraction de GPU impossibles à démarrer (bloquant, KAI)**. L'opérateur KAI déduit le mode CDI de son binder de la `ClusterPolicy` du GPU Operator, lue à sa propre installation. Sur Kapsule, cette `ClusterPolicy` n'existe qu'à l'arrivée du premier nœud GPU, donc après l'installation de la plateforme : le binder restait en mode non CDI et injectait un UUID de GPU que l'environnement d'exécution `nvidia` de Kapsule (CDI seul) refuse (« unresolvable CDI devices »). Correctif : `binder.cdiEnabled: true` et `admission.gpuFractionRuntimeClassName: nvidia` épinglés dans le `HelmRelease` KAI (test de politique `TestKAI_pinned`). Vérifié sur le lab neuf : le binder est en mode CDI dès sa première génération, sans correctif à la main.
2. **Exportateur DCGM de JAZO en boucle d'erreur (bloquant pour les métriques)**. Sans classe d'exécution, le conteneur ne voit pas les bibliothèques NVIDIA (« libnvidia-ml.so.1 is unavailable ») ; avec, il entre en conflit avec l'exportateur que Kapsule installe déjà, deux instances ne pouvant pas suivre les champs de profilage (« The third-party Profiling module returned an unrecoverable error »). Correctif : `runtimeClassName: nvidia` et liste de métriques sans les cinq champs `DCGM_FI_PROF_*` (test `TestDCGM_pinned`). Vérifié : le pod est `1/1 Running` à l'arrivée du nœud GPU, toujours sans redémarrage au relevé de 21:33:54 (8 min 36 s après son démarrage), et ses métriques sont lues sous charge.
3. **`jazo status`, tableau « Files KAI » (mineur)** : la file technique `default-queue` de KAI était listée et les files des équipes apparaissaient sans leur nom réel. Correctif : seules les files filles de `jazo` sont listées, sous leur nom `tenant-<équipe>`. La clé `nvidia.com/gpu` de `status.allocated` (supposée jusque-là) est confirmée : quota 0,5 et usage 0,5 affichés pour chaque équipe.
4. **`jazo model deploy` annonçait « prêt » pour un modèle encore `Pending` (mineur)**. Correctif : « Modèle … accepté, en attente (phase Pending) » tant que la phase n'est pas `Running`.

Le relevé réel de l'exportateur (`test/policy/testdata/dcgm-4.9.0-sample.txt`, anonymisé) remplace l'échantillon écrit à la main ; l'exportateur factice du profil local reprend ses labels.

## Écarts et limites

- **Écart avec le texte du cadrage** : le trafic vient de `demo/traffic.py`, pas de k6 (le test de charge k6 de C2 est prévu en J4), et les files comme la réclamation se lisent dans `jazo status` et dans les événements de KAI, la vue « Capacité GPU » n'existant pas encore (J3).
- **Attribution des métriques GPU** : avec une fraction KAI, DCGM attribue le GPU au pod de réservation de KAI (`namespace="kai-resource-reservation"`), jamais au pod de l'équipe. L'usage GPU par équipe (J3) devra venir des files KAI et des métriques vLLM, pas des labels DCGM.
- **Isolation mémoire** : une fraction KAI est une réservation d'ordonnancement, pas une limite appliquée par le GPU ; vLLM se borne lui-même par `--gpu-memory-utilization` (part × 0,9, posé par l'opérateur). Un conteneur malveillant ou mal réglé pourrait déborder sur la part voisine.
- **Un seul nœud GPU, un seul modèle** : le scénario ne couvre ni plusieurs nœuds GPU (cache Hugging Face en `ReadWriteOnce`), ni un H100, ni un GPU entier par réplica.
- **Mémoire GPU par processus** : `nvidia-smi --query-compute-apps` n'a rien renvoyé depuis les pods d'exportation (essai 4) ; le scénario s'est replié sur les métriques DCGM du nœud. Le partage est établi par le placement (même nœud, un seul L4), par les files KAI (0,5 alloué à chaque équipe) et par la mémoire totale utilisée, pas par une mémoire relevée processus par processus.
- **Latence** : le p95 est grossier (20 appels courts séquentiels en fin de scénario, un seul réplica chargé) ; `demo/traffic.py` ne mesure pas la latence.
- **Pod laissé en attente par KAI** : invisible dans `jazo model list` (la phase reste `Running` tant qu'un réplica est prêt) ; le compteur de tokens d'un pod `Pending` s'affiche `NA` dans les mesures.
- **Pas de taint sur les nœuds GPU de Kapsule** : des pods de la plateforme peuvent s'y placer et sont replanifiés à l'extinction du pool.
- **`jazo status` pendant une réconciliation périodique de Flux** : une Kustomization peut s'afficher « non » (`Progressing`, `DependencyNotReady`) quelques secondes alors que la plateforme est saine (vu une fois par essai).
- **Binaire et dépôt** : `make lab-install` utilise `bin/jazo` tel quel, et `platform-core` est embarqué dans le binaire ; un binaire construit avant un correctif installe l'ancien état (erreur commise puis rattrapée pendant la session, au bout de 2 minutes environ, avant le déploiement de KAI et de DCGM). Vérifier `./bin/jazo version` avant `make lab-install`.

Ces points sont repris dans `docs/j2c-reste-a-faire.md`.

## Coût

Estimation durée × prix HT (la facturation Scaleway n'apparaît qu'avec plusieurs heures de retard) :

| Ressource | Durée | Prix | Coût |
|---|---|---|---|
| `L4-1-24G`, session 1 (diagnostic, essais 1 à 3) | 36 min | 0,7875 €/h | ~0,47 € |
| `L4-1-24G`, session 2 (lab neuf, essai 4) | 17 min | 0,7875 €/h | ~0,23 € |
| `POP2-2C-8G` | ~3,1 nœud·h (2 nœuds × 57 min, puis 2 nœuds × 37 min) | 0,0735 €/h | ~0,23 € |
| LB-S, IP flexible, volumes bloc, registre | ~1 h 35 | — | ~0,10 € |
| **Total** | | | **~1,0 €** |

Budget de J2c : 15 h de L4 et 2 h de H100 (≈ 18 €) ; consommé : 53 min de L4, aucun H100. Les deux labs ont été détruits et `make lab-verify-empty` a confirmé « Aucune ressource facturable dans « jazo-lab » » (21:04 et 21:42).

## Rejouer

`docs/lab.md`, section « Session GPU » : `make build`, `make lab-apply && make lab-install`, `make lab-gpu-on`, `demo/c2/scenario.sh`, puis `make lab-gpu-off` et `make lab-destroy && make lab-verify-empty`. Compter 45 minutes au total, dont environ 20 minutes de GPU allumé (≈ 0,26 € de GPU, de l'ordre de 0,45 € avec les nœuds CPU et le reste).
