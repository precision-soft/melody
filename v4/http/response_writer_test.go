package http

import (
    "errors"
    "io"
    "net"
    nethttp "net/http"
    "net/http/httptest"
    "os"
    "strings"
    "sync/atomic"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/exception"
    "path/filepath"
    "github.com/precision-soft/melody/v4/internal/testhelper"
)

func TestRecordingResponseWriter_FlushRecordsHeaderCommit(t *testing.T) {
    writer := newRecordingResponseWriter(httptest.NewRecorder())

    if true == writer.HeadersWritten() {
        t.Fatal("expected no headers recorded before flush")
    }

    writer.Flush()

    if false == writer.HeadersWritten() {
        t.Fatal("expected Flush to record that the response headers were committed")
    }
}

func TestRecordingResponseWriter_FlushDoesNotRecordHeaderCommitWhenUnderlyingIsNotFlusher(t *testing.T) {
    writer := newRecordingResponseWriter(&nonFlushingResponseWriter{})

    writer.Flush()

    if true == writer.HeadersWritten() {
        t.Fatal("expected Flush over a non-flushing writer not to record a header commit")
    }
}

func TestRecordingResponseWriter_WriteHeaderRecordsHeaderCommit(t *testing.T) {
    writer := newRecordingResponseWriter(httptest.NewRecorder())

    writer.WriteHeader(200)

    if false == writer.HeadersWritten() {
        t.Fatal("expected WriteHeader to record that the response headers were committed")
    }
}

func TestRecordingResponseWriter_WriteRecordsHeaderCommit(t *testing.T) {
    writer := newRecordingResponseWriter(httptest.NewRecorder())

    _, writeErr := writer.Write([]byte("body"))
    if nil != writeErr {
        t.Fatalf("expected Write to succeed, got %v", writeErr)
    }

    if false == writer.HeadersWritten() {
        t.Fatal("expected Write to record that the response headers were committed")
    }
}

func TestRecordingResponseWriter_ReadFromForwardsToUnderlyingAndRecordsCommit(t *testing.T) {
    recorder := httptest.NewRecorder()
    writer := newRecordingResponseWriter(recorder)

    written, readFromErr := writer.ReadFrom(strings.NewReader("payload"))
    if nil != readFromErr {
        t.Fatalf("expected ReadFrom to succeed, got %v", readFromErr)
    }

    if int64(len("payload")) != written {
        t.Fatalf("expected ReadFrom to report %d bytes, got %d", len("payload"), written)
    }

    if "payload" != recorder.Body.String() {
        t.Fatalf("expected ReadFrom to forward the bytes to the underlying writer, got %q", recorder.Body.String())
    }

    if false == writer.HeadersWritten() {
        t.Fatal("expected ReadFrom to record that the response headers were committed")
    }
}

func TestRecordingResponseWriter_UnwrapReturnsUnderlying(t *testing.T) {
    recorder := httptest.NewRecorder()
    writer := newRecordingResponseWriter(recorder)

    if recorder != writer.Unwrap() {
        t.Fatal("expected Unwrap to return the underlying response writer so http.ResponseController can reach it")
    }
}

func TestWriteToHttpResponseWriter_ReadsATypedNilResponseAsAbsent(t *testing.T) {
    var unassignedResponse *Response

    recorder := httptest.NewRecorder()

    err := writeToHttpResponseWriter(nil, nil, recorder, unassignedResponse)
    if nil != err {
        t.Fatalf("expected no error, got %v", err)
    }

    if 200 != recorder.Code || "" != recorder.Body.String() {
        t.Fatalf("expected nothing written, got status %d body %q", recorder.Code, recorder.Body.String())
    }
}

func TestWriteToHttpResponseWriter_ResponseOwnedKeyReplacesTheWriterValue(t *testing.T) {
    recorder := httptest.NewRecorder()
    recorder.Header().Set(HeaderRequestId, "writer-id")
    recorder.Header().Set("X-Writer-Only", "kept")

    response := TextResponse(nethttp.StatusOK, "body")
    response.Headers().Set(HeaderRequestId, "response-id")

    writeErr := writeToHttpResponseWriter(nil, nil, recorder, response)
    if nil != writeErr {
        t.Fatalf("unexpected write error: %v", writeErr)
    }

    requestIdValues := recorder.Result().Header.Values(HeaderRequestId)
    if 1 != len(requestIdValues) || "response-id" != requestIdValues[0] {
        t.Fatalf("expected the response to own the key it names, got %v", requestIdValues)
    }

    if "kept" != recorder.Result().Header.Get("X-Writer-Only") {
        t.Fatalf("expected a key the response does not name to keep the writer's value")
    }
}

