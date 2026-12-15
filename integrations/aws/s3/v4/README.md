# Melody AWS S3 integration (v4)

An S3-compatible implementation of the Melody core [`storage`](https://github.com/precision-soft/melody) contract, backed by [`minio-go`](https://github.com/minio/minio-go). Works with MinIO and AWS S3 (and any S3-compatible service).

It implements `storage/contract.Storage`, so application code written against the core abstraction can use local disk in development and object storage in production without changes.

## Version lines

This integration ships for the third and the fourth major (`github.com/precision-soft/melody/integrations/aws/s3/v4`); no v1 or v2 bindings are currently planned.

## Installation

```bash
go get github.com/precision-soft/melody/integrations/aws/s3/v4
```

```go
import awss3 "github.com/precision-soft/melody/integrations/aws/s3/v4"
```

## Usage

```go
client, clientErr := awss3.NewClient("s3.example.com", awss3.Config{
    AccessKey: "...",
    SecretKey: "...",
})
if nil != clientErr {
    return clientErr
}

if ensureErr := awss3.EnsureBucket(runtimeInstance, client, "documents", awss3.EnsureBucketOptions{}); nil != ensureErr {
    return ensureErr
}

store := awss3.NewStorage(client, "documents", awss3.StorageConfig{})

documents := storage.For(runtimeInstance, store)

putErr := documents.Put("labels/awb-123.pdf", reader, size, storagecontract.PutOptions{
    ContentType: "application/pdf",
})

url, presignErr := documents.PresignedUrl("labels/awb-123.pdf", storagecontract.PresignOptions{Expiry: bound.Of(15 * time.Minute)})
```

`NewClient` answers an `*awss3.Client`, which `EnsureBucket`, `NewStorage` and `ModuleConfig.Client` take; `client.Raw()` answers the `*minio.Client` under it for a call the module does not wrap, the one way minio's type reaches an application. A zero `awss3.Client{}` is refused as no client, naming the argument.

### Transport security

The zero `Config` dials **https**. `Config.Insecure` selects plain http: credentials and objects cross the network in clear, and every presigned url is `http://`, so set it only for `localhost` or a loopback address. A plain http endpoint anywhere else — a private address and a single-label host such as a compose service name included — is named once per application, by the module's boot record and the storages it registers, or once per process by the storages built with `NewStorage`, at WARNING, with `bootWarning=aws.s3.plaintextEndpoint` and the endpoint's host in the record, never a credential. The module declares the code as a [boot warning](../../../../v4/.documentation/package/SECURITY.md#boot-warnings): over its `Client` it adds the warning at boot, written with the framework's own, and a storage built with `NewStorage` names it at the first use of one of its doors. An http or a cli process leaves it out under `MELODY_BOOT_WARNINGS_IGNORED=aws.s3.plaintextEndpoint`, on both
paths; the code is accepted in that list only while the module is registered. Two storages over one host, or the module and a
storage over the same host, name it once. The endpoint is read from the client itself.

`EnsureBucket` runs its calls under the runtime's context, bounded by `EnsureBucketOptions.OperationTimeout` (`30s` by default, unlimited admitted; the module hands `StorageConfig.OperationTimeout`), and refuses a nil runtime, a nil client and an empty bucket, naming the argument. The module checks the bucket itself with `ModuleConfig{BucketCheck: awss3.BucketCheckConfig{Enabled: true, Region: region}}`: the storage's provider ensures the bucket under the runtime of whoever resolves the storage before answering it, and the storage is built at boot by an http process; a command checks the bucket at its first use of the storage unless the mode is `container.BootFailureFailsBoot`. `BucketCheckConfig.BootFailure` is the mode of that build: the default, `container.BootFailureWarns`, boots with a warning when the bucket cannot be ensured and has the first use of the storage check it again; `container.BootFailureFailsBoot` stops the boot. An application calling `EnsureBucket` from a provider
of its own puts that provider on the resolution path of what uses the bucket, so it heals. `EnsureBucketOptions.Region` is the region a
missing bucket is created in; left empty, minio creates it in the client's region, and in `us-east-1` when the client names none either. A `Region` or a `BootFailure` set without `Enabled` is refused.

### Plug-and-play registration

The module registers the S3 backend under the core `storage.ServiceStorage` service name, so a handler binds it with `storage.FromRuntime(runtimeInstance)`, which answers the view and its error, and a provider resolves it with `storage.StorageMustFromResolver`; one `RegisterModule` call registers the storage service (an empty `ModuleConfig{}` registers nothing; a bucket or a storage configuration with no client, or a configured client with an empty bucket or a limit outside its rule is refused at boot):

```go
app.RegisterModule(awss3.NewModule(awss3.ModuleConfig{Client: client, Bucket: "documents"}))
```

`StorageConfig` declares the storage's bounds, each its default when left out and refused at `NewStorage` and through the module, naming the field, when below its minimum or, `OperationTimeout` aside, unlimited:

| Field                   | Meaning                                                                                                                                                                | Default  |
|-------------------------|------------------------------------------------------------------------------------------------------------------------------------------------------------------------|----------|
| `PutSpoolLimit`         | what a `Put` may hold in memory: a non-seekable body declared at or below it is buffered, a larger one streams                                                         | `16 MiB` |
| `MultipartAbortTimeout` | the bound of the detached abort of the multipart upload a failed `Put` started                                                                                         | `10s`    |
| `UnknownSizePartSize`   | the part size of a `Put` whose size is negative, unknown: the buffer it holds; 5 MiB to 5 GiB, unlimited refused                                                       | `16 MiB` |
| `OperationTimeout`      | the bound of each `Stat`, `Delete` and `PresignedUrl` and of the module's bucket check; unlimited admitted, `Put` and `Get` streaming under the caller's context alone | `30s`    |

## Footguns & caveats

- `NewClient` refuses an empty `AccessKey` or `SecretKey`: minio reads either empty credential as a request for **anonymous** access rather than an error, so a missing env var would boot cleanly and fail much later with a bare `AccessDenied`. Build the minio client directly if anonymous access is genuinely what you want.
- `Config` redacts `AccessKey` and `SecretKey` in every `fmt` rendering (`String`/`Format`) and when marshalled as json (`MarshalJSON`, a set secret written `[redacted]`): a config dropped into a log or an error context shows each secret only as set-or-not, never the value.
- `EnsureBucket` treats a lost creation race as success once a re-check confirms the bucket is usable — two replicas booting together no longer fail the loser — while a name owned by another account keeps failing.
- Neither the client nor `Storage` expose a `Close`: minio-go offers none, so the client's pooled connections live until idle timeout or process exit. This is a property of the underlying SDK, not a forgotten teardown door.
- `Put` with a negative size streams a body of unknown length in parts of `UnknownSizePartSize`, 16 MiB by default, one part in memory at a time, up to ten thousand parts, 156.25 GiB at the default; a body past that is refused and its upload aborted. A body of known size above 5 TiB, the largest object a bucket stores, is refused before anything is read.
- `Put` enforces the size you declare. A seekable body (`*bytes.Reader`, `*strings.Reader`, `multipart.File`, `*os.File`) is measured before the upload; a non-seekable one (an `http.Request.Body`) is checked as it streams and the upload is cut off before its last byte if the body turns out to be longer, so a wrong size never leaves a truncated object at the key. A body longer or shorter than declared is refused under `storagecontract.ErrDeclaredSizeMismatch`, before any request when it is seekable or spooled. Memory does not scale with the body: a declared size at or below `StorageConfig.PutSpoolLimit`, 16 MiB by default, is buffered so it can be rejected before any request, anything larger streams and is cut off mid-upload. Whether the upload goes up as one request or multipart is this storage's decision, whatever the limit: a known size up to 16 MiB is one request, a larger or unknown one runs the storage's own multipart upload, described below. Pass `-1` when the size is unknown and
  the client streams the object with no size check.
- A `Put` above 16 MiB, or of unknown size, runs its own multipart upload: parts of 16 MiB, raised in whole MiB so a known size fits ten thousand parts, or of `UnknownSizePartSize` for an unknown one, each read whole into one buffer of that size and sent with its `Content-MD5`, which the bucket checks. A body of unknown size that ends inside its first part, at most 16 MiB, is stored in one request. A known size is read through a limit one byte past it, so a longer body is refused before its tail goes up, and a shorter one before the upload completes; a failure of the body itself, an `http.Request.Body` cut mid-read included, refuses the put. When the upload fails, `Put` aborts that upload by its own id on a context detached from the request, so a concurrent `Put` of the same key keeps its upload; a failed abort is left to the bucket's lifecycle rule.
- `Get` answers the object after its `HEAD`, the one minio sends as the object's first call, so a missing object fails fast instead of erroring only on first read, and `Object.Info` comes from that `HEAD`'s headers: a download is one `HEAD` and one `GET`. `Stat` sends the `HEAD` alone. The info carries the bucket's `ETag` without its quotes as `EntityTag`, the content type the `Put` declared, `application/octet-stream` when it declared none, as the store and minio default it, the size, the modification time and the key asked. Close `Object.Body`. A negative `GetOptions.Range` is refused before any request; a range is read from the same `HEAD`'s size: the `GET` asks from the offset to the end and the body is cut at the length and ends the request at its close, and a range at or past the end is refused with `storagecontract.ErrRangeNotSatisfiable` before any `GET`.
- A key that names no object, `NoSuchKey` or a bodiless 404, answers `storagecontract.ErrObjectNotFound` in the chain at `Get` and `Stat`; a 403, a missing bucket or a transport failure never carries it. A `HEAD` has no body, so a 404 of a missing bucket reads like an absent key unless the server names the bucket, as MinIO does: the absence is confirmed by one `HEAD` of the bucket, sent only after an object's 404, and a bucket that is gone answers `object storage bucket does not exist`. `Delete` of an absent key answers `nil`.
- `PresignedUrl` takes a `storagecontract.PresignOptions`: `Expiry` is 15 minutes when left out, at least 1s and at most 7 days, the ceiling of an S3 signature, refused naming `PresignOptions.Expiry` before minio is asked; `Method` is `http.MethodGet`, a download link, when left out, or `http.MethodPut`, an upload link of the key, any other refused with `storagecontract.ErrPresignUnsupported`. An upload link binds neither a content type nor a size. Signing is local arithmetic when the client names its region.
- A bucket has no directories: a key that is only a prefix of other objects names no object, so `Get` and `Stat` answer `ErrObjectNotFound`, `Delete` sends the bucket's delete for it, which removes nothing and succeeds as for any absent key, and `storage.Bound.Exists` answers `false`. This storage never answers `storagecontract.ErrKeyIsDirectory`, the refusal `LocalStorage` returns for a key naming a directory.
- A key is folded the way `LocalStorage` folds it (backslash to slash, `.` and empty segments and a leading slash folded away), and a key that carries a `..` segment is refused by name at every door before the bucket is asked, so a key that climbs out of one prefix never addresses an object under another.
- The integration test (`storage_test.go`) is skipped unless `MINIO_ENDPOINT` (and `MINIO_ACCESS_KEY`/`MINIO_SECRET_KEY`) are set; it was verified against MinIO and LocalStack (the dev `docker-compose.yml` ships a LocalStack `s3` service).
