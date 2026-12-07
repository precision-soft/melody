package awss3

import (
    "bufio"
    "bytes"
    "context"
    "crypto/md5"
    "encoding/base64"
    "errors"
    "io"
    "net/http"
    "net/url"
    "path"
    "strings"
    "sync/atomic"
    "time"

    "github.com/minio/minio-go/v7"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    storagecontract "github.com/precision-soft/melody/v4/storage/contract"
)

/* normalizes a key the same way LocalStorage does (backslash to slash, "." and empty segments folded, the leading slash stripped) so a key both backends accept addresses the same object on both; LocalStorage alone also refuses a key of its reserved .melody-storage- temp namespace, which an object store keeps no temp objects in. A ".." segment is refused by name, as LocalStorage refuses it: folded, "tenant-b/../tenant-a/secret.txt" addressed the object of "tenant-a/secret.txt", crossing an application that isolates its callers by key prefix, and a presigned URL must never carry a segment the client collapses into a different signed path. */
func normalizeObjectKey(key string) (string, error) {
    normalized := strings.ReplaceAll(key, "\\", "/")

    for _, segment := range strings.Split(normalized, "/") {
        if ".." == segment {
            return "", exception.NewError("object storage key carries a \"..\" segment", map[string]any{"key": key}, nil)
        }
    }
    cleaned := strings.TrimPrefix(path.Clean("/"+normalized), "/")

    if "" == cleaned || "." == cleaned {
        return "", exception.NewError("object storage key is empty or invalid", map[string]any{"key": key}, nil)
    }

    return cleaned, nil
}

/* StorageConfig declares the storage's bounds. A limit outside its rule is refused at NewStorage, and at the module's registration, naming the field. */
type StorageConfig struct {
    /* PutSpoolLimit is what a Put may hold in memory: a body that cannot seek, declared at or below it, is spooled and sized in full before the upload, while a larger one is streamed under an over-read check that cuts the upload off. 16 MiB by default, minio's part size, at least 1, unlimited refused, since it is a memory bound. A body at or below 16 MiB goes up as one request and a larger one, or one of unknown size, as a multipart upload this storage drives, whatever the limit. */
    PutSpoolLimit bound.Count

    /* MultipartAbortTimeout bounds the detached abort of the multipart upload a failed Put started: 10s by default, at least 1ms, unlimited refused. The abort is one DELETE of that upload's id, so a bucket that is answering at all finishes it in milliseconds; the window only has to survive one slow round trip, and be short enough that an unresponsive bucket cannot hold the caller's goroutine after the request it belonged to is already gone. */
    MultipartAbortTimeout bound.Duration

    /* OperationTimeout bounds each Stat, Delete and PresignedUrl and the module's bucket check: 30s by default, at least 1ms, unlimited admitted. Put and Get stream a body of any size and stay under the caller's context. */
    OperationTimeout bound.Duration

    /* UnknownSizePartSize is the part size of a Put whose size is negative, unknown: the buffer one such put holds, and a tenth of a thousandth of the largest object it can write, s3 taking ten thousand parts. 16 MiB by default, 5 MiB, the smallest part s3 takes, to 5 GiB, the largest, unlimited refused. A body of a known size is parted at 16 MiB, raised in whole MiB so it fits ten thousand parts. */
    UnknownSizePartSize bound.Count
}

var putSpoolLimitRule = bound.Rule[int]{
    Name:    "StorageConfig.PutSpoolLimit",
    Default: 16 * 1024 * 1024,
    Minimum: 1,
}

var unknownSizePartSizeRule = bound.Rule[int]{
    Name:    "StorageConfig.UnknownSizePartSize",
    Default: minioPartSize,
    Minimum: 5 * 1024 * 1024,
    Maximum: 5 * 1024 * 1024 * 1024,
}

var multipartAbortTimeoutRule = bound.Rule[time.Duration]{
    Name:    "StorageConfig.MultipartAbortTimeout",
    Default: 10 * time.Second,
    Minimum: bound.TimeoutMinimum,
}

var operationTimeoutRule = bound.Rule[time.Duration]{
    Name:              "StorageConfig.OperationTimeout",
    Default:           30 * time.Second,
    Minimum:           bound.TimeoutMinimum,
    UnlimitedAdmitted: true,
}

type resolvedStorageConfig struct {
    putSpoolLimit         int64
    multipartAbortTimeout time.Duration
    unknownSizePartSize   uint64
    operationTimeout      bound.Resolved[time.Duration]
}