type panickingHeaderWriter struct {
    nethttp.ResponseWriter
}

func (instance *panickingHeaderWriter) WriteHeader(statusCode int) {
    panic("invalid WriteHeader code")
}

func TestRecordingResponseWriter_APanickingDelegateLeavesTheCommitFlagFalse(t *testing.T) {
    recording := newRecordingResponseWriter(&panickingHeaderWriter{httptest.NewRecorder()})

    func() {
        defer func() { _ = recover() }()
        recording.WriteHeader(99)
    }()

    if true == recording.HeadersWritten() {
        t.Fatalf("expected a delegate that panicked before committing to leave the flag false; a lying flag made the recovery skip its 500 and the client received an implicit empty 200")
    }
}

func TestRecordingResponseWriter_ReadFromLeavesTheCommitFlagFalseWhenTheSourceFailsBeforeTheFirstByte(t *testing.T) {
    recorder := httptest.NewRecorder()
    writer := newRecordingResponseWriter(recorder)

    _, readFromErr := writer.ReadFrom(&failingAtFirstByteReader{})
    if nil == readFromErr {
        t.Fatal("expected the failing source's error to propagate")
    }

    if true == writer.HeadersWritten() {
        t.Fatal("expected a copy that moved no byte to record no commit")
    }

    if 0 != writer.CommittedStatusCode() {
        t.Fatalf("expected no committed status, got %d", writer.CommittedStatusCode())
    }
}

type failingAtFirstByteReader struct{}

func (instance *failingAtFirstByteReader) Read(buffer []byte) (int, error) {
    return 0, nethttp.ErrBodyReadAfterClose
}

func TestRecordingResponseWriter_CommittedStatusCodeAnswersTheExplicitStatus(t *testing.T) {
    writer := newRecordingResponseWriter(httptest.NewRecorder())

    writer.WriteHeader(nethttp.StatusTeapot)

    if nethttp.StatusTeapot != writer.CommittedStatusCode() {
        t.Fatalf("expected the explicitly written status, got %d", writer.CommittedStatusCode())
    }
}

func TestRecordingResponseWriter_CommittedStatusCodeAnswersTheImplicitTwoHundredOnFirstWrite(t *testing.T) {
    writer := newRecordingResponseWriter(httptest.NewRecorder())

    _, writeErr := writer.Write([]byte("body"))
    if nil != writeErr {
        t.Fatalf("expected the write to succeed, got %v", writeErr)
    }

    if nethttp.StatusOK != writer.CommittedStatusCode() {
        t.Fatalf("expected the implicit 200, got %d", writer.CommittedStatusCode())
    }
}

func TestRecordingResponseWriter_APanickingFlushLeavesTheCommitFlagFalse(t *testing.T) {
    writer := newRecordingResponseWriter(&panickingFlushWriter{httptest.NewRecorder()})

    func() {
        defer func() { _ = recover() }()
        writer.Flush()
    }()

    if true == writer.HeadersWritten() {
        t.Fatal("expected a flush that panicked before committing to leave the flag false")
    }
}

type panickingFlushWriter struct {
    *httptest.ResponseRecorder
}

func (instance *panickingFlushWriter) Flush() {
    panic("flush died before committing")
}

func TestWriteToHttpResponseWriter_RefusesAStatusOutsideTheWritableRangeByName(t *testing.T) {
    recorder := httptest.NewRecorder()

    response := NewResponse(1000, []byte("body"))

    writeErr := writeToHttpResponseWriter(nil, nil, recorder, response)
    if nil == writeErr {
        t.Fatal("expected the out-of-range status to be refused")
    }

    if false == strings.Contains(writeErr.Error(), "status code is not a final status") {
        t.Fatalf("expected the refusal to name the rule, got %q", writeErr.Error())
    }

    if 0 != recorder.Body.Len() {
        t.Fatalf("expected nothing written to the delegate, got %d bytes", recorder.Body.Len())
    }
}

