package awss3

import (
    "context"
    "io"
    "net/http"
    "net/http/httptest"
    "strings"
    "sync"
    "testing"

    "github.com/precision-soft/melody/v4/bound"
    storagecontract "github.com/precision-soft/melody/v4/storage/contract"
)

/* scriptedMultipartServer answers the multipart calls of one Put and records them in order */
type scriptedMultipartServer struct {
    server        *httptest.Server
    mutex         sync.Mutex
    calls         []string
    md5Missing    int
    contentTypes  []string
    completeFails bool
    initiateFails bool
}

func newScriptedMultipartServer(t *testing.T) *scriptedMultipartServer {
    recorder := &scriptedMultipartServer{}

    recorder.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        query := request.URL.Query()
        _, _ = io.Copy(io.Discard, request.Body)

        recorder.mutex.Lock()
        defer recorder.mutex.Unlock()

        switch {
        case http.MethodPost == request.Method && true == query.Has("uploads"):
            recorder.calls = append(recorder.calls, "initiate")
            recorder.contentTypes = append(recorder.contentTypes, request.Header.Get("Content-Type"))
            if true == recorder.initiateFails {
                writer.WriteHeader(http.StatusForbidden)

                return
            }

            writer.Header().Set("Content-Type", "application/xml")
            _, _ = io.WriteString(writer, `<?xml version="1.0" encoding="UTF-8"?><InitiateMultipartUploadResult><Bucket>bucket</Bucket><Key>k</Key><UploadId>upload-1</UploadId></InitiateMultipartUploadResult>`)
        case http.MethodPut == request.Method && "" != query.Get("partNumber"):
            recorder.calls = append(recorder.calls, "part")
            if "" == request.Header.Get("Content-Md5") {
                recorder.md5Missing++
            }

            writer.Header().Set("ETag", `"etag-`+query.Get("partNumber")+`"`)
        case http.MethodPost == request.Method && "" != query.Get("uploadId"):
            recorder.calls = append(recorder.calls, "complete")
            if true == recorder.completeFails {
                writer.WriteHeader(http.StatusBadRequest)

                return
            }

            writer.Header().Set("Content-Type", "application/xml")
            _, _ = io.WriteString(writer, `<?xml version="1.0" encoding="UTF-8"?><CompleteMultipartUploadResult><Bucket>bucket</Bucket><Key>k</Key><ETag>"done"</ETag></CompleteMultipartUploadResult>`)
        case http.MethodDelete == request.Method && "" != query.Get("uploadId"):
            recorder.calls = append(recorder.calls, "abort")
            writer.WriteHeader(http.StatusNoContent)
        case http.MethodPut == request.Method:
            recorder.calls = append(recorder.calls, "single")
            writer.Header().Set("ETag", `"single"`)
        default:
            writer.WriteHeader(http.StatusOK)
        }
    }))

    t.Cleanup(recorder.server.Close)

    return recorder
}

func (instance *scriptedMultipartServer) storage(t *testing.T, config StorageConfig) *Storage {
    client, clientErr := NewClient(strings.TrimPrefix(instance.server.URL, "http://"), Config{AccessKey: "test", SecretKey: "test", Insecure: true, Region: "us-east-1"})
    if nil != clientErr {
        t.Fatalf("client: %v", clientErr)
    }

    return NewStorage(client, "bucket", config)
}

func (instance *scriptedMultipartServer) recorded() []string {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return append([]string(nil), instance.calls...)
}

func TestPutMultipart_DrivesEachShapeOfBodyThroughItsOwnUpload(t *testing.T) {
    const mebibyte = 1024 * 1024

    for _, testCase := range []struct {
        name     string
        size     int64
        body     int64
        partSize int
        expected string
        refused  bool
    }{
        {"unknown size inside the first part", -1, 3 * mebibyte, 16 * mebibyte, "single", false},
        {"unknown size of exactly one part", -1, 16 * mebibyte, 16 * mebibyte, "initiate part complete", false},
        {"unknown size past the first part", -1, 17 * mebibyte, 16 * mebibyte, "initiate part part complete", false},
        {"unknown size between 16 MiB and a larger part", -1, 20 * mebibyte, 32 * mebibyte, "initiate part complete", false},
        {"known size of two parts", 17 * mebibyte, 17 * mebibyte, 16 * mebibyte, "initiate part part complete", false},
        {"known size longer than declared", 17 * mebibyte, 18 * mebibyte, 16 * mebibyte, "initiate part abort", true},
        {"known size shorter than declared", 33 * mebibyte, 32 * mebibyte, 16 * mebibyte, "initiate part part abort", true},
    } {
        server := newScriptedMultipartServer(t)
        store := server.storage(t, StorageConfig{UnknownSizePartSize: bound.Of(testCase.partSize)})

        source := &cancellingDeliveringReader{remaining: testCase.body, cancelAfter: testCase.body * 2, cancel: func() {}}
        putErr := store.putMultipart(context.Background(), "k", "k", io.LimitReader(source, testCase.body), testCase.size, "text/csv")

        if 0 <= testCase.size && testCase.size+1 < source.delivered {
            t.Fatalf("%s: expected the body read no further than one byte past its declared size, read %d", testCase.name, source.delivered)
        }

        if testCase.refused != (nil != putErr) {
            t.Fatalf("%s: expected refused %v, got %v", testCase.name, testCase.refused, putErr)
        }

        if calls := strings.Join(server.recorded(), " "); testCase.expected != calls {
            t.Fatalf("%s: expected %q, got %q", testCase.name, testCase.expected, calls)
        }

        if 0 != server.md5Missing {
            t.Fatalf("%s: expected every part sent with its Content-MD5, %d without", testCase.name, server.md5Missing)
        }

        for _, contentType := range server.contentTypes {
            if "text/csv" != contentType {
                t.Fatalf("%s: expected the content type on initiate, got %q", testCase.name, contentType)
            }
        }
    }
}

