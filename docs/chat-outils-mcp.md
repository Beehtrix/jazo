# Outils externes de l'interface de chat (MCP)

L'interface de chat (Open WebUI, `https://chat.<domaine>`) peut appeler des outils externes : consulter les tickets d'un GitLab, interroger une base interne, lire l'état de la plateforme… Ces outils sont des **serveurs MCP** (Model Context Protocol) que l'administrateur déclare avec `jazo chat tool`. Les décisions et leurs vérifications sont dans l'[ADR 0008](adr/0008-outils-mcp-du-chat.md).

## Ce qui est pris en charge

- **Transport** : MCP Streamable HTTP uniquement (c'est le seul qu'Open WebUI v0.13.3 parle nativement). Un serveur MCP qui ne parle que `stdio` ou SSE doit être placé derrière une passerelle qui l'expose en Streamable HTTP.
- **Authentification** (`--auth`) :

| Valeur | Ce qu'Open WebUI envoie au serveur MCP | Usage |
|---|---|---|
| `none` (défaut) | rien | serveur interne protégé par le réseau seulement |
| `bearer` | `Authorization: Bearer <jeton>`, un jeton partagé lu dans une variable d'environnement (`--token-env`) | compte de service (jeton GitLab, clé d'API interne) |
| `session` | le jeton de session Open WebUI de l'utilisateur | service **du cluster** qui valide les jetons d'Open WebUI ; vers un autre hôte, refusé sauf `--allow-external-session` |
| `oauth` | le jeton d'accès Keycloak de l'utilisateur (realm `jazo`) | serveur qui vérifie l'identité et les groupes de l'utilisateur ; avertissement vers un hôte hors du cluster |

**Ce que reçoit le serveur avec `session` ou `oauth`.** Ces deux modes transmettent un identifiant qui permet d'agir **au nom de l'utilisateur**, administrateurs compris :

- `session` : le jeton de session Open WebUI (signé par `WEBUI_SECRET_KEY`) est un identifiant complet de l'utilisateur dans l'interface de chat. Pour un membre de `platform-admins`, son détenteur peut lire la clé du locataire `chat` et les jetons des serveurs d'outils, et réécrire les connexions. Ce mode est donc **refusé** vers un hôte qui n'est pas un service du cluster (`*.svc`, `*.svc.cluster.local`) ; `--allow-external-session` le force, avec un avertissement, pour un serveur de confiance. L'option est enregistrée dans la déclaration (`allowExternalSession`) : sans elle, l'opérateur écarte aussi une entrée `session` externe ajoutée à la main dans la ConfigMap.
- `oauth` : le jeton d'accès Keycloak permet d'agir au nom de l'utilisateur, jusqu'à son expiration, auprès de tout service qui l'accepte. Vers un hôte hors du cluster, le CLI accepte la déclaration mais affiche un avertissement.

- **Accès** (`--groups`) : `platform-admins` (défaut : administrateurs d'Open WebUI, c'est-à-dire les membres du groupe Keycloak `platform-admins`) ou `*` (tous les utilisateurs du chat). Open WebUI v0.13.3 ne sait pas réserver un serveur d'outils à un autre groupe de façon déclarative (il faut l'identifiant interne du groupe, créé à la première connexion) : le CLI refuse tout autre groupe. Pour un serveur réservé à une équipe, déclarez-le pour tous (`*`) ou pour les administrateurs, et faites porter le contrôle par le serveur MCP lui-même avec `--auth oauth`.

## Commandes

```bash
# Déclarer (ou remplacer) un serveur
jazo chat tool add <nom> --url <url> [--auth none|bearer|session|oauth] [--token-env VARIABLE] [--groups platform-admins|*] [--description "…"] [--allow-external-session]

# Lister : les jetons ne sont jamais affichés (« défini » ou « absent »)
jazo chat tool list

# Retirer un serveur et son jeton
jazo chat tool remove <nom>
```

`--cluster` choisit le cluster (défaut `jazo`). Le nom est un label DNS (minuscules, chiffres et `-`, 40 caractères au plus) : il préfixe le nom des fonctions vues par le modèle (`<nom>_<outil>`).

L'URL est refusée si elle porte des identifiants, des paramètres de requête ou un fragment, ou si elle vise une adresse de bouclage (`localhost`, `127.0.0.1`, `::1`), lien-local ou de métadonnées cloud (`169.254.0.0/16`, `fe80::/10`). Avec un jeton (`bearer`, `session`, `oauth`), `http://` n'est accepté que vers un service du cluster (`*.svc`, `*.svc.cluster.local`) : partout ailleurs, `https://` est obligatoire, sinon le jeton circulerait en clair. Ce contrôle lit l'adresse telle qu'elle est écrite et ne fait aucune résolution DNS : un nom d'hôte qui pointe vers une adresse de bouclage, ou une écriture inhabituelle d'adresse IP (`2130706433`, `127.1`), n'est pas détecté. La commande est réservée aux administrateurs de la plateforme : vérifiez vous-même l'adresse que vous déclarez.

Chaque modification est prise en compte en une à deux minutes : l'opérateur met à jour la configuration d'Open WebUI (Secret `jazo-chat/openwebui-connections`), qui **redémarre** pour l'appliquer. Les conversations en cours sont interrompues pendant ce redémarrage : faites les changements hors des heures de pointe.

Une fois déclaré, l'outil apparaît dans le menu « + » de la zone de saisie du chat, pour les utilisateurs qui y ont droit ; chacun l'active dans sa conversation.

## Exemple 1 : GitLab