func TestWriteToHttpResponseWriter_ARefusedStatusLeavesNoHeaderOnTheWriter(t *testing.T) {
    recorder := httptest.NewRecorder()

    response := NewResponse(1000, []byte("body"))
    response.Headers().Set("Set-Cookie", "session=abc")
    response.Headers().Set("X-Refused", "left-behind")

    writeErr := writeToHttpResponseWriter(nil, nil, recorder, response)
    if nil == writeErr {
        t.Fatal("expected the out-of-range status to be refused")
    }

    if "" != recorder.Header().Get("Set-Cookie") {
        t.Fatalf("expected the refused response to leave no cookie behind, got %q", recorder.Header().Get("Set-Cookie"))
    }

    if "" != recorder.Header().Get("X-Refused") {
        t.Fatalf("expected the refused response to leave no header behind, got %q", recorder.Header().Get("X-Refused"))
    }
}

func TestWriteToHttpResponseWriter_RefusesAStatusBelowTheWritableRange(t *testing.T) {
    recorder := httptest.NewRecorder()

    response := NewResponse(99, []byte("body"))
    response.Headers().Set("X-Refused", "left-behind")

    writeErr := writeToHttpResponseWriter(nil, nil, recorder, response)
    if nil == writeErr {
        t.Fatal("expected the below-range status to be refused")
    }

    if "" != recorder.Header().Get("X-Refused") {
        t.Fatalf("expected the refused response to leave no header behind, got %q", recorder.Header().Get("X-Refused"))
    }
}

func TestWriteToHttpResponseWriter_AnAcceptedStatusStillCarriesItsHeaders(t *testing.T) {
    recorder := httptest.NewRecorder()

    response := NewResponse(nethttp.StatusCreated, []byte("body"))
    response.Headers().Set("X-Accepted", "carried")

    writeErr := writeToHttpResponseWriter(nil, nil, recorder, response)
    if nil != writeErr {
        t.Fatalf("unexpected write error: %v", writeErr)
    }

    if "carried" != recorder.Header().Get("X-Accepted") {
        t.Fatalf("expected the accepted response's header to reach the writer, got %q", recorder.Header().Get("X-Accepted"))
    }

    if nethttp.StatusCreated != recorder.Code {
        t.Fatalf("expected the accepted status on the connection, got %d", recorder.Code)
    }
}

func TestWriteToHttpResponseWriter_KeepsACookieTheHandlerWroteOnTheWriter(t *testing.T) {
    recorder := httptest.NewRecorder()
    nethttp.SetCookie(recorder, &nethttp.Cookie{Name: "handler_cookie", Value: "kept", Path: "/"})

    response := NewResponse(nethttp.StatusOK, []byte("body"))
    SetCookie(response, &nethttp.Cookie{Name: "melody_session", Value: "abc", Path: "/"})

    writeErr := writeToHttpResponseWriter(nil, nil, recorder, response)
    if nil != writeErr {
        t.Fatalf("unexpected error: %v", writeErr)
    }

    emitted := recorder.Header().Values("Set-Cookie")
    if 2 != len(emitted) {
        t.Fatalf("expected both cookies on the wire, got %v", emitted)
    }

    handlerCookieEmitted := false
    responseCookieEmitted := false
    for _, cookieLine := range emitted {
        if true == strings.HasPrefix(cookieLine, "handler_cookie=kept") {
            handlerCookieEmitted = true
        }
        if true == strings.HasPrefix(cookieLine, "melody_session=abc") {
            responseCookieEmitted = true
        }
    }

    if false == handlerCookieEmitted {
        t.Fatalf("expected the handler's own cookie to survive, got %v", emitted)
    }

    if false == responseCookieEmitted {
        t.Fatalf("expected the response's cookie to be emitted, got %v", emitted)
    }
}

func TestWriteToHttpResponseWriter_StillReplacesANonCookieHeaderTheResponseNames(t *testing.T) {
    recorder := httptest.NewRecorder()
    recorder.Header().Set(HeaderRequestId, "from-the-writer")

    response := NewResponse(nethttp.StatusOK, []byte("body"))
    response.Headers().Set(HeaderRequestId, "from-the-response")

    writeErr := writeToHttpResponseWriter(nil, nil, recorder, response)
    if nil != writeErr {
        t.Fatalf("unexpected error: %v", writeErr)
    }

    emitted := recorder.Header().Values(HeaderRequestId)
    if 1 != len(emitted) || "from-the-response" != emitted[0] {
        t.Fatalf("expected the response to own the header it names, got %v", emitted)
    }
}

