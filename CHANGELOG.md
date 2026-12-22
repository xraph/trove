# Changelog

All notable changes to Trove are documented in this file.

## [Unreleased]

### Middleware

#### Fixed
- **`Get` returned wrong bytes, with no error, when two middleware both transformed the data.** Reads ran the middleware in write order, so `WithMiddleware(compress.New(), encrypt.New(...))` tried to decompress ciphertext, passed it through, decrypted it and handed you the compressed bytes. Reads now undo writes in reverse, by priority and then registration order. The write path is unchanged, so objects you already stored read back correctly.
- Read-only middleware (`watermark`) still runs after whatever was registered before it. The halves of a transform registered with `WithWriteMiddleware` and `WithReadMiddleware` are paired by instance, then by name, so a read list you had reversed by hand keeps working.
- The dashboard's Middleware page no longer warns about read order.

#### Before you upgrade
- **If you worked around this by moving `encrypt` before `compress`, move `compress` back to the front.** Objects written while `compress` came first only read correctly that way round now, and with `encrypt` first you get compressed bytes and no error. Objects written with `encrypt` first read correctly either way.
- `Resolver.ResolveRead` returns the new order.

---

### Dependencies

#### Changed
- **The drivers and the extension require the root at v1.8.5.** They asked for v1.8.0 and v1.8.2, so installing one on its own resolved a root without the read order fix above.
- **The root, `s3driver` and `bench` need Go 1.26.** They declared 1.25.7. OpenTelemetry v1.47.0 requires 1.26.0 and its fix was not backported, so a build on Go 1.25 with `GOTOOLCHAIN=local` stops with a version error.

#### Fixed
- **`klauspost/compress` v1.18.4 → v1.20.4** for GO-2026-6865, a panic the compress middleware could reach while writing an object.
- **OpenTelemetry v1.45.0 → v1.47.0 in the root** for GO-2026-6974, a bypass of the span attribute length limit.
- **`golang.org/x/net` → v0.64.0 in `extension`, `azuredriver` and `gcsdriver`** for GO-2026-7051 and GO-2026-7052, both excessive CPU use. In `azuredriver` this and `golang.org/x/text` v0.44.0 also clear GO-2026-4918, GO-2026-5026 and GO-2026-5970, which were on the allowlist.

---

### Telemetry

#### Added
- **A span for every storage operation.** `put object`, `get object`, `head object`, `copy object`, `delete object`, `list objects`, `create bucket`, `delete bucket` and `list buckets`, each with `trove.driver`, `trove.operation`, `trove.result` and the object size where there is one. Remote drivers get Client spans, `mem` and `local` Internal ones. The write middleware, the scan middleware, CAS stores and CAS garbage collection get spans of their own. They go to the global tracer provider, which a Forge app installs, so inside Forge you see them without doing anything.
- **Metrics through `trove.WithMetrics(observe.Recorder)`.** `trove_operation_duration_seconds`, `trove_object_bytes_total`, `trove_scans_total`, `trove_cas_stores_total`, `trove_cas_gc_deleted_total` and `trove_cas_gc_freed_bytes_total`. Package `observe` declares them with their labels and buckets and has no dependencies; `cas.WithMetrics` does the same for a CAS you build yourself.
- **The extension records them on the app's registry.** They scrape as `forge_trove_*`. Every store shares one set of series, with no store, bucket or tenant label.

#### Changed
- **Driver calls run without the caller's baggage**, so a client's `baggage` header never travels on to a storage provider or a scanner.
- **The root requires `go.opentelemetry.io/otel` v1.45.0**, the version forge v1.12.9 and grove v1.8.0 pin. It still has no xraph dependencies.
- **The drivers and the extension require the root at v1.8.0.**
- **The extension needs forge v1.12.9, grove v1.8.0, chronicle v1.9.0, dispatch v1.9.1, vault v1.8.0 and warden v1.8.0.** Vault's `GetSecret` takes a tenant now and matches it exactly. The encryption key provider asks for the app-level secret (an empty tenant), which is where every secret written before vault v1.8.0 lives, so an existing key keeps working. A key stored under a tenant is not found, though: `Key` fails with vault's `ErrSecretNotFound` and encrypted reads and writes stop. If you stored `trove/data-encryption-key` under a tenant, store it again at app level (no tenant) before you upgrade.