/* boundedContext answers ctx under the timeout, or a cancel of its own when the timeout is unlimited */
func boundedContext(ctx context.Context, timeout bound.Resolved[time.Duration]) (context.Context, context.CancelFunc) {
    if true == timeout.Unlimited {
        return context.WithCancel(ctx)
    }

    return context.WithTimeout(ctx, timeout.Value)
}

func resolveStorageConfig(config StorageConfig) (resolvedStorageConfig, error) {
    putSpoolLimit, putSpoolLimitErr := bound.Resolve(config.PutSpoolLimit, putSpoolLimitRule)
    if nil != putSpoolLimitErr {
        return resolvedStorageConfig{}, putSpoolLimitErr
    }

    multipartAbortTimeout, multipartAbortTimeoutErr := bound.Resolve(config.MultipartAbortTimeout, multipartAbortTimeoutRule)
    if nil != multipartAbortTimeoutErr {
        return resolvedStorageConfig{}, multipartAbortTimeoutErr
    }

    unknownSizePartSize, unknownSizePartSizeErr := bound.Resolve(config.UnknownSizePartSize, unknownSizePartSizeRule)
    if nil != unknownSizePartSizeErr {
        return resolvedStorageConfig{}, unknownSizePartSizeErr
    }

    operationTimeout, operationTimeoutErr := bound.Resolve(config.OperationTimeout, operationTimeoutRule)
    if nil != operationTimeoutErr {
        return resolvedStorageConfig{}, operationTimeoutErr
    }

    return resolvedStorageConfig{
        putSpoolLimit:         int64(putSpoolLimit.Value),
        multipartAbortTimeout: multipartAbortTimeout.Value,
        unknownSizePartSize:   uint64(unknownSizePartSize.Value),
        operationTimeout:      operationTimeout,
    }, nil
}

/* NewStorage builds the storage over a bucket; a nil client, an empty bucket and a limit outside its rule panic, naming what they refuse. */
func NewStorage(client *minio.Client, bucket string, config StorageConfig) *Storage {
    if nil == client {
        exception.Panic(exception.NewError("object storage client is nil", exceptioncontract.Context{"argument": "client"}, nil))
    }

    if "" == bucket {
        exception.Panic(exception.NewError("object storage bucket is empty", exceptioncontract.Context{"argument": "bucket"}, nil))
    }

    resolved, resolveErr := resolveStorageConfig(config)
    if nil != resolveErr {
        exception.Panic(exception.FromError(resolveErr))
    }

    return newStorage(client, bucket, resolved)
}

func newStorage(client *minio.Client, bucket string, resolved resolvedStorageConfig) *Storage {
    return &Storage{
        client:                   client,
        bucket:                   bucket,
        config:                   resolved,
        plaintextEndpointWarning: plaintextEndpointWarningOf(client),
    }
}

type Storage struct {
    client *minio.Client
    bucket string
    config resolvedStorageConfig
    /* plaintextEndpointWarning is written once at the first use of a door, nil over an https or a loopback endpoint */
    plaintextEndpointWarning *plaintextEndpointWarning
}

func (instance *Storage) Put(
    runtimeInstance containercontract.Runtime,
    key string,
    reader io.Reader,
    size int64,
    options storagecontract.PutOptions,
) error {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "awss3.Storage.Put"); nil != refuseErr {
        return refuseErr
    }

    instance.plaintextEndpointWarning.write(runtimeInstance)

    normalizedKey, keyErr := normalizeObjectKey(key)
    if nil != keyErr {
        return keyErr
    }

    /* a body longer than its declared size must never complete: minio would store it truncated and report success, replacing the object */
    body, streaming, bodyErr := validatedPutBody(runtimeInstance.Context(), key, reader, size, instance.config.putSpoolLimit)
    if nil != bodyErr {
        return bodyErr
    }

    var putErr error
    if 0 > size || minioPartSize < size {
        putErr = instance.putMultipart(runtimeInstance.Context(), key, normalizedKey, body, size, options.ContentType)
    } else {
        /* minio's single-shot putObject uploads an io.ReaderAt and io.Seeker body through ReadAt, so the body is handed over as an io.LimitReader, which takes the sequential path and consumes exactly size bytes */
        _, putErr = instance.client.PutObject(
            runtimeInstance.Context(),
            instance.bucket,
            normalizedKey,
            boundedPutReader(body, size),
            size,
            minio.PutObjectOptions{ContentType: options.ContentType},
        )
    }

    if nil != putErr {
        /* the body cut the upload off itself: report the size mismatch the caller can act on, not the transport failure it surfaced as */
        if nil != streaming && true == streaming.rejected.Load() {
            return declaredSizeMismatchError(key, size)
        }

        return exception.NewError("object storage put failed", map[string]any{"key": key, "bucket": instance.bucket}, putErr)
    }

    return nil
}

