# Developing Golem

This is the maintainer reference. Application usage and upgrade requirements live
in the [user guide](GUIDE.md); the [root README](../README.md) is the starting point.
Keep one current account of a design here instead of introducing parallel guides
or dated task ledgers. Historical release notes and proposals remain in Git.

## Contents

- [Repository and ownership](#repository)
- [Generated bundle preparation](#bundle-startup)
- [Verification](#verification)
- [Query-cost checking](#document-checking)
- [Release procedure](#releasing)
- [System-owned fields](#system-fields)
- [Mutation row locks](#row-locks)
- [Continuation envelopes](#continuations)
- [Ordinary subscription dependencies](#ordinary-subscription-dependencies)
- [Policy fact authority](#fact-authority)
- [Static policy templates](#scope-contracts)
- [Compatibility procedures](#compatibility)
- [Mixed-load example](#loadmix)

<a id="repository"></a>

## Repository and ownership

| Directory | Responsibility |
| --- | --- |
| `go/` | Core SDK, generated application runtime, driver-free SQL policy and shared contracts |
| `go/provider/sqlite/` | SQLite module, WASM driver, SQL engine, pool and maintenance lifecycle |
| `go/provider/postgresql/` | PostgreSQL module, pgx driver, SQL engine, pool and PostgreSQL test environment |
| `go/cmd/golem/` | Installable CLI module; explicitly composes both providers |
| `go/internal/tooling/` | Private compiler, generation, GraphQL code generation and migration workflow module |
| `go/internal/integration/` | Private cross-provider fixtures, acceptance orchestration and white-box test sources |
| `client/core/`, `client/react/` | Go protocol client and React hooks; independently published npm workspaces |
| `typescript/` | Prisma/NestJS backend and its npm workspace packages |
| `docs/GUIDE.md` | Authoritative user documentation, including executable examples |
| `scripts/verify.sh`, `.github/workflows/` | Verification tiers and release automation |

The compiler owns schema and contract identities. Generated bindings must match
the application schema and reviewed migration history; change declarations and
regenerate instead of hand-editing `zz_golem_*`. The runtime owns admission,
authorization and transaction behavior. Providers own their SQL and storage
contracts. Browser code consumes the generated manifest rather than guessing
model dependencies, result shapes or commit evidence.

All `go/internal/` packages are private. The exported API is enforced by
`go/internal/publicapi/surface.txt` and `TestPublicSurfaceMatchesItsRecord`.
When an intentional public change occurs, review the reported additions/removals
and update that record in the same change. A generated `surface.actual.txt` is
ignored; it is a comparison artifact, not an alternative specification.

Go 0.10 separates the providers from core. `go.work` owns the development module
set, including the three examples. Its exact-version replacements resolve unpublished matching modules
locally. Distribution checks must use actual candidate module archives with
`GOWORK=off`, fresh consumer caches and no replacements in module files.

Provider handles retain a selected backend, so runtime verification, ledger and
data identity, queue/event storage, query plans and driver fault classification
follow the database that was opened. Core policy renderers and the vector codec
remain driver-free. Concrete SQLite functions and vector registration belong to
the SQLite module. The CLI composes opaque handles from each selected provider's `tooling.New()`
entry point. These factories import the SQL engine without the database-handle
restore lifecycle, so lower-level test packages can exercise storage without
an import cycle through outbox validation. Neutral fault vocabulary belongs to
`internal/provider/fault`; upsert owns rowlock precedence and untrusted retry
policy, while each provider decodes its own driver errors. Compiler IR remains
behind Go's internal-package boundary.

Driver-dependent white-box tests have one authoritative source under
`go/internal/integration/testdata/overlays`, mirrored by repository-relative
virtual paths. The verifier's `coretests` command composes these files with the
optional staged-writer overlay through Go's supported `-overlay` mechanism.
Tests keep their original package, source identity and physical fixtures.
Packages consisting entirely of overlay tests retain a physical `package.go`:
Go vet and the verifier need an existing package working directory in a fresh
checkout. Their test implementations remain under the private overlay owner.
`testworkspace` derives fixture workspaces and standalone fixture replacements
from the repository's module set. It owns this local-only preparation; real
archive-consumer acceptance deliberately does not use it.
Running `go test ./...` directly in core, the CLI or the examples does not include this
integration coverage; use `scripts/verify.sh` for the maintained tiers. For a focused pass
from the repository root:

```sh
GOLEM_REPOSITORY_ROOT="$PWD" GOMAXPROCS=1 GOFLAGS=-p=1 \
  go run ./go/internal/integration/cmd/coretests test -count=1 ./runtime -run '^TestName$'
```

The outer verifier invocation owns its process group and temporary overlay
stage. Nested invocations share that ownership, wait for atomic group
publication, and leave cleanup to the outer owner. Cancellation stops that
group before its overlay maps are removed. A failed cleanup retains the maps
and reports failure. Existing compiler overlays must be supplied through
`GOLEM_VERIFICATION_OVERLAY`; rehearsal overlays use
`GOLEM_VERIFICATION_EXTRA_OVERLAY` so neither silently replaces the other.

Keep application adoption work outside Golem's task list. Consumer fixtures in
this repository test Golem's compatibility boundaries; they do not certify an
application migration or production deployment.

## Instance extensions and computed read scopes

Explicit receiver declarations belong to compiler IR. They survive initial
bootstrap discovery so same-package application setup can reference generated
configuration types. Used instance methods have a canonical declaration identity
separate from the configured invocation. The shared IR inventory feeds both
registry generation and the existing prepared-schema cache. Runtime startup
validates the application's opaque binding catalog against that cached inventory;
it must not decode the full compilation on every Open.

Generated `Config.Extensions` carries typed application-owned receivers. Their
bound methods stay outside immutable schema preparation and belong to one App.
Direct operations, public custom registries, HTTP roots and page dispatch retain
canonical admission/grant identities while resolving invocation through that App.
Computed resolver, batch-loader and cache-codec bindings follow the same catalog.

The runtime read scope wraps a caller without exposing it. Its lease reuses the
existing usage gate, cancels and drains admitted calls on close, and refuses
retained use. Generated read-scope clients are distinct concrete types; exposing
an interface backed by the full caller would permit a type assertion back to
write capability. Native read, analytics and indexed-search owners retain policy,
actor, hook and limit enforcement. Typed parent rows come from the existing
masked `Requires` projection and share the existing argument-aware batch cache.

Scoped computed subscriptions resolve a fresh caller for each delivered frame
through the existing `App.ForPrincipal` owner. The event caller factory owns the
subscriber's principal snapshot and context; frame cancellation does not replace
that authority. The scope and hydrator use the fresh caller and expire together.
This adds one principal resolution/policy-cache lookup per scoped frame. Legacy
subscriptions without scoped computed handlers retain their existing path.
The native stream retains its original audience judge; fresh frame scopes use
the already-admitted entity and preserve native revalidation and resync behavior.

## Value-keyset read boundaries

`golem.SeekAfter` freezes an owned tuple of exact scalar values or explicit nulls.
The ordinary read binder validates model/generation identities, scalar types and
nullability. The planner requires the complete effective order after adding
primary-key tie breakers and retains the existing ordering-permission checks.
Seek predicates are pagination boundaries, separate from caller filters and
selector-based cursors; they do not require an anchor lookup.

The SQL read owner uses one lexicographic comparison implementation for strict
value seeks and inclusive selector cursors. Both use the existing portable
ordering and operand encoders. Root, correlated and batched reads retain their
own parameter ordering while delegating boundary rendering to that owner.
Frozen-request cloning, hook replay and runtime read reconstruction must retain
the boundary. Identity hydration, semantic reads and ambiguous pagination forms
reject it rather than silently dropping it.

## Client read and failure ownership

Paged React hook options derive from the native `useInfiniteQuery` function's
argument contract. Its generic positions remain stable across supported
TanStack 5 releases, while the options interface changed arity. The shared
paged-options owner also reserves Golem's query identity and pagination fields.

The core client owns terminal live-query transitions, HTTP/GraphQL failure
classification, and read invalidation. React hooks retain raw query identity
and delegate result selection to TanStack observers; selected view shapes never
replace the shared raw cache. A terminal failure fences pending work and closes
sibling streams before publishing query error and FAILED status. Ordinary late
failures retain accepted data; authorization/session boundaries and malformed protocol packets clear it. A native persister callback identifies the actual managed query execution. Independent query-function calls retain promise fences but never own entry transitions. Delegated persister results and failures pass the same execution owner, including synchronous clearing before error publication and outer/page provenance transfer.

`errors.ts` owns safe classification and response status context. Transport
response parsing retains status and retry metadata without discarding commit
evidence or converting cancellation into a retryable network failure.
`query-invalidation.ts` owns dependency selection and the complete session-fenced
invalidation sequence for both public refresh and committed mutations. Document
normalization uses the existing analyzer; unknown model filters reject before
side effects. Opaque and variable-dependent reads remain conservative.

In client 0.3.5, LiveSync separates ordinary refresh from loss of trust. Manual
and commit refresh advance the existing read generation and cancel obsolete
requests without clearing displayed data. Continuation planning refuses an
append from an older population. If a load-more action cancels a replacement
refetch, the read owner resumes that refetch after the no-op append settles;
a captured session and generation prevent it crossing a reset. TanStack owns
page traversal, including the first retained maxPages anchor. Structural sharing
transfers fresh page provenance even when response values are unchanged.

Only a declared operation-invalidation stream's single DEPENDENCY_CHANGED
terminal permits retained-data resubscription. Row-stream dependency resync,
network gaps, unknown terminals, authorization and session/incarnation changes
retain hard clearing. Valid typed protocol/contract mismatch refusals retain
the previously accepted snapshot while surfacing their error, as before; they
do not admit the refused response. A confirmed unscoped commit may rely on fully ACKed active
live coverage: public generated dependencies or exclusively declared-operation
streams. Legacy opaque and mixed inferred coverage cannot certify hidden facts;
partial/unknown commits also retain conservative refresh. Mutation response
models never substitute for write scope or dependency coverage.

GraphQL handshake admission is owned by `go/graphql/protocol.go`. Ordinary
HTTP queries and mutations may omit the Golem block regardless of schema
capabilities. Explicit full handshakes retain complete validation. An
identity-only block independently enforces the database-incarnation precondition;
explicit null handshake fields count as a supplied handshake and cannot turn
partial declarations into identity-only requests. The existing incarnation
admission owner is shared by both forms. WebSocket connection
initialization and SSE subscription admission require a matching handshake
before acknowledgement or subscription execution. SSE content negotiation does
not change this rule for ordinary queries or mutations. Authentication,
authorization, document admission, continuation checks and response identity
stamping remain with their existing owners. A request without the block does
not assert an expected contract or data incarnation. SDK 0.3.4 ordinary requests
omit schema metadata; opted requests retain the identity-only precondition.
Authenticated nonce discovery is independent of schema fingerprint, but validates
an explicitly supplied handshake. The client validates the nonce and canonical
identity, retains session/mutation/cache fencing, and never adopts an identity
from a business response or subscription acknowledgement. Subscription payloads
and socket initialization retain their existing handshake bytes. No compiler,
manifest format, generated-contract digest or event-storage contract changes.

These client additions ship in 0.3.2. The focused live-failure, failure,
public-invalidation and selector regressions cover the new contracts. The full
core/React suites, package builds and real generated-server acceptance passed
for this release. Session REST endpoints remain application-owned.

<a id="document-checking"></a>

## Document admission and query-cost checking

Released in Go 0.9.4 and browser packages 0.3.3.

`go/graphql/document_check.go` owns the shared document admission flow used by
the server and offline checker. `document_complexity.go` retains the server's
single cost calculation; there is no TypeScript approximation. Both generated
execution and profile export derive list bounds from the existing operation
compiler and the same limit translation. Callers must export with their actual
deployment configuration, not independently chosen defaults.

`document_check_profile.go` serializes the trusted backend build artifact:
contract fingerprint, SDL, fully resolved limits, introspection and sorted list
bounds, including whether a generated take argument narrows each bound. Parsing
rejects unknown formats, incomplete policy and invalid bounds. Format 1 pins
both the wire shape and admission/cost semantics; an incompatible rule change
requires a format bump, with rejection of unsupported formats. The contract
fingerprint detects different generated schemas, not tampering with a profile.
Profiles must come from the backend build being checked.

`client/core/src/document-checks.ts` owns conversion of a named document catalog
to concrete wire request cases. It delegates enrichment, streams and pagination
to the runtime analyzer/planners. Its output carries the manifest contract and
never calculates cost. Variables are snapshotted with JSON wire semantics;
paginated inputs require representative noninitial parameters. The CLI parses
the two bounded artifacts and reports the shared checker results. It does not
load a schema project, connect to a database or execute application resolvers.

The checker covers GraphQL document admission, not generated operation
compilation or execution. A passing cost check cannot establish page-size
semantics, authorization, valid continuation tokens, protocol negotiation,
response limits or SQL latency. Missing-variable/validation failures have
unknown cost rather than a fabricated zero. Documentation and output must keep
these boundaries clear. See the [usage workflow](GUIDE.md#application-document-checks).

The focused Go tests compare server refusals and profile round-trips. SDK tests
compare actual runtime requests for each mode. `TestFreshGeneratedDocumentChecks`
uses a fresh generated bundle and manifest, gql.tada documents, the real SDK
helper and CLI; computed/page resolver sentinels must never run. The existing
generated-consumer harness owns its disposable SQLite fixture. This test is
registered with the existing `writer4-client` tier alongside the three HTTP
client acceptances; no second verification path is introduced.

<a id="bundle-startup"></a>

## Generated bundle preparation

`golem.SchemaBundle` owns separate active and historical preparation slots.
Generated registries retain one bundle instance through `sync.OnceValue`.
`internal/policy/schema` memoizes common bundle admission and lazy runtime
registry construction for that instance and owns the typed prepared metadata.
There is no process-global schema cache; preparation is retained only while
its bundle is reachable.

The runtime bridge carries opaque preparation across the package boundary.
The schema owner checks the exact bundle instance and admission mode before
accepting that value. A claimed generation digest cannot establish this
identity. Cross-bundle, wrong-type and typed-nil substitutions fail closed.
The bridge is runtime infrastructure, not an application initialization API.

The immutable runtime registry and operation-argument registry are lazy facets.
Metadata-only GraphQL bundles may omit provider documents; requesting the full
runtime registry still validates the complete provider inventory. Argument
validation remains deferred until a consumer requests that facet. Compilation
and operation accessors return owned copies; mutable compiler IR never escapes
the preparation as shared application state.

Each Open still validates its own bindings and configuration, verifies its
provider and database, and reads the durable data incarnation. Actor policies,
callbacks, page keys, database handles and results are not part of preparation.
Selected physical-schema decoding and reviewed migration-manifest validation
also remain separate startup costs; this does not make the entire Open free.
Existing generated sources remain functional, but must be regenerated to retain
a bundle instance and obtain the startup reuse.

Migration comparison uses `compiler/ir.MigrationModelFingerprint`: every
non-enum part of ModelIR remains authoritative, while enum definitions are
included only when a stored scalar or scalar-list element references them.
Full ModelIR and ContractIR fingerprints and their canonical formats are
unchanged. This replaces the requirement to create a storage migration for an
enum used only by GraphQL input/output types.

When the active full model differs from a storage-equivalent reviewed head,
generation embeds that head's original canonical snapshot alongside the
migration manifest. The opaque migration-document binding covers both payloads
and their provider/generation identity. The shared IR verifier establishes the
snapshot's original full fingerprint before comparing storage meaning. Prepared
metadata retains that verified fingerprint once per bundle; startup still
checks it against the immutable manifest head and verifies the live ledger.
Existing bundles retain their exact full-fingerprint path. No mapping between
unverified hashes is accepted, and no reviewed snapshot is rewritten.

Data corrections preserve the reviewed before/after model bytes and full
fingerprints even when the current generated contract has output-only changes.
Required-column backfill approval remains owned by the migration workflow:
target-field operations and checks referencing only that new field are reviewed
with the companion. This does not reclassify unrelated `addCheck` operations or
relax the one-column, one-provider restriction.

<a id="verification"></a>

## Verification

Run commands from the repository root unless a command explicitly says otherwise.
Install only the workspaces needed for the change. Avoid concurrent builds on a
developer machine; a focused Go invocation can use `GOMAXPROCS=2 go test -p=1`.

```sh
make help
scripts/verify.sh list
scripts/verify.sh format
```

The normal Go verification tiers are `format`, `vet`, `gate`, `database-free`,
`cli-and-harness`, `database-bound`, the three `oracle-*` tiers and `race`.
`make gate` checks generated drift/byte identity; `make verify` runs the complete
suite and requires the configured PostgreSQL services. `make release-check` adds
the pinned vulnerability scan. These broad gates can compile generated consumers
and start owned fixtures; do not describe a focused run as the full suite.

Go documentation tests in `go/cmd/golem/quickstart_documentation_test.go` extract
individual `<!-- chapter:name -->` sections from `docs/GUIDE.md`. Keep the matching
end markers and runnable file names when editing the quickstart, application,
queue, full-text, semantic and render chapters. Tests migrate, generate, compile
and run those examples; queue also has a PostgreSQL acceptance. Chapters are
isolated because several examples intentionally use the same `notes/` file names.

The formatting step also checks that the guide's declared Go release matches its
installation command and the root README. Change these together for a release.
The nine package READMEs are intentionally short npm entry points; keep detailed
behavior in the guide and use package READMEs for installation and navigation.

`scripts/verify.sh compatibility` reruns the pinned-source consumers with the
same private PostgreSQL fixture owner as `database-bound`. Run
`scripts/verify.sh cache-compatibility` first. This explicit network step prepares
the complete root module graph and the pinned consumers in disposable modules,
then verifies that the root graph is readable offline. CI calls this same owner;
the compatibility test commands remain offline. Set `PG_BINDIR`
when `pg_config` points to client-only tools. CI keeps its PostgreSQL 17 service
profiles and explicitly uses PostgreSQL 18 for the private cluster. The verifier
prints the selected server version before creating that cluster.

The complete staged policy read/write consumer has a five-minute child budget;
other generated consumers retain two minutes. The generated-execution owner
resolves this duration once and derives an outer watchdog with one minute for
child failure output. Successful runs retain child output and elapsed time so a
provider slowdown remains visible. Each child line is labeled to distinguish its
test records from the outer verifier's required tests. The policy fixture reports
PostgreSQL JIT availability/settings and analyzed-table counts without changing planner
settings or running ANALYZE. CI PostgreSQL 18 completion must establish the
appropriate budget; local PostgreSQL 17 timing alone is insufficient evidence.

For the browser client, install with `npm --prefix client ci --strict-peer-deps`,
then use the workspace build, type-check and test scripts in `client/package.json`.
The shared development tools require Node 22.22.2, 24.15 or later in those major
lines, or Node 26 and later. Public SDKs retain Node >=20.19 with GraphQL 16.
TypeScript 6.0.3 remains the selected compiler. The current GraphQL language
plugin accepts TypeScript 5 and 6, but its TypeScript 7 range starts at
7.1.0-0; stable 7.0.2 is outside that range. gql.tada 1.11.6 declares TypeScript
6 support, but npm 11.16.0's strict resolver selects an incompatible automatic
TypeScript 7 peer for that graph. The lockfile retains the working gql.tada
1.11.5 graph. Accept an update only when the complete workspace resolves and
installs with strict peer checks.
For the Prisma backend, use `make ts-install`, `make ts-build` and `make ts-test`.
These are independent workspaces; a client-only change does not require rebuilding
the Prisma backend.

Custom GraphQL scalars use gqlgen's function-backed
`github.com/99designs/gqlgen/graphql.Any` model. Upstream resolves this name through
`MarshalAny` and `UnmarshalAny`; the absence of an `Any` type is not a generation
defect. Replacing it with bare `any` can omit those codecs. Exercise nested scalar
inputs with `TestCustomScalarExecutableGeneration`, the complete CLI lifecycle
with `TestCustomScalarInspectCheckAndDoctor`, and actual wire values with
`TestFreshGeneratedGQLGenHTTPExactScalarAndRenamedEnumContract`.

Compare generated content hashes as well as `GenerationDigest` when updating
gqlgen. The digest identifies schema, provider, generator and artifact inventory;
it excludes artifact bytes. Executable output can change while the generation
digest stays the same. Do not bump unrelated ABIs to manufacture a digest change.

Generated bytes do not depend on the Go release that generates them, within the
supported Go 1.26 and Go 1.27 series. `internal/tooling/gotoolchain` is the only
owner of which go command the tooling starts: the release linked into the
binary, `runtime.Version()`, because the linked `go/types` and
`golang.org/x/tools` packages must read what that same release's `go list`
writes. On first use it runs one lookup,
`GOTOOLCHAIN=<linked release> GOPROXY=off go env GOROOT`, with the `go` in
`PATH`: the go command answers with its own GOROOT when it is that release and
otherwise with an installed copy's, and `GOPROXY=off` makes a download
impossible. The same lookup reports `GOVERSION`; a go command that answers for
another release, such as one older than Go 1.21 or a wrapper of a fixed
release, is an error. A missing toolchain or a release outside the supported series is an
error, never a fallback to the `go` in `PATH`. A version string that is not a release, such as `go1.26.3 X:exp`, is an
error too. It then pins the process once: that GOROOT, its `bin` directory first
in `PATH`, and `GOTOOLCHAIN=local`. The pin is process-wide because
`packages.Load` and gqlgen's own package loads only look `go` up in `PATH`.
Tooling starts go commands with `gotoolchain.Command`, which runs
`<GOROOT>/bin/go` by path, runs them with `gotoolchain.Output`, whose error
carries the go command's standard error, and loads packages with the
environment from `gotoolchain.PinnedEnvironment`; neither `exec.Command` with `go` nor a
hand-built environment belongs in `internal/tooling`. Every `Env` field and
`environment` parameter in the tooling holds overrides in `NAME=value` form
applied over the process environment; only those two functions produce a
complete environment, with the pin last.

gqlgen prints a custom scalar's Go type from export data, and Go releases
disagree on whether an empty interface inside a composite type is spelled `any`
or `interface{}`. `spellEmptyInterfaceAsAny` rewrites the type expressions of
every gqlgen output file to `any` from their syntax tree positions and reformats
the file. It never replaces text, because the schema is inlined in the same file
as a string literal. This is unrelated to the `graphql.Any` model above.

gqlgen type-checks its bind packages, `gqlgen/graphql` and the framework's
`graphql`, in a private module. `resolvePrivateGQLGenModule` lists those
packages in the consumer with the flags of the prospective type-check
(`gomodfile.IsolatedBuildFlags`), requires every module the consumer selects for
them with the consumer's replacements, and writes beside it the checksums
`gomodfile.Sums` reports the consumer already trusts: its `go.sum`, or in a
workspace the `go.sum` of every used module and the `go.work.sum`. The private
module's `go` line is the linked release's language version. Its go commands,
the load check and gqlgen's own loads, use the request's environment overrides
with `GOWORK=off` and the request's `GOFLAGS` minus `-mod` and `-modfile`, plus
`-mod=mod`. Those `GOFLAGS` are the ones `go env GOFLAGS` reports under the
request's overrides, so flags saved with `go env -w` are kept too. A consumer
whose own build is complete
therefore generates offline. A fresh application that has not yet recorded
gqlgen's checksums resolves them online into the throwaway module file, as the
prospective type-check already does; its `go.mod` and `go.sum` are not written.
`verifyPrivateModuleLoads` loads the bind packages before gqlgen runs, so a
module that cannot load fails with the go command's text instead of gqlgen's
`unable to find type`.

`scripts/verify.sh generation-identity` builds the CLI, checks both examples
against their checked-in generated files, builds a second CLI with the
`go.mod` toolchain release and checks the social example with it while the `go`
in `PATH` is the job's own, and runs the generated fixture tests,
the toolchain owner's tests and the GraphQL code generation tests. CI runs it
under Go 1.27.x as an additional leg of the Go matrix, where that second check
runs a Go 1.26 CLI with Go 1.27 first in `PATH`; every other leg uses the
`go.mod` toolchain. `TestCustomScalarListExecutableBytesAreTheSameUnderEverySupportedGoRelease`
pins the digests of an executable with list-of-custom-scalar fields and
arguments. Take new digests from the `go.mod` toolchain when gqlgen changes, and
expect the Go 1.27 leg to reproduce them.

`migration apply`, `doctor` and queue storage commands share the CLI's SQLite
profile parser and public provider opener. The default is `local`; `network`
selects rollback journaling and `network-wal` selects exclusive WAL. Doctor
retains its existing-file DSN guard, and queue inspection retains its raw
read-only connection rather than running public-opener maintenance. Profile
arguments are validated before module recovery or database access. Exercise the
actual CLI lifecycle with `TestSQLiteProfilesMigrationAndDoctor`, including
journal/locking state, repeated application and refusal of a competing handle.
These local-file checks establish profile behavior, not NAS performance.

Before the first local `scripts/verify.sh database-bound` or
`scripts/verify.sh oracle-failure-and-event` run, explicitly cache the pinned
Core NATS image with `scripts/verify.sh cache-nats`. The cache action uses the
image declared in the verifier; it does not start a container. It requires an
available local Unix Docker socket. Set `DOCKER_HOST=unix:///absolute/socket/path`
when that socket is not `/var/run/docker.sock`; remote endpoints are refused.

Ordinary verification does not fetch or inspect images in the shell. Its Go
fixtures inspect the exact cached image through a 15-second Docker command
bound and fail required gates when the image or daemon is unavailable. The
explicit cache action can wait on the daemon or network; cancel it if the local
daemon stalls. CI runs it as a separate prerequisite with a five-minute step
deadline, before either NATS-dependent verification tier. It is not an additional
verification matrix tier. PostgreSQL prerequisites and private cluster ownership
remain unchanged.

The database tier first runs the ordinary V3 suite, then a scoped V4 compiler
overlay for the named history/policy-fact runtime tests and four generated
consumers covering authorization equivalence and bound scope/fact templates.
These template consumers require historical route evidence and run in the
mandatory V4 pass. The existing client CI job separately runs
`scripts/verify.sh writer4-client` after installing and checking the locked
client packages. This starts fresh generated applications for continuation,
custom invalidation, and browser recovery after restore on their declared
providers. These required passes reject missing or skipped tests, including
skipped subtests; the checked-in writer default remains V3.

For focused local verification, `scripts/verify.sh writer4-database` runs the
staged database acceptances without repeating the ordinary database tier.
Both explicit writer actions use the existing private PostgreSQL owner. The
client action also requires Node and the installed client dependencies.
Existing Go flags are preserved; an existing compiler overlay is refused rather
than silently replaced. Temporary overlay files are removed on exit.

The staged runtime pass uses temporary stubs for the external test package
when it contains no selected tests, `TestMain`, or `init` functions. This avoids
compiling unrelated generated-application tests for the internal selection;
the ordinary V3 suite still runs them. Finding any of those declarations keeps
the entire external package, including its helpers. The runtime package import
path, required-test inventory, and generated-application checks stay intact.


<a id="releasing"></a>

## Release procedure

Release namespaces are independent: `go/vX.Y.Z` is the core Go module,
`client/vX.Y.Z` is the browser client, and plain `vX.Y.Z` belongs to the
Prisma/NestJS packages. A tag in one namespace does not release the others.
Starting with the 0.10 module layout, coordinated Go releases also require
`go/provider/sqlite/vX.Y.Z`, `go/provider/postgresql/vX.Y.Z`,
`go/internal/tooling/vX.Y.Z` and `go/cmd/golem/vX.Y.Z` at the same tested commit.
The private integration module is repository verification tooling and is not
an application dependency. The CLI retains both providers. All Go release
namespaces are excluded from the Prisma publisher.

- **PR.** CI verifies GitHub's merge checkout against the event's head and base
  and requires the checkout to have the same tree as the PR head. CI runs
  the affected suites using the diff between that candidate and its base.
  Release-only changes run the PR checks for the proof and release script. A new run cancels an older
  in-progress run for the same PR.
- **Merge.** The `main` ruleset requires a PR, a passing `PR verification` check
  from GitHub Actions, an up-to-date base, and a squash merge. When the base
  advances, update the PR and wait for its checks before merging.
- **Main.** `Go vulncheck` scans the exact signed squash commit for the Go tag
  rule. The PR supplies the test results. Wait for the scan before tagging.
- **Go tag.** Push the four sibling tags in batches of at most three, then push
  the core tag separately. GitHub suppresses push workflows for more than
  three tags in one push. The core tag starts the release checks, which confirm
  all five tags resolve to the checked main commit, verify the public modules
  and checksums, and smoke-test a clean install of the published CLI. If the
  modules have not reached the proxy by the end of the retry, rerun the tag
  workflow once they are available. Announce the release after the tag workflow
  passes and every module is available.

- **Client tag.** Push `client/vX.Y.Z` at a signed commit on `main`. The client
  publisher builds and publishes the matching browser packages to npm in
  dependency order. The PR supplies the client tests and audit.

Scheduled vulnerability scans still run independently. Use a manual CI run
when you need to run the full suites on demand.

1. Update the appropriate package/lockfile versions and guide requirements.
   For Go, use matching CLI/library builds and state any generated-contract,
   migration, outbox, queue-storage or rollback boundary in the upgrade chapter.
2. Run the checks required by that surface. Go releases use the PR, main, and tag
   checks above. Client releases require both workspace builds, type checks
   and tests. Check packed declarations against the minimum supported TanStack
   versions with compatible React and TypeScript peers, strict peer resolution
   and full declaration checking. Preserve signing and repository protections.
3. Review the diff and release-check results. Never move an already-published
   tag to include a later documentation change; use a follow-up commit.
4. Check the corresponding GitHub workflow, Go module resolution and/or npm
   package versions and distribution tags. Workflow definitions in
   `.github/workflows/` are the executable release authority.

A server-before-client release can include both version bumps in one PR.
Publish Go first and verify all public Go modules and the installed CLI.
Then push the client tag at the tested commit to publish both browser packages.

Current documented releases are Go 0.12.0 and browser client 0.3.8. The Go release
uses the Go 1.26.12 toolchain. Automatic writers remain V3; staged V4 verification
does not activate V4 in a released application. Dependency evidence uses the
opt-in V5 writer. Keep compatible readers while the outbox or a backup contains
V4 or V5 facts. NAS measurements and production rollout remain unverified.

<a id="system-fields"></a>

## System-owned fields

The former system-fields proposal is implemented. A caller input naming a
`system` field is refused even if a hook would replace its value. Hooks and
system clients can write it through system field handles or `golem.SetCreate`;
`system;immutable` still cannot be rewritten on update. A `readonly` field has
neither create nor set input. Declare `golem.GraphQLHookOwned(...)` when a
required create field is supplied by a hook. Generated declarations execute in
their declared stance; a broader system escape is explicit and observed. Keep
this boundary in the schema and runtime, not in transport-specific checks. See
[field modes](GUIDE.md#application-the-tag-vocabulary) for the current API;
the original decision record remains in Git.

<!-- chapter:row-locks -->
<a id="row-locks"></a>

## Mutation row locks

Internal decision record for maintainers. One current account: correct it in
place when the design changes.

<a id="row-locks-decision"></a>

### Decision

On PostgreSQL every transaction keeps one ordered lock ledger (`Ledger`). Every
row a write reads in order to change it, every foreign-key parent it relies on,
every upsert selector guard and every application lock key is locked through
the ledger, in one total order, before the write's statements run. SQLite runs one writer at a time and takes no
row locks.

<a id="row-locks-why"></a>

### Why

Before go/v0.6.5 each statement locked rows in whatever order its own query
returned them (`SELECT ... FOR UPDATE` in predicate order, cascades in
dependency order, foreign-key checks inside the write). Valid concurrent writes
deadlocked, PostgreSQL detected it only after `deadlock_timeout` (1s), and one
write was aborted with 40P01. Named cases, each with a regression test in
`runtime/postgresql_lock_order_test.go`, `postgresql_parent_lock_test.go`,
`postgresql_lock_upgrade_test.go` and `upsert_guard_order_test.go`:

- two updates linking self-related rows to each other in opposite directions;
- a cascade delete of a parent racing an update that relinked one of its
  children;
- a cascade delete racing a transaction that updated a child and then created
  another;
- two transactions that both reference a parent (KEY SHARE from the foreign
  key) and then both update it (upgrade deadlock);
- an `UpdateMany` racing a link between the same rows;
- a nested upsert racing a root upsert on the same selector.

The cost was not only the abort: every blocked writer waited the full deadlock
timeout behind the victims, so throughput collapsed under contention.

<a id="row-locks-protocol"></a>

### Protocol

1. **Order.** A key is `(model ID, encoded primary identity)`; upsert guards
   (prefix `\x00\x00`) sort first, application lock keys (`\x00\x01`) next,
   and rows (`\x01`) last. `strongestSorted` merges duplicate keys, keeping the
   stronger mode. `plan` decides, from the keys the transaction already holds,
   which keys still need a lock and whether each may wait.
2. **One lock statement shape.** Every row lock is
   `SELECT <columns>, <match>, <ordinal> FROM t WHERE <keys> ORDER BY <ordinal>
   FOR UPDATE` (or `FOR KEY SHARE`, `NOWAIT` where step 3 requires it), one
   statement per run of keys sharing a model, a mode, the wait choice and (for
   a locking read) the reader, chunked to the parameter limit. `WHERE` names only
   primary keys, so every row it finds is locked and returned, and recorded in
   the ledger. A plain `Lock` reads no caller columns and has no predicate.
3. **Never wait out of order.** A key that sorts before the highest key the
   transaction already holds, or an upgrade of a key it holds (KEY SHARE to
   UPDATE), is taken with `NOWAIT`. Lock failure (55P03) is reported as
   `CONFLICT`. Waiting happens only in ledger order, so the waits-for graph has
   no cycle.
4. **Predicate selections: enumerate, then lock and read in one statement**
   (`SelectMatching`). The caller's query enumerates the candidate rows without
   locks. Each candidate the transaction does not already hold is then locked
   by a statement that also returns the caller's columns and evaluates the
   caller's predicate as a column (`<match>`): PostgreSQL re-evaluates both on
   the row version it locked, so the result is the row as locked and whether it
   still matches. Each enumerating statement has its own `Reader` (columns,
   predicate, arguments); the nested set difference enumerates current members
   and each desired target separately, and a row both enumerate is locked by
   the first reader's statement and read again, without waiting, by the
   second's. Rows already held are returned as enumerated: no other
   transaction can have changed them.

   The merged lock-read is used only for a reader proven, from its rendered
   SQL, to read nothing but the target row, and whose own arguments leave room
   in the parameter bound for at least one identity (`Reader.mergeable`). The
   proof is syntactic and closed: after skipping quoted identifiers and
   literals, the columns and predicate may not contain `SELECT`, `FROM`, `JOIN`,
   `TABLE`, `LATERAL` or `VALUES`, and every function call must be a listed
   operator form (`COALESCE`, `CASE`, ...), a `pg_catalog.` function or a type
   cast. Anything else, including a policy or field grant that follows a
   relation (an `EXISTS (SELECT ...)`), takes the fresh-read path: the reader's
   keys are locked with a plain `Lock` in the same ordered round. Once the
   round has taken any lock, every such reader that enumerated rows runs its
   enumeration again as a new statement and keeps the rows the transaction
   holds, including a reader whose rows were all held before the round: any
   lock in the round may have waited, and a grant it depends on may have been
   revoked meanwhile. Why: a statement's subqueries read other tables at the
   snapshot taken when the statement started. If a lock waits, a grant revoked
   by the blocking transaction would be unseen and the write authorized on
   stale data; a new statement after the lock sees it. A merged reader whose
   rows were all held keeps its enumeration: it reads only those rows, and no
   other transaction can change a row this one holds. The parameter fallback keeps
   a selection whose own arguments fill the bound working, as it did before.
5. **Complete selections: enumerate, lock, enumerate again** (`Select`). The
   cascade closure, the root upsert probe and foreign-key parents found through
   a unique key must see every row, including one that started to match after
   enumeration, which a locking read of known keys cannot find. They lock with
   `Lock` and run the enumeration again under the locks.
6. **Foreign-key parents** a write will reference are locked `FOR KEY SHARE`
   (`LockReferences`) before the write, in the same order, so the database's own
   foreign-key check never takes a lock out of order. A parent referenced by
   its primary key is keyed from the written value without a query (mutation
   input is refused when it exceeds the column's declared precision or scale,
   and identity encoding is canonical, so the key equals the row's). A parent
   referenced through another unique key is found by a query, a complete
   selection. A parent the transaction already holds is not locked again.
7. **Upsert guards** are transaction advisory locks ordered before every row: a
   guard is acquired blocking only while the transaction holds no row, and
   otherwise with `pg_try_advisory_xact_lock` (failure is `CONTENTION` →
   `CONFLICT`).
8. **Application lock keys** (`LockKeys` on a transaction, `Session.LockApp`)
   are transaction advisory locks on the two-int4 key formed from the first 64
   bits of SHA-256 of the order string, a key space disjoint from the guards'
   single-bigint keys. Two keys whose digests collide share one advisory lock:
   that can add a wait, or form a cycle that PostgreSQL detects as a deadlock
   and that is reported as `CONFLICT`. The keys of one call are sorted,
   recorded with `Mode=Update`, and taken by `plan`'s rule: blocking with
   `pg_advisory_xact_lock` while nothing held sorts after the key, otherwise
   with `pg_try_advisory_xact_lock` (failure is `CONTENTION` → `CONFLICT`). A
   blocking wait can still deadlock with a wait the ledger does not track, such
   as a unique-index check on a row another transaction inserted; PostgreSQL
   aborts one transaction and the lock call reports `CONFLICT`. SQLite
   validates the keys and takes no lock.
9. **Savepoints.** `Mark` records the ledger length when a savepoint opens;
   `RollbackTo` removes, or restores the previous mode of, every key acquired
   after it, because PostgreSQL releases those locks on rollback to the
   savepoint.

<a id="row-locks-what-a-selection-returns"></a>

### What a selection returns

`SelectMatching` returns the rows this transaction holds `FOR UPDATE` that still
match, each as it was when locked, in enumeration order.

- A row deleted before it was locked is absent: the lock statement does not
  find it. A row changed so it no longer matches is locked but its `<match>`
  column is false, so it is left out. A delete's goal state is already reached;
  an update has nothing to change.
- A row that starts matching after enumeration is not among the keys and is
  not held. This covers `DeleteMany`/`UpdateMany` (root and nested), nested
  relation expansions, and single-target pre-images, on both paths: the merged
  lock-read names only enumerated keys, and the fresh-read path keeps only rows
  the transaction holds. A row that stopped matching is judged on the version
  locked; on the fresh-read path any other table it depends on is read after
  the lock. Including rows that start matching would need
  a second, possibly out-of-order, lock round and could chase concurrent
  inserts without bound.
- The predicate is a column, not part of `WHERE`. In `WHERE`, PostgreSQL would
  lock a row whose new version fails the re-check and not return it, so the
  ledger would not know it holds that lock and could later wait out of order
  while holding it.

`Select` (complete) returns the second enumeration. A row it returns without
holding fails with `ConflictError` (`CONFLICT`): for the cascade closure the
database removes every dependent, so an unlocked one would be deleted without
its event (new dependents can appear only below the first level, under
children not yet locked); for the upsert probe an unseen row would collide with
the create branch. The one exception is a `FOR KEY SHARE` parent key that the
first enumeration requested and that was missing when locked: it is admitted,
and a missing parent is reported by the foreign key itself. A parent key the
second enumeration finds that the first did not (another row took the unique
value) is a `CONFLICT`, since the foreign-key check would lock it out of order.

So a single target that vanished or stopped matching is `NOT_FOUND`, a batch
changes exactly the rows it holds, and the count, hooks, events and cascade
facts are built from those rows. Tests: `runtime/row_lock_ledger_test.go`,
`runtime/row_lock_batch_rule_test.go` (injected through `WithEnumeratedFault`).

<a id="row-locks-under-isolationserializable"></a>

### Under `Isolation(Serializable)`

Everything above assumes READ COMMITTED, the default, where every statement
takes a new snapshot. A transaction opened with
`golem.Isolation(golem.Serializable)` begins with `sql.LevelSerializable` and
keeps one snapshot for its whole life. The ordering rules (steps 1 to 3 and 6
to 9) are unchanged: locks are still taken in ledger order, so the waits-for
graph stays acyclic, and serializable checking adds aborts, not waits. Two
rules of step 4 and of the section above change:

- **Authorization is judged at the transaction snapshot.** The fresh-read
  statement still runs after the lock round, but it reads the snapshot the
  transaction began with, not a fresh one, so a grant revoked by a transaction
  that committed after this one started is not seen. PostgreSQL tracks
  read-write dependencies only between SERIALIZABLE transactions. When the
  revoking transaction is also Serializable, the write is ordered before the
  revocation in a serial order, or, if no such order exists, one transaction
  fails with 40001, reported as `CONFLICT`. When the revoking transaction runs
  at READ COMMITTED, as every default golem transaction and every standalone
  mutation does, it takes no predicate locks: the revocation is not detected,
  and this transaction commits a write authorized on its snapshot. So
  Serializable protects invariants that every participating writer checks
  under Serializable, such as count-check-insert. It does not make
  authorization fresher; under READ COMMITTED a grant is read after every
  lock wait, and that is the stronger rule for revocation.
- **A concurrently changed row is a `CONFLICT`, not a re-check.** When a lock
  statement reaches a row that another transaction updated or deleted and
  committed after this snapshot, PostgreSQL raises 40001 instead of
  re-evaluating the newer version (EvalPlanQual). The `<match>` column is
  never computed on a newer version, and a row deleted after the snapshot is
  not silently absent: the statement fails and golem reports `CONFLICT`.

40001 and 40P01 are classified as `CONFLICT` wherever they surface: at a write
statement, at a read statement, while flushing the outbox, and at COMMIT.
`golem.RetryConflicts(n)` re-runs the whole callback on `CONFLICT`, at most `n`
attempts in all, each in a fresh transaction with a fresh ledger and mutation
state; after-commit hooks run once, after the attempt that commits. Without it
the callback runs exactly once. SQLite already runs one writer at a time
(`BEGIN IMMEDIATE`), which meets Serializable, so the option sends it no level.
REPEATABLE READ is not offered: it has the per-transaction snapshot without the
serializable check, so it could write on a stale grant without an abort even
when every other writer is Serializable, and it does not stop count-check-insert.

Serializable aborts can be false positives. PostgreSQL records what a
serializable transaction read as predicate locks on btree index pages, and
promotes them to relation locks when there are many, so an insert into a page
another serializable transaction read conflicts with it even when the rows are
unrelated. Every golem write also inserts into shared system tables (the event
outbox and delivery rows, and queue jobs when it enqueues), whose indexes
concentrate inserts on the same rightmost pages, and any serializable read of
those tables, or of a hot application index, widens the shared surface. Two
serializable transactions that touch unrelated application rows can therefore
form a read-write cycle through shared pages, and one fails with 40001,
reported as `CONFLICT`. This is inherent to SSI, not a golem fault; callers
that use Serializable should pass `RetryConflicts`.
Tests: `runtime/postgresql_serializable_test.go`,
`runtime/transaction_option_test.go`.

<a id="row-locks-cost"></a>

### Cost

Beyond its enumeration, a merged predicate selection costs one statement; a
fresh-read predicate selection (a policy, grant or predicate that reads another
table, or arguments that fill the parameter bound) and a complete selection
cost two. A single-row update with a single-table policy is 6 statements inside
its transaction; with a relation policy it is 7, as in go/v0.6.6. The counts
are pinned by the PostgreSQL observation oracles (`internal/integration/p8oracle/mutation`,
`internal/integration/p8oracle/load`, single-table policies), by
`runtime/mutation_cascade_cost_test.go`, and, for the fresh-read path, by
`runtime/row_lock_fresh_read_test.go`.

<a id="row-locks-rejected-keep-predicate-order-locks-and-map-40p01-to-conflict"></a>

### Rejected: keep predicate-order locks and map 40P01 to `CONFLICT`

Measured with the contention harness (32 workers, mixed writes on PostgreSQL
17, 20s runs):

| hot rows | v0.6.4 (40P01 → CONFLICT) | ledger |
|---|---|---|
| 10 | 45 ops/s, success p99 9.1s | 1046 ops/s, success p99 299ms |
| 50 | 191 ops/s, success p99 3.4s | 1409 ops/s, success p99 67ms |

Lowering `deadlock_timeout` to 100ms only shortens the stall: 341 ops/s at 10
hot rows, still about 3x worse than the ledger, and it is a server setting
golem cannot own. Uncontended, the ledger as first shipped (go/v0.6.5) cost
about +0.4ms per write (two extra statements: lock and re-read) and about 20%
single-writer throughput (528 → 423 updates/s). Merging the lock and the
re-read (go/v0.6.7) leaves one extra statement per predicate selection whose
reads stay on the target row: a single-row update under a single-table policy
is 6 statements inside its transaction (v0.6.4: 5, v0.6.5: 7), and in alternating runs single-writer update latency fell by about 0.8ms
(p50) with about 12% more updates/s.

<a id="row-locks-known-trade-off"></a>

### Known trade-off

An application transaction that writes rows in an order other than the ledger
order does not wait: it fails fast with `CONFLICT` when another transaction
holds an earlier key. Writers that touch shared rows in a consistent order, or
retry on `CONFLICT`, are unaffected. The GUIDE says this in user terms.

<a id="row-locks-known-gap"></a>

### Known gap

A row whose primary key another transaction changes, and commits, while a lock
statement waits for it is locked but not returned: PostgreSQL re-checks
`WHERE <keys>` on the new version, which no longer matches. The ledger does not
record that lock, so a later wait in the same transaction can be out of order.
Single updates may change a primary key; batch updates may not. Present since
go/v0.6.5, unchanged by the merged lock-read.

The merged lock-read evaluates the target row's own columns on the version it
locked, but a statement cannot see other tables after its start. That is why a
reader that reads any other table, or that cannot be proven not to, uses the
fresh-read path; the price is the second statement go/v0.6.6 paid.
<a id="row-locks-nullable-unique-values"></a>

### Nullable unique values

Scalar identity verification requires complete before/after projections, including
the primary key and all unique-key fields when an identity may change. A present
SQL NULL in a nullable unique field is a complete projected value. The shared
row decoder enforces schema nullability before the verifier receives a result;
primary and other required fields still reject NULL. Keep missing-field checks
separate from nullability rather than imposing another non-NULL policy on the
flattened identity projection.

`TestNullableUniqueScalarUpdatesAcrossProviders` exercises nullable transitions,
unrelated composite uniques, real conflicts and transaction rollback.
`TestFreshGeneratedNullableUniqueGraphQLUpdates` covers the generated HTTP path.
The batch renderer retains its separate restriction on authoring identity fields.
<!-- /chapter:row-locks -->

<!-- chapter:continuations -->
<a id="continuations"></a>

## Continuation envelopes

This package owns the private authenticated envelope used by custom page
execution. It does not authorize data, serialize application arguments, store
rank snapshots, or establish that an application ordering is immutable.
It does not install a pageable operation or expose a public token-signing API.

Registered `PageQuery` execution is owned by `runtime.DispatchCallerPage`.
Application startup requires the exact generated page-resolver inventory and
an explicit `Pages` configuration for schemas declaring pages. This table is
separate from custom mutation/transaction registrations and cannot carry
`Within` grants. The scope callback receives the admitted actor snapshot; the
dispatcher pins that actor in context before scope derivation or resolution.

`custom.PrepareCanonical` bounds declared types and incoming values before
ordinary preparation validates or clones them. The dispatcher binds effective
take plus ordinary arguments, excluding only `after`, and passes the same owned
prepared values to the generated resolver decoder. The resolver receives a
typed `PageRequest` and returns a `PageBatch`, which contains candidate
consumption and private checkpoint bytes rather than a signed token.
Ordinary custom execution also selects this bounded preparation automatically
for registered page declarations; native embeddings cannot reach an unbounded
copy step merely by bypassing the HTTP compiler.

The immutable batch constructor bounds its own copying too. Oversized item
lists/checkpoints retain at most one element/byte beyond the shared protocol
ceiling as an invalid witness. Every such witness exceeds all legal declaration
limits and is rejected before a response can be served. These ceilings have one
Go owner in `internal/pagecontract`, shared by declaration validation, batch
construction and continuation admission; request-specific take remains tighter.

The GraphQL adapter normalizes within the admitted item bound, applies ordinary
caller hydration and DTO row gates, drops unreadable direct-model page items,
and encodes once with a nullable continuation placeholder. Only successful
encoding without field failures can finalize a token. The selection owner then
fills selected `next` aliases in the encoded page. A denied candidate still
advances the private traversal; hydration and encoding failures issue no token.
Hydration matches candidates through a separately validated primary-key
correlation, so private identity cells do not become public filters or selected
fields. Typed before-read hooks retain that correlation through their public
option roundtrip; hook-authored filters and lookup windows still pass normal
authorization and bound checks.

`Bind` hashes length-framed canonical operation inputs: contract, registered
operation identity, ranking revision, data incarnation, arguments and the
admitted actor's durable audience/profile/revision. The operation owner supplies
those canonical bytes. Process-local caller counters and policy-cache keys are
not durable audience identities. A changed data incarnation invalidates tokens
issued before restoration even when the schema and encryption keys survive.

`Begin` fixes the chain's absolute deadline. `Resume` authenticates that scope
and the complete envelope before trusting its private position or candidate
count. `Advance` retains the original deadline and requires positive bounded
candidate consumption and different, nonempty state. Retryable replay is
intentional; each request must still authorize its items. Candidate consumption
includes denied/deleted candidates and is independent of emitted item count.
An empty page can therefore have a continuation. Terminal pages do not mint a
token.

The page dispatcher must enforce its own tighter operation limits and ordering
contract. An opaque position plus an increasing consumption counter cannot
prove an arbitrary keyset advanced. A ranked snapshot needs an immutable order,
a deterministic tie breaker, a validated ordinal and storage whose lifetime is
at least the chain deadline. Keyset traversal needs an immutable ordering and
defined population boundary. Neither may silently regenerate a changed order
when a token is resumed.

AES-256-GCM uses the standard library's random-nonce implementation. Version,
key identifier and scope digest are authenticated additional data. Private
state is encrypted, so hidden candidate identifiers are not disclosed by base64
decoding. The fixed ceilings are 2 KiB state, 8 KiB encoded token, 10,000 consumed
candidates per advancement and eight keys. The deployment explicitly supplies
a whole-second absolute lifetime of at most 24 hours; there is no generated
startup key or default lifetime.

All serving processes must share the configured keyring. Constructing a new
codec with a new active key and retained retiring keys rotates issuance; removing
a retiring key revokes its tokens. Retain decrypt keys through their maximum
token lifetime and rotate before 2^32 encryptions across every instance sharing
the key. A restarted process with the same configuration can resume tokens.
Reducing the configured maximum lifetime also rejects existing envelopes whose
original lifetime exceeds the new maximum. Configuration material is copied
into immutable cipher state.
<!-- /chapter:continuations -->

<a id="ordinary-subscription-dependencies"></a>

## Ordinary subscription dependencies

The subscription planner keeps each relation path when grouping ordinary
dependency watches by model. Policy observation projects necessary root policy
and filter conditions through the path's correlation keys. It accepts portable
UUID and integer correlations and projects a positive to-one predicate through
the matching hop. An unproven path keeps the model watch conservative. Named
facts use their own historical authority and routing.

The runtime skips an otherwise needed resync only when the applicable committed
fact images exclude every path. It uses the recorded before-image, after
identity, and V5 private after keys. Mutation planning requests these keys
for scalar, batch and nested writes. External CDC can provide them from the
source change image and replays use the stored fact format. A live row read
with a matching version is insufficient because an external write can change
the key before CDC assigns a new row version. Before applying an exclusion the
runtime revalidates the subscription's bound policy and hook observation.
Invalidation and existing errors still terminate streams through the runtime.

The optional Go read-after-ready contract captures its cutoff after all
sources attach. Each member shares its stream's cutoff, and candidates arriving
during admission wait in a bounded list of transaction markers. Other stream
failures bypass that list. Ordinary dependency resyncs can be suppressed for a
visible commit only after fresh policy and hook authority agree. The user guide
describes the fresh read that establishes the application's baseline.

The producer attaches a private app-instance identity and a transaction marker
at outbox flush. PostgreSQL uses the top-level transaction ID and the
admission snapshot's active transaction list. SQLite reserves a slot in the
existing transactional counter, so allocating a marker can leave a gap in
public row versions. A missing, foreign, or oversized visibility proof preserves
recovery. V5 lives within the existing outbox columns and outer event envelope.
Its writer is opt-in. The reader validates V5 against its exact producer
generation and preserves V3 and V4 decoding. Historical authority remains owned
by the V4 policy history path.

<!-- chapter:fact-authority -->
<a id="fact-authority"></a>

## Policy fact authority

The internals below include the staged V4 path. Go 0.9.0 ships V3/V4 readers with automatic V3 writing; named-fact runtime admission and V4 writer activation remain deferred.

Named facts inspect physical relationships without granting access to the
related rows. Their observation contract permits conservative source
invalidation, so an author must explicitly authorize the domain in which that
activity may be disclosed.

One immutable `ir.FactScope` belongs to the whole fact-owning policy. Every
resolved fact retains this same scope identity. Effective row and selected-field
conditions intersect the scope **after** ordered rule resolution, for every
caller action. In particular, negative facts, denials and unconditional
fallback grants cannot escape the domain. Raw fact-reference resolution retains
ordinary Boolean meaning; it does not inject a scope underneath negation.

The first release requires configured subscriptions for the owner and every
scope/body participant, including unused definitions. Policy activation checks
this inventory before query or write grants become available, rather than
waiting for a stream to open. Target read grants remain independent: a subscribed
physical dependency may still be unreadable to that caller.

Fact declaration freezing retains authored logical branches until binding;
`true OR relationship` cannot erase an inline participant before observation
admission checks it. Compiled templates independently retain their complete
static inventory through parameter normalization. Template matching compares
normalized copies and returns the authored condition, so additional dead
participants cannot disappear during equivalence checking either. Both use
the ordinary predicate freezer and evaluator; ordinary caller predicate
normalization and the later policy truth normalization keep their existing
semantics.

The shared `policy/capture` validator checks every authored definition against
the registered scope/body projections before normalization, including unused
definitions and dead branches. References retain their complete physical
prefix when coverage is checked. Admission has one aggregate work budget;
delivery reuses the same static checks under its matcher budget and cancellation.
Registered model coverage is distinct from a row's presence as a graph root:
additional captured scalar scopes still use their exact historical row proof.

Scopes support scalar predicates, Boolean composition, explicit constants and
positive correlated `Is`/`Some` witnesses in the predicate IR. Actor grant keys
come from the authoritative actor snapshot;
they are not a cache of current fact truth. An explicit `true` scope authorizes
conservative activity observation throughout the root domain. A missing scope
is invalid. Related authority gates retain a distinct physical boundary during
normalization, query planning and mutation final verification. Negative
relationship predicates remain data/rule truth inside a positive authority
cover; a historical authority claim must not depend on proving absence.

Ordinary runtime admission rejects every named-fact declaration with a
route-evidence error, including scalar, unused and operation-only definitions.
A local body can still be observed through a relationship, so its syntax cannot
establish a safe reader-only exemption. Internal historical admission/planning
accepts facts under the captured writer contract; related scopes also require
registered bindings. Runtime selects this mode only when the actual binary
writer and registered capture inventory both require history. The default
reader-release binary writes V3 and does not activate named-fact policies.

Observation has two separate questions:

- **Authority:** the exact policy scope plus the source route established by
  captured correlation keys.
- **Relevance:** conservative Boolean bounds on whether a dependency could
  affect the source. Unknown relevance may widen work inside the domain; it
  must never widen authority.

Missing data-witness fields therefore retain a scoped route for conservative
recovery. Missing fields in a historical scope remain an error. A negative
relationship quantifier may invert data relevance; it never inverts authority.

The policy scope is applied once when entering a fact region. A nested fact
reference beneath a self-relation still belongs to the original policy root;
it must not rebind that scope to the related row. A related fact-owning row is
also observed independently. Historical planning walks scope relationships
separately from data relationships, with a constant scope-only body and no
unused data-template prerequisite. Scope, data and owner-row roles retain
distinct path identities. Shared scope walks deduplicate only within the same
exact bound scope and ordinary source occurrence, so concurrent loss of data
truth cannot hide a domain change.

A stream keeps its initial observation graph, not an initial Caller execution.
Before a dependency notice can invalidate a fact-owning stream, the runtime
resolves the principal again and fingerprints the current expanded row,
caller/hook filters and complete selected-field masks. Ordinary readable
members and physical members share this freshness boundary. A changed contract
ends the stream with a generic resync, without attributing the signal to hidden
activity. Reopening builds a new graph. Configured periodic revalidation uses
the same comparison, including policies whose fact definitions are unused.
Newly broadened graphs still need reopening, periodic revalidation, expiration
or explicit policy invalidation when no notice reaches the initial graph.

Full selections lift child row policies, selected masks and count policies
through their parent relation, retaining each child's own scope and its local
and ancestor read context. Scope ownership is tracked independently of surviving
fact references. An unused fact-owning child therefore still receives fresh
principal checks and a scope-only historical witness; its unused data bodies do
not become observation dependencies. Lifted questions share the fact expansion
budget, in addition to the observation path limit.

Fresh planning invokes source read-before hooks per dependency notice and per
configured periodic check. This work runs outside the hub lock and follows
both subscriber and hub cancellation. Hooks must tolerate repeated execution;
plan limits and queues bound work, but representative workload measurements
are still required before making latency or capacity claims.

Old and new persisted routes are both needed for deletes and reparenting.
Missing routing or authorization evidence cannot be replaced by a universal
audience. Runtime evidence failures and history compatibility still require
integration acceptance before release. This is not a release claim for the
complete event contract. Historical paths retain every fact-owning scope on
their captured ordinary chain, including positive conjunctive to-one side
witnesses. Each requirement names its exact captured primary identity, complete
scope and occurrence. A non-root captured owner needs present images in both
phases; an explicit root retains its certified absence semantics. Incomplete
evidence remains unknown.

Current scope, ordinary source and local guard probes share one SQL statement.
Each candidate keeps its own conjunction even when probes share execution.
Historical scopes must hold together in the same phase. Generic cleanup may
waive a currently false scope only when this causation certified that scope's
loss; a different scope revoked later cannot borrow the waiver.

Filter and selected-field questions inherit the source row's authority and
ordinary guards. They do not create separate source audiences. Data-fact truth
stays conservatively projected, so a false data fact does not erase authority
or prevent recovery. Identical complete questions reuse one walk. Local data
facts sharing one scope retain their Boolean algebra; conditional or negative
side scope boundaries and distinct-scope alternatives remain explicit coverage
errors. Physical fact/scope traversal never imports target read scopes.

Authority beneath an uncaptured ordinary prefix can move forward only through
matching positive to-one main-path edges. Source and intermediate fact-free
guards remain current; the carried child scope and local guards are certified
at the exact captured cut. An unrecorded source-owned scope or an unrelated
side edge remains unknown. This lets profile- and playlist-owned rows recover
through a recorded Video without treating their ownership as a historical fact.

For example, a copy's before image can name Video V after its last granted
copy is deleted. If another transaction reparents V from Media M1 to M2 before
delivery, joining that old copy with current V invents authority for M2 and
loses the M1 route. Complete same-causation delivery cannot repair this
cross-causation ambiguity.

Generated scope and fact templates now define the actor-independent path and
projection inventory. Bound predicates retain the template and typed argument
provenance; there is no separate author-supplied capture declaration. The
registry fingerprints the complete inventory, including independent authority
branches. Capture is independent of connected subscribers.

The mutation scope owns first-before and final-after row images, including
savepoint rollback. The graph assembler requires a provider-certified snapshot
and explicit complete relationship extents. Outbox ordinals describe declared
graph order, not physical write chronology. Witness reads never become
synthetic updates, and membership truth is never cached.

The staged V4 format stores one private graph anchor and commits it to the
complete ordered causation. Transport carries references rather than the
graph. A consumer recovers and verifies the bounded complete causation from
one database statement, checks exact notice membership and producer schema,
and retains only immutable physical evidence for that notice. A subscriber's
canceled load cannot poison another subscriber's evidence lookup.

Historical conditions use the ordinary policy evaluator with exact producing
descriptors. A missing extent is unknown; partial to-many rows never establish
completeness. A missing to-one extent may be derived only from same-phase
correlation and a declared unique target key, or exact primary-key absence.
Present captured rows and known-absent roots remain different operations.

The V4 consumer discovers owners only in the committed graph. It enumerates
complete recorded sibling routes and certifies the suffix between a stable
cut identity and its exact owner. The current ordinary source prefix stops at
that cut's primary key; it cannot rejoin today's cut-to-owner relationship or
cross another fact-owning policy. A matching suffix is not a historical row
visibility claim or current authorization.

The cut's own ordinary guard is checked now as well as historically. Each
recorded path retains the exact intermediate primary identities; its mutable
ordinary guards become identity-bound current questions. Historical truth and
current guards must belong to that same path. Distinct paths remain alternatives
and cannot borrow each other's successful predicates. Current guards reject
fact-owning boundaries, including sibling branches whose fact nodes disappeared
during Boolean projection.

Current source-prefix, intermediate-guard and explicit owner-scope probes share
one SQL statement per owner. Named-unique and composite cut routes retain the
stable primary identity even when a unique value moves to another row.
Current rule bodies, field masks and fact truth cannot replace the scope fence.
A certified true-to-false scope loss permits generic, unattributed cleanup;
an unchanged historical scope cannot attribute activity after current scope is
revoked. Direct-owner deletion may remove the current source row as well.
An uncaptured source prefix additionally relies on its ordinary source-event
cleanup when that prefix changes; the local SQLite regression verifies this
backstop without disclosing the source to another actor.

Physical dependency delivery always uses the historical handler. Missing
history is refused before any current-target snapshot or live route probe;
there is no V3 physical live-join fallback. Ordinary V3 members keep their
existing judges and dispatch. Historical observation plans refuse `BindChange`
even for a local/empty plan. The default writer remains V3. Controlled
writer-release rehearsals use the native
writer, publisher and subscription factory to verify related-scope gain/loss,
false/unused data facts, actor isolation and delayed data reparenting on SQLite.
The freshly generated six-model Frames kernel fixture also exercises read and
private-write equivalence on SQLite and PostgreSQL, then native hidden-copy
update, deletion and recreation through Media, Video, Episode, WatchProgress
and PlaylistVideo streams. Related filters retain source authority, foreign
rows stay silent, certified losses are unattributed, and delayed reparenting
cannot borrow the new Media's authority. Full application adoption, GraphQL
selection coverage beyond this fixture, remaining route-loss and compatibility
gates are separate release requirements. The same generated application's HTTP
handler checks actor parity and nested progress/playlist ownership. A physical
fact can grant a source row while ordinary `some: {}` still finds no readable
target. Selecting a target model with no read grant retains its ordinary
`FORBIDDEN` / `NOT_GRANTED` refusal.

History finalization has one pre-flush owner after application callbacks and
fact ordering. It uses the existing binding, registry and historical resolver;
it neither opens another transaction nor holds the state mutex across capture
reads. Empty/uncaptured transactions retain V3. A sealed graph is reusable only
while both history and fact epochs match, and a failed required capture cannot
fall back to V3.

The binary's automatic writer format also controls its transaction snapshot
requirement. A V4 writer with registered capture templates selects PostgreSQL
Serializable before beginning any of the six mutation transaction families;
an explicit weaker option is refused before application callbacks. A successful
driver begin is the only issuer of that binding's certificate. Reader-mode V3
and no-template applications retain their previous isolation behavior, including
nil/default driver options. SQLite retains its existing write-transaction
ownership. Driver tests prove requested options and refusal. Disposable
PostgreSQL 17.9 tests additionally check the server isolation level, committed
reparent history, and a real two-connection conflict retry whose replacement
graph uses the fresh attempt's before state. A separate disjoint-write case
reads a complete relation extent while another transaction inserts a member;
the resulting write skew must cause a serialization refusal, and fresh replay
must capture the winner's committed state. Giving a RepeatableRead transaction
a false Serializable certificate makes that regression fail. Broader provider
and deployment gates remain pending.

The same binary writer contract controls producer admission and legacy fact
routing. A V4 writer with capture inventory rejects current `CDCAdapters` at
startup: their changed-row images cannot certify the source transaction's
complete historical relationships. Its physical fact consumers also refuse
retained V3 notices with generic revalidation before decoding images or probing
current routes. They never attribute old activity through today's intermediate
relationships. Ordinary event members, reader-mode V3 and no-template
applications retain their existing compatibility. Activating this contract
requires handling incompatible backlog; it does not reconstruct old evidence.

This explicit authority contract supersedes inference from the upper bound of
the source's data facts and the special repair for shared to-one paths.
<!-- /chapter:fact-authority -->

<!-- chapter:scope-contracts -->
<a id="scope-contracts"></a>

## Static policy templates

The internals below include the staged V4 path. Go 0.9.0 ships V3/V4 readers with automatic V3 writing; named-fact runtime admission and V4 writer activation remain deferred.

`Subscriptions(ScopeTemplate(name, func(args Args) Predicate[Model] { ... }))`
declares one parameterized positive authority expression. The function is
interpreted statically. It contains one return expression using ordinary
predicate constructors, constants, generated field/relation handles and direct
exported argument fields. Application calls, captured values and control flow
are rejected. Argument types are author-owned named structs.

The compiler owns template identity, typed parameter inventory, normalization
and fingerprinting. The fingerprint includes derived capture keys, fields and
correlations. Capture projections are derived from the expression instead of
being authored or persisted separately. Independent existential branches retain
their path occurrences; composite correlation component order remains exact.
Every participating model must enable subscriptions. Unsupported through
relations fail explicitly until complete junction correlation evidence exists.

`FactTemplate(name, scopeName, func(args Args) Predicate[Model] { ... })`
declares a data predicate associated with a scope on the same model. Both
families share parsing, typed parameters, scalar binding and capture projection
owners. Data expressions also admit negation, negative/universal relations,
ordered scalar comparisons and presence tests. Authority expressions retain
their positive relation grammar. JSON/list predicate algebra and implicit
through relations are explicitly unsupported by static templates.

The scope footprint describes authority paths, not arbitrary data-fact paths.
For example, an unrestricted owner scope has no relation footprint even when
its readiness facts inspect hidden children. Complete producer inventory must
also come from static fact templates whose generated bindings are the actual
fact bodies, associated with the policy's one scope binding. Fact fingerprints
include that authority contract. Body projection retains paths in dead branches
and distinguishes repeated relation occurrences. Capture must derive the union
of authority and body footprints, including complete empty extents for negative
questions. Neither fake dead branches in an unrestricted scope nor separately
authored approximate watch predicates establish coverage. Capture activation
must verify registered provenance for every participating physical definition;
inline definitions alone do not prove coverage.

ContractIR v8 carries this metadata and the generated ABI is `p8-go-abi-v8`.
The runtime registry recomputes the contract and exposes immutable copies.
Older generated contracts follow the existing regenerate/drain refusal. A
mixed-version reader/writer and historical-backlog compatibility window remains
a separate acceptance requirement; this version bump does not prove it.

Code generation emits a `<Model>Scopes` namespace. Each method accepts the
author-owned argument type and returns an opaque `golem.BoundFactScope[Model]`
for `rules.BindFactScope(...)`. This value cannot enter caller predicates or
selections. The generated expression uses stable field/relation handles; the
declaration function never executes to construct policy truth.

The matching `<Model>Facts` methods return opaque `golem.BoundFact[Model]`
values. `rules.BindFact(...)` creates a reference owned by that rules builder.
The registry-backed binder verifies the name, template, body, arguments and
exact authority association. The bound value cannot enter caller expressions;
the resulting policy reference follows the existing fact ownership rules.

The public freezer owns exact typed arguments, including empty sets and full
timestamp precision. Frozen policies with template bindings use version 4;
ordinary policies and inline fact scopes retain versions 2 and 3. The runtime
binder checks the template identity, digest, complete parameter inventory and
types, then reconstructs its expression through ordinary scalar binding and
compares normalized executable truth. Attached metadata alone is insufficient.
Scope and fact templates use shared immutable `TemplateArgument` values.
Bound provenance survives policy normalization, fact resolution and authority
gates even when a body becomes constant. Scope provenance also survives when
data definitions are unused.

The registry derives an immutable union of private capture fields across all
registered templates. Scalar SQL projects these fields independently of caller
field grants and public result selections. Batch and cascade images already
contain complete rows. Schemas without templates retain their prior SQL.

Successful write applications feed a transaction-local image journal before
mutation-capable observers or hooks run. Savepoint-owned contributions retain
the first before-image and final after-image, including deletion/recreation;
rolling back a nested write restores the earlier surviving after-image. Known
absence is distinct from an incomplete image. Cascaded changes and actual
model-row version stamps participate; global clock bookkeeping does not.
The journal has a one-MiB scalar payload budget (`policy_history_bytes`) and a
bounded application count. It is cleared on commit or discard.

The private snapshot reader applies the journal to bounded physical equality
queries. Before-state reads remove current matching changed rows and restore
every matching first-before image, including rows whose old correlation no
longer matches current SQL. Final-state reads use final after-images. Missing
fields, changed write epochs and overflow are errors, never empty extents.
Queries use the existing scalar codecs and project only static capture fields;
the overflow row is a sentinel. Scalar payload and graph work are bounded by
`policy_history_bytes` and `policy_history_nodes`. A failed reader cannot be
reused as complete evidence.

Snapshot admission requires an owned captured write transaction. SQLite uses
its held write transaction; PostgreSQL requires an explicitly Serializable
transaction. Default PostgreSQL isolation is refused. These checks do not yet
constitute the full provider/concurrency acceptance matrix.

The registry also retains each template owner's immutable path inventory.
The private graph assembler follows changed images backwards in each phase
to discover affected roots, then walks the declared paths forwards to capture
complete relation extents. Root absence and complete empty extents are explicit;
an unrecorded root or relation remains unknown. Independent predicate branches
share physical rows without filtering their witnesses or multiplying joins.
The ordinary policy evaluator consumes only the condition's finite dependency
tree from this graph. Its work budget includes recursive immutable-record
construction, so deep paths with wide leaves cannot evade the capture bounds.

The shared immutable graph has a canonical version-1 codec. It binds the exact
producer generation, the static capture fingerprint, and an ordered commitment
to the original V3 fact contents and private before-images. V4 facts reference
that graph; only the first fact stores it in a versioned private-evidence
container in the existing outbox. The ordinary V3 row blob remains unchanged
inside that container. The graph and all container overhead count toward the
existing one-MiB combined outbox limit. Sealing rechecks both physical-write and
fact-buffer revisions before staging, and flush refuses later changes.

The publisher validates the whole V4 causation and its unique first-fact graph
before publication. Transport V1 preserves V4 metadata and before-images while
omitting the graph. Model-routed subscribers may never receive the first event,
so consumers must load and validate the graph from the producing outbox; a
missing retained graph cannot become current-state evidence. No new physical
table or independently retained graph is introduced.

Automatic writers still emit V3. The staged V4 acceptance exercises historical consumer lookup, source routing and authority evaluation, including related scopes. This is not public runtime activation: named-fact admission remains deferred in the released writer. No V3 bytes are reinterpreted as historical route evidence.
<!-- /chapter:scope-contracts -->

<!-- chapter:compatibility -->
<a id="compatibility"></a>

## Compatibility procedures

<a id="compatibility-frames-generator-dependency-prerequisite"></a>

### Frames generator dependency prerequisite

`TestGQLGenConsumerMVS` builds the current CLI from source inside a
disposable consumer that pins Frames' gqlgen v0.17.94 and gqlparser v2.5.36.
It inspects a nested DTO/input schema, creates its reviewed initial migration,
generates and checks the application, and compiles every generated package.
The selected generator versions must equal Golem's current module selection
before and after these operations; the lower consumer pins remain unchanged.
Using a CLI built in Golem's own module would miss generator API skew.

This tests the two generator pins under consumer module selection, not Frames'
complete application dependency graph or its production build. Neither Golem's
dependency versions nor Frames' files are changed. The shared subprocess owner
below keeps the check serial and offline; all selected transitive module sources
must already be in the local cache. A cache miss is an incomplete check, not
evidence that generated bindings are incompatible.

The Go CI database tier prepares the unchanged pinned consumer dependencies
before running these offline tests. `scripts/verify.sh cache-compatibility` owns
the shared local/CI preparation, including root graph metadata that a generated
consumer does not necessarily retain after tidy. Its preparation uses disposable
module files; it does not normalize the checked-in fixtures or application
dependencies. First generation is followed by the documented `go mod tidy`
step before checking and compiling the generated application.

<a id="compatibility-shared-session-consumer-prerequisite"></a>

### Shared-session consumer prerequisite

`TestFreshGeneratedLoginCookieAndSessionRevocation` generates an application
and compiles its consumer against the exact unreplaced PondSocket v0.2.9 pin.
The local SQLite acceptance passes: an HTTP custom login mutation sets the
session cookie through real middleware, and the same cookie authenticates HTTP,
Golem subscriptions and PondSocket connections. Revocation prevents further
private-row delivery, closes both sockets within the configured bounds, and
rejects HTTP and socket reconnects. A separate case checks credential expiry.

Golem uses its documented rolling revalidation or explicit credential deadline.
PondSocket requires an application-owned session cancellation callback that
closes the connection; cancellation of the upgrade request is insufficient.
The disposable session validator demonstrates this integration boundary, not
Frames' production credential verification or session-store migration. CI caches
the test-owned consumer pin separately; Golem's module dependencies are unchanged.

<a id="compatibility-released-fact-codec-prerequisite"></a>

### Released fact codec prerequisite

`TestReleasedV088AndCurrentFactCodecCompatibility` exercises the actual
`github.com/eleven-am/golem/go@v0.8.8` fact decoder against the current checkout's
V3 create-fact metadata and a genuinely sealed V4 causation. The released decoder must accept
and preserve V3 bytes and reject V4 specifically as an unsupported format. Its
own constructor/encoder also produces V3 metadata which the current reader must
accept and preserve byte for byte. The current reader must accept both versions
and validate the complete sealed V4 causation.

The helper imports the released `schematest.NewSubscribedGraph`, not a copied
schema or decoder. The current fixture uses `NewPolicyCaptureGraph`, whose
subscribed Post event shape is compatible with the released fixture. A changed
event shape fails this test instead of pretending the old registry understands
it. No prior-release codec source is copied into this directory.

The nested module pins v0.8.8. Its `go.sum` retains the published release's
dependency checksums plus the cached module's checksums. The parent copies the
module to a temporary directory, so Go's module normalization cannot modify
tracked files. Both modules and their dependencies must already be cached.
The subprocess disables downloads, checksum service access, workspace overrides,
private-module proxy bypasses, and toolchain switching. It runs with `-p=1` and
`GOMAXPROCS=1`, a three-minute process deadline, bounded metadata files, and
bounded diagnostic capture. Do not run it concurrently with another build.

From the `go` directory, with a local Go 1.26 toolchain:

```sh
GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off GOPRIVATE= GONOPROXY=none GONOSUMDB=none GOVCS='*:off' GOMAXPROCS=1 GOLEM_REPOSITORY_ROOT="$(cd .. && pwd)" go run ./internal/integration/cmd/coretests test -p=1 -count=1 -timeout=5m ./compatibility -run '^TestReleasedV088AndCurrentFactCodecCompatibility$'
```

The offline acceptance passes locally against cached v0.8.8. It verifies the
create-fact codec boundary, not a complete release matrix. The second reader is the checkout under test. The released go/v0.9.0 dual-reader boundary is described in the [upgrade guide](GUIDE.md#upgrading).

Before later V4 writer activation, deploy and verify the named go/v0.9.0 V3/V4 reader release while automatic writers remain V3. After any V4 commit, the supported rollback target
must retain V4 readers; v0.8.8 is explicitly **not** that target. Historical
schema bundles cannot add a decoder to an old binary. This codec test does not
certify mixed publisher/consumer fleets, writer activation, rollback of a
running deployment, or retention windows. The separate released-backup gate
below covers one explicit archive path. Complete deployed fleet acceptance is separate from this codec fixture. No writer default changes.

<a id="compatibility-writer-activation-and-rollback-rehearsal"></a>

### Writer activation and rollback rehearsal

`TestFreshGeneratedMixedWriterProviderRolloutRollback` generates one application
and compiles two executables from this checkout: a V3 writer with V3/V4 readers,
and the same source with only the automatic writer constant switched to V4.
It verifies pending V3 delivery after upgrade, persisted V4 delivery, and a fresh
V3-writer process draining pending V4 before writing V3 again. All four groups
must reach durable delivered state without changing the generated schema or
database identity. An unused scope declaration enables static capture; ordinary
read policies remain in effect throughout. Named facts are not enabled while
V3 writers coexist.

SQLite uses its supported process-local transport and waits for each application
process to exit before opening the next. That local acceptance passes. PostgreSQL
keeps both subscribers running on real Core NATS and checks deliveries in each
process. That local acceptance also passes with owned PostgreSQL 17.9 and the
exact pinned Core NATS image. Its broker reuses the existing pinned-image and
container-ownership lifecycle.
The database CI tier requires the broker, so missing prerequisites fail the gate.

These executables rehearse writer activation in the current development tree.
They are not two shipped releases or evidence of a deployed rollout. The
automatic writer default remains V3; the named go/v0.9.0 dual-reader release must be deployed and verified
before later writer activation, and v0.8.8 remains an unsupported rollback target
after V4 writes. No NAS or production rollout is certified by this test.

<a id="compatibility-v088-offline-sqlite-backup-prerequisite"></a>

### v0.8.8 offline SQLite backup prerequisite

`TestReleasedV088BackupRestore` runs the actual pinned v0.8.8 generated
`p10operations` application through its released runtime and provider. It creates
and updates rows, leaving three V3 facts and their pending deliveries, plus
pending and leased queue jobs. It closes the sole provider, runs the released
`CheckpointForBackup`, and creates a standalone read-only archive. Its original
Model2, Contract7, Physical3 documents, reviewed history and bounded row evidence
come from that executable; they are not regenerated by the current reader.

The current historical registry verifies Contract7 and Contract8 through
independent frozen vocabulary, normalization and fingerprint owners
(`historical_contract_v7.go` and the `historical_contract_v8*.go` files). Contract9 adds each
relation field's resolved `nestedWrites` level; a Contract8 document has none,
and the frozen v8 owner refuses bytes that carry it. Active applications
require Contract9 and regeneration. Contract formats1–6 and fact codecs
V1/V2 remain retired. Retaining a schema does not add a codec or grant current
hidden-fact scope authority across generations.

The restore test first requires refusal of the old queue layout, then explicitly
upgrades only an extracted copy. Both resume-at-least-once and abandon/resync
must preserve every source job and delivery identity. The test applies a reviewed
Physical3→4 identity migration, publishes with a fresh identity, verifies the
final catalog and exact ledger, and compares model data, facts, versions and
counters with the released archive. Original archive bytes remain unchanged.
A regression that deletes the archived queue is observed to fail before these
checks pass on the normal implementation.

```sh
GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off GOPRIVATE= GONOPROXY=none GONOSUMDB=none GOVCS='*:off' GOMAXPROCS=1 GOLEM_REPOSITORY_ROOT="$(cd .. && pwd)" go run ./internal/integration/cmd/coretests test -p=1 -count=1 -timeout=5m ./compatibility -run '^TestReleasedV088BackupRestore$'
```

This names the tested local archive window: v0.8.8 Contract7/Physical3 with V3
facts and its recognized queue layout. The current target is newly authored,
lowered metadata for offline publication; this test does not claim regenerated
application startup or browser recovery. Those have separate current-runtime
and generated-process gates. It does not ship a reader release, validate arbitrary
older archives, or establish NAS, asset-reconciliation or fleet rollout guarantees.

<a id="compatibility-sqlite-queue-startup-prerequisite"></a>

### SQLite queue startup prerequisite

`TestReleasedV088RefusesPrioritySQLiteQueueBeforeService` uses the same pinned,
offline v0.8.8 module and bounded subprocess owner. The current provider creates
real pending, promoted and leased jobs, then closes the database. The released
provider must open that file but refuse `EnsureSchema` specifically because the
priority-aware `golem_queue_claim` index differs from its released definition.
An unrelated provider/open error does not satisfy this test. A separate fresh
database created by the released provider must pass startup and claim a job,
showing that its ordinary runtime works. The current parent compares every
queue field and the complete SQLite schema before and after the refusal, then
checks that current startup still accepts the database.

```sh
GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off GOPRIVATE= GONOPROXY=none GONOSUMDB=none GOVCS='*:off' GOMAXPROCS=1 GOLEM_REPOSITORY_ROOT="$(cd .. && pwd)" go run ./internal/integration/cmd/coretests test -p=1 -count=1 -timeout=5m ./compatibility -run '^TestReleasedV088RefusesPrioritySQLiteQueueBeforeService$'
```

This is startup refusal for the exact v0.8.8 SQLite executable, not a fence on
already-running old producers or workers. Those must be drained before the
explicit storage upgrade. Arbitrary older releases and mixed-fleet operation
remain separate gates.

Local runtime restart acceptance additionally reopens the same disposable
SQLite file through public provider/runtime startup. The fresh app reads pending
V3 and V4 groups, resolves a non-anchor V4 notice, and publishes valid complete
groups. Missing or malformed V4 companions block the whole affected group while
an independent V3 group still delivers. Default post-restart writes remain V3.

The automatic V4 path is rehearsed by compiling the binary's writer selection
as V4 in a disposable local test run, then restoring V3. SQLite mutation-family,
hook/savepoint, graph-limit rollback and no-template compatibility acceptances
pass without manual sealing. A semantic drain insertion failure also rolls back
the application write, sealed evidence, delivery, semantic shadow and queue job
together, without invoking embeddings or after-commit hooks.

Disposable PostgreSQL 17.9 acceptance verifies the actual Serializable default,
committed before/after reparent graph, refusal of explicit ReadCommitted before
callbacks, and a two-connection conflict retry. The retry discards the failed
attempt's facts and delivery, then seals a graph from the fresh attempt. A
disjoint-write relation-phantom case separately requires a genuine PostgreSQL
serialization refusal and history consistent with the winner after replay. The
fixture checks its private Unix socket and actual data directory before any
schema writes, creates a separate database per test, and removes the owned
cluster afterward. These are local provider checks; they do not ship a reader
release, activate a deployment, or establish fleet, backup or production gates.


<a id="compatibility-postgresql-queue-startup-prerequisite"></a>

### PostgreSQL queue startup prerequisite

`TestReleasedV088RefusesPriorityPostgreSQLQueueBeforeService` performs the same
exact released-executable check on PostgreSQL. It requires both explicit
`GOLEM_POLICY_HISTORY_PG_ROOT` and `GOLEM_POLICY_HISTORY_PG_DSN`; it never selects
a default local server. The existing disposable-database owner validates the
private Unix socket and actual server data directory before creating separate
target and control databases. The child receives only those database identities
in a bounded mode-0600 fixture file through the existing offline harness.

The current provider enqueues normal, promoted and leased jobs in the target.
The actual v0.8.8 provider must admit and claim its own old-layout control, then
refuse the target specifically for the priority-aware claim-index columns.
The parent compares every queue row field and public namespace column, index
and constraint definition before and after refusal, then requires current
startup to accept the target. This is a local executable compatibility check;
it does not exclude already-running old workers or provide an old-fleet fence.
Run the existing bounded offline command with
`-run '^TestReleasedV088RefusesPriorityPostgreSQLQueueBeforeService$'` and the
explicit private-cluster environment supplied by its owner.

The existing `scripts/verify.sh` database and race tiers now supply this owner.
They use `PG_BINDIR`, or binaries found through `pg_config`, to create a bounded,
socket-only PostgreSQL 15+ cluster under a private temporary root. Required
PostgreSQL checks fail when configuration is missing. A complete root/DSN pair
provided by the caller keeps its existing lifecycle; the verifier stops and
removes only a cluster it created itself. These paths have a local lifecycle
smoke check; the complete CI tiers remain separate verification work.
<!-- /chapter:compatibility -->

<!-- chapter:loadmix -->
<a id="loadmix"></a>

## Mixed-load example

A load tool for the commit path and the event delivery path. It is a tool, not
a gate: it has no baseline, no thresholds and no release wiring.

- `loadmix/` is a generated golem app whose Article, ArticleAudio, ChatThread,
  ChatMessage and ReadingSession mirror Readable's column shapes, with
  Subscriptions on every model except ReadingSession, which writes no facts and
  is the control.
- `cmd/loadmix` is the driver: open-loop Poisson arrivals through the generated
  mutation API, one principal per simulated user, the event publisher and one
  Article and one ChatMessage subscription per user.

Run from `go/examples/loadmix/` with `GOLEM_TEST_POSTGRES_DSN` set and `make go-build`
done at the repository root:

```
go run ./cmd/loadmix -kind all
go run ./cmd/loadmix -kind steady -users 100
go run ./cmd/loadmix -kind burst
go run ./cmd/loadmix -kind saturation -writers 16
go run ./cmd/loadmix -kind steady -users 10 -warmup 3s -measure 12s
```

`-kind all` runs steady at `-users`, burst at U=100 and saturation. `-json`
prints the full result. The exit code is 1 when any run fails.

A run fails only on correctness: a stream termination (recorded by code, and
the run stops at the first one), a foreign delivery, a duplicate or surplus
delivery, a shortfall between expected and delivered events after a bounded
drain, or a mutation error. Expected events are counted per owner subscription
from successful Article and ChatMessage writes; delivered events are counted by
(subscription, event ID).
<!-- /chapter:loadmix -->