#### Fixed
- **A DSN that fails to parse no longer puts its credentials in the error.** The message names the scheme and the kind of problem and nothing else. forge records a failed `Register`'s error on its lifecycle span, so the old message sent access keys and secrets to your trace backend.
- **`gcsdriver` keeps object paths and your trace context away from Google's telemetry.** It opens the client with `option.WithTelemetryDisabled`, so there's no HTTP span recording `url.full` and no `traceparent` or `baggage` header goes to Google, and it runs the storage library under an unsampled span, so a parent-based sampler won't sample the library's own spans. Those spans are still recorded, with Google's error text (bucket, object, sometimes the account), under a sampler that ignores the parent, and in the forge dashboard's Traces view while it collects; forge's sampler records unsampled spans for it. Nothing reaches OTLP in that second case.
- **`gcsdriver` reports an existing bucket as `ErrBucketExists`.** GCS answers 409 to a create for a bucket that already exists, and the driver passed it through unclassified, so a GCS store's startup `CreateBucket` recorded `result="error"` on every boot. Only CreateBucket maps 409; a delete of a bucket that still holds objects is also a 409 and stays unclassified.
- **A failed upload through write middleware no longer strands a goroutine.** `Put` closes the pipe once the driver returns, so the middleware goroutine stops instead of blocking on its next write forever.

#### Removed
- **`hooks.MetricsHook`, `hooks.NewMetricsHook`, `RegisterMetrics`, the `RecordObjectCreated`, `RecordDriverLatency`, `RecordDriverError` and `RecordCASDedup` methods, and the fourteen `Metric*` constants (`MetricObjectsTotal` through `MetricQuotaLimitBytes`).** They recorded nothing. `hooks.NewMetrics` is the working replacement, and the extension wires it for you.

---

### Dashboard

#### Added
- **A content route on every app that uses the extension.** It mounts at `dashboard_content_path` (default `/dashboard/trove/content`) whether or not you run the Forge dashboard, and `disable_routes` does not turn it off. Downloads, previews and uploads go through it, authorised by short-lived signed tickets. If a proxy or firewall filters paths in front of your app, it has to let this one through.
- **Three config keys.** `dashboard_content_path` sets where the route mounts. `dashboard_max_upload_bytes` caps an upload and defaults to 64 MiB. `dashboard_content_secret` signs the tickets: leave it empty and each process makes a random key, which breaks tickets behind a load balancer, so the app logs a warning at start. Set it and it has to be at least 32 bytes, or the app refuses to start.
- **A `trove` contract contributor** with 20 intents, registered through forge's `ContractContributorAware`. The React plugin reads it.
- **`Trove.Backends()` and `Trove.DriverFor(bucket, key)`** in core: the names of the backends registered with `WithBackend`, and the driver that serves a given bucket and key after routing.

#### Changed
- **The extension needs forge v1.12.0.** `extension/go.mod` moves up from v1.11.2. It's the first forge release whose dashboard packages import neither templ nor forgeui, which is what lets both leave the module graph.
- **grove v1.7.0 and newer extension dependencies.** The extension moves to grove v1.7.0 and its three drivers, chronicle at the commit on its main branch that removed its templ dashboard, dispatch v1.6.7, and vault and warden v1.6.4. None of them brings templ back into the graph.

#### Removed
- **The templ dashboard under `extension/dashboard/`.** If you import `github.com/xraph/trove/extension/dashboard`, that import has to go. The dashboard now lives in the Forge dashboard's React shell as `@forge-go/dashboard-plugin-trove`, and it reads the `trove` contract contributor. `MIGRATION.md` lists what moved, what changed and what was dropped. Neither `github.com/a-h/templ` nor `github.com/xraph/forgeui` is in `extension/go.mod` any more.
- **`Extension.DashboardContributor()`.** The extension no longer satisfies forge's `DashboardAware`, so code that asserts it, or calls the method, has to go. Forge looks for the contract contributor instead.

---

### Listing

#### Changed
- **`memdriver`, `localdriver` and `sftpdriver` now honour `Delimiter`.** They used to ignore it, so `WithDelimiter("/")` returned every key under the prefix as an object. Keys below a delimiter now fold into `ObjectIterator.CommonPrefixes()` and no longer come back as objects, the same as on S3, GCS and Azure. Objects and prefixes form one lexicographic sequence, and `MaxKeys` counts both.
- **On S3, GCS and Azure the cursor is now the backend's opaque token.** `NextToken()` carries the S3 `ContinuationToken`, the GCS page token or the Azure `NextMarker`, and you pass it back unchanged through `WithCursor`. A key passed as `Cursor` no longer means "start after this key" on those drivers. A GCS cursor you saved before the upgrade (it was the last key) now fails, so restart those listings from the beginning.
- **A page can hold zero objects and still carry a non-empty `NextToken`.** That happens on a page that holds only prefixes, and on a cloud backend's empty page. Stop paging only when `NextToken()` is empty, never when `len(objects) == 0`.
- **`vfs.FS.ReadDir` now reports directories the driver folded.** Entries come back sorted by name, files and directories interleaved, instead of files first.
- **`gcsdriver` no longer returns rows with `Key: ""` for prefixes.** Prefixes are reported through `CommonPrefixes()` like everywhere else.