/* minioPartSize is minio's part size for a body of a known size, which goes up as one request below it and multipart above, and the default of StorageConfig.UnknownSizePartSize */
const minioPartSize = 16 * 1024 * 1024

/* maximumMultipartParts is the most parts one upload holds */
const maximumMultipartParts = 10000

/* multipartPartSize is minio's part for a known size, raised in whole MiB so the body fits ten thousand parts, and the configured part for an unknown size, whose object is bounded at ten thousand of them */
func multipartPartSize(size int64, unknownSizePartSize uint64) int64 {
    if 0 > size {
        return int64(unknownSizePartSize)
    }

    partSize := int64(minioPartSize)
    if size > partSize*maximumMultipartParts {
        const mebibyte = 1024 * 1024
        partSize = ((size/maximumMultipartParts)/mebibyte + 1) * mebibyte
    }

    return partSize
}

/* maximumObjectSize is the largest object an S3 bucket stores, 5 TiB */
const maximumObjectSize = int64(5) * 1024 * 1024 * 1024 * 1024

/* sourceFailureReader records the failure of the body itself, so a body cut mid-read with io.ErrUnexpectedEOF is told apart from io.ReadFull's short last part */
type sourceFailureReader struct {
    source  io.Reader
    failure error
}

func (instance *sourceFailureReader) Read(buffer []byte) (int, error) {
    read, readErr := instance.source.Read(buffer)
    if nil != readErr && false == errors.Is(readErr, io.EOF) {
        instance.failure = readErr
    }

    return read, readErr
}

/* readPart fills the buffer from the body and answers whether the body ended, a failure of the body itself answered as the error */
func readPart(body *sourceFailureReader, buffer []byte) (int, bool, error) {
    read, readErr := io.ReadFull(body, buffer)
    if nil != body.failure {
        return read, true, body.failure
    }

    if nil == readErr {
        return read, false, nil
    }

    if true == errors.Is(readErr, io.EOF) || true == errors.Is(readErr, io.ErrUnexpectedEOF) {
        return read, true, nil
    }

    return read, true, readErr
}

