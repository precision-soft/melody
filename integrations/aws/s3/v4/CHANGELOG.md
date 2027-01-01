# Changelog

All notable changes to `precision-soft/melody/integrations/aws/s3/v4` will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [v4.0.0-rc.2] - 2027-01-06 - Second Release Candidate of the Fourth Major

The second release candidate of this integration's fourth major, built against `github.com/precision-soft/melody/v4` `v4.0.0-rc.2`. Its API stays frozen: until `v4.0.0` a change to it is a defect repair or a listed freeze exception.

### Fixed

- `storage.go`: a `Put` whose body fails with an error whose `Unwrap` chain reaches itself returns, where it never did.
- `storage.go`: `Put` refuses a nil or typed nil reader with `object storage put reader is nil`, naming the key, before any request, as `LocalStorage` does, where it panicked.

## [v4.0.0-rc.1] - 2026-12-15 - First Release Candidate of the Fourth Major

The first release candidate of this integration's fourth major, built against `github.com/precision-soft/melody/v4` `v4.0.0-rc.1`. Its API is frozen from this release: until `v4.0.0` a change to it is a defect repair.

### Added

- This major includes every change of the third major, `integrations/awss3/v3`, up to v3.1.0; that history is in the third major's changelog.
- `storage.go`, `provider.go`, `module.go`: `StorageConfig` of `PutSpoolLimit`, what a `Put` may hold in memory, 16 MiB when left out as the constant was, at least 1, unlimited refused, and `MultipartAbortTimeout`, the bound of the detached abort, 10s when left out as the constant was, at least 1ms, unlimited refused; `EnsureBucketOptions` of `Region`; `ModuleConfig.Storage`.
- `storage.go`: `Storage.Stat(runtime, key, options)` answers the object's `storagecontract.ObjectInfo` from one `HEAD`; `PresignedUrl` signs an upload link under `PresignOptions{Method: http.MethodPut}`; `Get` reads `GetOptions.Range` with one `GET` from the offset, a range past the end refused with `storagecontract.ErrRangeNotSatisfiable` before it; a negative range refused before any request; an absent key answers `storagecontract.ErrObjectNotFound` in the chain at `Get` and `Stat`, confirmed by one `HEAD` of the bucket after the object's 404, so a missing bucket answers a failure. See the framework's `UPGRADE.md`.
- `module.go`, `service_resolver.go`: `ModuleConfig.BucketCheck`, a `BucketCheckConfig{Enabled, Region, BootFailure}`: enabled, the storage's provider ensures the bucket under the runtime of whoever resolves the storage before answering it, and the storage is built at boot with the declared mode, the zero value warning and the first use checking the bucket again; a bucket check without a client, and a `Region` or a `BootFailure` without `Enabled`, are refused naming the field.
- `module.go`, `plaintext_endpoint.go`: the module is a `BootWarningModule`: it declares `aws.s3.plaintextEndpoint`, exported as `BootWarningNamePlaintextEndpoint`, and over a plaintext client off this machine adds the warning at boot, so `MELODY_BOOT_WARNINGS_IGNORED` accepts the code and silences it in the http and the cli process; a storage built with `NewStorage` honours the key at its first use.
- `storage.go`: `StorageConfig.UnknownSizePartSize`, the part size of a `Put` of unknown size, 16 MiB by default, 5 MiB to 5 GiB, unlimited refused.
- `storage.go`, `provider.go`, `service_resolver.go`: `StorageConfig.OperationTimeout` bounds each `Stat`, `Delete` and `PresignedUrl` and the module's bucket check, 30s by default, at least 1ms, unlimited admitted, and `EnsureBucketOptions.OperationTimeout` bounds `EnsureBucket` the same way, where an endpoint that never answered held each call through minio's dial and retries, about five minutes, and the boot bucket check as long; `Put` and `Get` stream under the caller's context alone.
- `module.go`: the module's name is the exported constant `ModuleName`, so an application names it as a constant.

### Changed

