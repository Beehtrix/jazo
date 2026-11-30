# Valeurs par défaut de service par modèle — plan

**But :** le catalogue fixe, par modèle, la longueur de réponse et l'effort de raisonnement appliqués aux appels qui n'en fixent pas ; la valeur de l'appelant l'emporte.

**Architecture :** deux champs facultatifs du catalogue (`defaultMaxTokens`, `defaultReasoningEffort`), que l'opérateur enregistre dans les `litellm_params` de chaque nom servi. Aucun changement des serveurs de modèle, de `jazo-api` ni de la console.

**Référence :** spécification §5.3 (CRDs) et §5.4 (passerelle et routage) ; demande d'Ayo du 16 novembre 2026 (« fais un et deux ») ; ADR 0013.

## Décisions (défauts révisables, à relire par Ayo)

| N° | Décision | Pourquoi | Si c'est faux |
|---|---|---|---|
| D45 | Les défauts sont des champs du **catalogue**, pas du `ModelDeployment` ni du locataire. | Ils dépendent du modèle ; le catalogue est tenu par l'administrateur de la plateforme. | Un réglage par instance ou par locataire s'ajoute au-dessus sans défaire celui-ci. |
| D46 | Appliqués par la **passerelle** (`litellm_params.max_tokens`, `reasoning_effort`). | La valeur de l'appelant l'emporte (LiteLLM `v1.108.2`), un seul mécanisme pour les deux moteurs, pas de redémarrage du modèle. | Repli vLLM : `--default-chat-template-kwargs` rendu par l'opérateur. |
| D47 | Bornes : `task: chat`, pas `gated`, `defaultMaxTokens` de 1 à 1 048 576 et ≤ `contextLength`/2 pour vLLM, effort ∈ `none, minimal, low, medium, high` et seulement avec `reasoningParser`. | vLLM refuse un prompt plus long que le contexte moins la réponse demandée (lu dans les sources de `v0.32.0`). | La borne se desserre dans `checkServingDefaults`. |
| D48 | `qwen2.5-0.5b-instruct` : `defaultMaxTokens: 1024`. Entrées GPU : rien avant mesure sur H100. | Le défaut du modèle CPU exerce la chaîne dans l'e2e sans dépense ; des valeurs GPU non mesurées seraient des suppositions livrées aux clients. | Une ligne du catalogue. |
| D49 | `ModelCovers` compare les deux défauts à l'identique. | Un défaut retiré doit quitter la passerelle ; la passerelle n'en pose aucun d'elle-même (constaté sur le lab). | Remplacements répétés d'une entrée : visibles au journal de l'opérateur. |

## Tâche unique

**Fichiers :** `internal/catalog/catalog.go` (+ test), `internal/litellm/admin.go` (+ test), `internal/operator/modeldeployment/registration.go` (+ `registration_test.go`, `controller_test.go`), `platform-core/models/catalog.yaml`, `test/e2e/e2e_test.go`, `docs/adr/0013-…`, `docs/architecture.md`, `docs/j3c-reste-a-faire.md`.

- [x] Tests du catalogue : `TestCatalogServingDefaults` (valeurs acceptées et refus : négatif, au-delà de la moitié du contexte, texte, fraction, effort sans analyseur, `xhigh`, `Low`, entrée `embed`, entrée `gated`).
- [x] Tests du client : `TestUpsertModel_ServingDefaults`, `TestListModels_UnusableMaxTokensIsNeverCovered`.
- [x] Test de l'opérateur : `TestServingDefaultsOfTheCatalogueEntryAreRegistered` (alias compris, entrée sans défaut, remplacement d'une entrée laissée par un ancien catalogue).
- [x] Implémentation : `catalog.Entry.DefaultMaxTokens`, `DefaultReasoningEffort`, `checkServingDefaults` ; `litellm.Model.MaxTokens`, `ReasoningEffort` ; `litellmModel`.
- [x] e2e (assertion écrite à l'étape (b) ; exécutée par la porte de fusion de la branche) : `/model/info` porte `max_tokens: 1024` pour le modèle CPU et son alias, rien pour l'embedding.
- [ ] Session H100 du lab (payante, à l'accord d'Ayo) : liste dans `docs/j3c-reste-a-faire.md`, « Valeurs par défaut des modèles » ; puis valeurs des entrées GPU dans le catalogue.