/* putMultipart drives the upload through its own upload id, so a failure aborts this upload alone, never another upload of the same key a concurrent Put runs. Parts are read whole into one buffer of the part size and each carries its Content-MD5, which the bucket checks. A known size is read through a limit one byte past it, so a body longer than declared is refused before its tail is uploaded, and a body shorter is refused before the upload completes. A body that ends inside its first part, at most 16 MiB, is stored in one request; a failure of the body itself refuses the put. */
func (instance *Storage) putMultipart(ctx context.Context, key string, normalizedKey string, source io.Reader, size int64, contentType string) error {
    if maximumObjectSize < size {
        return exception.NewError("object storage put is larger than an object can be", map[string]any{"key": key, "size": size, "maximumSize": maximumObjectSize}, nil)
    }

    if 0 <= size {
        source = io.LimitReader(source, size+1)
    }

    body := &sourceFailureReader{source: source}
    partSize := multipartPartSize(size, instance.config.unknownSizePartSize)
    buffer := make([]byte, partSize)

    read, ended, readErr := readPart(body, buffer)
    if nil != readErr {
        return readErr
    }

    if true == ended && int64(read) <= minioPartSize {
        if 0 <= size && int64(read) != size {
            return declaredSizeMismatchError(key, size)
        }

        _, putErr := instance.client.PutObject(ctx, instance.bucket, normalizedKey, bytes.NewReader(buffer[:read]), int64(read), minio.PutObjectOptions{ContentType: contentType})

        return putErr
    }

    core := minio.Core{Client: instance.client}

    uploadId, initiateErr := core.NewMultipartUpload(ctx, instance.bucket, normalizedKey, minio.PutObjectOptions{ContentType: contentType})
    if nil != initiateErr {
        return initiateErr
    }

    parts := make([]minio.CompletePart, 0)
    total := int64(0)

    for partNumber := 1; ; partNumber++ {
        if 0 < read {
            if maximumMultipartParts < partNumber {
                instance.abortMultipartUpload(ctx, normalizedKey, uploadId)

                return exception.NewError("object storage body holds more than ten thousand parts", map[string]any{"key": key, "partSize": partSize}, nil)
            }

            total += int64(read)
            if 0 <= size && total > size {
                instance.abortMultipartUpload(ctx, normalizedKey, uploadId)

                return declaredSizeMismatchError(key, size)
            }

            digest := md5.Sum(buffer[:read])
            part, partErr := core.PutObjectPart(ctx, instance.bucket, normalizedKey, uploadId, partNumber, bytes.NewReader(buffer[:read]), int64(read), minio.PutObjectPartOptions{Md5Base64: base64.StdEncoding.EncodeToString(digest[:])})
            if nil != partErr {
                instance.abortMultipartUpload(ctx, normalizedKey, uploadId)

                return partErr
            }

            parts = append(parts, minio.CompletePart{PartNumber: part.PartNumber, ETag: part.ETag})
        }

        if true == ended {
            break
        }

        read, ended, readErr = readPart(body, buffer)
        if nil != readErr {
            instance.abortMultipartUpload(ctx, normalizedKey, uploadId)

            return readErr
        }
    }

    if 0 <= size && total != size {
        instance.abortMultipartUpload(ctx, normalizedKey, uploadId)

        return declaredSizeMismatchError(key, size)
    }

    if _, completeErr := core.CompleteMultipartUpload(ctx, instance.bucket, normalizedKey, uploadId, parts, minio.PutObjectOptions{ContentType: contentType}); nil != completeErr {
        instance.abortMultipartUpload(ctx, normalizedKey, uploadId)

        return completeErr
    }

    return nil
}

/* abortMultipartUpload aborts this Put's own upload on a context detached from the request, which may be the very cancellation that failed it, under StorageConfig.MultipartAbortTimeout; a failed abort is not reported, the bucket's lifecycle rule sweeping what it leaves */
func (instance *Storage) abortMultipartUpload(ctx context.Context, normalizedKey string, uploadId string) {
    abortContext, cancelAbort := context.WithTimeout(context.WithoutCancel(ctx), instance.config.multipartAbortTimeout)
    defer cancelAbort()

    _ = minio.Core{Client: instance.client}.AbortMultipartUpload(abortContext, instance.bucket, normalizedKey, uploadId)
}

/* validatedPutBody prepares the body handed to minio so a declared size shorter than the body never leaves a truncated object at the key. A seekable body is sized in place and streamed; one that cannot seek is wrapped in a reader that withholds the last declared byte once it finds more behind it, drained first when its declared size is at or below putSpoolLimit, streamed with the over-read cutting the upload off above it. A negative size is streamed unvalidated; a body shorter than declared is refused by minio on the single-request path and by the total check on the multipart path. */
func validatedPutBody(ctx context.Context, key string, reader io.Reader, size int64, putSpoolLimit int64) (io.Reader, *sizeCheckedReader, error) {
    if 0 > size {
        return reader, nil, nil
    }

    if seeker, isSeeker := reader.(io.Seeker); true == isSeeker {
        remaining, measured, seekErr := seekableRemainingLength(seeker)
        if nil != seekErr {
            return nil, nil, exception.NewError("object storage put body could not be measured", map[string]any{"key": key}, seekErr)
        }

        if true == measured {
            if size < remaining {
                return nil, nil, declaredSizeMismatchError(key, size)
            }

            return reader, nil, nil
        }
    }

    checked := newSizeCheckedReader(ctx, key, reader, size)

    if putSpoolLimit < size {
        return checked, checked, nil
    }

    var spooled bytes.Buffer

    if _, copyErr := io.Copy(&spooled, checked); nil != copyErr {
        if true == checked.rejected.Load() {
            return nil, nil, copyErr
        }

        return nil, nil, exception.NewError("object storage put body could not be spooled", map[string]any{"key": key}, copyErr)
    }

    return bytes.NewReader(spooled.Bytes()), nil, nil
}

/* sizeCheckLookahead is the smallest buffer bufio accepts and all the lookahead a size check needs: one byte past the declared size. A read larger than that buffer goes straight into the caller's buffer, so a streaming body is never copied through it. */
const sizeCheckLookahead = 16

