# ADR 0015 : JAZO devient open source — AGPL-3.0, dépôt public neuf, revenus par le support et l'offre entreprise

Date : 30 novembre 2026. Demande d'Ayo du 30 novembre 2026 : rendre le projet open source et rentable, en commençant tout de suite plutôt qu'après la démo de mi-mars 2027. Statut : accepté le 30 novembre 2026 (la société JAZO détient le code) ; la publication reste soumise à la phase 0 du plan.

## Contexte

- Le dépôt `ayoubbenmbarek/jazo` est privé, sans fichier de licence. Il compte 278 commits, tous d'Ayo, avec une adresse e-mail personnelle.
- Le 30 novembre 2026, j'ai recherché des secrets dans tout l'historique git (clés `sk-`, clés Scaleway, clés GitHub et AWS, clés privées PEM, jetons Slack, mots de passe en clair). Aucun n'a été trouvé. Les seuls résultats sont des identifiants de GPU fictifs dans les tests et des noms de variables. Cette recherche par motifs ne remplace pas un outil dédié comme `gitleaks`.
- L'historique contient aussi des documents commerciaux qui ne doivent pas devenir publics : la liste des prospects, l'hypothèse de prix, les scripts de démo et le plan d'affaires (`docs/go-to-market/`, `docs/plan-jazo.md` et son PDF).
- Les briques assemblées sont libres :
  - Apache-2.0 : Keycloak, KEDA, KAI Scheduler, vLLM, Envoy Gateway, cert-manager, CloudNativePG, OpenTelemetry Collector ;
  - MIT : llama.cpp, et LiteLLM hors de son dossier `enterprise` ;
  - AGPL-3.0 : Grafana et Loki, utilisés sans modification.
- Open WebUI a sa propre licence. Elle interdit de retirer ou de remplacer sa marque au-delà de 50 utilisateurs sur 30 jours glissants, sauf licence entreprise d'Open WebUI. JAZO ne change pas sa marque aujourd'hui ; aucune variable `WEBUI_NAME` n'est fixée dans `components/chat`.
- Le catalogue de modèles indique déjà la licence de chaque modèle (`platform-core/models/catalog.yaml`).
- Le marché visé (spécification, §1) est l'administration, la santé et l'industrie. Ces clients exigent la souveraineté, et l'État recommande le logiciel libre (socle interministériel, catalogue SILL).
- La spécification et l'ADR 0011 prévoyaient un modèle « open core » : CLI, opérateur, CRDs et `platform-core` ouverts sous Apache-2.0, `jazo-api`, console et rapports de conformité fermés. Des hébergeurs proposent déjà leur propre couche logicielle (SSO, quotas, journaux) au-dessus de leurs GPU.

## Décision

1. **Licence AGPL-3.0 pour tout le code de JAZO** : CLI, opérateur, `jazo-api`, console et `platform-core`. Cela remplace la répartition ouvert/fermé de la spécification et de l'ADR 0011, dont la frontière technique est gardée (l'API et la console restent retirables d'un bloc). Celui qui propose JAZO comme service modifié doit publier ses modifications, ce qui protège contre un hébergeur qui le revendrait sans contribuer. Apache-2.0 a été écartée : plus attirante, mais elle ne protège de rien. La BSL et la FSL ont été écartées : ce ne sont pas des licences libres au sens de l'OSI, ce qui ferme la porte du SILL et irrite les développeurs.
2. **Tout ce qui existe aujourd'hui reste libre**, y compris le SSO, les quotas, l'audit et le modèle de coût. Aucune fonction n'est retirée pour être vendue : faire payer le SSO est très mal reçu des développeurs.
3. **Les revenus viennent de quatre sources, sans changer la licence** :
   - **Support** : abonnement annuel par plateforme, avec délai de réponse garanti, correctifs de sécurité et accès direct à l'équipe.
   - **Versions certifiées** : archives signées (ADR 0014), testées sur des configurations de référence, avec maintenance longue durée.
   - **Services** : choix du matériel, installation chez le client, intégration à l'annuaire, formation.
   - **Modules entreprise** sous licence commerciale, pour des fonctions encore à écrire et qui ne servent qu'aux grandes organisations : mode hors ligne, multi-cluster, rapports de conformité RGPD/HDS/SecNumCloud, synchronisation LDAP/AD avancée.
4. **Accord de contribution (CLA)** : chaque contributeur cède une licence large à l'éditeur, qui peut ainsi vendre une licence commerciale aux clients qui refusent l'AGPL. Il est signé automatiquement sur GitHub par CLA Assistant.
5. **Dépôt public neuf, avec un historique repris de zéro** :
   - le dépôt privé actuel reste l'archive interne, avec les documents commerciaux et l'historique complet ;
   - le dépôt public part d'un seul commit, fait à partir de l'arbre nettoyé et signé avec l'adresse `noreply` de GitHub ;
   - l'historique, les documents commerciaux et l'adresse personnelle d'Ayo ne sont donc pas publiés ;
   - le travail continue ensuite dans le dépôt public, et seuls les documents commerciaux restent dans un dépôt privé séparé.
6. **Langue** : le `README.md` public passe en anglais pour toucher les développeurs du monde entier, avec un `README.fr.md`. Les messages du CLI, les ADR et la documentation client restent en français, comme le prévoit `CLAUDE.md`. Une traduction anglaise du CLI viendra plus tard.
7. **Marque** : le nom « JAZO » et le logo ne sont pas couverts par l'AGPL. Ils seront déposés à l'INPI avant la publication, et une politique de marque (`TRADEMARKS.md`) dira ce qu'un tiers peut en faire.
8. **Open WebUI garde sa marque.** Le `NOTICE` le rappelle. Si un client veut un chat à ses couleurs pour plus de 50 utilisateurs, il lui faut une licence entreprise d'Open WebUI, ou il faudra remplacer l'interface.

## Conséquences

- **Coûts** : en dépôt public, les GitHub Actions des runners standards deviennent gratuites et illimitées. La limite de 2 000 minutes par mois disparaît, et l'e2e pourra revenir en CI sur un runner plus grand (payant) ou être découpé.
- **Exposition** : la sécurité doit être prête dès le premier jour (`SECURITY.md`, adresse de signalement, avis de sécurité GitHub). Une faille sera publique.
- **Charge de maintenance** : issues et PR externes. Il faut prévoir un tri hebdomadaire et des règles de contribution (`CONTRIBUTING.md`).
- **Concurrence** : un concurrent peut utiliser JAZO. L'AGPL l'oblige à publier ses modifications s'il le propose en service. Ce qu'il ne pourra pas copier, c'est le support, la marque et l'avance d'exécution.
- **Prérequis hors du code, à la charge d'Ayo** :
  - vérifier la clause de propriété intellectuelle de son contrat de travail ;
  - choisir l'entité qui détient les droits et signe les contrats (auto-entreprise ou société) ;
  - déposer la marque.
  Sans le premier point, rien n'est publié.
- Le plan détaillé est dans `docs/open-source/plan-publication.md`.
