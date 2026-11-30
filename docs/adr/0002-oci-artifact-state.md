# ADR 0002 : état désiré distribué en artefact OCI

## Contexte

Le CLI `jazo` installe une pile GitOps sur un cluster k3d local. Il faut décider d'où Flux lit l'état désiré du cluster. Exiger un dépôt Git côté client (création, identifiants, push) alourdit le premier démarrage et contredit l'objectif d'une installation locale en une commande.

## Décision

- L'état désiré du cluster est `platform-core@version`, poussé comme **artefact OCI** et suivi par Flux (`OCIRepository` + `Kustomization` racine). Il n'y a pas de dépôt Git côté client.
- Le CLI embarque l'arbre `platform-core/`, l'extrait dans un répertoire temporaire (`artifact.Stage`) puis le pousse (`artifact.Push`, bibliothèque `fluxcd/pkg/oci`) vers le registre k3d.
- Les secrets ne font pas partie de l'artefact : le CLI les crée comme `Secret` Kubernetes.
- Le registre k3d est joignable depuis le cluster sous `k3d-jazo-registry:5000` et depuis l'hôte sous `localhost:5111`. Le CLI pousse vers `localhost:5111/jazo/platform-core:<tag>` ; l'`OCIRepository` référence `oci://k3d-jazo-registry:5000/jazo/platform-core`.
- Règle de tag (implémentée par l'installeur) : `cfg.PlatformCore.Version` s'il est défini, sinon la version du binaire. Si cette version vaut `dev`, le tag est `dev-<timestamp unix>` afin que Flux re-tire l'artefact en développement.
- `jazo upgrade` pousse un nouveau tag ; Flux réconcilie vers cette version (voir « Mise à niveau »).

## Mise à niveau

- `jazo upgrade` met un cluster installé à la version **du binaire** : `--to <version>` n'est accepté que s'il vaut cette version (sinon « ce binaire livre la version X ; téléchargez le CLI <version> pour cette mise à niveau », avant tout appel au cluster). Il rejoue les étapes 5 à 8 de l'installation : publication de l'image de l'opérateur et de l'artefact `platform-core` sous l'étiquette du binaire, variables de cluster (les secrets existants ne sont jamais écrasés), amorçage de Flux sur la nouvelle étiquette, attente de toutes les `Kustomization` sur la nouvelle révision. Il valide ensuite l'`admin.key` existant contre LiteLLM, sans émettre de clé ni modifier de locataire ; une clé refusée renvoie vers `jazo install`.
- **Déjà à jour** : la comparaison porte sur le digest, pas sur l'étiquette (un binaire de développement change d'étiquette à chaque exécution). L'artefact est reproductible : date de création fixe, annotation de révision égale à la version sans horodatage, annotation `ai.jazo.operator.digest` portant le digest de l'image de l'opérateur (elle-même reproductible). **Corrigé le 18 novembre 2026** : les modes des fichiers mis en scène sont fixés (0644, répertoires 0755) quel que soit l'umask du poste ; ils entrent dans l'artefact, et une installation sous umask 077 suivie d'une mise à niveau sous umask 022 publiait le même contenu sous un autre digest. Si la partie `sha256:` de `status.lastAppliedRevision` de `jazo-root` est le digest publié, plateforme et opérateur sont inchangés : les variables et l'amorçage sont ignorés et la commande affiche « plateforme déjà à jour (<digest court>) : vérification de la réconciliation… ». Les variables sont ignorées : réécrire `JAZO_OPERATOR_IMAGE` avec la nouvelle étiquette redémarrerait l'opérateur sur une image identique. L'attente de réconciliation, elle, est toujours exécutée (sur l'étiquette que suit Flux) : `jazo-root` passe au nouveau digest avant que ses `Kustomization` filles soient prêtes, et une relance après un délai dépassé doit encore attendre puis enregistrer la révision.
- **Historique** : chaque mise à niveau qui atteint la nouvelle révision ajoute à `cluster.yaml` une entrée `upgrades` (`from`, `to` : révisions `<étiquette>@sha256:<digest>` ; `at` ; `duration`) et met à jour `platformCoreVersion`. Une révision déjà enregistrée n'est pas ajoutée une seconde fois. Les champs sont facultatifs : un état antérieur se lit sans changement, et une relance de `jazo install` conserve l'historique. `cluster.yaml` enregistre aussi la configuration de l'installation (`config`), que `jazo upgrade` réutilise sans `platformCore.version` ni `platformCore.dir` ; pour un état antérieur sans `config`, `allowInternet`, le domaine et le port HTTPS sont relus dans la ConfigMap `flux-system/jazo-cluster-vars` (avertissement « état local antérieur à la mise à niveau : configuration relue depuis le cluster »), et la mise à niveau s'arrête si elle est illisible.
- **Retour arrière** : un binaire plus ancien n'est pas refusé en J2 ; `jazo upgrade` avec ce binaire republie son artefact, mais rien ne garantit la compatibilité descendante (CRDs, schéma de la base LiteLLM).

## Conséquences

- Installation sans dépendance à un service Git ; le seul prérequis est le registre déjà créé avec le cluster.
- Les versions sont des tags immuables par convention, ce qui rend les mises à jour et retours arrière simples.
- Pas d'historique ni de revue de changements côté client : un mode Git (`jazo gitops export`) est un non-objectif reporté à plus tard.
- Le registre étant en HTTP simple, deux garde-fous se cumulent : le registre n'est publié que sur la boucle locale de l'hôte (`k3d registry create … --port 127.0.0.1:5111`), donc injoignable depuis le réseau ; et `Push` n'autorise le HTTP simple que vers des registres de boucle locale (`localhost`, `*.localhost`, adresses loopback comme `127.0.0.1` ou `::1`) ; tout autre hôte, y compris `k3d-jazo-registry`, exige HTTPS. Les ports d'entrée HTTP/HTTPS du cluster sont de même publiés sur `127.0.0.1` uniquement.

## Mesures

Mesures du 7 novembre 2026 (tâche 12), `jazo install --profile local --platform-core-dir ./platform-core`, Mac Apple Silicon, Docker Desktop 7,7 Gio, images non présentes en cache :

| Étape | Début |
|---|---|
| Registre et cluster k3d | 00:00 |
| Installation de Flux | 00:20 |
| Publication de l'artefact (39 fichiers) | 01:04 |
| Réconciliation (`infra-controllers` prêt à 02:41, `platform-data` à 04:31, `platform-apps` à 07:34, `models` à 08:59) | 01:04 |
| Clé d'administration LiteLLM | 08:59 |

- Première installation : **8 min 59 s** (« Installation terminée en 8m59s »).
- Seconde exécution sur le cluster existant (nouveau tag `dev-<timestamp>`, réconciliation par Flux) : **2 min 06 s**, sans erreur, clé d'administration conservée.