func TestRecordingResponseWriter_FlushReachesTheConnectionThroughAnIntermediateWrapper(t *testing.T) {
    connection := &flushCountingResponseRecorder{ResponseRecorder: httptest.NewRecorder()}
    writer := newRecordingResponseWriter(&intermediateResponseWriterWrapper{ResponseWriter: connection})

    writer.Flush()
    writer.Flush()

    if 2 != connection.flushes {
        t.Fatalf("expected both flushes to reach the connection, got %d", connection.flushes)
    }

    if false == writer.HeadersWritten() {
        t.Fatal("expected the flush that reached the connection to record the commit")
    }
}

func TestRecordingResponseWriter_AFailedFlushStillRecordsTheCommit(t *testing.T) {
    writer := newRecordingResponseWriter(&failingFlushResponseWriter{httptest.NewRecorder()})

    writer.Flush()

    if false == writer.HeadersWritten() {
        t.Fatal("expected a flush that reached a flusher to record the commit even though it failed")
    }

    if nethttp.StatusOK != writer.CommittedStatusCode() {
        t.Fatalf("expected the implicit 200 to be recorded, got %d", writer.CommittedStatusCode())
    }
}

type failingFlushResponseWriter struct {
    *httptest.ResponseRecorder
}

func (instance *failingFlushResponseWriter) FlushError() error {
    return errors.New("write tcp 127.0.0.1:8080->127.0.0.1:51234: write: broken pipe")
}

func TestRecordingResponseWriter_AnEarlyHintCommitsNothing(t *testing.T) {
    writer := newRecordingResponseWriter(httptest.NewRecorder())

    writer.WriteHeader(nethttp.StatusEarlyHints)

    if true == writer.HeadersWritten() || 0 != writer.CommittedStatusCode() {
        t.Fatalf("expected an early hint to commit nothing, got committed %v with status %d", writer.HeadersWritten(), writer.CommittedStatusCode())
    }
}

func TestRecordingResponseWriter_SwitchingProtocolsCommits(t *testing.T) {
    writer := newRecordingResponseWriter(httptest.NewRecorder())

    writer.WriteHeader(nethttp.StatusSwitchingProtocols)

    if false == writer.HeadersWritten() || nethttp.StatusSwitchingProtocols != writer.CommittedStatusCode() {
        t.Fatalf("expected 101 to commit, got committed %v with status %d", writer.HeadersWritten(), writer.CommittedStatusCode())
    }
}

func TestRecordingResponseWriter_AStatusWrittenAfterTheCommitKeepsTheCommittedOne(t *testing.T) {
    writer := newRecordingResponseWriter(httptest.NewRecorder())

    writer.WriteHeader(nethttp.StatusAccepted)
    writer.WriteHeader(nethttp.StatusInternalServerError)

    if nethttp.StatusAccepted != writer.CommittedStatusCode() {
        t.Fatalf("expected the committed 202, got %d", writer.CommittedStatusCode())
    }
}

func TestRecordingResponseWriter_AStatusWrittenAfterTheImplicitCommitKeepsTheImplicitTwoHundred(t *testing.T) {
    writer := newRecordingResponseWriter(httptest.NewRecorder())

    _, writeErr := writer.Write([]byte("body"))
    if nil != writeErr {
        t.Fatalf("expected the write to succeed, got %v", writeErr)
    }

    writer.WriteHeader(nethttp.StatusInternalServerError)

    if nethttp.StatusOK != writer.CommittedStatusCode() {
        t.Fatalf("expected the implicit 200, got %d", writer.CommittedStatusCode())
    }
}

func TestRecordingResponseWriter_AStatusWrittenAfterSwitchingProtocolsKeepsTheSwitch(t *testing.T) {
    writer := newRecordingResponseWriter(httptest.NewRecorder())

    writer.WriteHeader(nethttp.StatusSwitchingProtocols)
    writer.WriteHeader(nethttp.StatusInternalServerError)

    if nethttp.StatusSwitchingProtocols != writer.CommittedStatusCode() {
        t.Fatalf("expected the committed 101, got %d", writer.CommittedStatusCode())
    }
}

