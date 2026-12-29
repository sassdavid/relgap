# Go stack

**Every version below was checked on 2026-11-09:**
- Go modules: queried `proxy.golang.org/<module>/@latest`, and probed `/vN+1` to catch new major versions.
- Go toolchain: `go.dev/dl`.
- GitHub Actions: their GitHub releases.

**Re-checked on 2026-11-10 at M0** (same method): every pinned version below was still the latest.

**Updated on 2026-11-11** (tfcensus M5, mirrored here): every Go module went to its `@latest`,
queried one module at a time from the `go.mod` list. The owner waived the 3-day minimum age for
this update. Modules shared with tfcensus have the same version in both repos.
Since 2026-11-15 Renovate keeps everything current, with a 3-day minimum release age
([ADR-0015](adr/0015-dependency-updates-renovate.md)). The versions in the tables below are the ones chosen and
checked by hand; `mise.toml`, `mise.lock`, `go.mod` and the workflows hold the current ones.
Choices are justified in the [ADRs](adr/). Survey basis: go.mod files of gh, terragrunt, opentofu, trivy, syft, aqua,
goreleaser, chezmoi, k9s, golangci-lint.

## Toolchain (pinned in `mise.toml`)

| Item | Version | Note |
|---|---|---|
| Go | **1.27.5** toolchain; `go 1.27.0` directive per [version-policy.md](version-policy.md) | same as tfcensus |
| golangci-lint | **v2.16.0** | + golden config v2.16.0 ([ADR-0008](adr/0008-lint-config.md)) |
| gofumpt | built into golangci-lint | runs as a golangci-lint formatter (ADR-0008), with golines **v0.13.0** and goimports from the golden config; no separate binary |
| govulncheck (`golang.org/x/vuln`) | **v1.11.0** | |
| go-licenses (`github.com/google/go-licenses/v2`) | **v2.0.1** | collects third-party notices for the archives and fails on forbidden, restricted or unknown licenses ([ADR-0012](adr/0012-third-party-notices.md)); gh pins the same version |
| goreleaser | **v2.20.6** | |
| cosign | **v3.1.4** | pinned in `mise.ci.toml`, which the release job loads (`MISE_ENV=ci`) to sign `checksums.txt`; `mise run snapshot` skips signing, so mise installs no local copy |
| syft | **v1.57.2** | SBOMs for goreleaser `sboms:`, locally and in CI (installed by mise, so `anchore/sbom-action` isn't needed) |
| mise | **v2026.11.5** | pinned as `version:` of `jdx/mise-action` in workflows; `mise.lock` pins tool checksums |
| zizmor | **v1.32.0** | local workflow audit (`mise x zizmor@1.32.0 -- zizmor .github/workflows`); CI uses `zizmor-action`. Every audit is on, `self-repository` included: same-repository workflows are called with `$/` |
| arbitre | **v3.1.0** | `mise run lint:actions`, with `profile: default` in `.github/arbitre.yaml`. jdx's maintained fork of actionlint (MIT), called jactionlint until v2.7.2. v3.0.0 renamed it and rewrote it in Rust with the same rules, config keys and output (arbitre.jdx.dev/v3-migration). mise 2026.12.12 added `arbitre` to its registry and deprecated `jactionlint` (jdx/mise#17023), so CI pins that mise version or newer. It installs through the `packslip` backend, whose lock entry records the signing workflow (`release-v3.yaml`). v3.1.0 (2026-12-18) is younger than the 3-day minimum age; the owner asked for the latest release |
| shellcheck | **v0.12.0** | pinned in `mise.ci.toml`, which only CI jobs load (`MISE_ENV=ci`), so arbitre checks `run:` scripts with a fixed version (the ubuntu runner ships 0.9.0). Locally arbitre uses the system shellcheck (Homebrew), and mise installs no second copy |

## Docs site (pinned in `mise.docs.toml` and `docs/package.json`)

Checked on 2026-11-17 at M22 against the npm registry and GitHub releases, with the 3-day minimum
age except where the docs-site spec names the version ([ADR-0016](adr/0016-docs-site.md)).

| Item | Version | Note |
|---|---|---|
| node | **26.15.0** | current LTS line; only jobs with `MISE_ENV=docs` install it |
| aube | **2.10.1** | installs `docs/` from `docs/aube-lock.yaml`; lifecycle scripts denied (`docs/aube-workspace.yaml`) |
| lychee | **0.24.2** | `lychee --offline` on the built site |
| oxfmt | **0.82.0** | formats `docs/.vitepress`; an npm tool, so its lockfile is under `.mise/locks/` |
| oxlint | **1.97.0** | lints `docs/.vitepress` (`docs/.oxlintrc.json`); an aqua binary from the oxc project, like oxfmt. ESLint is slower and needs plugins; Biome would replace oxfmt too |
| VitePress | **1.6.4** | latest stable (2.0 is alpha) |
| vue | **3.5.45** | the version VitePress resolves, pinned so Renovate updates it |
| `@fontsource-variable/atkinson-hyperlegible-next`, `@fontsource-variable/atkinson-hyperlegible-mono` | **5.3.0** | self-hosted OFL fonts ([docs-design](../plan/specs/docs-design.md)) |
| `@napi-rs/canvas` | **1.1.1** | draws the social cards and raster icons with Skia and the site's variable font; zero dependencies, published with provenance. resvg-js, which jdx's sites use, ignores a variable font's weight axis and has had no stable release since 2024-03 |
| playwright-core | **1.65.1** | drives the runner's Chrome for `mise run docs:a11y`; zero dependencies, downloads no browser. puppeteer-core 25 needs a chromium-bidi without provenance, which aube rejects |
| `@axe-core/playwright` | **4.14.0** | runs axe-core 4.14.0 in those pages, the version Lighthouse 13.6.0 bundles |

## Libraries (core)

| Concern | Module | Latest | Why / alternatives rejected |
|---|---|---|---|
| CLI | `github.com/spf13/cobra` (+ `spf13/pflag`) | v1.10.2 (+ v1.1.0) | [ADR-0002](adr/0002-cli-cobra.md) |
| Completion for nushell, elvish, xonsh, tcsh, oil and clink | `github.com/carapace-sh/carapace` (+ `carapace-shlex/v2` v2.1.4) | v1.18.1 | [ADR-0013](adr/0013-shell-completion-and-man-pages.md); reuses cobra's completion functions, so users install nothing else |
| Config | `github.com/knadh/koanf/v2` + `providers/env/v2` v2.0.2, `providers/posflag` v1.0.2 | v2.4.1 | [ADR-0003](adr/0003-config-koanf.md). `providers/file` v1.2.1 is not used: files are decoded with yaml v4 (node positions for file:line errors) and handed to koanf as maps |
| XDG paths | `github.com/adrg/xdg` | v0.5.3 | stable; used by aqua, syft, k9s |
| Logging | `log/slog` + `github.com/lmittmann/tint` | stdlib / v1.2.1 | zap rejected ([ADR-0004](adr/0004-logging.md)) |
| Concurrency | `golang.org/x/sync` (errgroup) | **v0.25.0** | |
| HTTP retry | `github.com/hashicorp/go-retryablehttp` | v0.7.8 | latest; used by terraform, tofu, trivy |
| Rate limit | `golang.org/x/time` | v0.16.0 | |
| Go module path patterns | `golang.org/x/mod` (`module.MatchPrefixPatterns`) | v0.43.0 | the go command's own GOPRIVATE matcher; already in the module graph as an indirect dependency, at the version tfcensus has (relgap ADR-0020 detail 40) |
| HTTP cache | own ETag layer in `internal/httpx` | — | [relgap ADR-0006](../plan/adr/0006-http-cache.md). `bartventer/httpcache` v0.14.0 rejected: RFC 9111 never caches POST and stores `Vary: Authorization` request values; `gregjones/httpcache` is archived |
| Compression | `github.com/klauspost/compress` (zstd cache files) | v1.20.4 | |
| Styling and tables | `charm.land/lipgloss/v2` (+ `/table`) | v2.1.1 | [ADR-0017](adr/0017-terminal-output.md). Styles and borderless tables in `internal/term`; display width from `clipperhouse/displaywidth` v0.11.0. Brings `ultraviolet`, `x/termios`, `x/windows`, `go-colorful` v1.4.1, `go-runewidth` v0.0.24, `uniseg` v0.4.7, `cancelreader` v0.2.2 and `xo/terminfo` as indirect modules, all MIT |
| Color profile | `github.com/charmbracelet/colorprofile` | v0.4.3 | the writer that keeps (`ANSI`) or strips (`NoTTY`) styles; we pass the profile ourselves and never call `Detect` |
| ANSI text | `github.com/charmbracelet/x/ansi` | v0.11.8 | display width and word wrap for prose; the version lipgloss v2.1.1 requires |
| Terminal size | `github.com/charmbracelet/x/term` | v0.2.2 | `GetSize` for the wrap width; already required by lipgloss |
| TTY | `github.com/mattn/go-isatty` | v0.0.24 | kept over `x/term.IsTerminal` because it also detects Cygwin and MSYS ptys |
| Prompts | stdlib `bufio` → `charm.land/huh/v2` later | — / v2.0.3 | [ADR-0007](adr/0007-interactive-prompts.md) |
| JSON Schema validate | `github.com/santhosh-tekuri/jsonschema/v6` | v6.0.3 | |
| JSON Schema generate | `github.com/invopop/jsonschema` | v0.14.0 | config struct → schema; test-only (the schema sync test generates `schemas/config-v1.json`) |
| YAML | `go.yaml.in/yaml/v4` | **v4.0.0** (2026-11-04) | YAML org's maintained successor of `gopkg.in/yaml.v3`. If v4.0.0 shows early bugs at M0, fall back to `go.yaml.in/yaml/v3` v3.0.6 |
| TOML | `github.com/pelletier/go-toml/v2` | v2.4.3 | reads mise's `registry/*.toml` in `scripts/regsnapshot` |
| MCP | `github.com/modelcontextprotocol/go-sdk` | v1.8.0 | [ADR-0011](adr/0011-mcp-go-sdk.md). Checked 2026-11-12: still `@latest` on the module proxy (tagged 2026-09-04, GitHub release 2026-09-14), no `/v2`; terragrunt main pins the same version. Used by `internal/mcpkit` and `internal/testutil/mcptest`, shared with tfcensus. It links four new modules, all at their latest except one: `google/jsonschema-go` v0.4.3 (MIT; mcpkit imports it to build input schemas), `segmentio/encoding` v0.5.4 (MIT), `yosida95/uritemplate/v3` v3.0.2 (BSD-3-Clause) and `segmentio/asm` v1.1.3 (MIT). `segmentio/asm` v1.2.1 is newer but changed its license to MIT-0, which go-licenses doesn't recognize, so `mise run lint:licenses` fails on it |

## Testing

| Concern | Module | Latest |
|---|---|---|
| Assertions | `github.com/stretchr/testify` | v1.12.1 |
| Diffs | `github.com/google/go-cmp` | v0.7.0 |
| CLI scripts | `github.com/rogpeppe/go-internal` (testscript) | v1.16.0 |
| Mocks | `go.uber.org/mock` | v0.6.0 |
| HTTP record/replay | `gopkg.in/dnaeon/go-vcr.v4` | v4.0.7 |

## relgap domain libraries

| Concern | Module | Latest | Note |
|---|---|---|---|
| GitHub REST | `github.com/google/go-github/v94` | v94.0.0 | released 2026-12-23. It removed `WithHTTPClient` (google/go-github#4637): `internal/github` passes its transport with `WithTransport` and the token with `WithAuthToken`, which sends it to the API and upload URLs only |
| GitHub GraphQL | `github.com/shurcooL/githubv4` | v0.0.0-20260209031235-2402fdf4a9ed | pseudo-versions only (normal for this module) |
| GitHub auth | `github.com/cli/go-gh/v2` | v2.17.0 | only `pkg/config`, to read the token in gh's `hosts.yml` (it brings `gopkg.in/yaml.v3`). relgap reads `GH_TOKEN`/`GITHUB_TOKEN` from the injected env and runs `gh auth token` through `execx`, because `pkg/auth` reads `os.Getenv` and runs gh without a timeout |
| Markdown AST | `github.com/yuin/goldmark/v2` | **v2.1.16** (2026-11-11) | stable since v2.0.0 (2026-08-27); GitHub "Latest" release; 29 v2 releases. Every node carries a start position, which is what mdindex needs. The README's "early stages" note concerns third-party extensions only, and relgap uses none ([relgap ADR-0001](../plan/adr/0001-goldmark-section-index.md)) |
| HTML to Markdown | `github.com/JohannesKaufmann/html-to-markdown/v2` | v2.5.2 | web-doc adapter (`internal/htmlmd`). MIT, released 2026-06-07; its library packages need only `github.com/JohannesKaufmann/dom` v0.3.1 (MIT) and `golang.org/x/net/html`. Checked 2026-11-12: latest, no v3 ([relgap ADR-0011](../plan/adr/0011-enrichment-and-web-sources.md)) |
| HTML parsing | `golang.org/x/net` | v0.62.0 | `html` package, for the web-doc selectors; latest on 2026-11-12 (released 2026-10-27). Its requirements (`x/sys` v0.49.0, `x/text` v0.43.0) are older than the ones relgap and tfcensus use, so nothing else moves |
| CVSS scores | `github.com/pandatix/go-cvss` | v0.6.4 | OSV severity: base scores of CVSS v2, v3.0, v3.1 and v4.0 vectors. MIT, released 2026-08-20, no dependencies outside the standard library; osv-scanner v2.7.1 uses the same version. `goark/go-cvss` v1.6.7 (2024) has no v4.0 ([relgap ADR-0011](../plan/adr/0011-enrichment-and-web-sources.md)) |
| Versions | `github.com/Masterminds/semver/v3` + `github.com/hashicorp/go-version` | v3.5.0 + v1.9.0 | go-version only parses the `loose` scheme. relgap compares loose versions itself because go-version's `Compare` isn't transitive (`FuzzCompareProperties` found `"0" <= "0.0.0.0" <= "0A"` but `"0" > "0A"`) |
| Terraform pins | `github.com/hashicorp/terraform-config-inspect` | v0.0.0-20260904064934-75d64de68c31 | **not used** ([relgap ADR-0008](../plan/adr/0008-hcl-and-dockerfile-parsers.md)): no source positions, and it pulls in hcl v1 and `agext/levenshtein` v1.2.2. `internal/scan` reads `*.tf` with hcl/v2 |
| HCL | `github.com/hashicorp/hcl/v2` | v2.25.0 | released 2026-09-15; `*.tf`, `.terraform.lock.hcl` and terragrunt files at M5. Same version as tfcensus |
| HCL values | `github.com/zclconf/go-cty` | v1.20.0 | released 2026-11-06; reads the static values hcl/v2 returns. Same version as tfcensus |
| Dockerfile | `github.com/moby/buildkit` (`frontend/dockerfile/parser`) | v0.34.2 | **not used** ([relgap ADR-0008](../plan/adr/0008-hcl-and-dockerfile-parsers.md)). Measured at M5: +2.9 MB on a stripped binary (4.46 MB against a 1.57 MB baseline) and 4 new modules (protobuf, vtprotobuf, typeurl, pkg/errors). `internal/scan` has its own FROM/ARG/ENV parser |
| LLM (Bedrock) | `github.com/aws/aws-sdk-go-v2/service/bedrockruntime` | v1.63.13 | only for `--summarize` with the bedrock provider (Converse). v1.63.13 (released 2026-11-10) is the first that requires core v1.48.0, the version tfcensus pins; v1.63.12 requires v1.47.8 |
| AWS core for Bedrock | `github.com/aws/aws-sdk-go-v2` · `/config` · `/credentials` · `github.com/aws/smithy-go` | v1.48.0 · v1.33.18 · v1.21.0 · v1.28.9 | the versions tfcensus pins. `config` reads the shared AWS config and `llm.aws_profile`; `credentials` is required by `config` and used by the provider tests. The core module's `aws/signer/v4` signs `bedrock-mantle` requests; `smithy-go` gives the bearer token provider for Bedrock API keys and the SDK logger interface |
| AWS SDK internals for Bedrock | `aws/protocol/eventstream` · `feature/ec2/imds` · `internal/configsources` · `internal/endpoints/v2` · `internal/v4a` · `service/internal/accept-encoding` · `service/internal/presigned-url` · `service/sso` · `service/ssooidc` · `service/signin` · `service/sts` | v1.7.27 · v1.20.9 · v1.5.12 · v2.8.12 · v1.5.12 · v1.13.25 · v1.14.12 · v1.39.5 · v1.44.5 · v1.13.1 · v1.52.0 | indirect, required by `config` (SSO, `aws login`, assume-role and IMDS credentials) and `bedrockruntime`; the same versions as tfcensus. Adding them moved no other module |

**Never import:** `hashicorp/terraform` (BSL 1.1), terragrunt `internal/...`, or OpenTofu `internal/` ([ADR-0010](adr/0010-license-apache2.md); background in [tfcensus ADR-0001](https://github.com/sassdavid/tfcensus/blob/main/docs/plan/adr/0001-shell-out-to-terragrunt.md)).

## GitHub Actions (pin by commit SHA; versions as of 2026-11-09)

| Action | Latest |
|---|---|
| actions/checkout | v7.0.1 |
| actions/setup-go | v7.0.0 (or `jdx/mise-action` v5.2.7, which installs the whole mise toolchain; preferred) |
| golangci/golangci-lint-action | v9.3.0 |
| goreleaser/goreleaser-action | v7.3.0 |
| sigstore/cosign-installer | v4.1.3 |
| actions/attest | v4.2.2 |
| anchore/sbom-action | v0.24.3 |
| googleapis/release-please-action | v5.0.0 |
| github/codeql-action (SARIF upload) | v4.39.3 (bundle v2.27.4) |
| actions/upload-artifact | v7.0.2 (released 2026-10-07; relgap `live.yml`) |
| actions/download-artifact | v8.0.2 (released 2026-10-07; relgap `live.yml`) |
| actions/dependency-review-action | v5.0.0 |
| zizmorcore/zizmor-action | v0.8.1 |
| actions/create-github-app-token | v3.4.0, in `renovate.yml`, `renovate-regen.yml` and `release-please.yml` |
| renovatebot/github-action | v46.3.13 with Renovate 44.236.2, in `renovate.yml` and `renovate-config.yml`; Renovate updates both in one PR |

Indirect modules are whatever MVS selects, except where govulncheck flags a known (even unreachable)
vulnerability: at M0, `golang.org/x/text` went from v0.14.0 to v0.43.0 and `golang.org/x/sys` from
v0.28.0 to v0.49.0 (the newest releases older than the 3-day minimum age). On 2026-11-11 every
indirect module went to its latest: `golang.org/x/text` v0.44.0, `x/mod` v0.43.0, `x/tools`
v0.52.0, `go.yaml.in/yaml/v3` v3.0.6, `buger/jsonparser` v1.6.1, `agext/levenshtein` v1.2.3,
`go-viper/mapstructure/v2` v2.5.0, `cpuguy83/go-md2man/v2` v2.0.7, `knadh/koanf/maps` v0.1.3,
`pb33f/ordered-map/v2` v2.3.2, and `pb33f/go-yaml` v0.1.1 (new, required by ordered-map v2.3.2).

| Concern | Module | Version | Why |
|---|---|---|---|
| Windows console colors | `golang.org/x/sys` (`windows`) | v0.50.0 | turns on VT processing on stdout and stderr so ANSI styles render in conhost; already required by isatty |

## Refresh
The checker used for this table is in the session scratchpad. Re-create it in the repo as `scripts/latest-deps.py`
(it queries `proxy.golang.org/<module>/@latest` and probes `/vN+1`), or simply run `go get -u ./... && go list -m -u all`
once go.mod exists.