func TestPutMultipart_AFailedInitiateCompleteOrBodyEndsWithTheRightCalls(t *testing.T) {
    initiate := newScriptedMultipartServer(t)
    initiate.initiateFails = true
    if putErr := initiate.storage(t, StorageConfig{}).putMultipart(context.Background(), "k", "k", strings.NewReader(strings.Repeat("x", 17*1024*1024)), -1, ""); nil == putErr || "initiate" != strings.Join(initiate.recorded(), " ") {
        t.Fatalf("expected a refused initiate to end the put with nothing to abort, got %v %v", putErr, initiate.recorded())
    }

    complete := newScriptedMultipartServer(t)
    complete.completeFails = true
    if putErr := complete.storage(t, StorageConfig{}).putMultipart(context.Background(), "k", "k", strings.NewReader(strings.Repeat("x", 17*1024*1024)), -1, ""); nil == putErr || "initiate part part complete abort" != strings.Join(complete.recorded(), " ") {
        t.Fatalf("expected a refused complete aborted, got %v %v", putErr, complete.recorded())
    }

    cut := newScriptedMultipartServer(t)
    cutBody := io.MultiReader(strings.NewReader("partial"), &failingReader{failure: io.ErrUnexpectedEOF})
    if putErr := cut.storage(t, StorageConfig{}).putMultipart(context.Background(), "k", "k", cutBody, -1, ""); nil == putErr || 0 != len(cut.recorded()) {
        t.Fatalf("expected a body cut mid-read refused before anything is sent, got %v %v", putErr, cut.recorded())
    }

    tooLarge := newScriptedMultipartServer(t)
    if putErr := tooLarge.storage(t, StorageConfig{}).putMultipart(context.Background(), "k", "k", strings.NewReader("x"), maximumObjectSize+1, ""); nil == putErr || false == strings.Contains(putErr.Error(), "larger than an object can be") || 0 != len(tooLarge.recorded()) {
        t.Fatalf("expected a size above 5 TiB refused before anything is sent, got %v %v", putErr, tooLarge.recorded())
    }
}

func TestPutMultipart_TenThousandFullPartsCommitAndOneMoreIsRefused(t *testing.T) {
    for _, testCase := range []struct {
        parts   int
        refused bool
    }{
        {parts: maximumMultipartParts, refused: false},
        {parts: maximumMultipartParts + 1, refused: true},
    } {
        server := newScriptedMultipartServer(t)
        store := server.storage(t, StorageConfig{})
        store.config.unknownSizePartSize = 1

        putErr := store.putMultipart(context.Background(), "k", "k", strings.NewReader(strings.Repeat("x", testCase.parts)), -1, "")
        if testCase.refused != (nil != putErr) {
            t.Fatalf("%d parts: expected refused %v, got %v", testCase.parts, testCase.refused, putErr)
        }
    }
}

type failingReader struct {
    failure error
}

func (instance *failingReader) Read(buffer []byte) (int, error) {
    return 0, instance.failure
}

func TestNewStorage_ResolvesTheUnknownSizePartSize(t *testing.T) {
    server := newScriptedMultipartServer(t)
    if 16*1024*1024 != server.storage(t, StorageConfig{}).config.unknownSizePartSize {
        t.Fatalf("expected the default part of 16 MiB")
    }

    for _, refused := range []int{5*1024*1024 - 1, 5*1024*1024*1024 + 1} {
        func() {
            defer func() {
                if nil == recover() {
                    t.Fatalf("expected a part of %d refused", refused)
                }
            }()

            server.storage(t, StorageConfig{UnknownSizePartSize: bound.Of(refused)})
        }()
    }

    _ = storagecontract.PutOptions{}
}
