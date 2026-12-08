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

/* normalized as LocalStorage does, a ".." segment refused, so both backends address one object and a presigned url carries no segment a client collapses */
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

    /* MultipartAbortTimeout bounds the detached abort of the multipart upload a failed Put started: 10s by default, at least 1ms, unlimited refused. */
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

    return newStorage(client, bucket, resolved, processPlaintextEndpointJudge)
}

func newStorage(client *minio.Client, bucket string, resolved resolvedStorageConfig, judge *plaintextEndpointJudge) *Storage {
    return &Storage{
        client:                   client,
        bucket:                   bucket,
        config:                   resolved,
        plaintextEndpointWarning: plaintextEndpointWarningOf(client, judge),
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

        /* the multipart path judged the size itself and answers it bare, as the single-shot path does */
        if true == errors.Is(putErr, storagecontract.ErrDeclaredSizeMismatch) {
            return putErr
        }

        return exception.NewError("object storage put failed", map[string]any{"key": key, "bucket": instance.bucket}, putErr)
    }

    return nil
}

/* minioPartSize is minio's part size for a body of a known size, which goes up as one request below it and multipart above, and the default of StorageConfig.UnknownSizePartSize */
const minioPartSize = 16 * 1024 * 1024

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

/* putMultipart aborts its own upload id alone; a known size is read one byte past it, so a longer or shorter body is refused before the upload completes */
func (instance *Storage) putMultipart(ctx context.Context, key string, normalizedKey string, source io.Reader, size int64, contentType string) error {
    if maximumObjectSize < size {
        return exception.NewError("object storage put is larger than an object can be", map[string]any{"key": key, "size": size, "maximumSize": maximumObjectSize}, nil)
    }

    if 0 <= size {
        source = io.LimitReader(source, size+1)
    }

    /* a part is read whole before it is sent, so the body itself stops at the context's end, whatever path reached here */
    body := &sourceFailureReader{source: &contextBoundReader{ctx: ctx, source: source}}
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

/* detached from the request, whose cancellation may be what failed the Put; a failed abort is left to the bucket's lifecycle rule */
func (instance *Storage) abortMultipartUpload(ctx context.Context, normalizedKey string, uploadId string) {
    abortContext, cancelAbort := context.WithTimeout(context.WithoutCancel(ctx), instance.config.multipartAbortTimeout)
    defer cancelAbort()

    _ = minio.Core{Client: instance.client}.AbortMultipartUpload(abortContext, instance.bucket, normalizedKey, uploadId)
}

/* validatedPutBody keeps a declared size that differs from the body from leaving a truncated object at the key, and answers a short body under the sentinel rather than as a transport failure */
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
            if size != remaining {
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

/* a reader returning (0, nil) forever would otherwise spin a core with no bound and no deadline */
const maximumEmptyBodyRead = 100

func newSizeCheckedReader(ctx context.Context, key string, source io.Reader, size int64) *sizeCheckedReader {
    return &sizeCheckedReader{
        key:       key,
        size:      size,
        source:    bufio.NewReaderSize(&contextBoundReader{ctx: ctx, source: source}, sizeCheckLookahead),
        remaining: size,
    }
}

/* sizeCheckedReader stops one byte short once the body holds more than declared, and refuses a body ending before it, so the bucket commits nothing at the key */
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

    if 0 < instance.remaining && true == errors.Is(readErr, io.EOF) {
        return read, instance.reject()
    }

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

/* withholding the last declared byte is the atomicity mechanism, not an off-by-one: an over-read leaves the upload short and nothing lands at the key */
func (instance *sizeCheckedReader) guardLastByte() error {
    peeked, peekErr := instance.source.Peek(2)
    if 1 < len(peeked) {
        return instance.reject()
    }

    if 0 == len(peeked) {
        if true == exception.ChainIs(peekErr, io.EOF) {
            return instance.reject()
        }

        return peekErr
    }

    return nil
}

/* a failed probe is surfaced rather than read as io.EOF, which would fabricate an exact-match verdict */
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

/* a failed seek reports no length; a failed restore is fatal, since the body would upload from the wrong offset */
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
        storagecontract.ErrDeclaredSizeMismatch.Error(),
        map[string]any{"key": key, "declared": size},
        storagecontract.ErrDeclaredSizeMismatch,
    )
}

/* neither an io.ReaderAt nor an io.Seeker, so minio takes its sequential path and a size-checked body can cut the upload off */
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

/* a HEAD has no body, so minio reads every 404 as NoSuchKey: the absence is confirmed by one HEAD of the bucket */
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
