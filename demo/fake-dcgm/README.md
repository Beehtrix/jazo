# Exportateur DCGM factice

Sur le profil `local`, il n'y a pas de GPU : le Deployment `jazo-monitoring/fake-dcgm` (`platform-core/components/fake-dcgm`) expose à la place des métriques aux **mêmes noms et labels que DCGM exporter 4.9.0**, pour que les tableaux de bord Grafana (J3) soient identiques sur les profils `local` et `cloud`.

Il tourne avec l'image de l'opérateur (ADR 0004) :

```
jazo-operator fake-dcgm --listen :9400
```

Le label `hostname` est lu dans la variable `NODE_NAME` (nom du nœud), à défaut le nom d'hôte de la machine.

## Ce qu'il simule

- Deux GPU « NVIDIA L4 » de 23 034 Mio, attribués à des pods fictifs des espaces `tenant-a` et `tenant-b`.
- Cinq jauges : `DCGM_FI_DEV_GPU_UTIL_RATIO` (de 0 à 1), `DCGM_FI_DEV_FB_USED_BYTES`, `DCGM_FI_DEV_FB_FREE_BYTES`, `DCGM_FI_DEV_BOARD_POWER_WATTS`, `DCGM_FI_DEV_GPU_TEMP_CELSIUS`.
- Une charge périodique (10 minutes) qui ne dépend que de l'heure : à la même minute du cycle, mêmes valeurs. Une démo se rejoue donc à l'identique.

## Essayer sans cluster

```
go run ./cmd/jazo-operator fake-dcgm --listen 127.0.0.1:9400 &
curl -s 127.0.0.1:9400/metrics
curl -s 127.0.0.1:9400/healthz
```

`test/policy/dcgm_names_test.go` vérifie que les noms, HELP, types et labels sont un sous-ensemble de `test/policy/testdata/dcgm-4.9.0-sample.txt`.