- **Breaking** — `go.mod`: the module requires go 1.26, its go directive raised from `1.25.0` to `1.26.0`, the floor the whole fourth major declares; a consumer builds it with Go 1.26 or later.
- **Breaking** — `provider.go`, `README.md`: `EnsureBucketConfig` is `EnsureBucketOptions`, the struct `EnsureBucket` takes per call, a rename with no field and no behaviour changed.
- **Breaking** — `storage.go`: `Storage.Stat(runtimeInstance, key, storagecontract.StatOptions)` and `Delete(runtimeInstance, key, storagecontract.DeleteOptions)` follow the core contract, the empty per-call structs.
- **Breaking** — `service_resolver.go`: the exported `RegisterStorageService` and `ServiceRegistrar` are removed; `NewModule(ModuleConfig{Client, Bucket, Storage})` registers the storage, the module being the door.
- **Breaking** — `storage.go`: every door of `Storage` refuses a nil runtime, and one carrying no context, first, answering `the runtime is nil or carries no context` before any request is sent, where a nil runtime reached a dereference; see the framework's `UPGRADE.md`.
- **Breaking** with the framework: the fourth major's runtime is read from `v4/container/contract` and built through `v4/container/runtime`, a runtime resolving through its scope only; `runtime.New` and `Runtime.Container()` are gone. See the framework's `UPGRADE.md`.
- `module.go`: **Behavioural change**: `RegisterServices` refuses a `Bucket` or a `Storage` with no client, naming the field, where it registered nothing.
- **Breaking** — `provider.go`: the endpoint is `NewClient(endpoint, config)`'s argument, an empty one refused naming `argument: endpoint`, where it was `Config.Endpoint`, which is removed and no longer printed by `Config`'s rendering.
- **Breaking** — `provider.go`: `Config.Secure` is replaced by `Config.Insecure`, so a configuration that names neither dials https where it dialed plaintext http; the refusals of an empty endpoint or credential name the field.
- **Breaking** — `provider.go`: `EnsureBucket(runtimeInstance, client, bucket, config)` takes the runtime in place of a context, its three calls bounded by the runtime's context, a nil runtime refused.
- **Breaking** — `provider.go`, `storage.go`, `service_resolver.go`: `EnsureBucket` takes an `EnsureBucketOptions` after the bucket where it took the region, `NewStorage` a `StorageConfig` after the bucket, refused naming the field.
- **Breaking** — `storage.go`: `Storage.Exists` is removed with the contract's door; `storage.For(runtimeInstance, store).Exists(key, storagecontract.StatOptions{})` answers it from `Stat`.
- **Breaking** — `storage.go`: `Storage.Get(runtime, key, storagecontract.GetOptions)` answers a `storagecontract.Object`, its `Info` read from the `HEAD` the get already sends, and `Storage.PresignedUrl(runtime, key, storagecontract.PresignOptions)` takes the expiry as a `bound.Duration`, 15 minutes when left out where `0` was refused by minio, and a value outside 1s to 7 days is refused naming `PresignOptions.Expiry`. See the framework's `UPGRADE.md`.
- **Breaking** — `module.go`, `plaintext_endpoint.go`, `provider.go`: the module is named `aws.s3`, its boot warning `aws.s3.plaintextEndpoint`, and a `Config` prints as `aws.s3.Config{…}`, after the module's path, where they said `awss3`, so a journal filter on `awss3.plaintextEndpoint` matches nothing and `MELODY_BOOT_WARNINGS_IGNORED` naming it is refused at boot as an unknown code. The Go package stays `awss3`.
- `plaintext_endpoint.go`: the warning's code is written under `applicationcontract.BootWarningContextKey`, the framework's key, in place of a private copy of it.
- **Breaking** — `provider.go`, `storage.go`, `module.go`: `NewClient` answers an `*awss3.Client` wrapping the minio client, where it answered `*minio.Client`; `EnsureBucket`, `NewStorage` and `ModuleConfig.Client` take it, and `Client.Raw()` answers the `*minio.Client` for a call the module does not wrap, so minio's type reaches the frozen surface only there. A zero `Client{}` is refused as no client, naming the argument.

### Fixed