#### Added
- **`driver.NewObjectIteratorWithPrefixes`** and **`ObjectIterator.CommonPrefixes()`**: build an iterator that carries folded prefixes, and read them back. `driver.NewObjectIterator` is unchanged.
- **`driver.PageKeys` and `driver.KeyPage`**: one implementation of prefix, delimiter, cursor and `MaxKeys` handling over a sorted key set, used by the drivers that hold the whole key list.
- **`cas.CAS.Bucket()` and `cas.CAS.Stat()`**: the bucket a store writes to, and the index entry for a hash.
- **`stream.Stream.TotalSize()`**: the total size of a stream.

#### Fixed
- **S3 and Azure paging.** Both now page with the backend's own token and report common prefixes. S3 and Azure also clamp `MaxKeys` to the backend's page cap (1000 and 5000).
- **`s3driver`: `WithMaxKeys(0)` now means the default page size** of 1000 rather than a request for zero keys.

---

### Path Traversal

#### Fixed
- **`localdriver` applied its containment guard to one operation out of eight.** `safeJoin` was added to reject buckets and keys containing `..`, but only `Put` called it. `Get`, `Head`, `Delete`, `Copy` (source and destination), `List`, `CreateBucket`, and `DeleteBucket` each built their path with a bare `filepath.Join(rootDir, bucket, key)`, so a key of `../../etc/passwd` reached the filesystem unchecked on every one of them — readable via `Get`, removable via `Delete`. All of them now route through `safeJoin`, as does the bucket probe inside `classifyObjectErr`.
- **A key could cross bucket boundaries even where the guard did run.** `safeJoin` checked containment once, against the root, after joining every segment, so a key could spend the bucket segment on the way out and still land inside the root. `Put("tenant-a", "../tenant-b/secret.txt")` wrote into another bucket and passed the check. Containment is now enforced once per segment, against the directory the preceding segments produced: a key stays inside its bucket and a bucket stays inside the root. Buckets are Trove's tenancy boundary, so root-only containment was the wrong invariant.
- **`DeleteBucket(".")` deleted the entire storage root.** `.` resolved to `rootDir` itself, which was then handed to `os.RemoveAll`. The facade rejects an empty bucket name but not `.`. A segment that resolves to its own parent is now refused, which also stops `Delete(bucket, ".")` from removing a bucket directory through the object path.
- **`sftpdriver` had no containment check at all.** `objectPath` joined `BasePath`, bucket, and key with `path.Join` and returned the result, so the same traversals applied to the remote server. It now uses an equivalent `safeJoin` in remote path space — slash-separated regardless of the client's OS, with prefix-based containment since `path` has no `Rel` — and every operation handles its error.

#### Added
- **Rooted segments are rejected rather than silently reinterpreted.** `filepath.Join` treats a key of `/etc/passwd` as relative and stores the object at `<root>/<bucket>/etc/passwd`, handing the caller back an object at a key it never asked for. Leading separators, backslashes, and volume names are now refused on every platform, since `filepath.IsAbs` alone answers `false` for `/etc/passwd` on Windows.
- **Traversal test suites for both drivers.** `drivers/localdriver/traversal_test.go` runs every operation against traversal keys and bucket names, asserting both the rejection and that a planted out-of-root file and a sibling bucket's object are byte-identical afterward — an error alone does not prove containment. `drivers/sftpdriver/traversal_test.go` covers `safeJoin` and `objectPath` directly, since the SFTP operations need a live server, and adds a source assertion that no remote path is built with a bare `path.Join`. Both include control cases so that a guard rejecting everything would fail.

#### Changed
- **The gosec `G703` finding on `localdriver`'s `os.Rename` is suppressed with a documented justification.** `objPath` is containment-checked by `safeJoin` before it reaches the rename, but gosec's taint analysis tracks the flow from the bucket and key parameters to the filesystem sink and has no way to recognize a `filepath.Rel` check as a sanitizer — the check is already in the flow and the finding persists. Silencing it structurally would mean laundering the path through something the analyzer cannot follow, which would hide real traversal bugs there in future.