/* maximumEmptyBodyRead bounds consecutive (0, nil) reads from a body. Such a read is legal and only means nothing happened, but a reader that returns it forever would otherwise spin a core with no bound and no deadline, so the body is declared stalled instead. */
const maximumEmptyBodyRead = 100

func newSizeCheckedReader(ctx context.Context, key string, source io.Reader, size int64) *sizeCheckedReader {
    return &sizeCheckedReader{
        key:       key,
        size:      size,
        source:    bufio.NewReaderSize(&contextBoundReader{ctx: ctx, source: source}, sizeCheckLookahead),
        remaining: size,
    }
}

/* sizeCheckedReader yields exactly the declared number of bytes and stops one byte short the moment the body holds more, so the upload is short of its announced length and the bucket commits nothing at the key. Every read is bounded in size, and the context is honoured between reads; a source whose Read blocks is ended only by its own closer, so hand it a body a timeout bounds, as the server's read timeout bounds an http.Request.Body — closing an arbitrary io.Reader is not the storage's to do. */
type sizeCheckedReader struct {
    key        string
    size       int64
    source     *bufio.Reader
    remaining  int64
    emptyReads int
    rejected   atomic.Bool
}

func (instance *sizeCheckedReader) Read(buffer []byte) (int, error) {
    if 0 == len(buffer) {
        return 0, nil
    }

    if 0 == instance.remaining {
        return 0, instance.endOfBody()
    }

    if 1 == instance.remaining {
        if guardErr := instance.guardLastByte(); nil != guardErr {
            return 0, guardErr
        }
    }

    limit := instance.remaining
    if 1 < limit {
        limit--
    }

    if int64(len(buffer)) < limit {
        limit = int64(len(buffer))
    }

    read, readErr := instance.source.Read(buffer[:limit])
    instance.remaining -= int64(read)

    if 0 < read || nil != readErr {
        instance.emptyReads = 0

        return read, readErr
    }

    instance.emptyReads++
    if maximumEmptyBodyRead <= instance.emptyReads {
        return 0, exception.NewError("object storage body stalled", map[string]any{"key": instance.key}, nil)
    }

    return 0, nil
}

/* guardLastByte withholds the final declared byte until the body is known to end there. Withholding it IS the atomicity mechanism: an over-read leaves the upload short of the content length it announced, so a single-shot put is refused by the bucket and a multipart upload is aborted, and nothing ever appears at the key. It reads like an off-by-one and is not one. A peek that comes up empty is the body ending early, which minio refuses on its own. */
func (instance *sizeCheckedReader) guardLastByte() error {
    peeked, peekErr := instance.source.Peek(2)
    if 1 < len(peeked) {
        return instance.reject()
    }

    if 0 == len(peeked) {
        return peekErr
    }

    return nil
}

/* endOfBody reports the body's end, or the size mismatch when it still yields data past the declared size — the state a zero-sized declaration lands in immediately. A probe that fails with anything but a clean end is surfaced rather than folded into io.EOF: reporting EOF there would fabricate an exact-match verdict for a body whose length past the boundary is unknown, which is the one question this reader exists to answer. */
func (instance *sizeCheckedReader) endOfBody() error {
    peeked, peekErr := instance.source.Peek(1)
    if 0 < len(peeked) {
        return instance.reject()
    }

    if nil != peekErr && false == exception.ChainIs(peekErr, io.EOF) {
        return peekErr
    }

    return io.EOF
}

func (instance *sizeCheckedReader) reject() error {
    instance.rejected.Store(true)

    return declaredSizeMismatchError(instance.key, instance.size)
}

/* contextBoundReader stops feeding a body once the runtime context is done, so a client that stalls mid-upload cannot pin the spool or the upload past the request it belongs to. */
type contextBoundReader struct {
    ctx    context.Context
    source io.Reader
}

func (instance *contextBoundReader) Read(buffer []byte) (int, error) {
    if ctxErr := instance.ctx.Err(); nil != ctxErr {
        return 0, ctxErr
    }

    return instance.source.Read(buffer)
}