Les versions récentes de GitLab proposent un serveur MCP en Streamable HTTP ; vérifiez dans la documentation de votre version son chemin et les authentifications qu'il accepte (l'exemple suppose un jeton porteur ; à défaut, un serveur MCP GitLab de la communauté déployé dans le cluster fait l'affaire). Créez un jeton d'accès **en lecture seule** (portée `read_api`), au nom d'un compte de service :

```bash
read -rs GITLAB_MCP_TOKEN && export GITLAB_MCP_TOKEN   # saisi sans écho, jamais dans l'historique
jazo chat tool add gitlab \
  --url https://gitlab.exemple.fr/api/v4/mcp \
  --auth bearer --token-env GITLAB_MCP_TOKEN \
  --groups '*' \
  --description "Tickets et merge requests du GitLab interne (lecture seule)"
unset GITLAB_MCP_TOKEN
```

Le jeton est écrit dans le Secret `jazo-chat/chat-tool-tokens` ; il n'apparaît ni dans la ConfigMap `jazo-chat/chat-tool-servers`, ni dans la sortie du CLI, ni dans les journaux.

Rotation : recréez un jeton dans GitLab, relancez la même commande `add` avec la nouvelle valeur, puis révoquez l'ancien jeton. Même en changeant d'URL, la déclaration et le jeton basculent ensemble : Open WebUI ne redémarre qu'une fois, et le nouveau jeton n'est jamais envoyé à l'ancienne adresse.

## Exemple 2 : une base de données interne

Ne donnez jamais au chat un accès direct à une base. Placez devant elle un petit serveur MCP déployé dans le cluster (par exemple dans un espace `tools`), qui expose des requêtes **prédéfinies et en lecture seule**, avec un compte de base qui n'a que `SELECT` sur les vues utiles.

```bash
jazo chat tool add stock \
  --url http://stock-mcp.tools.svc:8000/mcp \
  --auth oauth \
  --groups '*' \
  --description "Niveaux de stock par entrepôt (lecture seule)"
```

Avec `--auth oauth`, le serveur reçoit le jeton Keycloak de l'utilisateur : il vérifie sa signature (JWKS du realm `jazo`) et ses groupes, et ne répond qu'aux membres de l'équipe concernée. Le scope `offline_access` du client `open-webui` permet à Open WebUI de rafraîchir ce jeton.

## Le serveur `jazo-platform`

L'opérateur JAZO sert lui-même un serveur MCP en lecture seule, déclaré par défaut et réservé aux administrateurs (`platform-admins`) :

| Outil | Contenu |
|---|---|
| `list_tenants` | locataires : libellé, état, modèles autorisés, groupes Keycloak, quota mensuel, chat |
| `list_models` | modèles déployés : nom servi, alias, espace, phase, répliques prêtes |
| `get_monthly_usage` | jetons consommés ce mois par locataire, quota et pourcentage (paramètre facultatif `tenant`) |
| `get_platform_health` | passerelle LiteLLM joignable, locataires et modèles prêts, problèmes en cours |

Il écoute sur le port 8090 du pod de l'opérateur (Service `jazo-product/jazo-platform-mcp`) ; une `NetworkPolicy` n'y laisse entrer que les pods d'Open WebUI, et chaque requête doit porter le jeton généré par `jazo install` (Secret `jazo-product/jazo-platform-mcp`). Aucun de ses outils ne modifie la plateforme.

Il reste **toujours réservé aux administrateurs** : le CLI refuse `--groups '*'`, une autre URL ou un autre mode pour `jazo-platform`, et aucun autre nom ne peut viser son Service ; une déclaration modifiée à la main est ramenée aux administrateurs (ou écartée) par l'opérateur. Pour le retirer : `jazo chat tool remove jazo-platform` ; pour le rétablir : `jazo chat tool add jazo-platform` (sans autre option).

## Règles de sécurité

1. **Lecture seule par défaut.** Un outil appelé par un modèle agit avec les droits de son jeton, sur la foi d'une conversation : donnez à chaque serveur un compte de service aux droits minimaux, en lecture seule tant qu'une écriture n'est pas indispensable et validée.
2. **Jamais de jeton en option ni dans une URL.** Le jeton se passe par `--token-env` ; une URL avec identifiants ou paramètres de requête est refusée (Open WebUI écrit les URL dans ses journaux).
3. **Jamais de jeton en clair hors du cluster** : `https://` obligatoire pour un serveur externe authentifié. Et jamais l'identité des utilisateurs à un tiers sans le vouloir : `session` reste réservé aux services du cluster (sauf `--allow-external-session`), et `oauth` vers un hôte externe n'est à utiliser que pour un serveur de confiance (avertissement du CLI).
4. **Un jeton par serveur**, révocable seul, avec une date d'expiration quand le fournisseur le permet. Retirez le serveur (`remove`) dès qu'il ne sert plus : son jeton est supprimé.
5. **Accès minimal.** Gardez `platform-admins` sauf besoin réel ; avec `*`, tout utilisateur SSO du chat peut faire appeler l'outil.
6. **Les administrateurs d'Open WebUI voient les jetons** (page d'administration des serveurs d'outils) et peuvent modifier les serveurs jusqu'au redémarrage suivant (Git fait foi) : le rôle d'administrateur est réservé au groupe `platform-admins`.
7. **Données sortantes.** Ce que renvoie un outil part dans la conversation, donc vers le modèle : n'exposez pas de données personnelles ou confidentielles qu'un utilisateur du chat ne devrait pas lire. Préférez des serveurs MCP internes au cluster ; pour un serveur externe, vérifiez où il est hébergé.
8. **Serveur indisponible.** Si un serveur MCP est injoignable ou refuse le jeton, l'outil apparaît en erreur (délai de 10 s à la connexion) et la conversation continue avec les autres outils.