- `storage.go`: a part read past a non-seekable `Put`'s declared size is judged against that size before the part count, so a body of exactly 16 MiB × 10,000 declared bytes carrying more is answered `ErrDeclaredSizeMismatch`, where its look-ahead byte opened part 10,001 and the put was answered "more than ten thousand parts"; the upload is aborted as before.
- `plaintext_endpoint.go`: a storage used under a configuration naming no kernel writes its plaintext warning, where reading the ignored codes panicked.
- `storage.go`: a multipart `Put`, of unknown size or of a known one past 16 MiB, refuses a body answering no byte and no error a hundred times in a row as `object storage body stalled`, the guard the size-checked path had, where it spun a core without end under a context with no deadline.
- `storage.go`: a failed multipart `Put` aborts its own upload by id, where a cancelled one removed every incomplete upload of the key and so aborted a concurrent `Put` of the same key, and any other failure aborted nothing; the upload is driven part by part through `minio.Core`, each part with its `Content-MD5`, a known size read no further than one byte past it, a body cut mid-read refused, a body past ten thousand parts refused, and a known size above 5 TiB refused before anything is read. See the framework's `UPGRADE.md`.
- `storage.go`: `Put` of a body of unknown size, a negative `size`, names a part size of 16 MiB, where the part size was left to the client, which sizes it for the largest object s3 holds and allocated a buffer of about 528 MiB for every such put; an object put this way is bounded at ten thousand parts, 156.25 GiB (160,000 MiB).
- `plaintext_endpoint.go`: the plaintext endpoint warning names `Config.Insecure`, where it told the reader to set `Secure`, a field the fourth major no longer has.
- `plaintext_endpoint.go`: the plaintext endpoint warning is written once per endpoint host per process, where each storage over the same client wrote its own, so an application registering the module and building a storage of its own over one client wrote it twice.
- `storage.go`: an upload body's read error whose `Unwrap` chain reaches itself no longer holds the goroutine that checks the body's end.
- `provider.go`: `EnsureBucket` refuses a nil client and an empty bucket naming the argument, where it panicked inside the client or asked the store about an unnamed bucket.
- a size mismatch found on the multipart path is answered bare under `storagecontract.ErrDeclaredSizeMismatch`, as the single-shot path answers it, where it came wrapped in `object storage put failed`; every size mismatch carries the sentinel.
- `storage.go`: a single-request `Put`, a known size up to 16 MiB, of a body shorter than its declared size answers `storagecontract.ErrDeclaredSizeMismatch` in the chain, before any request when the body is seekable or spooled, where minio's short read answered `object storage put failed`, as the local storage and the multipart path already answer it.
- a multipart put, an unknown size or a body past 16 MiB, stops reading its body at the runtime context's end while a part is read, where it filled the whole part first.
- the plaintext endpoint warning is judged per module, shared by its boot record and the storages it registers, so a second application in one process names the endpoint too; storages built with `NewStorage` keep one judgement per process.
- `Config` redacts `AccessKey` and `SecretKey` when marshalled as JSON.
- `storage.go`: a single-request `Put` of a non-seekable body whose source answers its last declared byte beside a read error, a `MaxBytesReader` capped at the declared size over a longer body, answers that error, where the upload succeeded cut to the declared size.

### Security

- `go.mod`: `golang.org/x/net` is raised from `v0.62.0` to `v0.64.0`, the version that fixes GO-2026-7051 and GO-2026-7052, with `golang.org/x/crypto` `v0.60.0`, which it requires.
- `go.mod`: `golang.org/x/crypto` v0.52.0, `golang.org/x/net` v0.55.0 and `github.com/klauspost/compress` v1.18.7, past the versions the advisories name. None of them reached code this module calls.
- `go.mod`: `golang.org/x/text` v0.41.0, the first release no Go vulnerability advisory names, which `minio-go` reaches through `golang.org/x/net/idna`.
- `go.mod`: `github.com/klauspost/compress` is raised from `v1.18.7` to `v1.20.2`, the version that fixes GO-2026-6865, `golang.org/x/net` from `v0.55.0` to `v0.62.0`, the one that fixes GO-2026-5026, GO-2026-5942, GO-2026-6603, GO-2026-6610, GO-2026-6611, GO-2026-6612, GO-2026-6617, GO-2026-6860 and GO-2026-6866, and `golang.org/x/crypto` from `v0.52.0` to `v0.59.0`, the first tagged one that fixes GO-2026-6303, GO-2026-5932, GO-2026-6354 and GO-2026-6355; the x/net and x/crypto versions require go 1.26, which the module now declares, and `golang.org/x/sys` and `golang.org/x/text` follow to `v0.50.0` and `v0.44.0`, the versions they require. The module-level vulnerability baseline holds no row of this module.

### Documentation

- `README.md`: the refusal of a `Region` or a `BootFailure` without `Enabled`; the GoDoc keeps one short line. The GoDoc of `PutSpoolLimit`, `UnknownSizePartSize` and `EnsureBucketOptions` keeps one short line too.

[Unreleased]: https://github.com/precision-soft/melody/compare/integrations/aws/s3/v4.0.0-rc.2...HEAD

[v4.0.0-rc.2]: https://github.com/precision-soft/melody/compare/integrations/aws/s3/v4.0.0-rc.1...integrations/aws/s3/v4.0.0-rc.2

[v4.0.0-rc.1]: https://github.com/precision-soft/melody/releases/tag/integrations/aws/s3/v4.0.0-rc.1