/* seekableRemainingLength measures the rest of a seekable body without reading it: capture the offset, probe the end, restore the offset. A seek that fails leaves the offset untouched, so a reader that only pretends to seek reports no length and the caller falls back to checking the size as the body is read; a failed restore is fatal instead, because the body would otherwise be uploaded from the wrong offset. */
func seekableRemainingLength(seeker io.Seeker) (int64, bool, error) {
    current, currentErr := seeker.Seek(0, io.SeekCurrent)
    if nil != currentErr {
        return 0, false, nil
    }

    end, endErr := seeker.Seek(0, io.SeekEnd)
    if nil != endErr {
        return 0, false, nil
    }

    if _, restoreErr := seeker.Seek(current, io.SeekStart); nil != restoreErr {
        return 0, false, restoreErr
    }

    if end < current {
        return 0, false, nil
    }

    return end - current, true, nil
}

func declaredSizeMismatchError(key string, size int64) error {
    return exception.NewError(
        "storage object size does not match the declared size",
        map[string]any{"key": key, "declared": size},
        nil,
    )
}

/* boundedPutReader wraps the body handed to minio in an io.LimitReader capped at the declared size. The wrapper is neither an io.ReaderAt nor an io.Seeker, so it defeats minio's single-shot SectionReader/ReadAt optimization and forces the sequential path, which consumes the body one part buffer at a time and lets a size-checked body cut the upload off mid-flight. The cap also bounds what minio can store at exactly `size`. A negative size means "unknown length" and is streamed whole with no cap. */
func boundedPutReader(reader io.Reader, size int64) io.Reader {
    if 0 <= size {
        return io.LimitReader(reader, size)
    }

    return reader
}

func (instance *Storage) Get(
    runtimeInstance containercontract.Runtime,
    key string,
    options storagecontract.GetOptions,
) (storagecontract.Object, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "awss3.Storage.Get"); nil != refuseErr {
        return storagecontract.Object{}, refuseErr
    }

    instance.plaintextEndpointWarning.write(runtimeInstance)

    normalizedKey, keyErr := normalizeObjectKey(key)
    if nil != keyErr {
        return storagecontract.Object{}, keyErr
    }

    if negativeErr := storagecontract.RefuseNegativeByteRange(options.Range); nil != negativeErr {
        return storagecontract.Object{}, negativeErr
    }

    object, getErr := instance.client.GetObject(runtimeInstance.Context(), instance.bucket, normalizedKey, minio.GetObjectOptions{})
    if nil != getErr {
        return storagecontract.Object{}, exception.NewError("object storage get failed", map[string]any{"key": key, "bucket": instance.bucket}, getErr)
    }

    /* the first call on a minio object is a HEAD, and the GET leaves at the first read, so the info costs no request of its own */
    minioInfo, statErr := object.Stat()
    if nil != statErr {
        object.Close()

        return storagecontract.Object{}, instance.statFailure(runtimeInstance.Context(), "object storage get failed", key, statErr)
    }

    objectInfo := objectInfoOf(key, minioInfo)

    offset, length, rangeErr := storagecontract.ResolveByteRange(options.Range, objectInfo.Size)
    if nil != rangeErr {
        object.Close()

        return storagecontract.Object{}, rangeErr
    }

    if 0 == offset && objectInfo.Size == length {
        return storagecontract.Object{Body: object, Info: objectInfo}, nil
    }

    /* a read after the seek leaves as one GET asking from the offset to the end, cut at the length by the reader and ended by its close */
    if _, seekErr := object.Seek(offset, io.SeekStart); nil != seekErr {
        object.Close()

        return storagecontract.Object{}, exception.NewError("object storage get failed", map[string]any{"key": key, "bucket": instance.bucket}, seekErr)
    }

    return storagecontract.Object{Body: rangeBody{Reader: io.LimitReader(object, length), Closer: object}, Info: objectInfo}, nil
}

/* rangeBody reads the range asked and closes the whole object */
type rangeBody struct {
    io.Reader
    io.Closer
}

func (instance *Storage) Stat(
    runtimeInstance containercontract.Runtime,
    key string,
    _ storagecontract.StatOptions,
) (storagecontract.ObjectInfo, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "awss3.Storage.Stat"); nil != refuseErr {
        return storagecontract.ObjectInfo{}, refuseErr
    }

    instance.plaintextEndpointWarning.write(runtimeInstance)

    normalizedKey, keyErr := normalizeObjectKey(key)
    if nil != keyErr {
        return storagecontract.ObjectInfo{}, keyErr
    }

    operationContext, cancel := boundedContext(runtimeInstance.Context(), instance.config.operationTimeout)
    defer cancel()

    minioInfo, statErr := instance.client.StatObject(operationContext, instance.bucket, normalizedKey, minio.StatObjectOptions{})
    if nil != statErr {
        return storagecontract.ObjectInfo{}, instance.statFailure(operationContext, "object storage stat failed", key, statErr)
    }

    return objectInfoOf(key, minioInfo), nil
}

