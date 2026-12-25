package main

import (
    "bytes"
    "fmt"
    "io"
    "time"

    awss3 "github.com/precision-soft/melody/integrations/aws/s3/v4"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    storagecontract "github.com/precision-soft/melody/v4/storage/contract"
)

/* objectStorageBucket is created on demand, so a fresh localstack volume needs no preparation */
const objectStorageBucket = "melody-e2e-v4"

/* objectStorageStreamingDeclaredSize sits just above the 16 MiB part size, where a body is streamed under the over-read check instead of spooled: the only path on which bytes of a refused body reach the bucket */
const objectStorageStreamingDeclaredSize = 16*1024*1024 + 64*1024

/* opaqueReader hides the body's io.Seeker, as an http request body does, so the put has to check the size as it reads */
type opaqueReader struct {
    source io.Reader
}

func (instance *opaqueReader) Read(buffer []byte) (int, error) {
    return instance.source.Read(buffer)
}

/* runObjectStorageCheck drives the v4 s3 storage against a live s3: a put of its declared size round trips with its stat and a ranged read, and a body longer than its declaration is refused before the object already at the key is replaced, on the spooled and the streaming path; a negative size streams unchecked */
func runObjectStorageCheck(endpoint string, accessKey string, secretKey string) {
    runtimeInstance := newRuntime()

    client, clientErr := awss3.NewClient(endpoint, awss3.Config{AccessKey: accessKey, SecretKey: secretKey, Insecure: true})
    if nil != clientErr {
        fail("v4 object storage: client: %v", clientErr)
    }
    if ensureErr := awss3.EnsureBucket(runtimeInstance, client, objectStorageBucket, awss3.EnsureBucketOptions{}); nil != ensureErr {
        fail("v4 object storage: ensure bucket: %v", ensureErr)
    }

    storage := awss3.NewStorage(client, objectStorageBucket, awss3.StorageConfig{})
    prefix := fmt.Sprintf("size-contract/%d/", time.Now().UnixNano())

    roundTripKey := prefix + "declared-exactly.txt"
    roundTripBody := []byte("the object storage put uploads exactly the size it declared")
    if putErr := storage.Put(runtimeInstance, roundTripKey, bytes.NewReader(roundTripBody), int64(len(roundTripBody)), storagecontract.PutOptions{ContentType: "text/plain"}); nil != putErr {
        fail("v4 object storage: put with the exact size: %v", putErr)
    }
    if false == bytes.Equal(roundTripBody, readObject(storage, runtimeInstance, roundTripKey, storagecontract.GetOptions{})) {
        fail("v4 object storage: the round-tripped body differs from the one put")
    }

    info, statErr := storage.Stat(runtimeInstance, roundTripKey, storagecontract.StatOptions{})
    if nil != statErr || int64(len(roundTripBody)) != info.Size || "text/plain" != info.ContentType || "" == info.EntityTag {
        fail("v4 object storage: stat answered %+v (%v), wanted the size, the declared content type and an entity tag", info, statErr)
    }

    ranged := readObject(storage, runtimeInstance, roundTripKey, storagecontract.GetOptions{Range: storagecontract.ByteRange{Offset: 4, Length: 6}})
    if false == bytes.Equal(roundTripBody[4:10], ranged) {
        fail("v4 object storage: the range 4+6 read %q, wanted %q", ranged, roundTripBody[4:10])
    }

    if deleteErr := storage.Delete(runtimeInstance, roundTripKey, storagecontract.DeleteOptions{}); nil != deleteErr {
        fail("v4 object storage: delete: %v", deleteErr)
    }
    if _, goneErr := storage.Stat(runtimeInstance, roundTripKey, storagecontract.StatOptions{}); false == exception.ChainIs(goneErr, storagecontract.ErrObjectNotFound) {
        fail("v4 object storage: after the delete the stat answered %v, wanted ErrObjectNotFound in its chain", goneErr)
    }
    pass("v4 object storage (1) round trip on live s3 under an exact declared size (%d bytes), its stat, a ranged read of 6 bytes, gone after the delete", len(roundTripBody))

    preserved := []byte("the object that was already at the key when the refused put arrived")

    spooledKey := prefix + "survivor-spooled.txt"
    seedObject(storage, runtimeInstance, spooledKey, preserved)
    overlongBody := []byte("a body that holds more bytes than the size its caller declared for it")
    if spooledErr := storage.Put(runtimeInstance, spooledKey, &opaqueReader{source: bytes.NewReader(overlongBody)}, int64(len(overlongBody))-1, storagecontract.PutOptions{ContentType: "text/plain"}); nil == spooledErr {
        fail("v4 object storage: a declared size shorter than the body was accepted on the spooled path")
    }
    if false == bytes.Equal(preserved, readObject(storage, runtimeInstance, spooledKey, storagecontract.GetOptions{})) {
        fail("v4 object storage: the refused put replaced the object already at %q", spooledKey)
    }
    pass("v4 object storage (2) a short declared size was refused on the spooled path and the object already there survived (%d bytes declared for %d)", len(overlongBody)-1, len(overlongBody))

    streamingKey := prefix + "survivor-streaming.bin"
    seedObject(storage, runtimeInstance, streamingKey, preserved)
    streamingBody := make([]byte, objectStorageStreamingDeclaredSize+32*1024)
    if streamingErr := storage.Put(runtimeInstance, streamingKey, &opaqueReader{source: bytes.NewReader(streamingBody)}, objectStorageStreamingDeclaredSize, storagecontract.PutOptions{ContentType: "application/octet-stream"}); nil == streamingErr {
        fail("v4 object storage: a declared size shorter than the body was accepted on the streaming path")
    }
    if false == bytes.Equal(preserved, readObject(storage, runtimeInstance, streamingKey, storagecontract.GetOptions{})) {
        fail("v4 object storage: the refused multipart put replaced the object already at %q", streamingKey)
    }
    pass("v4 object storage (3) a short declared size was refused above the 16 MiB part size and the object already there survived (%d bytes declared for %d)", objectStorageStreamingDeclaredSize, len(streamingBody))

    unknownLengthKey := prefix + "unknown-length.txt"
    unknownLengthBody := []byte("streamed with no declared length at all, so nothing is enforced")
    if unknownErr := storage.Put(runtimeInstance, unknownLengthKey, &opaqueReader{source: bytes.NewReader(unknownLengthBody)}, -1, storagecontract.PutOptions{ContentType: "text/plain"}); nil != unknownErr {
        fail("v4 object storage: put with an unknown length: %v", unknownErr)
    }
    if false == bytes.Equal(unknownLengthBody, readObject(storage, runtimeInstance, unknownLengthKey, storagecontract.GetOptions{})) {
        fail("v4 object storage: the unchecked stream did not round trip")
    }
    pass("v4 object storage (4) a size of -1 streamed an unchecked body of %d bytes", len(unknownLengthBody))

    for _, key := range []string{spooledKey, streamingKey, unknownLengthKey} {
        if deleteErr := storage.Delete(runtimeInstance, key, storagecontract.DeleteOptions{}); nil != deleteErr {
            fail("v4 object storage: clean up %q: %v", key, deleteErr)
        }
    }
}

func seedObject(storage *awss3.Storage, runtimeInstance containercontract.Runtime, key string, body []byte) {
    if putErr := storage.Put(runtimeInstance, key, bytes.NewReader(body), int64(len(body)), storagecontract.PutOptions{ContentType: "text/plain"}); nil != putErr {
        fail("v4 object storage: seed %q: %v", key, putErr)
    }
}

func readObject(storage *awss3.Storage, runtimeInstance containercontract.Runtime, key string, options storagecontract.GetOptions) []byte {
    object, getErr := storage.Get(runtimeInstance, key, options)
    if nil != getErr {
        fail("v4 object storage: get %q: %v", key, getErr)
    }
    defer object.Body.Close()

    body, readErr := io.ReadAll(object.Body)
    if nil != readErr {
        fail("v4 object storage: read %q: %v", key, readErr)
    }

    return body
}
