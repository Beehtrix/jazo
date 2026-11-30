# JAZO v0.4.0 — notes de version

Décembre 2026. **Première version publique**, sous licence AGPL-3.0, publiée sur https://github.com/jazo-ai/jazo. Elle s'installe en suivant [LISEZMOI.md](LISEZMOI.md).

Ces notes disent ce que la version contient, puis, sans rien arrondir, ce qu'elle ne fait pas, son défaut connu et ce qui n'a pas été éprouvé.

## Ce qui change depuis v0.3.0

- **Le code devient libre** : licence AGPL-3.0 (`LICENSE`), mention des composants tiers et de leurs licences (`NOTICE`), politique de marque (`TRADEMARKS.md`). Contributions sous accord de contribution (`CLA.md`).
- **Aucun changement de fonctionnement** : la plateforme installée est la même qu'en v0.3.0 (mêmes composants, mêmes versions, même configuration). Seuls des commentaires d'en-tête ont été ajoutés aux fichiers source.
- **Signalement des failles** : voir `SECURITY.md` du dépôt (signalement privé sur GitHub ou contact@jazo-groupe.fr).

## Contenu de la version

- **Installation en une commande** sur un cluster Kapsule de Scaleway (`cloud`) ou sur un poste, dans Docker (`local`) : `jazo preflight` contrôle les prérequis, `jazo install` installe, `jazo upgrade` met à niveau.
- **Recette de l'installation** : `jazo verify` contrôle la plateforme de bout en bout depuis votre poste et rend un verdict ; `--full` joue le parcours d'un client ; `--report` écrit un rapport sans secret.
- **API compatible avec celle d'OpenAI** (conversation, vectorisation, liste des modèles), derrière une passerelle unique.
- **Catalogue de modèles** : petits modèles sur processeur, modèles sur GPU ; déploiement partagé ou réservé à une équipe ; le nombre d'instances d'un modèle suit sa file d'attente.
- **Équipes, clés et quotas** : modèles autorisés, quota mensuel de jetons et clés par équipe ; blocage au dépassement.
- **Connexion unique** (Keycloak) pour la console, le chat et Grafana, avec trois rôles : administrateur de la plateforme, administrateur d'une équipe, lecteur d'une équipe.
- **Console d'administration** en français, et l'API d'administration qu'elle utilise, décrite en OpenAPI (`openapi.yaml`, joint à l'archive).
- **Interface de chat** pour les personnes qui n'écrivent pas de code : conversation, dépôt de documents interrogés par le modèle, outils branchés par l'administrateur.
- **Six vues Grafana** : capacité GPU, coûts, modèles, usage, conformité et audit, santé de la plateforme. Les coûts viennent des prix que vous donnez dans `jazo.yaml`.
- **Journal d'audit** de chaque appel, sans la question ni la réponse, avec durée de conservation réglable et effacement par équipe.
- **Archive vérifiable** : sommes de contrôle signées, clé publique jointe, empreinte communiquée par un autre canal.

## Versions des composants

La version exacte de chaque composant installé (images, charts, modèles) est dans [VERSIONS.md](VERSIONS.md). Rien n'y est désigné par une plage ni par « dernière version ». Toutes les images existent en amd64 et en arm64.

## Mise à niveau depuis une version antérieure

Depuis v0.3.0 : remplacez la commande `jazo`, puis `jazo upgrade` (guide, section « Mettre à niveau »). Rien ne change dans le cluster, sinon l'étiquette de version de l'opérateur, de `jazo-api` et de `platform-core`. Le passage de v0.3.0 à v0.4.0 n'a pas été joué tel quel ; la mise à niveau d'une installation par une version plus récente est testée à chaque e2e.

## Limites connues

### Ce que la version ne fait pas

- **Scaleway seulement.** L'installation `cloud` vise Kapsule, le Container Registry et le Load Balancer de Scaleway. Les autres hébergeurs et l'installation sur vos propres serveurs ne sont pas pris en charge.
- **Pas de mode hors ligne.** Les nœuds du cluster téléchargent les images, les charts et les modèles sur Internet à l'installation, à la mise à niveau et au déploiement d'un modèle. La liste des hôtes à autoriser est dans le guide.
- **Aucune sauvegarde intégrée.** Ni les bases de données (clés, équipes, comptes, conversations), ni les documents déposés dans le chat, ni le journal d'audit ne sont sauvegardés par la plateforme. Chaque base n'a qu'une instance : la plateforme n'est pas à haute disponibilité.
- **Effacement partiel.** `jazo audit erase` efface du journal d'audit toutes les entrées d'une équipe. Il n'efface pas les entrées d'une seule personne. Il n'atteint ni les documents et conversations du chat, ni les journaux de dépenses de la passerelle, qui gardent l'identifiant de la personne jusqu'à leur purge automatique (35 jours par défaut, `audit.spendLogRetentionDays`).
- **Pas de commande de désinstallation en `cloud`.** Retirer la plateforme revient à supprimer le cluster et ce qui l'entoure ; le guide dit quoi.
- **Le nombre de nœuds GPU ne s'ajuste pas tout seul.** Seul le nombre d'instances d'un modèle suit la charge, dans la limite des GPU présents. Un modèle déployé garde au moins une instance : il occupe son GPU même sans trafic.
- **Les documents numérisés ne sont pas lus.** Le chat extrait le texte des documents ; une image de texte (un PDF scanné) ne donne rien : il n'y a pas de reconnaissance de caractères.
- **Le binaire macOS n'est pas notarisé par Apple.** Le guide indique comment lever la quarantaine après avoir vérifié l'archive.
- **Retour à une version antérieure non garanti.** `jazo upgrade` ne va que vers la version de la commande.

### Défaut connu

- **En `tls.mode: http01`, la première installation peut échouer.** Lors de notre seul essai réel de ce mode, les certificats ont été demandés à l'instant où le load balancer venait d'être créé : Let's Encrypt n'a pas pu joindre le port 80, la demande suivante n'a lieu qu'une heure plus tard, et `jazo install` s'est arrêté à son délai de 20 minutes. Le guide (section 6) donne la manœuvre, avec `kubectl`, qui a débloqué l'installation. Ce défaut n'est pas corrigé dans cette version : préférez `tls.mode: dns01`, qui demande une zone DNS gérée chez Scaleway.

### Ce qui n'a pas été éprouvé sur une installation réelle

- **Les certificats de production (`tls.issuer: prod`) n'ont été joués qu'une fois.** Sur une installation réelle en `http01`, le passage de `staging` à `prod` a pris une minute et demie et donné des certificats reconnus. Une installation directement en `prod`, et `prod` avec `dns01`, n'ont pas été jouées : toutes nos autres installations réelles ont utilisé les certificats de recette (`staging`), que les navigateurs signalent.
- **Le mode `tls.mode: http01` n'a été joué qu'une fois**, avec le défaut décrit ci-dessus. Toutes nos autres installations réelles ont utilisé `dns01`.
- **Le bouton « Upload Files » du chat.** Le dépôt d'un document par glisser-déposer fonctionne. Lors d'un essai, le bouton n'a pas ouvert le sélecteur de fichiers du navigateur ; la cause n'est pas établie.
- **La charge.** Le nombre de personnes servies en même temps par un GPU n'a pas été mesuré.

Si vous rencontrez l'un de ces points, envoyez-nous le rapport de `jazo verify` : c'est ce qui nous permet de le reproduire.
