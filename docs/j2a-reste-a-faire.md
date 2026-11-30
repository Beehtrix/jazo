# J2a — reste à faire et points reportés

État au 8 novembre 2026, branche `j2a-couche-produit` (PR n° 2, brouillon). Tâches 1 à 14 du plan J2a implémentées et relues. CI verte le 8 novembre 2026 sur `c11c9e6` (run 42529467187, runner à 2 vCPU, opérateur compris) : première installation 10 min 32 s (12 min 42 s sur `8cc3655`), relance 3 s. (d) second locataire en 2 min 10 s : blocage 34 s après le trafic, déblocage 1 min 01 s après le relèvement du quota. (e) `jazo upgrade` en 2 min 39 s, nouveau digest puis « déjà à jour ». (f) suppression du locataire en 3 s. e2e complet en 15 min 45 s.

## À faire avec Ayo

- **Quota GPU** `L4-1-24G` (et `H100-1-80G` pour le test C2) en `fr-par-2` : la demande est en attente chez Scaleway. Elle bloque J2c et la partie GPU de J2b.
- **Suite** : J2b (lab Scaleway, profil `cloud`, `lab.jazo-groupe.fr`) peut démarrer dès maintenant sans GPU. J2c (vLLM, KAI, scénario C2) attend le quota. Plans : `docs/superpowers/plans/2026-11-08-j2b-lab-scaleway.md` et `2026-11-08-j2c-gpu-vllm-kai.md`.
- **Fusion de la PR n° 2** : la CI est verte sur `c11c9e6`, la PR peut sortir de l'état brouillon.
- **e2e en local** : `make e2e` ne peut pas tourner à côté du cluster de démo `jazo` sur le Mac (OOM système de la VM Docker à 7,65 Gio, le cluster de démo occupant environ 6 Gio). Pour le lancer en local, il faut arrêter `jazo` ou donner plus de mémoire à Docker.
- **Démo J2** : répéter `docs/go-to-market/script-demo-j2.md` sur le portable de démo, puis remplir sa section « Vérification ».

## Reporté

- **RBAC de l'opérateur** : le `ClusterRole` `jazo-operator` lit et écrit les Secrets, les espaces de noms, les Deployments et les NetworkPolicies de tout le cluster. Cible J4 : des RoleBindings par espace de locataire.
- **Compte de service Keycloak dédié** pour l'opérateur, qui utilise aujourd'hui `admin-cli` du realm master (D6). À faire en J4.
- **KAI absent du profil local** (D7) : la `Queue` n'est créée que si la CRD est servie. Le chemin KAI n'est prouvé qu'en envtest et le sera sur GPU en J2c.
- **Dérive de la spec après émission d'une clé** : changer `expiresAt` vers le futur ne régénère pas la clé LiteLLM, dont la durée est fixée à la création. Les refus `NoTenant` et `SecretConflict` ne révoquent pas une clé déjà émise (choix assumé). Un `spec.model` changé vers une entrée inconnue laisse en place l'ancienne charge de travail. Un déclarant d'alias plus ancien mais jamais prêt garde l'alias (documenté).
- **CRDs de KEDA** livrées par les `templates/` du chart (le chart ne les met pas sous `crds/`) : il faudra vérifier leur ordre et leur mise à jour à chaque montée de version du chart.
- **Repli de `jazo upgrade` pour un état local antérieur** : le parsing de `JAZO_ALLOW_INTERNET` doit être strict (`true`/`false` seulement), le port HTTPS relu doit être contrôlé dans sa plage, et la configuration relue depuis le cluster n'est enregistrée dans `cluster.yaml` que si une mise à niveau est inscrite à l'historique.
- **Retour arrière** : un binaire plus ancien n'est pas refusé par `jazo upgrade`, et la compatibilité descendante (CRDs, base LiteLLM) n'est pas garantie.
- **Locataire recréé sous le même nom** : un locataire supprimé puis recréé avec le même nom dans le même mois hérite de l'usage du mois, car la requête Prometheus compte par nom d'équipe depuis le 1er. Correctif possible : un identifiant d'équipe distinct du nom (par exemple le nom suivi de l'UID du `Tenant`).
- **Quota approximatif** : jusqu'à environ 2 min de trafic au-delà du quota (ADR 0005), et une réponse mal formée de Prometheus déclenche une temporisation sans passer la condition à `Unknown`.
- **Pods de modèle non surveillés** par le réconciliateur `ModelDeployment` : la phase est relue par une nouvelle réconciliation périodique (`RetryAfter`). Le PVC en `ReadWriteOnce` interdit plus d'une réplique sur des nœuds différents.
- **`healthCheckExprs` de `models`** : pas d'expression d'échec, donc Flux attend jusqu'au délai au lieu d'échouer vite (l'échec rapide reste fourni par le CLI sur l'init container).
- **`jazo status`** affiche toujours `non / Progressing` ou `DependencyNotReady` pendant la réconciliation périodique de Flux (reporté depuis J1).
- **`spec.oidcGroups` et `spec.storePrompts`** du `Tenant` sont acceptés (et `--oidc-group` de `jazo tenant create`) mais restent sans effet en J2a : pas de rattachement des groupes Keycloak ni de stockage des prompts.
- **`KeyInfo` par empreinte** : le réconciliateur `ApiKey` interroge `/key/info?key=<secret>`, donc la clé en clair passe dans l'URL d'une requête interne (masquée dans les erreurs). LiteLLM accepte aussi l'empreinte (hash) du jeton : à utiliser.
- **Rétention de Prometheus (7 j) et fenêtre mensuelle du quota** : `increase(...[<depuis le 1er>])` ne voit que 7 jours d'historique dans le profil local, donc l'usage d'un mois est sous-estimé après le 7. Le profil `cloud` (J2b) doit conserver au moins 32 jours, ou l'usage doit être cumulé par l'opérateur.
- **Consolidation des helpers** (plomberie de réconciliation `updateStatus`/`retryAfter`/`unavailable`, `StatusError`/`IsNotFound` dupliqués dans les clients) : prévue en J2c.
- **L'e2e n'exerce jamais « LiteLLM a oublié la clé »** (réémission de la clé et réécriture du Secret) : ce chemin n'est couvert qu'en envtest.
- **CLI** : préfixe cobra « Error: » en anglais sur les commandes sans `SilenceErrors`, et message en anglais pour une sous-commande inconnue.
- **Points J1 toujours ouverts** (voir [`j1-reste-a-faire.md`](j1-reste-a-faire.md)) : API Kubernetes de k3d sur `0.0.0.0`, préflight `cpu`, `fsGroup` du pod de modèle, découverte OIDC sans `:8443`, clé maître de LiteLLM détenue par Prometheus.