type cyclicFlushWriter struct {
    nethttp.ResponseWriter
}

func (instance *cyclicFlushWriter) FlushError() error {
    return newCyclicChainError()
}

func TestRecordingResponseWriter_FlushReturnsOnACyclicChain(t *testing.T) {
    writer := newRecordingResponseWriter(&cyclicFlushWriter{ResponseWriter: httptest.NewRecorder()})

    assertReturnsOnACyclicChain(t, writer.Flush)
}

func TestWriteToHttpResponseWriter_RefusesAnInformationalFinalStatus(t *testing.T) {
    for _, statusCode := range []int{100, 102, 103, 199} {
        recorder := httptest.NewRecorder()

        body := &closeTrackingReader{}
        response := &Response{statusCode: statusCode, headers: make(nethttp.Header), bodyReader: body}
        response.Headers().Set("X-Trace", "1")
        response.Headers().Add("Set-Cookie", "session=abc")

        writeErr := writeToHttpResponseWriter(nil, nil, recorder, response)
        if nil == writeErr || false == strings.Contains(writeErr.Error(), "status code is not a final status") {
            t.Fatalf("%d: expected the informational final status refused, got %v", statusCode, writeErr)
        }

        if 0 != recorder.Body.Len() || 0 != len(recorder.Header()) {
            t.Fatalf("%d: expected nothing written, got %d bytes and headers %v", statusCode, recorder.Body.Len(), recorder.Header())
        }

        if false == body.closed.Load() {
            t.Fatalf("%d: expected the refused response's body closed", statusCode)
        }
    }
}

func TestIsFinalStatusCode_AdmitsOnlyTheFinalRange(t *testing.T) {
    for statusCode, expected := range map[int]bool{99: false, 100: false, 101: false, 103: false, 199: false, 200: true, 999: true, 1000: false} {
        if expected != isFinalStatusCode(statusCode) {
            t.Fatalf("%d: expected %v", statusCode, expected)
        }
    }
}

func TestWriteResponse_RefusesSwitchingProtocolsBeforeAnythingIsWritten(t *testing.T) {
    recorder := httptest.NewRecorder()
    countingWriter := &writeHeaderCountingResponseWriter{ResponseWriter: recorder}

    body := &closeTrackingReader{}
    response := &Response{statusCode: nethttp.StatusSwitchingProtocols, headers: make(nethttp.Header), bodyReader: body}
    response.Headers().Add("Set-Cookie", "session=abc")

    writeErr := writeToHttpResponseWriter(nil, nil, countingWriter, response)
    if nil == writeErr || false == strings.Contains(writeErr.Error(), "status code is not a final status") {
        t.Fatalf("expected 101 refused, got %v", writeErr)
    }

    var melodyErr *exception.Error
    if false == errors.As(writeErr, &melodyErr) {
        t.Fatalf("expected a melody error, got %T", writeErr)
    }

    if nethttp.StatusSwitchingProtocols != melodyErr.Context()["statusCode"] || "200-999" != melodyErr.Context()["admitted"] {
        t.Fatalf("expected the refusal to name 101 and the admitted range, got %v", melodyErr.Context())
    }

    if 0 != countingWriter.writeHeaderCount || 0 != recorder.Body.Len() || 0 != len(recorder.Header()) {
        t.Fatalf("expected nothing written, got %d status writes, %d bytes and headers %v", countingWriter.writeHeaderCount, recorder.Body.Len(), recorder.Header())
    }

    if false == body.closed.Load() {
        t.Fatal("expected the refused response's body closed")
    }
}

