# Kit de démo

Outils pour montrer la plateforme en direct. Prérequis : `jazo install --profile local` terminé et Python 3.9 ou plus récent avec `openai` et `httpx` (`pip install openai`).

| Fichier | Usage |
|---|---|
| `chat.py` | pose une question à l'API compatible OpenAI, réponse en flux : `python3 demo/chat.py "Votre question"` (`--model` pour un autre modèle ou alias) |
| `traffic.py` | génère du trafic pour animer Grafana : `python3 demo/traffic.py --rps 0.5 --duration 300` ; `--model` choisit le modèle (défaut `chat-default`), `--key-file` la clé d'un locataire ; Ctrl-C arrête et affiche le bilan ; un refus de la passerelle est affiché avec son code et le début de la réponse (quota atteint : `401` « Team=<locataire> is blocked » ; modèle non autorisé : `403` « … is not available for this API key ») |
| `scenarios/demo.json` | scénario de la démonstration de 15 minutes, joué par `python3 demo/traffic.py --scenario demo/scenarios/demo.json` : trois phases de 5 minutes, « calme » (équipes A et B, 0,06 requête par seconde au total), « pointe-equipe-a » (l'équipe A monte vers son quota, 0,12 au total) et « reprise » (0,04 au total) ; voir ci-dessous |
| `c2/scenario.sh` | scénario C2 sur le lab GPU (deux locataires, fractions KAI, KEDA, réclamation) ; `--dry-run` affiche les commandes sans toucher au cluster ; voir [`c2/README.md`](c2/README.md) |

Clé utilisée : par défaut la clé d'administration (`~/.jazo/clusters/jazo/admin.key`) ; la variable `JAZO_API_KEY` la remplace pour les deux scripts, et `--key-file` pour `traffic.py`.

## Trafic à scénario

`python3 demo/traffic.py --scenario <fichier.json> [--cluster <nom>] [--base-url <url>] [--tolerate-errors]` joue un scénario : des phases les unes après les autres, et dans chaque phase plusieurs flux en même temps. Format :

```json
{"phases": [{"name": "calme", "duration_s": 300, "streams": [
  {"key_file": "equipe-a.key", "model": "chat-default", "rps": 0.03, "max_tokens": 48, "end_user": "alice.martin@example.org", "max_in_flight": 2}
]}]}
```

- `key_file` : fichier qui contient la clé d'API du flux, **relatif au fichier de scénario** ; `rps` : requêtes par seconde (nombre positif) ; `max_tokens` : facultatif, 48 par défaut ; `max_in_flight` : facultatif, entier positif, 2 par défaut, nombre maximal de requêtes du flux en attente d'une réponse ; `end_user` : facultatif, envoyé dans l'en-tête `x-litellm-customer-id` et enregistré dans le journal d'audit (champ `end_user`). C'est une donnée personnelle : dans un scénario commité, uniquement des adresses fictives du domaine `example.org`. L'utilisateur final n'apparaît que dans le journal d'audit (`jazo audit --end-user`, vue « Conformité et audit ») ; les métriques de Prometheus et les autres vues ne le portent pas.
- Tout est vérifié avant le premier envoi (fichiers de clés compris) : un fichier de clé absent ou vide, une phase sans flux, un `rps` nul ou négatif, un champ inconnu donnent un message en français et le code de sortie 2. `--rps`, `--duration`, `--model`, `--key-file` et `--max-tokens` ne s'utilisent pas avec `--scenario` (code 2).
- **Requêtes sautées** : quand un flux a déjà `max_in_flight` requêtes en attente au moment d'en envoyer une, celle-ci n'est pas envoyée et compte comme « sautée ». Le générateur suit donc le modèle quand il ralentit au lieu d'empiler des requêtes, et une phase ne démarre jamais sur un arriéré de la précédente de plus de `max_in_flight` requêtes par flux.
- Le bilan final donne, pour chaque flux de chaque phase, les requêtes prévues, réussies, en erreur et sautées, et les jetons, puis le total ; les lignes d'avancement (toutes les 10 secondes) comptent « en cours » les requêtes qui attendent leur réponse ; après un Ctrl-C, celles qui restent sont comptées « sans réponse ». Une requête sautée n'est pas une erreur. Une clé n'est jamais affichée, même quand la passerelle la recopie dans un refus. Code de sortie : 1 si une requête a échoué, sauf avec `--tolerate-errors`.
- **Débit** : la somme des `rps` d'une phase doit rester sous le débit du modèle. Sur le CPU d'un portable, le petit modèle local sert environ 0,15 à 0,2 requête par seconde (mesuré le 14 novembre 2026, machine chargée) ; `demo.json` demande au plus 0,12, pendant la pointe (20 % sous le bas de la fourchette). Le client abandonne une requête au bout de 120 s, mais la passerelle n'interrompt pas le moteur, qui continue de la calculer (et d'en compter les jetons dans le quota) : la borne `max_in_flight` limite cet arriéré.
- Sans `--scenario`, `traffic.py` se comporte comme avant (un seul flux, options `--rps`, `--duration`, `--key-file`, `--model`, `--max-tokens`).

**Clés du scénario `demo.json`.** Il lit `demo/scenarios/equipe-a.key` et `demo/scenarios/equipe-b.key`, créés par le script de démonstration (`script-demo-j3.md`, document commercial hors du dépôt public, « Préparation ») avec des droits 0600 :

```bash
./bin/jazo tenant create equipe-a --display-name "Équipe A" --token-quota 3800 --models chat-default
./bin/jazo tenant create equipe-b --display-name "Équipe B" --models chat-default
(umask 077 && ./bin/jazo key create facturation --tenant equipe-a | sed -n 1p > demo/scenarios/equipe-a.key)
(umask 077 && ./bin/jazo key create support --tenant equipe-b | sed -n 1p > demo/scenarios/equipe-b.key)
```

Les fichiers `*.key` sont ignorés par Git (`.gitignore`) : **ne jamais commiter une clé** ; vérifier avec `git check-ignore demo/scenarios/equipe-a.key` et `git status`. Après la démo : `rm demo/scenarios/*.key`, puis supprimer les locataires.

**Tests.** `make test-demo` (`python3 -m unittest`, sans réseau : la passerelle est simulée par `httpx.MockTransport`). Cette cible est séparée de `make test` : la CI n'installe ni Python ni `httpx`.

Les scripts de démo commentés (déroulé, timings, replis) sont des documents commerciaux de JAZO, gardés hors du dépôt public (ADR 0015) : `script-demo-j1.md` (socle local), `script-demo-j2.md` (deux locataires et quota en direct) et `script-demo-j3.md` (démonstration de 15 minutes depuis la console). Les enregistrements de l'installation sont dans [`docs/demo/`](../docs/demo/).
