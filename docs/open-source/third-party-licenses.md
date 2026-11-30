# Licences des dépendances tierces

Relevé du 30 novembre 2026 (ADR 0015). À refaire à chaque changement de `go.mod` ou de `console/package-lock.json` : `scripts/third-party-licenses.sh` régénère la partie Go, et `TestConsoleLock_licencesAllowed` (`test/policy`) refuse en CI toute licence npm hors de la liste autorisée.

Licences acceptées : Apache-2.0, MIT, BSD-2-Clause, BSD-3-Clause, ISC, 0BSD, BlueOak-1.0.0, CC0-1.0, Python-2.0 ; MPL-2.0 et LGPL-3.0-or-later seulement pour des paquets utilisés sans modification ; CC-BY-4.0 pour des données (`caniuse-lite`, construction seulement). Refusées : toute licence non libre, SSPL, BSL, ou absente.

## Modules Go compilés dans les binaires (`go list -deps ./cmd/...`)

88 modules, hors bibliothèque standard de Go (BSD-3-Clause). Classement automatique à partir des fichiers de licence de chaque module dans le cache Go ; « A AND B » signifie que le module contient plusieurs licences (par exemple sa documentation sous CC-BY-SA-4.0).

| Module | Version | Licence |
|---|---|---|
| `github.com/Masterminds/semver/v3` | v3.5.0 | MIT |
| `github.com/beorn7/perks` | v1.0.1 | MIT |
| `github.com/cespare/xxhash/v2` | v2.3.0 | MIT |
| `github.com/coreos/go-oidc/v3` | v3.21.0 | Apache-2.0 |
| `github.com/cyphar/filepath-securejoin` | v0.7.0 | BSD-3-Clause AND MPL-2.0 |
| `github.com/davecgh/go-spew` | v1.1.2-0.20180830191138-d8f796af33cc | ISC |
| `github.com/docker/cli` | v29.7.2+incompatible | Apache-2.0 |
| `github.com/docker/docker-credential-helpers` | v0.9.5 | MIT |
| `github.com/emicklei/go-restful/v3` | v3.13.0 | MIT |
| `github.com/evanphx/json-patch/v5` | v5.9.11 | BSD-3-Clause |
| `github.com/fluxcd/pkg/oci` | v0.73.0 | Apache-2.0 |
| `github.com/fluxcd/pkg/sourceignore` | v0.22.0 | Apache-2.0 |
| `github.com/fluxcd/pkg/tar` | v1.4.0 | BSD-3-Clause |
| `github.com/fluxcd/pkg/version` | v0.20.0 | Apache-2.0 |
| `github.com/fsnotify/fsnotify` | v1.9.0 | BSD-3-Clause |
| `github.com/fxamacker/cbor/v2` | v2.9.1 | MIT |
| `github.com/go-jose/go-jose/v4` | v4.1.4 | Apache-2.0 |
| `github.com/go-logr/logr` | v1.4.4 | Apache-2.0 |
| `github.com/go-logr/zapr` | v1.3.0 | Apache-2.0 |
| `github.com/go-openapi/jsonpointer` | v1.0.0 | Apache-2.0 |
| `github.com/go-openapi/jsonreference` | v1.0.0 | Apache-2.0 |
| `github.com/go-openapi/swag` | v0.27.1 | Apache-2.0 |
| `github.com/go-openapi/swag/cmdutils` | v0.27.1 | Apache-2.0 |
| `github.com/go-openapi/swag/conv` | v0.27.1 | Apache-2.0 |
| `github.com/go-openapi/swag/fileutils` | v0.27.1 | Apache-2.0 |
| `github.com/go-openapi/swag/jsonutils` | v0.27.1 | Apache-2.0 |
| `github.com/go-openapi/swag/loading` | v0.27.1 | Apache-2.0 |
| `github.com/go-openapi/swag/mangling` | v0.27.1 | Apache-2.0 |
| `github.com/go-openapi/swag/netutils` | v0.27.1 | Apache-2.0 |
| `github.com/go-openapi/swag/pools` | v0.27.1 | Apache-2.0 |
| `github.com/go-openapi/swag/stringutils` | v0.27.1 | Apache-2.0 |
| `github.com/go-openapi/swag/typeutils` | v0.27.1 | Apache-2.0 |
| `github.com/go-openapi/swag/yamlutils` | v0.27.1 | Apache-2.0 |
| `github.com/google/gnostic-models` | v0.7.1 | Apache-2.0 |
| `github.com/google/go-containerregistry` | v0.22.1 | Apache-2.0 |
| `github.com/google/jsonschema-go` | v0.4.3 | MIT |
| `github.com/google/uuid` | v1.6.0 | BSD-3-Clause |
| `github.com/gorilla/websocket` | v1.5.4-0.20250319132907-e064f32e3674 | BSD-2-Clause |
| `github.com/json-iterator/go` | v1.1.12 | MIT |
| `github.com/klauspost/compress` | v1.19.2 | Apache-2.0 |
| `github.com/moby/spdystream` | v0.5.1 | Apache-2.0 |
| `github.com/modelcontextprotocol/go-sdk` | v1.8.0 | Apache-2.0 |
| `github.com/modern-go/concurrent` | v0.0.0-20180306012644-bacd9c7ef1dd | Apache-2.0 |
| `github.com/modern-go/reflect2` | v1.0.3-0.20250322232337-35a7c28c31ee | Apache-2.0 |
| `github.com/munnerz/goautoneg` | v0.0.0-20191010083416-a7dc8b61c822 | BSD-3-Clause |
| `github.com/opencontainers/go-digest` | v1.0.0 | Apache-2.0 AND CC-BY-SA-4.0 |
| `github.com/opencontainers/image-spec` | v1.1.1 | Apache-2.0 |
| `github.com/pmezard/go-difflib` | v1.0.1-0.20181226105442-5d4384ee4fb2 | BSD-2-Clause |
| `github.com/prometheus/client_golang` | v1.24.1 | Apache-2.0 |
| `github.com/prometheus/client_model` | v0.6.3 | Apache-2.0 |
| `github.com/prometheus/common` | v0.72.0 | Apache-2.0 |
| `github.com/segmentio/asm` | v1.1.3 | MIT |
| `github.com/segmentio/encoding` | v0.5.4 | MIT |
| `github.com/sirupsen/logrus` | v1.10.2 | MIT |
| `github.com/spf13/cobra` | v1.10.2 | Apache-2.0 |
| `github.com/spf13/pflag` | v1.0.10 | BSD-3-Clause |
| `github.com/x448/float16` | v0.8.4 | MIT |
| `github.com/yosida95/uritemplate/v3` | v3.0.2 | BSD-3-Clause |
| `go.uber.org/multierr` | v1.11.0 | MIT |
| `go.uber.org/zap` | v1.27.1 | MIT |
| `go.yaml.in/yaml/v2` | v2.4.4 | Apache-2.0 AND MIT |
| `go.yaml.in/yaml/v3` | v3.0.5 | Apache-2.0 |
| `golang.org/x/mod` | v0.42.0 | BSD-3-Clause |
| `golang.org/x/net` | v0.61.0 | BSD-3-Clause |
| `golang.org/x/oauth2` | v0.37.0 | BSD-3-Clause |
| `golang.org/x/sync` | v0.24.0 | BSD-3-Clause |
| `golang.org/x/sys` | v0.49.0 | BSD-3-Clause |
| `golang.org/x/term` | v0.47.0 | BSD-3-Clause |
| `golang.org/x/text` | v0.43.0 | BSD-3-Clause |
| `golang.org/x/time` | v0.15.0 | BSD-3-Clause |
| `gomodules.xyz/jsonpatch/v2` | v2.4.0 | Apache-2.0 |
| `google.golang.org/protobuf` | v1.36.12 | BSD-3-Clause |
| `gopkg.in/evanphx/json-patch.v4` | v4.13.0 | BSD-3-Clause |
| `gopkg.in/inf.v0` | v0.9.1 | BSD-3-Clause |
| `gopkg.in/yaml.v3` | v3.0.1 | Apache-2.0 |
| `k8s.io/api` | v0.37.2 | Apache-2.0 |
| `k8s.io/apiextensions-apiserver` | v0.37.0 | Apache-2.0 |
| `k8s.io/apimachinery` | v0.37.2 | Apache-2.0 |
| `k8s.io/client-go` | v0.37.2 | Apache-2.0 |
| `k8s.io/klog/v2` | v2.140.0 | Apache-2.0 |
| `k8s.io/kube-openapi` | v0.0.0-20260721132016-d427ff9ee9ad | Apache-2.0 |
| `k8s.io/streaming` | v0.37.2 | Apache-2.0 |
| `k8s.io/utils` | v0.0.0-20260626114624-be93311217bd | Apache-2.0 |
| `sigs.k8s.io/controller-runtime` | v0.25.2 | Apache-2.0 |
| `sigs.k8s.io/json` | v0.0.0-20250730193827-2d320260d730 | Apache-2.0 |
| `sigs.k8s.io/randfill` | v1.0.0 | Apache-2.0 |
| `sigs.k8s.io/structured-merge-diff/v6` | v6.4.2 | Apache-2.0 |
| `sigs.k8s.io/yaml` | v1.6.0 | MIT |

## Paquets npm de la console

Seuls les paquets suivants finissent dans l'export statique embarqué dans `jazo-api` : `next` (MIT), `react` (MIT), `react-dom` (MIT), `scheduler` (MIT), `styled-jsx` (MIT), `client-only` (MIT), `@swc/helpers` (Apache-2.0), `oidc-client-ts` (Apache-2.0), `jwt-decode` (MIT). Les autres paquets ne servent qu'à la construction, aux tests ou à la vérification.

Répartition des 545 paquets de `console/package-lock.json` : MIT 435, Apache-2.0 41, ISC 19, MPL-2.0 13, LGPL-3.0-or-later 10 (binaires `libvips` de `sharp`, construction seulement), BSD-2-Clause 9, BlueOak-1.0.0 5, Apache-2.0 AND LGPL-3.0-or-later 4, BSD-3-Clause 3, 0BSD 2, Python-2.0 1, CC-BY-4.0 1, CC0-1.0 1, (MIT OR CC0-1.0) 1.

## Composants installés dans le cluster

Ils ne sont ni embarqués ni modifiés : voir `NOTICE` et `platform-core/VERSIONS.md`.