### Error Classification

#### Added
- **Canonical sentinels in `driver`** (`driver/errors.go`): `ErrNotFound`, `ErrObjectNotFound`, `ErrBucketNotFound`, `ErrBucketExists`, `ErrPermissionDenied`, `ErrQuotaExceeded`. Out-of-tree drivers in their own modules can now wrap them without importing the root package. The root package re-exports all of them, so `trove.ErrObjectNotFound` and `driver.ErrObjectNotFound` are the same value.
- **`ErrPermissionDenied`**: new sentinel for operations the backend refuses as unauthorized.
- **Not-found hierarchy**: `ErrObjectNotFound` and `ErrBucketNotFound` now unwrap to `ErrNotFound`, so callers can match either the specific resource or any missing resource.
- **Error contract documented** in the `driver` package: implementations MUST wrap the sentinels, using typed errors or status codes rather than message matching.
- **`trove.Permanent(err) bool`** (and `driver.Permanent`): reports whether retrying can ever change the outcome, so consumers share one retry taxonomy instead of each writing their own. Permanent: `ErrNotFound` (and both specific forms), `ErrPermissionDenied`, `ErrBucketExists`, `ErrInvalidPath`. Retryable: `ErrQuotaExceeded` — refused now, may be granted later — and any unclassified error, since dead-lettering a transient failure discards work that would have succeeded.
- **`ErrInvalidPath`**: new sentinel for a bucket name or key that is not addressable — empty, containing a NUL byte, rooted, or resolving outside the container it was addressed to. `localdriver` and `sftpdriver` wrap it from their `safeJoin` containment guards. It deliberately does **not** unwrap to `ErrNotFound`: nothing was looked up, so the request is malformed rather than the resource missing, and an HTTP surface answers `400` rather than `404`. Object-store drivers do not return it — their keys are opaque strings, so `../` is an ordinary character sequence with nothing to reject. `trovetest.RunDriverSuite` does not require it for that reason.