func TestWriteToHttpResponseWriter_AnswersABodilessStatusWithoutItsBodyOverARealConnection(t *testing.T) {
    for _, statusCode := range []int{nethttp.StatusNoContent, nethttp.StatusNotModified} {
        body := &closingStringReader{Reader: strings.NewReader("deleted")}
        writeErrs := make(chan error, 1)
        server := httptest.NewServer(nethttp.HandlerFunc(func(writer nethttp.ResponseWriter, httpRequest *nethttp.Request) {
            response := &Response{statusCode: statusCode, headers: make(nethttp.Header), bodyReader: body}
            response.Headers().Set("X-Trace", "1")
            writeErrs <- writeToHttpResponseWriter(nil, nil, writer, response)
        }))

        clientResponse, requestErr := server.Client().Get(server.URL)
        if nil != requestErr {
            server.Close()
            t.Fatalf("%d: expected the response answered, got %v", statusCode, requestErr)
        }
        clientResponse.Body.Close()
        server.Close()

        if writeErr := <-writeErrs; nil != writeErr {
            t.Fatalf("%d: expected no write error, got %v", statusCode, writeErr)
        }

        if statusCode != clientResponse.StatusCode || "1" != clientResponse.Header.Get("X-Trace") {
            t.Fatalf("%d: expected the status and its headers, got %d %v", statusCode, clientResponse.StatusCode, clientResponse.Header)
        }

        if false == body.closed.Load() {
            t.Fatalf("%d: expected the unwritten body closed", statusCode)
        }
    }
}

type closingStringReader struct {
    *strings.Reader
    closed atomic.Bool
}

func (instance *closingStringReader) Close() error {
    instance.closed.Store(true)
    return nil
}

func TestWriteToHttpResponseWriter_AFileThatGrewIsSentUpToItsDeclaredLength(t *testing.T) {
    path := filepath.Join(t.TempDir(), "app.log")
    if writeErr := os.WriteFile(path, []byte(strings.Repeat("a", 4096)+"appended after the length was declared"), 0o600); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    for _, bodyOf := range []func(file *os.File) io.Reader{
        func(file *os.File) io.Reader { return file },
        func(file *os.File) io.Reader { return struct{ io.ReadCloser }{file} },
    } {
        if length := lengthOfTheBodyServed(t, path, bodyOf); 4096 != length {
            t.Fatalf("expected the 4096 bytes declared, got %d", length)
        }
    }
}

func lengthOfTheBodyServed(t *testing.T, path string, bodyOf func(file *os.File) io.Reader) int {
    t.Helper()

    server := httptest.NewServer(nethttp.HandlerFunc(func(writer nethttp.ResponseWriter, request *nethttp.Request) {
        file, openErr := os.Open(path)
        if nil != openErr {
            t.Errorf("open: %v", openErr)

            return
        }

        response := EmptyResponse(nethttp.StatusOK)
        response.Headers().Set("Content-Length", "4096")
        response.SetBodyReader(bodyOf(file))
        if writeErr := writeToHttpResponseWriter(nil, testhelper.NewHttpTestRequestFromHttpRequest(request), newRecordingResponseWriter(writer), response); nil != writeErr {
            t.Errorf("write: %v", writeErr)
        }
    }))
    defer server.Close()

    connection, dialErr := net.Dial("tcp", server.Listener.Addr().String())
    if nil != dialErr {
        t.Fatalf("dial: %v", dialErr)
    }
    defer func() { _ = connection.Close() }()

    _ = connection.SetDeadline(time.Now().Add(5 * time.Second))
    if _, writeErr := io.WriteString(connection, "GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n"); nil != writeErr {
        t.Fatalf("request: %v", writeErr)
    }

    answer, readErr := io.ReadAll(connection)
    if nil != readErr {
        t.Fatalf("read: %v", readErr)
    }

    _, body, _ := strings.Cut(string(answer), "\r\n\r\n")

    return len(body)
}

func TestWriteToHttpResponseWriter_ABodyInMemoryLongerThanItsDeclaredLengthIsAnError(t *testing.T) {
    writeErrs := make(chan error, 1)
    server := httptest.NewServer(nethttp.HandlerFunc(func(writer nethttp.ResponseWriter, request *nethttp.Request) {
        response := EmptyResponse(nethttp.StatusOK)
        response.Headers().Set("Content-Length", "13")
        response.SetBodyReader(strings.NewReader(`{"total":12345}`))
        writeErrs <- writeToHttpResponseWriter(nil, testhelper.NewHttpTestRequestFromHttpRequest(request), newRecordingResponseWriter(writer), response)
    }))
    defer server.Close()

    answer, getErr := server.Client().Get(server.URL)
    if nil == getErr {
        _ = answer.Body.Close()
    }

    if writeErr := <-writeErrs; nil == writeErr {
        t.Fatal("expected the length declared below the body refused")
    }
}