## Mise à niveau d'un cluster J1

Un cluster J1 n'a ni `Tenant` ni `ApiKey`, et son `admin.key` est une clé créée avec la clé maître (alias `default-admin`). `jazo upgrade` détecte ce cas (pas de champ `tenant` dans `cluster.yaml`, ou pas de `Tenant` `default` dans le cluster) et exécute, après la réconciliation et avant la vérification de la clé, l'étape 9 de l'installation : création du locataire `default`, attente de son état `Ready` (90 s au plus), application de l'`ApiKey` `tenant-default/default-admin` même si l'ancienne clé est valide, écriture de la clé gérée dans `admin.key` (« clé J1 remplacée par la clé gérée default-admin »), puis révocation de la clé J1 par son alias exact (`default-admin` ; les clés de reprise `default-admin-<horodatage>` ne sont pas touchées ; un échec n'est qu'un avertissement). Une relance de `jazo install` fait de même. L'utilisateur doit relire `admin.key` : l'ancienne clé ne fonctionne plus. Le modèle partagé est téléchargé à nouveau : Flux supprime l'ancien PVC `model-cache` (prune) et l'opérateur crée `qwen2-5-0-5b-model-cache`. Ce chemin n'est couvert que par les tests de l'installeur, pas par l'e2e.

## Corrigé pendant J2a

L'e2e en CI a révélé deux bogues d'intégration, corrigés avant la fin du jalon :

- **Groupes Keycloak** : l'opérateur créait les groupes avec `"id": ""`. Keycloak 26 lit ce champ comme un déplacement de groupe et répond 404 (« Could not find child by id »), si bien qu'aucun `Tenant` n'atteignait `Ready`. La création n'envoie plus que `name` (commit `de8bc69`).
- **Attente de réconciliation** : elle ne vérifiait que l'étiquette de la révision, si bien qu'une révision de même étiquette mais d'un autre contenu passait pour appliquée. L'attente compare maintenant l'empreinte exacte (`<étiquette>@sha256:…`), et l'amorçage demande une réconciliation immédiate (`reconcile.fluxcd.io/requestedAt` sur l'`OCIRepository`) ; l'e2e vérifie aussi le locataire par défaut (commit `c11c9e6`).

## Dette mineure consignée par les revues (non bloquante)

- API : le test de validation des CRDs suppose une seule version et cherche dans tout le fichier ; `omitempty` sans effet sur `resource.Quantity` ; commentaire du type `Usage` à préciser.
- Clients d'administration : création d'équipe sans repli sur 409 (course), fenêtre suppression/création dans `UpsertModel`, `StatusError`/`IsNotFound` dupliqués dans trois paquets, test manquant pour une réponse sans `Location`, masquage du secret encodé dans une URL.
- Harnais de l'opérateur : `SkipNameValidation` actif aussi en production, course sur le port libre d'envtest, `controller_test.go` du `ModelDeployment` trop long, attentes par `sleep` dans les tests (alias, quota négatif), vérifications d'événements après rétablissement sujettes à une course.
- Réconciliateur `Tenant` : petite fenêtre TOCTOU sur `Blocked`, découverte KAI sans cache négatif, écritures de statut hors SSA, tests manquants (boucle chaude, événement `Reconciled` unique, recréation des objets possédés).
- Réconciliateur `ApiKey` : `updateStatus`/`retryAfter` dupliqués avec `Tenant` ; `RequeueAfter` négatif à l'instant exact de l'expiration ; message cosmétique après un échec d'écriture du statut.
- Catalogue : libellé de l'erreur sur un nom vide.
- Image de l'opérateur : `-X main.version` sans effet sur l'opérateur, propagation de l'erreur `NodeArchitecture` non testée, `all:bin` embarque tout fichier laissé dans le dossier, recompilation de l'opérateur à chaque `make build`.
- `platform-core` : requêtes KEDA à 25m, `make kustomize-check` rend chaque chemin (lent).
- Installeur : retrait du `gpuQuota` par manipulation de chaîne dans `manifest()`, `metadata.namespace` explicite requis pour les modèles partagés, chemins d'erreur de l'étape 9 non testés.
- e2e : le kubeconfig n'est plus écrit dans `e2e-diag` (il faut déboguer à partir des seuls diagnostics), `promHasSeries` se satisfait d'une seule série (hérité de J1).