#### Fixed
- **Drivers now wrap the sentinels for not-found conditions.** `memdriver`, `localdriver`, `s3driver`, `gcsdriver`, `azuredriver`, and `sftpdriver` previously returned descriptive-only errors (e.g. `memdriver: object %q not found in bucket %q`), so `errors.Is(err, trove.ErrNotFound)` returned `false` and callers could not tell a permanently missing object from a transient backend failure. Descriptive messages are preserved; the sentinel is added with `%w`. Covers Get, Head, Delete, Copy, List, GetRange, bucket operations, and multipart.
- **`azuredriver` no longer classifies deletes by substring.** `Delete` matched `"BlobNotFound"` and `"404"` against the rendered message; it now reads the typed service error code via `bloberror.HasCode`.
- **Cloud drivers map provider errors properly**: S3 `NoSuchKey`/`NoSuchBucket`/`NotFound`/`NoSuchUpload` plus API error codes and HTTP status; GCS `storage.ErrObjectNotExist`/`ErrBucketNotExist` and typed `googleapi.Error` (including the reason code that separates a quota 403 from a permission 403); Azure `BlobNotFound`/`ContainerNotFound` and `azcore.ResponseError` status.
- **`cas.ErrNotFound` now wraps `driver.ErrNotFound`.** Content missing from the content-addressable store had the same classification gap as the drivers, so a consumer had to special-case the CAS to recognize a permanently missing blob. `errors.Is(err, cas.ErrNotFound)` is unaffected.
- **Permission and quota failures are classified** where the backend reports them: `ErrPermissionDenied` and `ErrQuotaExceeded` across the cloud drivers, and `ErrPermissionDenied` for `localdriver` and `sftpdriver`.
- **Path-traversal rejections are classified.** `localdriver` and `sftpdriver` `safeJoin` returned bare descriptive errors, so every rejection reached the HTTP extension unclassified and became a `500`. They now wrap `ErrInvalidPath`.
- **The HTTP extension no longer echoes raw error text into 5xx responses.** `extension/handler` put `err.Error()` straight into the body on every driver failure. Because driver errors wrap os-level ones, a failed write answered with e.g. `mkdir /srv/trove/data/nested: permission denied` — disclosing the absolute storage root and the directory layout under it to any client that could provoke a failure. An unclassified error is now logged server-side with its operation and request path, and the client receives `{"error":"internal error"}`.
- **Malformed keys and bucket names answer `400`, not `500` or `404`.** A percent-encoded traversal (`%2e%2e%2f…`, which `net/http`'s mux passes through to the handler intact, unlike a literal `../`) previously returned `500` on `PUT`/`DELETE`/list and `404` on `GET`/`HEAD`. `GET` and `HEAD` also reported *every* failure as `404`, so a backend outage was indistinguishable from a missing object.

#### Changed
- **`trovetest.RunDriverSuite`** asserts the sentinels on not-found paths instead of merely asserting that an error occurred, so every driver — including the gated cloud integration runs — is held to the contract.
- **`extension/handler` maps classified errors to their documented status codes** across the object, bucket, and CAS routes: `ErrInvalidPath`/`ErrKeyEmpty`/`ErrBucketEmpty` → `400`, `ErrNotFound` → `404`, `ErrBucketExists` → `409`, `ErrPermissionDenied` → `403`, `ErrQuotaExceeded` → `507`. Classifying an error is now also a statement that its message is safe to publish, since classified messages are returned to clients and unclassified ones are not; the driver contract documents the rule.

---

### Dependencies and Supply Chain

#### Fixed
- **A Go patch release no longer breaks `main`.** The shared workflow's `security` job failed on any govulncheck finding, standard-library ones included. Those name the version of Go the runner happens to have installed, so from the moment an advisory is published until the fixed toolchain reaches the setup-go manifest, every branch went red on something nobody in this repository could act on. `govulncheck-fail-on-findings` is now `false` for that job, which keeps gosec gating there, and govulncheck gates from the new `vulncheck` job instead. gosec is unaffected.
- **Every module is scanned, through one shared gate.** `.github/actions/govulncheck-gate` holds the scan and the pass/fail rule, and the `vulncheck` matrix runs it over the root module, `extension`, and all four drivers. Standard-library findings are reported; only reachable third-party findings that are absent from `.github/govulncheck-allowlist.txt` fail the build. The root module and `extension` have no reachable third-party findings, so neither appears in the allowlist. `vulncheck` deliberately does not declare `needs: ci`, so it cannot be skipped by a failure elsewhere.
- **`sftpdriver`: `golang.org/x/crypto` v0.37.0 → v0.52.0.** Five advisories in `x/crypto/ssh` were reachable, not merely present — `Open` calls `ssh.Dial`, `ssh.ParsePrivateKey`, and `sftp.NewClient` directly: infinite loop on large channel writes (GO-2026-5020), FIDO/U2F physical-interaction bypass (GO-2026-5019), DoS from pathological RSA/DSA parameters (GO-2026-5018), client-triggered server deadlock (GO-2026-5017), and a byte-arithmetic underflow panic (GO-2026-5013). The module's `go` directive is unchanged; x/crypto v0.52.0 requires only Go 1.25.0.

#### Added
- **govulncheck now runs against each driver sub-module** in CI's `drivers` matrix job. It resolves imports per module, so the shared `go-ci.yml` `security` job — which runs at the repository root — never scanned `azuredriver`, `gcsdriver`, `s3driver`, or `sftpdriver` at all. Every third-party dependency the project ships lives in those modules, which is why the x/crypto findings above were invisible to CI while Dependabot reported them.
- **The `drivers`, `extension`, `bench` and `lint` jobs no longer skip when the shared root-module workflow fails.** A reusable workflow reports a single conclusion for all of its jobs, so a `ci / Security` failure — currently two standard-library advisories about the runner's Go patch release — marked the whole `ci` job failed and skipped every job that declared `needs: ci`. The driver sub-modules and the extension module were therefore not being built or tested at all, and a skipped job reports as neither pass nor fail, so the coverage vanished without a red check anywhere. They now run unless the workflow is cancelled; `needs: ci` is kept for ordering.
- **`.github/govulncheck-allowlist.txt`** records the reachable findings that remain in `gcsdriver`, `s3driver`, and `azuredriver`, all of them indirect. It is a backlog rather than an exemption: the gate fails on anything not listed, so removing a line is how a fix gets enforced. Standard-library findings are reported but never gate, since they track the runner's Go patch release rather than this repository, and gating on them would red every branch whenever a new Go version lands.

---

### Phase 8: Cloud Drivers, Middleware, and Benchmarks

#### Added — Storage Drivers
- **GCS Driver** (`drivers/gcsdriver/`): Google Cloud Storage with multipart (compose), pre-signed URLs, and byte-range reads. Separate module: `github.com/xraph/trove/drivers/gcsdriver`.
- **Azure Driver** (`drivers/azuredriver/`): Azure Blob Storage with block blob staging, SAS URL generation, and range reads. Separate module: `github.com/xraph/trove/drivers/azuredriver`.
- **SFTP Driver** (`drivers/sftpdriver/`): SSH/SFTP remote file storage. Buckets as directories, metadata sidecars. Separate module: `github.com/xraph/trove/drivers/sftpdriver`.

#### Added — Middleware
- **Content Scanning** (`middleware/scan/`): Write-only middleware that scans uploads for threats via pluggable `ScanProvider` interface. Blocks malicious content with `ErrContentBlocked`. Includes built-in ClamAV INSTREAM provider.
- **Watermark** (`middleware/watermark/`): Read-only middleware that embeds invisible metadata in PNG (tEXt chunk) and JPEG (COM marker) images. Supports static and dynamic text via `WithTextFunc()`.

#### Added — Benchmarks
- **Benchmark suite** (`bench/`): Comprehensive benchmarks for memdriver and localdriver covering Put, Get, Head, Delete, Copy, and List operations at multiple sizes (1KB/1MB/10MB).

#### Changed
- **Makefile**: Added `STORAGE_DRIVER_MODULES` variable; updated `build-all`, `test-all`, and `lint-all` targets to include storage driver sub-modules.

---

## Phase 7: Forge Extension

#### Added
- **Extension module** (`extension/`): Full Forge integration with lifecycle management, config, DI, and HTTP route registration.
- **Grove models** (`extension/model/`): Bucket, Object, UploadSession, CASEntry, Quota models with Grove ORM.
- **Store layer** (`extension/store/`): CRUD operations for all models with list options and driver detection.
- **Migrations** (`extension/migrate/`): 5 tables under "trove" namespace with Grove migration system.
- **HTTP handlers** (`extension/handler/`): REST endpoints for objects, buckets, uploads, CAS, and admin.
- **Ecosystem hooks** (`extension/hooks/`): Chronicle audit logging, Dispatch event publishing, Warden policy checks, Vault key management, Metrics reporting.

## Phase 6: Streaming Engine

#### Added
- **Streaming engine** (`stream/`): Stream pool with backpressure, chunk management, concurrent upload/download, and progress callbacks.

## Phase 5: Virtual Filesystem

#### Added
- **VFS** (`vfs/`): Virtual filesystem layer implementing `io/fs.FS` with Stat, ReadDir, Walk, Open, and Create.

## Phase 4: Content-Addressable Storage

#### Added
- **CAS engine** (`cas/`): Content-addressable storage with Store, Retrieve, Pin, GC, and pluggable hash algorithms.

## Phase 3: Middleware Pipeline

#### Added
- **Middleware system** (`middleware/`): Direction-aware, scope-aware pipeline with resolver, caching, and runtime registration.
- **Encryption** (`middleware/encrypt/`): AES-256-GCM with KeyProvider interface.
- **Compression** (`middleware/compress/`): Zstd with auto-detect, skip list, and size guard.
- **Deduplication** (`middleware/dedup/`): BLAKE3 content hashing with duplicate detection callbacks.

## Phase 2: Driver Framework

#### Added
- **Driver interface** (`driver/`): 13-method Driver interface with capability interfaces (MultipartDriver, PresignDriver, RangeDriver).
- **DSN parser** (`driver/dsn.go`): Generic DSN parsing for all drivers.
- **Registry** (`driver/registry.go`): Global driver registration with Lookup/Register.
- **Local driver** (`drivers/localdriver/`): Filesystem storage with metadata sidecars.
- **Memory driver** (`drivers/memdriver/`): In-memory storage for testing.
- **S3 driver** (`drivers/s3driver/`): AWS S3 and S3-compatible services.
- **Conformance suite** (`trovetest/`): 22-subtest conformance suite with RunDriverSuite().

## Phase 1: Core Module

#### Added
- **Root module** (`github.com/xraph/trove`): Core Trove type with Put, Get, Delete, Head, List, Copy, bucket operations.
- **TypeIDs** (`id/`): Type-safe identifiers for objects, buckets, uploads, downloads, streams, policies, versions, chunks.
- **Checksums** (`internal/`): SHA-256, BLAKE3, XXHash checksum support.
- **Sentinel errors**: ErrNotFound, ErrBucketNotFound, ErrObjectNotFound, ErrContentBlocked, and more.