/* statFailure answers a failed HEAD: a key that names no object, a prefix included, carries ErrObjectNotFound beside minio's error, and any other failure carries minio's error alone. A HEAD has no body, so minio reads every 404 of an object as NoSuchKey unless the server names the bucket, as MinIO does; the absence is confirmed by one HEAD of the bucket, on this path only, and a bucket that is gone, or cannot be asked, is a failure, never an absent key. */
func (instance *Storage) statFailure(ctx context.Context, message string, key string, statErr error) error {
    if "NoSuchKey" != minio.ToErrorResponse(statErr).Code {
        return exception.NewError(message, map[string]any{"key": key, "bucket": instance.bucket}, statErr)
    }

    bucketExists, bucketErr := instance.client.BucketExists(ctx, instance.bucket)
    if nil != bucketErr {
        return exception.NewError(message, map[string]any{"key": key, "bucket": instance.bucket}, errors.Join(statErr, bucketErr))
    }

    if false == bucketExists {
        return exception.NewError("object storage bucket does not exist", map[string]any{"key": key, "bucket": instance.bucket}, statErr)
    }

    return exception.NewError("object storage object not found", map[string]any{"key": key, "bucket": instance.bucket}, errors.Join(storagecontract.ErrObjectNotFound, statErr))
}

/* objectInfoOf maps the bucket's answer for the key asked; the entity tag loses the quotes of its header form */
func objectInfoOf(key string, minioInfo minio.ObjectInfo) storagecontract.ObjectInfo {
    return storagecontract.ObjectInfo{
        Size:        minioInfo.Size,
        ContentType: minioInfo.ContentType,
        ModifiedAt:  minioInfo.LastModified,
        EntityTag:   strings.Trim(minioInfo.ETag, `"`),
        Key:         key,
    }
}

func (instance *Storage) Delete(
    runtimeInstance containercontract.Runtime,
    key string,
    _ storagecontract.DeleteOptions,
) error {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "awss3.Storage.Delete"); nil != refuseErr {
        return refuseErr
    }

    instance.plaintextEndpointWarning.write(runtimeInstance)

    normalizedKey, keyErr := normalizeObjectKey(key)
    if nil != keyErr {
        return keyErr
    }

    operationContext, cancel := boundedContext(runtimeInstance.Context(), instance.config.operationTimeout)
    defer cancel()

    removeErr := instance.client.RemoveObject(operationContext, instance.bucket, normalizedKey, minio.RemoveObjectOptions{})
    if nil != removeErr {
        return exception.NewError("object storage delete failed", map[string]any{"key": key, "bucket": instance.bucket}, removeErr)
    }

    return nil
}

func (instance *Storage) PresignedUrl(
    runtimeInstance containercontract.Runtime,
    key string,
    options storagecontract.PresignOptions,
) (string, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "awss3.Storage.PresignedUrl"); nil != refuseErr {
        return "", refuseErr
    }

    instance.plaintextEndpointWarning.write(runtimeInstance)

    normalizedKey, keyErr := normalizeObjectKey(key)
    if nil != keyErr {
        return "", keyErr
    }

    method, methodErr := storagecontract.ResolvePresignMethod(options.Method)
    if nil != methodErr {
        return "", methodErr
    }

    expiry, expiryErr := storagecontract.ResolvePresignExpiry(options.Expiry)
    if nil != expiryErr {
        return "", expiryErr
    }

    operationContext, cancel := boundedContext(runtimeInstance.Context(), instance.config.operationTimeout)
    defer cancel()

    var presigned *url.URL
    var presignErr error
    if http.MethodPut == method {
        presigned, presignErr = instance.client.PresignedPutObject(operationContext, instance.bucket, normalizedKey, expiry)
    } else {
        presigned, presignErr = instance.client.PresignedGetObject(operationContext, instance.bucket, normalizedKey, expiry, nil)
    }
    if nil != presignErr {
        return "", exception.NewError("object storage presign failed", map[string]any{"key": key, "bucket": instance.bucket, "method": method}, presignErr)
    }

    return presigned.String(), nil
}

var _ storagecontract.Storage = (*Storage)(nil)
