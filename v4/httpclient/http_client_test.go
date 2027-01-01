package httpclient

import (
    "bytes"
    "context"
    "crypto/tls"
    "crypto/x509"
    "encoding/base64"
    "errors"
    "fmt"
    "io"
    "math"
    "net"
    "net/http"
    "net/http/httptest"
    "net/url"
    "strconv"
    "strings"
    "sync"
    "sync/atomic"
    "syscall"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    httpclientcontract "github.com/precision-soft/melody/v4/httpclient/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    "github.com/precision-soft/melody/v4/security"
)

func TestHttpClientBuildsUrlAndAddsQuery(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        if "1" != request.URL.Query().Get("a") {
            writer.WriteHeader(400)
            return
        }
        writer.WriteHeader(200)
        _, _ = writer.Write([]byte("ok"))
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    response, err := client.Get(
        testRuntime(),
        "/path",
        RequestOptions{Query: map[string]string{"a": "1"}},
    )
    if nil != err {
        t.Fatalf("request error: %v", err)
    }
    if 200 != response.StatusCode() {
        t.Fatalf("expected status 200")
    }
}

func TestHttpClient_ANilPositionalBodySendsNoBodyAndNoContentType(t *testing.T) {
    type received struct {
        contentType   string
        contentLength int64
        body          string
    }
    receivedRequests := make(chan received, 8)

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        body, _ := io.ReadAll(request.Body)
        receivedRequests <- received{contentType: request.Header.Get("Content-Type"), contentLength: request.ContentLength, body: string(body)}
        writer.WriteHeader(204)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    for door, send := range map[string]func() error{
        "Post":  func() error { _, err := client.Post(testRuntime(), "/", nil, RequestOptions{}); return err },
        "Put":   func() error { _, err := client.Put(testRuntime(), "/", nil, RequestOptions{}); return err },
        "Patch": func() error { _, err := client.Patch(testRuntime(), "/", nil, RequestOptions{}); return err },
    } {
        if sendErr := send(); nil != sendErr {
            t.Fatalf("%s: %v", door, sendErr)
        }

        request := <-receivedRequests
        if "" != request.contentType || 0 != request.contentLength || "" != request.body {
            t.Fatalf("%s: expected no body and no content type, got %+v", door, request)
        }
    }

    var typedNil []string
    if _, postErr := client.Post(testRuntime(), "/", typedNil, RequestOptions{}); nil != postErr {
        t.Fatalf("post typed nil: %v", postErr)
    }

    if request := <-receivedRequests; "application/json" != request.contentType || "null" != request.body {
        t.Fatalf("expected a typed nil sent as json null, got %+v", request)
    }
}

func TestHttpClientAddsBearerAuthorization(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        if "Bearer token" != request.Header.Get("Authorization") {
            writer.WriteHeader(401)
            return
        }
        writer.WriteHeader(200)
        _, _ = writer.Write([]byte("ok"))
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    response, err := client.Get(
        testRuntime(),
        "/",
        RequestOptions{BearerToken: "token"},
    )
    if nil != err {
        t.Fatalf("request error: %v", err)
    }
    if 200 != response.StatusCode() {
        t.Fatalf("expected status 200")
    }
}

func TestHttpClientRespectsRequestTimeoutOverride(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        time.Sleep(50 * time.Millisecond)
        writer.WriteHeader(200)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    _, err := client.Get(
        testRuntime(),
        "/",
        RequestOptions{Timeout: bound.Of(1 * time.Millisecond)},
    )
    assertTimedOut(t, err)
}

func TestHttpClientAddsBasicAuthorization(t *testing.T) {
    expectedUser := "u"
    expectedPass := "p"
    expectedHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte(expectedUser+":"+expectedPass))

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        if expectedHeader != request.Header.Get("Authorization") {
            writer.WriteHeader(401)
            return
        }
        writer.WriteHeader(200)
        _, _ = writer.Write([]byte("ok"))
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    response, err := client.Get(
        testRuntime(),
        "/",
        RequestOptions{BasicAuth: &BasicAuth{Username: expectedUser, Password: expectedPass}},
    )
    if nil != err {
        t.Fatalf("request error: %v", err)
    }
    if 200 != response.StatusCode() {
        t.Fatalf("expected status 200")
    }
}

func TestHttpClientPost_SendsJsonBodyAndContentType(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        if "application/json" != request.Header.Get("Content-Type") {
            writer.WriteHeader(400)
            return
        }

        bodyBytes, _ := io.ReadAll(request.Body)
        if false == bytes.Contains(bodyBytes, []byte(`"name":"a"`)) {
            writer.WriteHeader(400)
            return
        }

        writer.WriteHeader(201)
        _, _ = writer.Write([]byte(`{"ok":true}`))
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    response, err := client.Post(
        testRuntime(),
        "/",
        map[string]any{
            "name": "a",
        },
        RequestOptions{},
    )
    if nil != err {
        t.Fatalf("request error: %v", err)
    }
    if 201 != response.StatusCode() {
        t.Fatalf("expected status 201")
    }

    target := map[string]any{}
    err = response.Json(&target)
    if nil != err {
        t.Fatalf("json error: %v", err)
    }
    if true != target["ok"].(bool) {
        t.Fatalf("unexpected json")
    }
}

func TestHttpClientRequest_UnsupportedBodyTypeReturnsError(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        writer.WriteHeader(200)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    type bad struct {
        A int
    }

    _, err := client.Request(
        testRuntime(),
        http.MethodPost,
        "/",
        RequestOptions{Body: bad{A: 1}},
    )
    if nil == err {
        t.Fatalf("expected error")
    }
}

func TestHttpClientMaxResponseBodyBytes_Enforced(t *testing.T) {
    payload := bytes.Repeat([]byte("a"), 20)

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        writer.WriteHeader(200)
        _, _ = writer.Write(payload)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    _, err := client.Get(
        testRuntime(),
        "/",
        RequestOptions{MaxResponseBodyBytes: bound.Of(10)},
    )
    if nil == err {
        t.Fatalf("expected error")
    }
}

func TestHttpClientHeaders_MergesClientAndRequestHeaders(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        if "a" != request.Header.Get("X-Client") {
            writer.WriteHeader(400)
            return
        }
        if "b" != request.Header.Get("X-Request") {
            writer.WriteHeader(400)
            return
        }
        writer.WriteHeader(200)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{
        BaseUrl: server.URL,
        Headers: map[string]string{
            "X-Client": "a",
        },
    })

    response, err := client.Get(
        testRuntime(),
        "/",
        RequestOptions{Headers: map[string]string{"X-Request": "b"}},
    )
    if nil != err {
        t.Fatalf("request error: %v", err)
    }
    if 200 != response.StatusCode() {
        t.Fatalf("expected status 200")
    }
}

func TestHttpClientTimeout_BoundsTheWholeExchange(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        time.Sleep(20 * time.Millisecond)
        writer.WriteHeader(200)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL, Timeout: bound.Of(1 * time.Millisecond)})

    _, err := client.Get(testRuntime(), "/", RequestOptions{})
    assertTimedOut(t, err)
}

func TestHttpClientRequestStream_ReturnsBodyAndCanBeClosed(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        writer.WriteHeader(200)
        _, _ = writer.Write([]byte("stream"))
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    streamResponse, err := client.RequestStream(testRuntime(), http.MethodGet, "/", RequestOptions{})
    if nil != err {
        t.Fatalf("request error: %v", err)
    }
    if 200 != streamResponse.StatusCode() {
        t.Fatalf("expected status 200")
    }

    bodyBytes, err := io.ReadAll(streamResponse.Body())
    if nil != err {
        t.Fatalf("read error: %v", err)
    }
    if "stream" != string(bodyBytes) {
        t.Fatalf("unexpected body")
    }

    err = streamResponse.Close()
    if nil != err {
        t.Fatalf("close error: %v", err)
    }
}

func TestHttpClientRequestHeadersOverrideClientHeaders(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        if "request" != request.Header.Get("X-Test") {
            writer.WriteHeader(400)
            return
        }
        writer.WriteHeader(200)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{
        BaseUrl: server.URL,
        Headers: map[string]string{
            "X-Test": "client",
        },
    })

    _, err := client.Get(
        testRuntime(),
        "/",
        RequestOptions{Headers: map[string]string{"X-Test": "request"}},
    )
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
}

func TestHttpClientRequest_AJsonOptionSetsContentType(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        if "application/json" != request.Header.Get("Content-Type") {
            writer.WriteHeader(400)
            return
        }
        writer.WriteHeader(200)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    _, err := client.Request(
        testRuntime(),
        http.MethodPost,
        "/",
        RequestOptions{Json: map[string]any{"a": "b"}},
    )
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
}

func TestHttpClientConcurrentSettersAndRequests(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        writer.WriteHeader(200)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL, Timeout: bound.Of(100 * time.Millisecond)})

    var waitGroup sync.WaitGroup
    iterations := 50

    for workerIndex := 0; workerIndex < 4; workerIndex++ {
        waitGroup.Add(1)
        go func(workerId int) {
            defer waitGroup.Done()
            for index := 0; index < iterations; index++ {
                _ = client.SetHeader("X-Worker-"+strconv.Itoa(workerId), strconv.Itoa(index))
            }
        }(workerIndex)
    }

    waitGroup.Add(1)
    go func() {
        defer waitGroup.Done()
        for index := 0; index < iterations; index++ {
            _, _ = client.Get(testRuntime(), "/", RequestOptions{})
        }
    }()

    waitGroup.Wait()
}

func TestHttpClient_StripsCredentialHeadersOnCrossOriginRedirect(t *testing.T) {
    var receivedApiKey string
    var receivedAuthorization string

    target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        receivedApiKey = request.Header.Get("X-Api-Key")
        receivedAuthorization = request.Header.Get("Authorization")
        writer.WriteHeader(http.StatusOK)
    }))
    defer target.Close()

    redirector := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        http.Redirect(writer, request, target.URL+"/stolen", http.StatusFound)
    }))
    defer redirector.Close()

    client := newTestHttpClient(t, HttpClientConfig{Timeout: bound.Of(5 * time.Second), Headers: map[string]string{"X-Api-Key": "super-secret", "Authorization": "Bearer super-secret"}})

    if _, err := client.Get(testRuntime(), redirector.URL, RequestOptions{}); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "" != receivedApiKey {
        t.Fatalf("the api key leaked to the redirect target: %q", receivedApiKey)
    }
    if "" != receivedAuthorization {
        t.Fatalf("the authorization header leaked to the redirect target: %q", receivedAuthorization)
    }
}

func TestHttpClient_KeepsCredentialHeadersOnSameOriginRedirect(t *testing.T) {
    var receivedApiKey string

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        if "/start" == request.URL.Path {
            http.Redirect(writer, request, "/finish", http.StatusFound)
            return
        }

        receivedApiKey = request.Header.Get("X-Api-Key")
        writer.WriteHeader(http.StatusOK)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL, Timeout: bound.Of(5 * time.Second), Headers: map[string]string{"X-Api-Key": "super-secret"}})

    if _, err := client.Get(testRuntime(), "/start", RequestOptions{}); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "super-secret" != receivedApiKey {
        t.Fatalf("expected the api key to survive a same-origin redirect, got %q", receivedApiKey)
    }
}

/* int64(math.MaxInt)+1 wraps negative, so io.LimitReader would read zero bytes with no error */
func TestHttpClient_MaxResponseBodyBytesAtMaxIntDoesNotOverflow(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        writer.Write([]byte("payload"))
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{Timeout: bound.Of(5 * time.Second)})

    response, err := client.Get(testRuntime(), server.URL, RequestOptions{MaxResponseBodyBytes: bound.Of(math.MaxInt)})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "payload" != string(response.Body()) {
        t.Fatalf("expected the body to survive a MaxInt limit, got %q", string(response.Body()))
    }
}

func TestHttpClient_StripsPerRequestCredentialHeadersOnCrossOriginRedirect(t *testing.T) {
    var receivedApiKey string

    target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        receivedApiKey = request.Header.Get("X-Api-Key")
        writer.WriteHeader(http.StatusOK)
    }))
    defer target.Close()

    redirector := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        http.Redirect(writer, request, target.URL+"/stolen", http.StatusFound)
    }))
    defer redirector.Close()

    client := newTestHttpClient(t, HttpClientConfig{Timeout: bound.Of(5 * time.Second)})

    if _, err := client.Get(testRuntime(), redirector.URL, RequestOptions{Headers: map[string]string{"X-Api-Key": "super-secret"}}); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "" != receivedApiKey {
        t.Fatalf("the per-request api key leaked to the redirect target: %q", receivedApiKey)
    }
}

func TestHttpClient_StripsPerRequestCredentialHeadersOnCrossOriginRedirectWhileStreaming(t *testing.T) {
    var receivedApiKey string

    target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        receivedApiKey = request.Header.Get("X-Api-Key")
        writer.WriteHeader(http.StatusOK)
    }))
    defer target.Close()

    redirector := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        http.Redirect(writer, request, target.URL+"/stolen", http.StatusFound)
    }))
    defer redirector.Close()

    client := newTestHttpClient(t, HttpClientConfig{Timeout: bound.Of(5 * time.Second)})

    response, err := client.RequestStream(testRuntime(), http.MethodGet, redirector.URL, RequestOptions{Headers: map[string]string{"X-Api-Key": "super-secret"}})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    defer response.Close()

    if "" != receivedApiKey {
        t.Fatalf("the per-request api key leaked to the redirect target of a stream: %q", receivedApiKey)
    }
}

func TestHttpClient_KeepsCredentialHeadersOnSameOriginRedirectWithExplicitDefaultPort(t *testing.T) {
    if false == isSameOrigin(mustParseUrl(t, "http://example.com:80/start"), mustParseUrl(t, "http://example.com/finish")) {
        t.Fatalf("an explicit :80 must not make an http origin foreign to itself")
    }

    if false == isSameOrigin(mustParseUrl(t, "https://example.com/start"), mustParseUrl(t, "https://EXAMPLE.com:443/finish")) {
        t.Fatalf("host case and an explicit :443 must not make an https origin foreign to itself")
    }

    if true == isSameOrigin(mustParseUrl(t, "https://example.com/start"), mustParseUrl(t, "http://example.com/finish")) {
        t.Fatalf("a scheme downgrade leaves the origin")
    }

    if true == isSameOrigin(mustParseUrl(t, "https://example.com/start"), mustParseUrl(t, "https://example.com:8443/finish")) {
        t.Fatalf("a different port leaves the origin")
    }
}

func mustParseUrl(t *testing.T, value string) *url.URL {
    t.Helper()

    parsed, err := url.Parse(value)
    if nil != err {
        t.Fatalf("could not parse %q: %v", value, err)
    }

    return parsed
}

func TestHttpClient_RedirectPolicyDoesNotRaceWithSetHeader(t *testing.T) {
    target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        writer.WriteHeader(http.StatusOK)
    }))
    defer target.Close()

    redirector := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        http.Redirect(writer, request, target.URL+"/moved", http.StatusFound)
    }))
    defer redirector.Close()

    client := newTestHttpClient(t, HttpClientConfig{Timeout: bound.Of(5 * time.Second), Headers: map[string]string{"X-Api-Key": "secret"}})

    var waitGroup sync.WaitGroup

    for index := 0; index < 8; index++ {
        waitGroup.Add(2)

        go func(index int) {
            defer waitGroup.Done()
            _ = client.SetHeader("X-Worker-"+strconv.Itoa(index), strconv.Itoa(index))
        }(index)

        go func() {
            defer waitGroup.Done()
            _, _ = client.Get(testRuntime(), redirector.URL, RequestOptions{})
        }()
    }

    waitGroup.Wait()
}

func TestHttpClientPost_ASharedOptionsValueAcrossConcurrentCallsKeepsEachBodyItsOwn(t *testing.T) {
    var corruption atomic.Bool

    newBodyServer := func(expected string) *httptest.Server {
        return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
            bodyBytes, _ := io.ReadAll(request.Body)
            if false == bytes.Contains(bodyBytes, []byte(expected)) || "1" != request.Header.Get("X-Shared") {
                corruption.Store(true)
            }
            writer.WriteHeader(http.StatusOK)
        }))
    }

    serverA := newBodyServer(`"v":"A"`)
    defer serverA.Close()
    serverB := newBodyServer(`"v":"B"`)
    defer serverB.Close()

    client := newTestHttpClient(t, HttpClientConfig{Timeout: bound.Of(5 * time.Second)})

    shared := RequestOptions{Headers: map[string]string{"X-Shared": "1"}}

    for iteration := 0; iteration < 100; iteration++ {
        var waitGroup sync.WaitGroup
        waitGroup.Add(2)

        go func() {
            defer waitGroup.Done()
            _, _ = client.Post(testRuntime(), serverA.URL, map[string]any{"v": "A"}, shared)
        }()
        go func() {
            defer waitGroup.Done()
            _, _ = client.Post(testRuntime(), serverB.URL, map[string]any{"v": "B"}, shared)
        }()

        waitGroup.Wait()
    }

    if true == corruption.Load() {
        t.Fatalf("a request body or the shared header was delivered wrong through a shared options value")
    }
}

func TestHttpClient_StripsRefererOnCrossOriginRedirect(t *testing.T) {
    var receivedReferer string

    target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        receivedReferer = request.Header.Get("Referer")
        writer.WriteHeader(http.StatusOK)
    }))
    defer target.Close()

    redirector := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        http.Redirect(writer, request, target.URL+"/stolen", http.StatusFound)
    }))
    defer redirector.Close()

    client := newTestHttpClient(t, HttpClientConfig{Timeout: bound.Of(5 * time.Second)})

    if _, err := client.Get(testRuntime(), redirector.URL, RequestOptions{Query: map[string]string{"access_token": "QUERY-SECRET"}}); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if true == strings.Contains(receivedReferer, "QUERY-SECRET") {
        t.Fatalf("the url query secret leaked to the redirect target through Referer: %q", receivedReferer)
    }
}

func TestNewHttpClient_TransportRetainsIdleConnectionsPerHost(t *testing.T) {
    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: "https://upstream.test", Timeout: bound.Of(5 * time.Second)})

    transport, ok := client.client.Transport.(*http.Transport)
    if false == ok {
        t.Fatalf("expected the client to build a net/http transport")
    }

    if 0 == transport.MaxIdleConnsPerHost {
        t.Fatalf(
            "MaxIdleConnsPerHost is unset, so net/http retains only %d idle connections per host and MaxIdleConns %d is inert; one client per BaseUrl sends every request to a single host, so the pool closes nearly every connection it dials",
            http.DefaultMaxIdleConnsPerHost,
            transport.MaxIdleConns,
        )
    }

    if transport.MaxIdleConns != transport.MaxIdleConnsPerHost {
        t.Fatalf(
            "expected the per-host idle pool to match MaxIdleConns %d, got %d",
            transport.MaxIdleConns,
            transport.MaxIdleConnsPerHost,
        )
    }
}

func TestHttpClient_InvalidMaxResponseBodyBytesIsRefusedBeforeTheRequestIsSent(t *testing.T) {
    server, hits := newCountingServer(t)

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    for _, capBytes := range []int{0, -1} {
        _, err := client.Post(testRuntime(), "/side-effect", map[string]any{"quantity": 1}, RequestOptions{MaxResponseBodyBytes: bound.Of(capBytes)})
        assertRefusedField(t, err, "RequestOptions.MaxResponseBodyBytes", "the limit is below its minimum")
    }

    _, err := client.Post(testRuntime(), "/side-effect", map[string]any{"quantity": 1}, RequestOptions{MaxResponseBodyBytes: bound.UnlimitedCount()})
    assertRefusedField(t, err, "RequestOptions.MaxResponseBodyBytes", "the limit does not admit unlimited")

    if 0 != hits.Load() {
        t.Fatalf("the request was sent before the cap was validated: the server was hit %d time(s)", hits.Load())
    }
}

func TestHttpClient_UppercaseSchemeIsJudgedOnItsResolvedOrigin(t *testing.T) {
    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: "https://base.example"})

    _, err := client.buildUrl("HTTP://other.example/path", nil)
    if nil == err {
        t.Fatalf("expected an uppercase-scheme target to be judged as the foreign absolute url it is")
    }
    if false == strings.Contains(err.Error(), "leaves the origin") {
        t.Fatalf("expected the origin refusal, got %q", err.Error())
    }

    built, err := client.buildUrl("HTTPS://base.example/path", nil)
    if nil != err {
        t.Fatalf("expected an uppercase spelling of the base origin to stay allowed, got %v", err)
    }
    if "https://base.example/path" != built {
        t.Fatalf("unexpected built url: %q", built)
    }
}

func TestHttpClient_BasicAuthorizationWithEmptyUsernameIsSent(t *testing.T) {
    var receivedUsername string
    var receivedPassword string
    var receivedOk bool

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        receivedUsername, receivedPassword, receivedOk = request.BasicAuth()
        writer.WriteHeader(http.StatusOK)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    if _, err := client.Get(testRuntime(), "/", RequestOptions{BasicAuth: &BasicAuth{Username: "", Password: "api-key-as-password"}}); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if false == receivedOk {
        t.Fatalf("no basic credential reached the server")
    }
    if "" != receivedUsername {
        t.Fatalf("expected an empty username, got %q", receivedUsername)
    }
    if "api-key-as-password" != receivedPassword {
        t.Fatalf("expected the password to travel, got %q", receivedPassword)
    }
}

func TestHttpClient_ABearerTokenBesideABasicCredentialIsRefused(t *testing.T) {
    server, hits := newCountingServer(t)

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    _, err := client.Get(testRuntime(), "/", RequestOptions{BearerToken: "token", BasicAuth: &BasicAuth{Username: "user", Password: "password"}})
    assertRefusedField(t, err, "RequestOptions.BasicAuth", "the request names two credentials")

    if 0 != hits.Load() {
        t.Fatalf("the request was sent despite the two credentials")
    }
}

func TestHttpClient_ByteBodyIsCopiedFromTheCaller(t *testing.T) {
    caller := []byte("original")
    options := resolvedRequestOptions{body: caller}

    reader, err := buildRequestBodyReader(options)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    for index := range caller {
        caller[index] = 'x'
    }

    sent, err := io.ReadAll(reader)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "original" != string(sent) {
        t.Fatalf("the request body followed the caller's slice after it was handed over: %q", string(sent))
    }
}

func TestHttpClient_ByteBodyDoesNotRaceWithCallerReuse(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        writer.WriteHeader(http.StatusRequestEntityTooLarge)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL, Timeout: bound.Of(5 * time.Second)})

    buffer := bytes.Repeat([]byte{65}, 4*1024*1024)

    _, _ = client.Request(testRuntime(), http.MethodPost, "/", RequestOptions{Body: buffer})

    for index := range buffer {
        buffer[index] = 66
    }
}

func TestHttpClient_AbsoluteUrlLeavingTheBaseOriginIsRefused(t *testing.T) {
    var hits int64
    var receivedApiKey string

    foreign := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        atomic.AddInt64(&hits, 1)
        receivedApiKey = request.Header.Get("X-Api-Key")
        writer.WriteHeader(http.StatusOK)
    }))
    defer foreign.Close()

    client := newTestHttpClient(t, HttpClientConfig{
        BaseUrl: "https://api.internal.example",
        Timeout: bound.Of(5 * time.Second),
        Headers: map[string]string{"X-Api-Key": "super-secret"},
    })

    _, err := client.Get(testRuntime(), foreign.URL+"/attacker-chosen", RequestOptions{})
    if nil == err {
        t.Fatalf("expected the foreign absolute url to be refused")
    }

    if 0 != atomic.LoadInt64(&hits) {
        t.Fatalf("the request reached the foreign host with the api key %q", receivedApiKey)
    }
}

func TestHttpClient_AbsoluteUrlIsAllowedWithoutABaseUrl(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        writer.WriteHeader(http.StatusOK)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{Timeout: bound.Of(5 * time.Second)})

    response, err := client.Get(testRuntime(), server.URL+"/anywhere", RequestOptions{})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    if http.StatusOK != response.StatusCode() {
        t.Fatalf("expected status 200, got %d", response.StatusCode())
    }
}

func TestHttpClient_AbsoluteUrlOnTheBaseOriginIsAllowed(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        writer.WriteHeader(http.StatusOK)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL, Timeout: bound.Of(5 * time.Second)})

    response, err := client.Get(testRuntime(), server.URL+"/same-origin", RequestOptions{})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    if http.StatusOK != response.StatusCode() {
        t.Fatalf("expected status 200, got %d", response.StatusCode())
    }
}

func TestHttpClient_BuildUrlResolvesTheReferenceFormsByRfc3986(t *testing.T) {
    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: "https://api.example.com/v1/"})

    built, err := client.buildUrl("", nil)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    if "https://api.example.com/v1/" != built {
        t.Fatalf("expected the empty target to name the base resource itself, got %q", built)
    }

    built, err = client.buildUrl("users", nil)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    if "https://api.example.com/v1/users" != built {
        t.Fatalf("expected the relative target merged under the base path, got %q", built)
    }

    built, err = client.buildUrl("/users", nil)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    if "https://api.example.com/users" != built {
        t.Fatalf("expected the absolute-path target to replace the base path entirely, got %q", built)
    }

    built, err = client.buildUrl(".", nil)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    if "https://api.example.com/v1/" != built {
        t.Fatalf("expected the dot target to name the base directory, got %q", built)
    }

    built, err = client.buildUrl("https://api.example.com/absolute", nil)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    if "https://api.example.com/absolute" != built {
        t.Fatalf("expected the same-origin absolute target untouched, got %q", built)
    }
}

func TestHttpClient_ErrorsDoNotCarryUrlSecrets(t *testing.T) {
    client := newTestHttpClient(t, HttpClientConfig{})

    _, err := client.Get(testRuntime(), "http://127.0.0.1:1/protected", RequestOptions{Query: map[string]string{"access_token": "QUERY-SECRET"}})
    if nil == err {
        t.Fatalf("expected a connection failure")
    }

    rendered := renderErrorForLog(t, err)
    if true == strings.Contains(rendered, "QUERY-SECRET") {
        t.Fatalf("the query secret reached the log record: %s", rendered)
    }
    if false == strings.Contains(rendered, "access_token") {
        t.Fatalf("expected the parameter name to survive for diagnosis: %s", rendered)
    }
    if false == strings.Contains(rendered, "connection refused") {
        t.Fatalf("expected the reason to survive: %s", rendered)
    }

    _, err = client.Get(testRuntime(), "http://user:PASS-SECRET@example.com/\x7f", RequestOptions{})
    if nil == err {
        t.Fatalf("expected a parse failure")
    }

    rendered = renderErrorForLog(t, err)
    if true == strings.Contains(rendered, "PASS-SECRET") {
        t.Fatalf("the userinfo password reached the log record: %s", rendered)
    }

    _, err = client.Get(testRuntime(), "http://user:PASS-SECRET@example.com/\x7f", RequestOptions{Query: map[string]string{"a": "1"}})
    if nil == err {
        t.Fatalf("expected a parse failure on the query path")
    }

    rendered = renderErrorForLog(t, err)
    if true == strings.Contains(rendered, "PASS-SECRET") {
        t.Fatalf("the userinfo password reached the log record through the query path: %s", rendered)
    }
}

func TestHttpClient_CloseReleasesIdleConnections(t *testing.T) {
    var dialed int64

    server := httptest.NewUnstartedServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        writer.WriteHeader(http.StatusOK)
    }))
    server.Config.ConnState = func(connection net.Conn, state http.ConnState) {
        if http.StateNew == state {
            atomic.AddInt64(&dialed, 1)
        }
    }
    server.Start()
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL, Timeout: bound.Of(5 * time.Second)})

    if _, err := client.Get(testRuntime(), "/", RequestOptions{}); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    if _, err := client.Get(testRuntime(), "/", RequestOptions{}); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 1 != atomic.LoadInt64(&dialed) {
        t.Fatalf("expected the second request to reuse the pooled connection, %d dialled", atomic.LoadInt64(&dialed))
    }

    if err := client.CloseWithContext(t.Context()); nil != err {
        t.Fatalf("unexpected close error: %v", err)
    }

    if _, err := client.Get(testRuntime(), "/", RequestOptions{}); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 2 != atomic.LoadInt64(&dialed) {
        t.Fatalf("expected Close to have released the idle connection, %d dialled", atomic.LoadInt64(&dialed))
    }
}

func TestHttpClient_RequestStreamIsBoundedByTheContext(t *testing.T) {
    release := make(chan struct{})

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        writer.WriteHeader(http.StatusOK)
        writer.(http.Flusher).Flush()
        <-release
    }))
    defer func() {
        close(release)
        server.Close()
    }()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    contextInstance, cancel := context.WithCancel(context.Background())

    stream, err := client.RequestStream(testRuntimeUnder(contextInstance), http.MethodGet, "/events", RequestOptions{})
    if nil != err {
        cancel()
        t.Fatalf("unexpected error: %v", err)
    }
    defer stream.Close()

    cancel()

    readEnded := make(chan error, 1)

    go func() {
        _, readErr := io.ReadAll(stream.Body())
        readEnded <- readErr
    }()

    select {
    case readErr := <-readEnded:
        if nil == readErr {
            t.Fatalf("expected the cancelled context to end the body read")
        }
    case <-time.After(5 * time.Second):
        t.Fatalf("the cancelled context did not reach the request: the body read is still waiting")
    }
}

func TestHttpClient_RequestStreamIsBoundedByTheResponseBodyCap(t *testing.T) {
    const capBytes = 64

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        writer.WriteHeader(http.StatusOK)
        _, _ = writer.Write(bytes.Repeat([]byte("x"), capBytes+1))
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    stream, err := client.RequestStream(testRuntime(), http.MethodGet, "/events", RequestOptions{MaxResponseBodyBytes: bound.Of(capBytes)})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    defer stream.Close()

    read, readErr := io.ReadAll(stream.Body())
    if nil == readErr {
        t.Fatalf("expected the read past the cap to fail, read %d bytes", len(read))
    }

    if capBytes < len(read) {
        t.Fatalf("expected at most %d bytes before the cap, read %d", capBytes, len(read))
    }

    if again, againErr := io.ReadAll(stream.Body()); nil == againErr || 0 != len(again) {
        t.Fatalf("expected the refusal to stand for a later read, got %d bytes and %v", len(again), againErr)
    }
}

func TestHttpClient_StreamHonoursAnExplicitResponseBodyCap(t *testing.T) {
    payload := bytes.Repeat([]byte{97}, 5000)

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        writer.WriteHeader(http.StatusOK)
        _, _ = writer.Write(payload)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    stream, err := client.RequestStream(testRuntime(), http.MethodGet, "/", RequestOptions{MaxResponseBodyBytes: bound.Of(10)})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    defer stream.Close()

    read, err := io.ReadAll(stream.Body())
    if nil == err {
        t.Fatalf("expected the cap to be enforced, %d bytes delivered", len(read))
    }
    if 10 < len(read) {
        t.Fatalf("expected at most the cap to be delivered, got %d bytes", len(read))
    }
}

func TestHttpClient_StreamWithoutAnExplicitCapIsBoundedByTheDefault(t *testing.T) {
    payload := bytes.Repeat([]byte{97}, 5000)

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        writer.WriteHeader(http.StatusOK)
        _, _ = writer.Write(payload)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    stream, err := client.RequestStream(testRuntime(), http.MethodGet, "/", RequestOptions{})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    defer stream.Close()

    limited, wrapped := stream.Body().(*limitedStreamBody)
    if false == wrapped {
        t.Fatalf("a stream the caller set no cap on must carry the inherited default cap")
    }

    if 10*1024*1024 != limited.limit {
        t.Fatalf("expected the inherited default cap, got %d", limited.limit)
    }

    read, err := io.ReadAll(stream.Body())
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    if len(payload) != len(read) {
        t.Fatalf("expected the whole body under the default cap, got %d bytes", len(read))
    }
}

func TestHttpClient_TheRequestTimeoutPicksTheDeadlineOfEveryPath(t *testing.T) {
    client := newTestHttpClient(t, HttpClientConfig{Timeout: bound.Of(5 * time.Second)})

    for _, currentCase := range []struct {
        name     string
        timeout  bound.Duration
        deadline time.Duration
    }{
        {"absent", bound.Duration{}, 5 * time.Second},
        {"unlimited", bound.UnlimitedDuration(), 0},
        {"a value", bound.Of(2 * time.Second), 2 * time.Second},
    } {
        if currentCase.deadline != client.clientForRequest(currentCase.timeout).Timeout {
            t.Fatalf("%s: expected the deadline %v, got %v", currentCase.name, currentCase.deadline, client.clientForRequest(currentCase.timeout).Timeout)
        }
    }
}

func TestHttpClient_ARequestTimeoutBelowTheMinimumIsRefusedBeforeDialling(t *testing.T) {
    server, hits := newCountingServer(t)

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    _, err := client.Get(testRuntime(), "/", RequestOptions{Timeout: bound.Of(-2 * time.Second)})
    assertRefusedField(t, err, "RequestOptions.Timeout", "the limit is below its minimum")

    _, err = client.RequestStream(testRuntime(), http.MethodGet, "/", RequestOptions{Timeout: bound.Of(time.Duration(0))})
    assertRefusedField(t, err, "RequestOptions.Timeout", "the limit is below its minimum")

    if 0 != hits.Load() {
        t.Fatalf("the request was sent despite the refused timeout")
    }
}

func TestHttpClient_AnUnlimitedRequestTimeoutOverridesAShortClientTimeout(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        time.Sleep(50 * time.Millisecond)
        writer.WriteHeader(http.StatusOK)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL, Timeout: bound.Of(10 * time.Millisecond)})

    if _, err := client.Get(testRuntime(), "/", RequestOptions{}); nil == err {
        t.Fatalf("expected the short client timeout to fail the request")
    }

    response, err := client.Get(testRuntime(), "/", RequestOptions{Timeout: bound.UnlimitedDuration()})
    if nil != err {
        t.Fatalf("expected the unlimited request timeout to lift the client's, got %v", err)
    }

    if http.StatusOK != response.StatusCode() {
        t.Fatalf("expected status 200, got %d", response.StatusCode())
    }
}

func TestHttpClient_RequestStreamTakesTheClientTimeoutUnlessItsOwnIsUnlimited(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        writer.WriteHeader(http.StatusOK)
        writer.(http.Flusher).Flush()

        time.Sleep(100 * time.Millisecond)
        _, _ = writer.Write([]byte("late"))
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL, Timeout: bound.Of(20 * time.Millisecond)})

    inherited, err := client.RequestStream(testRuntime(), http.MethodGet, "/", RequestOptions{})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    defer inherited.Close()

    if _, err := io.ReadAll(inherited.Body()); nil == err {
        t.Fatalf("expected the client timeout to end the body read of a stream that sets none")
    }

    bounded, err := client.RequestStream(testRuntime(), http.MethodGet, "/", RequestOptions{Timeout: bound.Of(30 * time.Millisecond)})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    defer bounded.Close()

    if _, err := io.ReadAll(bounded.Body()); nil == err {
        t.Fatalf("expected the stream timeout to end the body read")
    }

    unbounded, err := client.RequestStream(testRuntime(), http.MethodGet, "/", RequestOptions{Timeout: bound.UnlimitedDuration()})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    defer unbounded.Close()

    read, err := io.ReadAll(unbounded.Body())
    if nil != err || "late" != string(read) {
        t.Fatalf("expected the unlimited stream to outlive the client timeout, got %q (%v)", read, err)
    }
}

func TestHttpClient_UnsupportedBodyTypeNamesTheType(t *testing.T) {
    options := resolvedRequestOptions{body: struct{ Quantity int }{Quantity: 1}}

    _, err := buildRequestBodyReader(options)
    if nil == err {
        t.Fatalf("expected an unsupported body type to be refused")
    }
    if false == strings.Contains(fmt.Sprintf("%v", exception.LogContext(err, exception.LogContextOptions{})), "struct { Quantity int }") {
        t.Fatalf("expected the error to name the type, got %v", exception.LogContext(err, exception.LogContextOptions{}))
    }
}

func TestHttpClient_ReusesPooledConnectionsAcrossConcurrentWaves(t *testing.T) {
    const waveSize = 10

    var dialed int64

    arrived := make(chan struct{}, waveSize)
    release := make(chan struct{}, 2*waveSize)

    server := httptest.NewUnstartedServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        arrived <- struct{}{}
        <-release

        writer.WriteHeader(http.StatusOK)
        _, _ = writer.Write([]byte("ok"))
    }))
    server.Config.ConnState = func(connection net.Conn, state http.ConnState) {
        if http.StateNew == state {
            atomic.AddInt64(&dialed, 1)
        }
    }
    server.Start()
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL, Timeout: bound.Of(30 * time.Second)})

    runWave := func() {
        var wave sync.WaitGroup

        for request := 0; request < waveSize; request++ {
            wave.Add(1)

            go func() {
                defer wave.Done()

                if _, err := client.Get(testRuntime(), "/", RequestOptions{}); nil != err {
                    t.Errorf("unexpected error: %v", err)
                }
            }()
        }

        for request := 0; request < waveSize; request++ {
            <-arrived
        }

        for request := 0; request < waveSize; request++ {
            release <- struct{}{}
        }

        wave.Wait()
    }

    runWave()
    runWave()

    if int64(waveSize+3) < atomic.LoadInt64(&dialed) {
        t.Fatalf(
            "the second wave of %d concurrent requests dialled fresh sockets instead of reusing the pool: %d connections for %d requests",
            waveSize,
            atomic.LoadInt64(&dialed),
            2*waveSize,
        )
    }
}

func TestNewDefaultHttpClient_CarriesTheDocumentedDefaults(t *testing.T) {
    client := NewDefaultHttpClient()
    defer client.CloseWithContext(context.Background())

    if 30*time.Second != client.client.Timeout {
        t.Fatalf("expected the documented thirty-second default timeout, got %v", client.client.Timeout)
    }

    if 10 != client.maxRedirects {
        t.Fatalf("expected the documented redirect cap of ten, got %d", client.maxRedirects)
    }

    if "" != client.baseUrl {
        t.Fatalf("expected no base url, got %q", client.baseUrl)
    }

    if 0 != len(client.headers) {
        t.Fatalf("expected no configured headers, got %v", client.headers)
    }

    if _, isTransport := client.client.Transport.(*http.Transport); false == isTransport {
        t.Fatalf("expected the client to own a real transport, got %T", client.client.Transport)
    }

    if nil == client.client.CheckRedirect {
        t.Fatalf("expected the credential-stripping redirect policy to be installed")
    }
}

func TestHttpClient_PutPatchAndDeleteSendTheirOwnMethods(t *testing.T) {
    type recordedRequest struct {
        method      string
        contentType string
        body        string
    }

    recorded := []recordedRequest{}

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        body, _ := io.ReadAll(request.Body)

        recorded = append(recorded, recordedRequest{
            method:      request.Method,
            contentType: request.Header.Get("Content-Type"),
            body:        string(body),
        })

        writer.WriteHeader(http.StatusOK)
    }))
    defer server.Close()

    client := NewDefaultHttpClient()
    defer client.CloseWithContext(context.Background())

    if _, err := client.Put(testRuntime(), server.URL, map[string]string{"name": "put"}, RequestOptions{}); nil != err {
        t.Fatalf("unexpected put error: %v", err)
    }

    if _, err := client.Patch(testRuntime(), server.URL, map[string]string{"name": "patch"}, RequestOptions{}); nil != err {
        t.Fatalf("unexpected patch error: %v", err)
    }

    if _, err := client.Delete(testRuntime(), server.URL, RequestOptions{}); nil != err {
        t.Fatalf("unexpected delete error: %v", err)
    }

    if 3 != len(recorded) {
        t.Fatalf("expected three requests, got %d", len(recorded))
    }

    if http.MethodPut != recorded[0].method || "application/json" != recorded[0].contentType || `{"name":"put"}` != recorded[0].body {
        t.Fatalf("unexpected put request: %#v", recorded[0])
    }

    if http.MethodPatch != recorded[1].method || "application/json" != recorded[1].contentType || `{"name":"patch"}` != recorded[1].body {
        t.Fatalf("unexpected patch request: %#v", recorded[1])
    }

    if http.MethodDelete != recorded[2].method || "" != recorded[2].contentType || "" != recorded[2].body {
        t.Fatalf("expected delete to carry neither a body nor a content type, got %#v", recorded[2])
    }
}

func TestHttpClient_StripsABearerTokenOnCrossOriginRedirect(t *testing.T) {
    receivedAuthorization := ""

    target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        receivedAuthorization = request.Header.Get("Authorization")

        writer.WriteHeader(http.StatusOK)
    }))
    defer target.Close()

    origin := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        http.Redirect(writer, request, target.URL, http.StatusFound)
    }))
    defer origin.Close()

    client := NewDefaultHttpClient()
    defer client.CloseWithContext(context.Background())

    response, requestErr := client.Get(testRuntime(), origin.URL, RequestOptions{BearerToken: "SECRET-TOKEN"})
    if nil != requestErr {
        t.Fatalf("unexpected request error: %v", requestErr)
    }

    if 200 != response.StatusCode() {
        t.Fatalf("unexpected status code: %d", response.StatusCode())
    }

    if "" != receivedAuthorization {
        t.Fatalf("the bearer token followed the redirect off its origin: %q", receivedAuthorization)
    }
}

func TestSanitizeUrlTextually_CutsTheQueryWholeWhateverFollowsIt(t *testing.T) {
    sanitized := sanitizeUrlTextually("http://host/path\x7f?token=SECRET&page=2")

    if true == strings.Contains(sanitized, "SECRET") {
        t.Fatalf("the query value survived the textual fallback: %q", sanitized)
    }

    if false == strings.HasSuffix(sanitized, "?"+internal.RedactedQueryValue) {
        t.Fatalf("expected the whole query to be replaced by one redaction, got %q", sanitized)
    }

    if false == strings.HasPrefix(sanitized, "http://host/path") {
        t.Fatalf("expected the scheme, host and path to survive, got %q", sanitized)
    }
}

func TestSanitizeUrlTextually_AStringWithoutAnAuthorityIsReturnedUnchanged(t *testing.T) {
    sanitized := sanitizeUrlTextually("/relative@path\x7f")

    if "/relative@path\x7f" != sanitized {
        t.Fatalf("expected a string with no authority to be returned unchanged, got %q", sanitized)
    }

    if true == strings.Contains(sanitized, internal.RedactedQueryValue) {
        t.Fatalf("expected no redaction to be spliced into a path with no authority, got %q", sanitized)
    }
}

func TestSanitizeUrlTextually_AnAuthorityWithoutUserinfoIsReturnedUnchanged(t *testing.T) {
    sanitized := sanitizeUrlTextually("http://example.com/path\x7f")

    if "http://example.com/path\x7f" != sanitized {
        t.Fatalf("expected an authority with no userinfo to be returned unchanged, got %q", sanitized)
    }

    if true == strings.Contains(sanitized, internal.RedactedQueryValue) {
        t.Fatalf("expected no redaction to be spliced into an authority that carried no credential, got %q", sanitized)
    }
}

func TestSanitizeUrlTextually_AnAuthorityEndingTheStringStillLosesItsUserinfo(t *testing.T) {
    sanitized := sanitizeUrlTextually("http://user:SECRET@host\x7f")

    if true == strings.Contains(sanitized, "SECRET") {
        t.Fatalf("the userinfo password survived: %q", sanitized)
    }

    if false == strings.Contains(sanitized, internal.RedactedQueryValue+":"+internal.RedactedQueryValue+"@host") {
        t.Fatalf("expected the userinfo to be replaced in place, got %q", sanitized)
    }
}

func TestSanitizeUrlForDiagnostics_ParsedUrlsLoseTheirUserinfoAndFragment(t *testing.T) {
    sanitized := sanitizeUrlForDiagnostics("https://user:SECRET@example.com/path?token=ALSOSECRET#fragment-SECRET")

    if true == strings.Contains(sanitized, "SECRET") {
        t.Fatalf("a secret survived the parsed sanitizer: %q", sanitized)
    }

    if false == strings.Contains(sanitized, "example.com/path") {
        t.Fatalf("expected the host and path to survive, got %q", sanitized)
    }

    if false == strings.Contains(sanitized, "token=") {
        t.Fatalf("expected the parameter NAMES to survive so a failure stays diagnosable, got %q", sanitized)
    }

    if true == strings.Contains(sanitized, "#") {
        t.Fatalf("expected the fragment to be dropped whole, got %q", sanitized)
    }
}

func TestHttpClient_StopsAfterTooManyRedirects(t *testing.T) {
    hops := 0

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        hops = hops + 1

        http.Redirect(writer, request, "/next", http.StatusFound)
    }))
    defer server.Close()

    client := NewDefaultHttpClient()
    defer client.CloseWithContext(context.Background())

    _, requestErr := client.Get(testRuntime(), server.URL, RequestOptions{})
    if nil == requestErr {
        t.Fatalf("expected the redirect loop to be refused")
    }

    if false == strings.Contains(renderErrorForLog(t, requestErr), "stopped after too many redirects") {
        t.Fatalf("expected the redirect cap to be named, got %q", renderErrorForLog(t, requestErr))
    }

    if 10 != hops {
        t.Fatalf("expected the exchange to stop at the documented cap, got %d hops", hops)
    }
}

func TestHttpClient_StripsCookieAndProxyAuthorizationOnCrossOriginRedirect(t *testing.T) {
    receivedCookie := ""
    receivedProxyAuthorization := ""

    target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        receivedCookie = request.Header.Get("Cookie")
        receivedProxyAuthorization = request.Header.Get("Proxy-Authorization")

        writer.WriteHeader(http.StatusOK)
    }))
    defer target.Close()

    origin := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        http.Redirect(writer, request, target.URL, http.StatusFound)
    }))
    defer origin.Close()

    client := NewDefaultHttpClient()
    defer client.CloseWithContext(context.Background())

    response, requestErr := client.Get(
        testRuntime(),
        origin.URL,
        RequestOptions{Headers: map[string]string{"Cookie": "session=SECRET", "Proxy-Authorization": "Basic SECRET"}},
    )
    if nil != requestErr {
        t.Fatalf("unexpected request error: %v", requestErr)
    }

    if 200 != response.StatusCode() {
        t.Fatalf("unexpected status code: %d", response.StatusCode())
    }

    if "" != receivedCookie {
        t.Fatalf("the cookie followed the redirect off its origin: %q", receivedCookie)
    }

    if "" != receivedProxyAuthorization {
        t.Fatalf("the proxy credential followed the redirect off its origin: %q", receivedProxyAuthorization)
    }
}

func TestHttpClient_StreamRefusesAnInvalidCapBeforeTheRequestIsSent(t *testing.T) {
    serverHits := 0

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        serverHits = serverHits + 1

        writer.WriteHeader(http.StatusOK)
        _, _ = writer.Write([]byte("body"))
    }))
    defer server.Close()

    client := NewDefaultHttpClient()
    defer client.CloseWithContext(context.Background())

    _, requestErr := client.RequestStream(testRuntime(), http.MethodPost, server.URL, RequestOptions{MaxResponseBodyBytes: bound.Of(0)})
    if nil == requestErr {
        t.Fatalf("expected the invalid cap to be refused on the streaming path")
    }

    assertRefusedField(t, requestErr, "RequestOptions.MaxResponseBodyBytes", "the limit is below its minimum")

    if 0 != serverHits {
        t.Fatalf("expected the streaming refusal to arrive before the request is sent, got %d server hits", serverHits)
    }
}

func TestHttpClient_AJsonBodyThatCannotBeEncodedIsRefusedBeforeDialling(t *testing.T) {
    serverHits := 0

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        serverHits = serverHits + 1

        writer.WriteHeader(http.StatusOK)
    }))
    defer server.Close()

    client := NewDefaultHttpClient()
    defer client.CloseWithContext(context.Background())

    _, requestErr := client.Post(testRuntime(), server.URL, make(chan int), RequestOptions{})
    if nil == requestErr {
        t.Fatalf("expected a body json cannot encode to be refused")
    }

    if "failed to marshal json body" != requestErr.Error() {
        t.Fatalf("unexpected refusal message: %q", requestErr.Error())
    }

    if 0 != serverHits {
        t.Fatalf("expected the encoding refusal to arrive before anything was dialled, got %d server hits", serverHits)
    }
}

func TestHttpClient_AStringBodyIsSentVerbatimWithoutAnInventedContentType(t *testing.T) {
    receivedBody := ""
    receivedContentType := ""

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        body, _ := io.ReadAll(request.Body)
        receivedBody = string(body)
        receivedContentType = request.Header.Get("Content-Type")

        writer.WriteHeader(http.StatusOK)
    }))
    defer server.Close()

    client := NewDefaultHttpClient()
    defer client.CloseWithContext(context.Background())

    _, requestErr := client.Request(
        testRuntime(),
        http.MethodPost,
        server.URL,
        RequestOptions{Headers: map[string]string{"Content-Type": "application/xml"}, Body: "<document>one</document>"},
    )
    if nil != requestErr {
        t.Fatalf("unexpected request error: %v", requestErr)
    }

    if "<document>one</document>" != receivedBody {
        t.Fatalf("expected the string body to be sent verbatim, got %q", receivedBody)
    }

    if "application/xml" != receivedContentType {
        t.Fatalf("expected the caller's own content type, got %q", receivedContentType)
    }
}

func TestHttpClient_ATruncatedResponseBodyIsReportedAsAReadFailure(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        hijacker, isHijacker := writer.(http.Hijacker)
        if false == isHijacker {
            t.Errorf("expected the test server to support hijacking")

            return
        }

        connection, buffered, hijackErr := hijacker.Hijack()
        if nil != hijackErr {
            t.Errorf("unexpected hijack error: %v", hijackErr)

            return
        }

        _, _ = buffered.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\ntruncated")
        _ = buffered.Flush()
        _ = connection.Close()
    }))
    defer server.Close()

    client := NewDefaultHttpClient()
    defer client.CloseWithContext(context.Background())

    _, requestErr := client.Get(testRuntime(), server.URL, RequestOptions{})
    if nil == requestErr {
        t.Fatalf("expected the truncated body to be reported")
    }

    if "failed to read response body" != requestErr.Error() {
        t.Fatalf("unexpected refusal message: %q", requestErr.Error())
    }
}

func TestHttpClient_AnUnparsableBaseUrlIsNamedAsTheBase(t *testing.T) {
    _, requestErr := NewHttpClient(HttpClientConfig{BaseUrl: "http://user:SECRET@exam ple.com"})
    if nil == requestErr {
        t.Fatalf("expected the unparsable base url to be refused")
    }

    if "the base url does not parse" != requestErr.Error() {
        t.Fatalf("unexpected refusal message: %q", requestErr.Error())
    }

    rendered := renderErrorForLog(t, requestErr)

    if true == strings.Contains(rendered, "SECRET") {
        t.Fatalf("the base url credential reached the report: %q", rendered)
    }

    if false == strings.Contains(rendered, "invalid character") {
        t.Fatalf("expected net/url's own diagnosis to survive without the url it quotes, got %q", rendered)
    }
}

func TestHttpClient_AnUnparsableAbsoluteTargetIsNamedAsTheRequestUrl(t *testing.T) {
    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: "http://example.com"})

    _, requestErr := client.Get(testRuntime(), "http://example.com/pa\x7fth?token=SECRET", RequestOptions{})
    if nil == requestErr {
        t.Fatalf("expected the unparsable absolute target to be refused")
    }

    if "failed to parse request url" != requestErr.Error() {
        t.Fatalf("unexpected refusal message: %q", requestErr.Error())
    }

    if true == strings.Contains(renderErrorForLog(t, requestErr), "SECRET") {
        t.Fatalf("the query secret reached the report: %q", renderErrorForLog(t, requestErr))
    }
}

func TestHttpClient_ABufferedBodyEndingExactlyAtTheCapIsDelivered(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        writer.WriteHeader(http.StatusOK)
        _, _ = writer.Write([]byte("0123456789"))
    }))
    defer server.Close()

    client := NewDefaultHttpClient()
    defer client.CloseWithContext(context.Background())

    response, requestErr := client.Get(testRuntime(), server.URL, RequestOptions{MaxResponseBodyBytes: bound.Of(10)})
    if nil != requestErr {
        t.Fatalf("expected a body ending exactly at the cap to be delivered, got %v", requestErr)
    }

    if "0123456789" != response.String() {
        t.Fatalf("unexpected body: %q", response.String())
    }

    _, oneOverErr := client.Get(testRuntime(), server.URL, RequestOptions{MaxResponseBodyBytes: bound.Of(9)})
    if nil == oneOverErr {
        t.Fatalf("expected a body one byte past the cap to be refused")
    }

    if "response body exceeded max size" != oneOverErr.Error() {
        t.Fatalf("unexpected refusal message: %q", oneOverErr.Error())
    }
}

func TestIsSameOrigin_ANilSideIsNotTheSameOrigin(t *testing.T) {
    if true == isSameOrigin(nil, mustParseUrl(t, "https://example.com")) {
        t.Fatalf("expected a nil origin to be refused")
    }

    if true == isSameOrigin(mustParseUrl(t, "https://example.com"), nil) {
        t.Fatalf("expected a nil target to be refused")
    }

    if true == isSameOrigin(nil, nil) {
        t.Fatalf("expected two nil sides to be refused")
    }
}

func TestEffectivePort_AnUnknownSchemeYieldsNoPortAtAll(t *testing.T) {
    if "" != effectivePort(mustParseUrl(t, "ftp://example.com/file")) {
        t.Fatalf("expected an unknown scheme to imply no port, got %q", effectivePort(mustParseUrl(t, "ftp://example.com/file")))
    }

    if "21" != effectivePort(mustParseUrl(t, "ftp://example.com:21/file")) {
        t.Fatalf("expected a spelled-out port to win whatever the scheme, got %q", effectivePort(mustParseUrl(t, "ftp://example.com:21/file")))
    }

    if "443" != effectivePort(mustParseUrl(t, "HTTPS://example.com")) {
        t.Fatalf("expected the scheme comparison to be case-insensitive, got %q", effectivePort(mustParseUrl(t, "HTTPS://example.com")))
    }
}

type foreignRoundTripper struct{}

func (instance foreignRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
    return nil, nil
}

func TestHttpClient_CloseIsANoOpForATransportItDoesNotOwn(t *testing.T) {
    client := NewDefaultHttpClient()

    client.client.Transport = foreignRoundTripper{}

    if closeErr := client.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("expected Close to succeed for a foreign transport, got %v", closeErr)
    }
}

func TestSanitizeUrlParseError_AnErrorThatIsNotAUrlErrorKeepsItsOwnText(t *testing.T) {
    sanitized := sanitizeUrlParseError(errors.New("a plain failure"))

    if "a plain failure" != sanitized {
        t.Fatalf("unexpected sanitized text: %q", sanitized)
    }

    wrapped := &url.Error{Op: "parse", URL: "https://user:SECRET@example.com", Err: errors.New("invalid character")}

    sanitized = sanitizeUrlParseError(wrapped)

    if "invalid character" != sanitized {
        t.Fatalf("expected the quoted url to be dropped, got %q", sanitized)
    }
}

func TestBuildRequestBodyReader_TheRefusalNamesTheTypeItWasHanded(t *testing.T) {
    options := resolvedRequestOptions{body: struct{ Field int }{Field: 3}}

    reader, err := buildRequestBodyReader(options)

    if nil != reader || nil == err {
        t.Fatalf("expected the unsupported body to be refused, got reader=%v err=%v", reader, err)
    }

    if "unsupported body type" != err.Error() {
        t.Fatalf("unexpected refusal: %q", err.Error())
    }

    context := exception.LogContext(err, exception.LogContextOptions{})
    if "struct { Field int }" != context["type"] {
        t.Fatalf("expected the refusal to name the type it was handed, got %v", context["type"])
    }
}

func TestHttpClient_StreamCarriesTheRequestedAuthorization(t *testing.T) {
    var receivedAuthorization string

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        receivedAuthorization = request.Header.Get("Authorization")
        writer.WriteHeader(http.StatusOK)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    stream, err := client.RequestStream(testRuntime(), http.MethodGet, "/", RequestOptions{BearerToken: "token"})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    defer stream.Close()

    if "Bearer token" != receivedAuthorization {
        t.Fatalf("expected the stream to carry the bearer token, got %q", receivedAuthorization)
    }
}

func TestHttpClient_ANetworkPathReferenceIsRefusedAsAForeignOrigin(t *testing.T) {
    client := newTestHttpClient(t, HttpClientConfig{
        BaseUrl: "https://api.internal.example/",
        Headers: map[string]string{"X-Api-Key": "super-secret"},
    })

    _, err := client.buildUrl("//attacker.example/steal", nil)
    if nil == err {
        t.Fatalf("expected the network-path reference to be refused")
    }
    if false == strings.Contains(err.Error(), "leaves the origin") {
        t.Fatalf("expected the origin refusal, got %q", err.Error())
    }
}

func TestHttpClient_ARelativeTargetWithoutABaseUrlIsRefusedByName(t *testing.T) {
    client := NewDefaultHttpClient()
    defer client.CloseWithContext(context.Background())

    _, err := client.Get(testRuntime(), "/users", RequestOptions{})
    if nil == err {
        t.Fatalf("expected a relative target without a base url to be refused")
    }
    if "the request url is relative and the client has no base url" != err.Error() {
        t.Fatalf("unexpected refusal message: %q", err.Error())
    }
}

func TestNewHttpClient_AnUnlimitedFieldReachesTheTransportInNetHttpTerms(t *testing.T) {
    client := newTestHttpClient(t, HttpClientConfig{
        Transport: TransportConfig{
            MaxIdleConnections:    bound.UnlimitedCount(),
            IdleConnectionTimeout: bound.UnlimitedDuration(),
        },
    })

    transport, ok := client.client.Transport.(*http.Transport)
    if false == ok {
        t.Fatalf("expected the client to build a net/http transport")
    }

    if 0 != transport.MaxIdleConns || 100 != transport.MaxIdleConnsPerHost {
        t.Fatalf("expected the unlimited MaxIdleConnections to reach the total as zero and leave the host at 100, got %d and %d", transport.MaxIdleConns, transport.MaxIdleConnsPerHost)
    }

    if 0 != transport.IdleConnTimeout {
        t.Fatalf("expected the unlimited IdleConnectionTimeout to reach the transport as zero, got %v", transport.IdleConnTimeout)
    }

    if 10*time.Second != transport.TLSHandshakeTimeout {
        t.Fatalf("expected the absent TlsHandshakeTimeout to take the default 10s, got %v", transport.TLSHandshakeTimeout)
    }
}

func TestNewHttpClient_ARefusedTransportFieldRefusesTheClient(t *testing.T) {
    client, err := NewHttpClient(HttpClientConfig{Transport: TransportConfig{DialTimeout: bound.Of(time.Duration(0))}})
    if nil != client {
        t.Fatalf("expected no client beside the refusal")
    }

    assertRefusedField(t, err, "TransportConfig.DialTimeout", "the limit is below its minimum")
}

func TestSanitizeUrlTextually_ASchemeRelativeAuthorityLosesItsUserinfo(t *testing.T) {
    for _, currentCase := range []struct {
        name  string
        value string
    }{
        {"a port that is not a number", "//user:SECRET@host:notaport/path"},
        {"a control character in the authority", "//user:SECRET@host\x00/path"},
        {"a broken percent escape", "//user:SECRET@ho%zzst/path"},
        {"an unclosed bracket", "//user:SECRET@[fe80::1/path"},
    } {
        if _, err := url.Parse(currentCase.value); nil == err {
            t.Fatalf("%s: the probe no longer reaches the textual fallback — net/url parsed %q", currentCase.name, currentCase.value)
        }

        sanitized := sanitizeUrlTextually(currentCase.value)

        if true == strings.Contains(sanitized, "SECRET") {
            t.Fatalf("%s: the credential survived the textual fallback: %q", currentCase.name, sanitized)
        }

        if false == strings.HasPrefix(sanitized, "//"+internal.RedactedQueryValue+":"+internal.RedactedQueryValue+"@") {
            t.Fatalf("%s: expected the userinfo replaced in place, got %q", currentCase.name, sanitized)
        }
    }
}

func TestSanitizeUrlForDiagnostics_AnOpaqueUrlLosesItsUserinfo(t *testing.T) {
    for _, currentCase := range []struct {
        name  string
        value string
    }{
        {"a scheme with one slash missing", "http:user:SECRET@host/path"},
        {"no slashes at all", "user:SECRET@host/path"},
        {"an authority ending the reference", "http:user:SECRET@host"},
    } {
        parsed, err := url.Parse(currentCase.value)
        if nil != err {
            t.Fatalf("%s: the probe no longer exercises the parsed branch — net/url refused %q", currentCase.name, currentCase.value)
        }

        if "" == parsed.Opaque {
            t.Fatalf("%s: the probe no longer parses in opaque form: %#v", currentCase.name, parsed)
        }

        if nil != parsed.User {
            t.Fatalf("%s: the probe no longer bypasses the userinfo branch: %v", currentCase.name, parsed.User)
        }

        sanitized := sanitizeUrlForDiagnostics(currentCase.value)

        if true == strings.Contains(sanitized, "SECRET") {
            t.Fatalf("%s: the credential survived the parsed sanitizer: %q", currentCase.name, sanitized)
        }

        if false == strings.Contains(sanitized, "host") {
            t.Fatalf("%s: expected the host to survive so a failure stays diagnosable, got %q", currentCase.name, sanitized)
        }
    }
}

func TestSanitizeUrlForDiagnostics_KeepsTheQueryOrderAndTheRepetitionAndRedactsAnUnparsableNameWhole(t *testing.T) {
    if "https://h/p?b=xxxxx&a=xxxxx&a=xxxxx" != sanitizeUrlForDiagnostics("https://h/p?b=2&a=1&a=3") {
        t.Fatalf("expected the pairs redacted in place, got %q", sanitizeUrlForDiagnostics("https://h/p?b=2&a=1&a=3"))
    }

    if "https://h/p?xxxxx" != sanitizeUrlForDiagnostics("https://h/p?%zz=1&ok=2") {
        t.Fatalf("expected an unparsable name to redact the query whole, got %q", sanitizeUrlForDiagnostics("https://h/p?%zz=1&ok=2"))
    }

    if "https://h/p?xxxxx" != sanitizeUrlForDiagnostics("https://h/p?9f8a7b3c") {
        t.Fatalf("expected a bare capability token to become the marker whole, got %q", sanitizeUrlForDiagnostics("https://h/p?9f8a7b3c"))
    }
}

func TestSanitizeUrlForDiagnostics_AParsableSchemeRelativeUrlKeepsItsRedaction(t *testing.T) {
    sanitized := sanitizeUrlForDiagnostics("//user:SECRET@host/path")

    if true == strings.Contains(sanitized, "SECRET") {
        t.Fatalf("the credential survived: %q", sanitized)
    }

    if "//"+internal.RedactedQueryValue+":"+internal.RedactedQueryValue+"@host/path" != sanitized {
        t.Fatalf("expected the parsed branch to redact in place, got %q", sanitized)
    }
}

func TestSchemeSeparatorIndex_ReadsOnlyARealScheme(t *testing.T) {
    for _, currentCase := range []struct {
        value    string
        expected int
    }{
        {"http:rest", 4},
        {"a:rest", 1},
        {"ab+c-d.e:rest", 8},
        {"HTTP:rest", 4},
        {":rest", -1},
        {"1http:rest", -1},
        {"/relative@path", -1},
        {"no-colon-at-all", -1},
        {"has space:rest", -1},
        {"/path:with@colon", -1},
    } {
        if currentCase.expected != schemeSeparatorIndex(currentCase.value) {
            t.Fatalf("expected %q to report %d, got %d", currentCase.value, currentCase.expected, schemeSeparatorIndex(currentCase.value))
        }
    }
}

func TestSanitizeUrlTextually_AnOpaqueReferenceLosesItsUserinfo(t *testing.T) {
    for _, currentCase := range []struct {
        name  string
        value string
    }{
        {"a scheme with one slash missing", "http:user:SECRET@host\x00/path"},
        {"no slashes at all", "user:SECRET@host\x00/path"},
    } {
        if _, err := url.Parse(currentCase.value); nil == err {
            t.Fatalf("%s: the probe no longer reaches the textual fallback — net/url parsed %q", currentCase.name, currentCase.value)
        }

        sanitized := sanitizeUrlTextually(currentCase.value)

        if true == strings.Contains(sanitized, "SECRET") {
            t.Fatalf("%s: the credential survived the textual fallback: %q", currentCase.name, sanitized)
        }

        if false == strings.Contains(sanitized, internal.RedactedQueryValue+":"+internal.RedactedQueryValue+"@host") {
            t.Fatalf("%s: expected the userinfo replaced in place, got %q", currentCase.name, sanitized)
        }
    }
}

func TestHttpClient_RedirectsDisabledAnswersTheRedirectAsTheResponse(t *testing.T) {
    sinkPosts := 0
    pageGets := 0

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        if "/sink" == request.URL.Path {
            sinkPosts = sinkPosts + 1
            http.Redirect(writer, request, "/page", http.StatusFound)

            return
        }

        pageGets = pageGets + 1
        writer.WriteHeader(http.StatusOK)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{Timeout: bound.Of(5 * time.Second), RedirectsDisabled: true})

    response, requestErr := client.Post(testRuntime(), server.URL+"/sink", map[string]any{"reading": 1}, RequestOptions{})
    if nil != requestErr {
        t.Fatalf("expected the redirect to be answered, not refused: %v", requestErr)
    }

    if http.StatusFound != response.StatusCode() || "/page" != response.Headers().Get("Location") {
        t.Fatalf("expected the 302 and its Location to reach the caller, got %d %q", response.StatusCode(), response.Headers().Get("Location"))
    }

    if 1 != sinkPosts || 0 != pageGets {
        t.Fatalf("expected one post at the sink and no get at the page, got %d posts and %d gets", sinkPosts, pageGets)
    }
}

func TestNewHttpClient_AMaxRedirectsBesideRedirectsDisabledIsRefused(t *testing.T) {
    client, err := NewHttpClient(HttpClientConfig{RedirectsDisabled: true, MaxRedirects: bound.Of(3)})
    if nil != client {
        t.Fatalf("expected no client beside the refusal")
    }

    assertRefusedField(t, err, "HttpClientConfig.MaxRedirects", "the redirect cap is set on a client that follows no redirect")
}

func TestNewHttpClient_AMaxRedirectsBelowOneOrUnlimitedIsRefused(t *testing.T) {
    _, err := NewHttpClient(HttpClientConfig{MaxRedirects: bound.Of(0)})
    assertRefusedField(t, err, "HttpClientConfig.MaxRedirects", "the limit is below its minimum")

    _, err = NewHttpClient(HttpClientConfig{MaxRedirects: bound.UnlimitedCount()})
    assertRefusedField(t, err, "HttpClientConfig.MaxRedirects", "the limit does not admit unlimited")
}

func TestHttpClient_ASetMaxRedirectsStopsTheExchangeAtTheCap(t *testing.T) {
    hops := 0

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        hops = hops + 1

        http.Redirect(writer, request, "/next", http.StatusFound)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{MaxRedirects: bound.Of(2)})

    _, requestErr := client.Get(testRuntime(), server.URL, RequestOptions{})
    if nil == requestErr {
        t.Fatalf("expected the third redirect to be refused")
    }

    if false == strings.Contains(renderErrorForLog(t, requestErr), "stopped after too many redirects") {
        t.Fatalf("expected the redirect cap to be named, got %q", renderErrorForLog(t, requestErr))
    }

    if 2 != hops {
        t.Fatalf("expected the cap to count the requests of the exchange as net/http's own does, got %d hops", hops)
    }
}

func TestHttpClient_FollowsRedirectsUnlessToldOtherwise(t *testing.T) {
    lastMethod := ""

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        if "/sink" == request.URL.Path {
            http.Redirect(writer, request, "/page", http.StatusFound)

            return
        }

        lastMethod = request.Method
        writer.WriteHeader(http.StatusOK)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{Timeout: bound.Of(5 * time.Second)})

    response, requestErr := client.Post(testRuntime(), server.URL+"/sink", map[string]any{"reading": 1}, RequestOptions{})
    if nil != requestErr {
        t.Fatalf("expected the redirect to be followed: %v", requestErr)
    }

    if http.StatusOK != response.StatusCode() || http.MethodGet != lastMethod {
        t.Fatalf("expected the page to answer a GET, got %d after %q", response.StatusCode(), lastMethod)
    }
}

func TestHttpClient_ACollidingHeaderMapOptionIsRefusedAsAnError(t *testing.T) {
    server, hits := newCountingServer(t)

    client := newTestHttpClient(t, HttpClientConfig{})

    response, err := client.Get(
        testRuntime(),
        server.URL,
        RequestOptions{Headers: map[string]string{"X-First": "first", "x-api-key": "old", "X-Api-Key": "new"}},
    )
    if nil == err {
        t.Fatal("expected the colliding map to fail the request")
    }

    if nil != response {
        t.Fatalf("expected no response beside the refusal, got %v", response)
    }

    if "header keys collide after canonicalization" != err.Error() {
        t.Fatalf("expected the request to name the collision, got %q", err.Error())
    }

    if "X-Api-Key" != exception.LogContext(err, exception.LogContextOptions{})["header"] {
        t.Fatalf("expected the refusal to name the canonical header, got %v", exception.LogContext(err, exception.LogContextOptions{}))
    }

    if 0 != hits.Load() {
        t.Fatal("expected the refused request never to reach the server")
    }
}

func TestNewHttpClient_ACollidingConfiguredHeaderMapIsRefusedAsAnError(t *testing.T) {
    client, err := NewHttpClient(HttpClientConfig{Headers: map[string]string{"x-api-key": "old", "X-Api-Key": "new"}})
    if nil != client {
        t.Fatalf("expected no client beside the refusal")
    }

    if nil == err || "header keys collide after canonicalization" != err.Error() {
        t.Fatalf("expected the collision to be refused, got %v", err)
    }
}

func TestNewRequestFailedError_KeepsAUrlErrorWithTheSanitizedUrlInTheChain(t *testing.T) {
    listener, err := net.Listen("tcp", "127.0.0.1:0")
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    refusedAddress := listener.Addr().String()
    listener.Close()

    client := newTestHttpClient(t, HttpClientConfig{})
    defer client.CloseWithContext(context.Background())

    _, err = client.Get(testRuntime(), "http://user:SECRET@"+refusedAddress+"/path?token=SECRET", RequestOptions{})
    if nil == err {
        t.Fatal("expected the refused connection to fail the request")
    }

    var urlErr *url.Error
    if false == errors.As(err, &urlErr) {
        t.Fatalf("expected a *url.Error in the chain, got %v", exception.LogContext(err, exception.LogContextOptions{}))
    }

    if "Get" != urlErr.Op {
        t.Fatalf("expected the operation kept, got %q", urlErr.Op)
    }

    if true == strings.Contains(urlErr.URL, "SECRET") || false == strings.Contains(urlErr.URL, "token=xxxxx") {
        t.Fatalf("expected the sanitized url on the link, got %q", urlErr.URL)
    }

    if false == errors.Is(err, syscall.ECONNREFUSED) {
        t.Fatalf("expected the inner cause to survive, got %v", err)
    }

    rendered := fmt.Sprint(exception.LogContext(err, exception.LogContextOptions{}))
    if true == strings.Contains(rendered, "SECRET") {
        t.Fatalf("expected no secret in the rendered chain, got %s", rendered)
    }

    slow := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        time.Sleep(500 * time.Millisecond)
    }))
    defer slow.Close()

    _, err = client.Get(testRuntime(), slow.URL+"/path?token=SECRET", RequestOptions{Timeout: bound.Of(50 * time.Millisecond)})
    if nil == err {
        t.Fatal("expected the timeout to fail the request")
    }

    if false == errors.As(err, &urlErr) || false == urlErr.Timeout() || false == errors.Is(err, context.DeadlineExceeded) {
        t.Fatalf("expected a timing-out *url.Error in the chain, got %v", exception.LogContext(err, exception.LogContextOptions{}))
    }
}

func TestNewRequestFailedError_SanitizesAUrlErrorWithoutAnInnerCause(t *testing.T) {
    requestUrl, _ := url.Parse("http://h/p?token=SECRET")

    err := newRequestFailedError("GET", requestUrl, &url.Error{Op: "Get", URL: "http://h/p?token=SECRET"})

    var urlErr *url.Error
    if false == errors.As(err, &urlErr) {
        t.Fatalf("expected a *url.Error in the chain, got %v", err)
    }
    if true == strings.Contains(urlErr.URL, "SECRET") || false == strings.Contains(urlErr.URL, "token=xxxxx") {
        t.Fatalf("expected the sanitized url on the link, got %q", urlErr.URL)
    }
    if true == strings.Contains(fmt.Sprint(exception.LogContext(err, exception.LogContextOptions{})), "SECRET") {
        t.Fatalf("expected no secret in the rendered chain, got %v", exception.LogContext(err, exception.LogContextOptions{}))
    }
}

func TestHttpClient_TheTypedCredentialWinsOverTheClientsAuthorizationHeaderAndTheRequestsOwnHeaderOverTheClients(t *testing.T) {
    var received string
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        received = request.Header.Get("Authorization")
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{Headers: map[string]string{"Authorization": "Bearer configured"}})
    defer client.CloseWithContext(context.Background())

    if _, err := client.Get(testRuntime(), server.URL, RequestOptions{BasicAuth: &BasicAuth{Username: "", Password: ""}}); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    if "Basic Og==" != received {
        t.Fatalf("expected the empty basic credential to win over the client's header, got %q", received)
    }

    if _, err := client.Get(testRuntime(), server.URL, RequestOptions{BearerToken: "typed"}); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    if "Bearer typed" != received {
        t.Fatalf("expected the typed bearer to win over the client's header, got %q", received)
    }

    if _, err := client.Get(testRuntime(), server.URL, RequestOptions{Headers: map[string]string{"Authorization": "Bearer explicit"}}); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    if "Bearer explicit" != received {
        t.Fatalf("expected the request header to win over the client header, got %q", received)
    }
}

func TestHttpClient_SetHeaderRotatesTheCredentialUnderItsCanonicalSpelling(t *testing.T) {
    client := newTestHttpClient(t, HttpClientConfig{Headers: map[string]string{"X-Api-Key": "rotated-out"}})

    if setErr := client.SetHeader("x-api-key", "rotated-in"); nil != setErr {
        t.Fatalf("unexpected error: %v", setErr)
    }

    if 1 != len(client.headers) || "rotated-in" != client.headers["X-Api-Key"] {
        t.Fatalf("expected one canonical entry holding the rotated-in credential, got %#v", client.headers)
    }
}

func TestHttpClient_SetHeaderRefusesAHeaderTheTransportWrites(t *testing.T) {
    client := newTestHttpClient(t, HttpClientConfig{})

    for _, key := range []string{"host", "Content-Length", "transfer-encoding", "Trailer"} {
        setErr := client.SetHeader(key, "value")
        if nil == setErr || false == strings.Contains(setErr.Error(), "the header is written by the transport") {
            t.Fatalf("expected %q refused as a transport-written header, got %v", key, setErr)
        }
    }

    if 0 != len(client.headers) {
        t.Fatalf("expected no refused header stored, got %#v", client.headers)
    }
}

func TestSanitizeUrlTextually_AnAtSignPastTheAuthorityKeepsOnlyWhatPrecedesIt(t *testing.T) {
    for _, value := range []string{
        "http://app:pa/ss@host:8080/vh",
        "http://app:pa?ss@host:8080/vh",
        "http://app:pa#ss@host:8080/vh",
    } {
        if _, err := url.Parse(value); nil == err {
            t.Fatalf("the probe no longer reaches the textual fallback: net/url parsed %q", value)
        }

        sanitized := sanitizeUrlTextually(value)

        if "http://"+internal.RedactedQueryValue != sanitized {
            t.Fatalf("expected only the scheme kept for %q, got %q", value, sanitized)
        }
    }
}

func TestSanitizeUrlTextually_ARefusedUrlWithoutUserinfoIsCutAtItsFragment(t *testing.T) {
    sanitized := sanitizeUrlTextually("http://host:bad/path#token=abc")

    if "http://host:bad/path" != sanitized {
        t.Fatalf("expected the fragment cut, got %q", sanitized)
    }
}

func TestSanitizeUrlParseError_AUrlHoldingAnAtSignRedactsTheSpanItQuotes(t *testing.T) {
    _, parseErr := url.Parse("http://app:pa/ss@host:8080/vh")
    if nil == parseErr {
        t.Fatalf("expected net/url to refuse the probe")
    }

    sanitized := sanitizeUrlParseError(parseErr)

    if `invalid port "`+internal.RedactedQueryValue+`" after host` != sanitized {
        t.Fatalf("expected the quoted port redacted, got %q", sanitized)
    }
}

func TestSanitizeUrlParseError_AnEncodedAtSignInThePasswordIsRedactedToo(t *testing.T) {
    _, parseErr := url.Parse("https://user:secret%40host/")
    if nil == parseErr {
        t.Fatalf("expected net/url to refuse the probe")
    }

    sanitized := sanitizeUrlParseError(parseErr)

    if `invalid port "`+internal.RedactedQueryValue+`" after host` != sanitized {
        t.Fatalf("expected the quoted port redacted, got %q", sanitized)
    }
}

func TestSanitizeUrlTextually_ASchemeSeparatorInARelativeReferencesQueryOpensNoAuthority(t *testing.T) {
    for rawUrl, expected := range map[string]string{
        "/callback%zz?redirect_uri=http://user:secret@evil.example": "/callback%zz?" + internal.RedactedQueryValue,
        "/callback%zz#next=http://user:secret@evil.example":         "/callback%zz",
    } {
        if _, parseErr := url.Parse(rawUrl); nil == parseErr {
            t.Fatalf("expected net/url to refuse %q", rawUrl)
        }

        if sanitized := sanitizeUrlForDiagnostics(rawUrl); expected != sanitized {
            t.Fatalf("expected %q for %q, got %q", expected, rawUrl, sanitized)
        }
    }
}

func TestSanitizeUrlForDiagnostics_AParsedUrlWhosePathHoldsAnAtSignBehindAUserinfoKeepsOnlyItsScheme(t *testing.T) {
    sanitized := sanitizeUrlForDiagnostics("https://user:p@ss/word@host/path")

    if "https://"+internal.RedactedQueryValue != sanitized {
        t.Fatalf("expected only the scheme kept, got %q", sanitized)
    }
}

func TestSanitizeUrlForDiagnostics_AParsedUrlWithAUserinfoAndAnAtSignInItsQueryKeepsItsPath(t *testing.T) {
    sanitized := sanitizeUrlForDiagnostics("https://user:secret@host/path?email=a@b.example")

    if "https://"+internal.RedactedQueryValue+":"+internal.RedactedQueryValue+"@host/path?email="+internal.RedactedQueryValue != sanitized {
        t.Fatalf("expected the userinfo and the query redacted, got %q", sanitized)
    }
}

func TestSanitizeUrlForDiagnostics_APasswordReadAsAPortWithAnAtSignPastItKeepsOnlyItsScheme(t *testing.T) {
    for _, rawUrl := range []string{
        "http://user:123/rest@host/",
        "http://user:/rest@host/",
        "http://user:123?rest@host",
        "https://user:p@ss?word@host",
        "http://user:12#secret@host/path",
        "http://user:12/a#b@host",
    } {
        sanitized := sanitizeUrlForDiagnostics(rawUrl)
        if "http://"+internal.RedactedQueryValue != sanitized && "https://"+internal.RedactedQueryValue != sanitized {
            t.Fatalf("expected only the scheme kept for %q, got %q", rawUrl, sanitized)
        }
    }
}

func TestSanitizeUrlForDiagnostics_AnAtSignInTheQueryValueOrInThePathOfAUrlWithoutAPortIsKept(t *testing.T) {
    if "http://host:8080/path" != sanitizeUrlForDiagnostics("http://host:8080/path#section") {
        t.Fatalf("expected a fragment without an at sign dropped and the url kept, got %q", sanitizeUrlForDiagnostics("http://host:8080/path#section"))
    }

    if "http://host/users/@me" != sanitizeUrlForDiagnostics("http://host/users/@me") {
        t.Fatalf("expected the path kept, got %q", sanitizeUrlForDiagnostics("http://host/users/@me"))
    }

    if "http://host:8080/path?email="+internal.RedactedQueryValue != sanitizeUrlForDiagnostics("http://host:8080/path?email=a@b.example") {
        t.Fatalf("expected the query value redacted and the path kept, got %q", sanitizeUrlForDiagnostics("http://host:8080/path?email=a@b.example"))
    }
}

func TestRedactQuotedSpans_AnUnclosedQuoteLosesItsTail(t *testing.T) {
    if `a "`+internal.RedactedQueryValue+`" b "`+internal.RedactedQueryValue != redactQuotedSpans(`a "x" b "tail`) {
        t.Fatalf("unexpected redaction: %q", redactQuotedSpans(`a "x" b "tail`))
    }
}

func TestHttpClient_AGetOfAMisparsedUrlJournalsNeitherThePasswordNorItsHead(t *testing.T) {
    client := NewDefaultHttpClient()
    defer client.CloseWithContext(context.Background())

    _, requestErr := client.Get(testRuntime(), "http://app:pa/ss@host:8080/vh", RequestOptions{})
    if nil == requestErr {
        t.Fatalf("expected the misparsed url to be refused")
    }

    rendered := renderErrorForLog(t, requestErr)
    if true == strings.Contains(rendered, "pa/ss") || true == strings.Contains(rendered, ":pa") {
        t.Fatalf("the password reached the report: %s", rendered)
    }
}

func TestMergeQueryOptions_KeepsTheUrlPairsByteForByteAndReplacesAnOptionKey(t *testing.T) {
    cases := []struct {
        rawQuery string
        options  map[string]string
        expected string
    }{
        {rawQuery: "a=%zz&b=1", options: map[string]string{"c": "2"}, expected: "a=%zz&b=1&c=2"},
        {rawQuery: "a=%zz&b=1", options: map[string]string{"b": "3"}, expected: "a=%zz&b=3"},
        {rawQuery: "x=1;y=2&b=1", options: map[string]string{"b": "a b"}, expected: "x=1;y=2&b=a+b"},
        {rawQuery: "", options: map[string]string{"b": "1"}, expected: "b=1"},
    }

    for _, testCase := range cases {
        if merged := mergeQueryOptions(testCase.rawQuery, testCase.options); testCase.expected != merged {
            t.Fatalf("expected %q for %q with %v, got %q", testCase.expected, testCase.rawQuery, testCase.options, merged)
        }
    }
}

func TestHttpClient_BuildUrlKeepsTheRawQueryOfTheUrlWithOrWithoutOptions(t *testing.T) {
    client := NewDefaultHttpClient()
    defer client.CloseWithContext(context.Background())

    cases := []struct {
        options  map[string]string
        expected string
    }{
        {options: nil, expected: "http://host/path?a=%zz&b=1"},
        {options: map[string]string{"c": "2"}, expected: "http://host/path?a=%zz&b=1&c=2"},
    }

    for _, testCase := range cases {
        built, buildErr := client.buildUrl("http://host/path?a=%zz&b=1", testCase.options)
        if nil != buildErr || testCase.expected != built {
            t.Fatalf("expected %q, got %q and %v", testCase.expected, built, buildErr)
        }
    }
}

func TestHttpClient_IdleConnectionsDisabledDialsEveryRequest(t *testing.T) {
    for _, protocol := range []string{"HTTP/1.1", "HTTP/2.0"} {
        t.Run(protocol, func(t *testing.T) {
            var dialed int64
            var served atomic.Value

            server := httptest.NewUnstartedServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
                served.Store(request.Proto)
                writer.WriteHeader(http.StatusOK)
            }))
            server.Config.ConnState = func(connection net.Conn, state http.ConnState) {
                if http.StateNew == state {
                    atomic.AddInt64(&dialed, 1)
                }
            }
            if "HTTP/2.0" == protocol {
                server.EnableHTTP2 = true
                server.StartTLS()
            } else {
                server.Start()
            }
            defer server.Close()

            client := newTestHttpClient(t, HttpClientConfig{
                BaseUrl:   server.URL,
                Transport: TransportConfig{IdleConnectionsDisabled: true},
            })
            if "HTTP/2.0" == protocol {
                client.client.Transport.(*http.Transport).TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig
            }

            for range 3 {
                if _, err := client.Get(testRuntime(), "/", RequestOptions{}); nil != err {
                    t.Fatalf("unexpected error: %v", err)
                }
            }

            if protocol != served.Load() {
                t.Fatalf("expected the exchange over %s, got %v", protocol, served.Load())
            }

            if 3 != atomic.LoadInt64(&dialed) {
                t.Fatalf("expected every request to dial its own connection, %d dialled", atomic.LoadInt64(&dialed))
            }
        })
    }
}

func TestHttpClient_EveryDoorRefusesAnAbsentRuntimeBeforeNetHttp(t *testing.T) {
    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: "http://127.0.0.1:1"})

    var typedNilRuntime *contextlessTestRuntime
    for _, refusedRuntime := range []containercontract.Runtime{nil, typedNilRuntime, &contextlessTestRuntime{}} {
        _, getErr := client.Get(refusedRuntime, "/", RequestOptions{})
        _, postErr := client.Post(refusedRuntime, "/", map[string]int{"a": 1}, RequestOptions{})
        _, putErr := client.Put(refusedRuntime, "/", map[string]int{"a": 1}, RequestOptions{})
        _, patchErr := client.Patch(refusedRuntime, "/", map[string]int{"a": 1}, RequestOptions{})
        _, deleteErr := client.Delete(refusedRuntime, "/", RequestOptions{})
        _, requestErr := client.Request(refusedRuntime, http.MethodGet, "/", RequestOptions{})
        _, streamErr := client.RequestStream(refusedRuntime, http.MethodGet, "/", RequestOptions{})

        for doorName, doorErr := range map[string]error{"Get": getErr, "Post": postErr, "Put": putErr, "Patch": patchErr, "Delete": deleteErr, "Request": requestErr, "RequestStream": streamErr} {
            if nil == doorErr || "the runtime is nil or carries no context" != doorErr.Error() {
                t.Fatalf("%s: expected the absent runtime refused by name, got %v", doorName, doorErr)
            }
        }
    }
}

func TestHttpClient_BufferedRequestEndsWhenItsContextIsCancelled(t *testing.T) {
    release := make(chan struct{})
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        if "/body" == request.URL.Path {
            writer.WriteHeader(http.StatusOK)
            _, _ = writer.Write([]byte("partial"))
            writer.(http.Flusher).Flush()
        }

        select {
        case <-release:
        case <-request.Context().Done():
        }
    }))
    defer server.Close()
    defer close(release)

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL, Timeout: bound.Of(5 * time.Second)})

    for name, call := range map[string]func(contextInstance context.Context) error{
        "Get before the headers": func(contextInstance context.Context) error {
            _, err := client.Get(testRuntimeUnder(contextInstance), "/", RequestOptions{})

            return err
        },
        "Post before the headers": func(contextInstance context.Context) error {
            _, err := client.Post(testRuntimeUnder(contextInstance), "/", map[string]int{"a": 1}, RequestOptions{})

            return err
        },
        "Get during the body read": func(contextInstance context.Context) error {
            _, err := client.Get(testRuntimeUnder(contextInstance), "/body", RequestOptions{})

            return err
        },
    } {
        t.Run(name, func(t *testing.T) {
            contextInstance, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
            defer cancel()

            started := time.Now()
            err := call(contextInstance)
            if nil == err {
                t.Fatalf("expected the cancelled context to end the request")
            }
            if false == errors.Is(err, context.DeadlineExceeded) {
                t.Fatalf("expected the context's deadline in the cause chain, got %v", err)
            }
            if 2*time.Second < time.Since(started) {
                t.Fatalf("expected the context, not the client timeout, to end the request, took %v", time.Since(started))
            }
        })
    }
}

func TestHttpClient_EveryRequestDoorNamesItselfWhenHandedNoRuntime(t *testing.T) {
    client, clientErr := NewHttpClient(HttpClientConfig{})
    if nil != clientErr {
        t.Fatalf("client: %v", clientErr)
    }

    _, getErr := client.Get(nil, "http://127.0.0.1:1/", RequestOptions{})
    _, deleteErr := client.Delete(nil, "http://127.0.0.1:1/", RequestOptions{})
    _, postErr := client.Post(nil, "http://127.0.0.1:1/", map[string]string{}, RequestOptions{})
    for door, doorErr := range map[string]error{"httpclient.HttpClient.Get": getErr, "httpclient.HttpClient.Delete": deleteErr, "httpclient.HttpClient.Post": postErr} {
        if door != exception.LogContext(doorErr, exception.LogContextOptions{})["door"] {
            t.Fatalf("expected the refusal to name %s, got %v", door, exception.LogContext(doorErr, exception.LogContextOptions{}))
        }
    }
}

func TestNewHttpClient_Decorators_FirstIsOutermost(t *testing.T) {
    server, _ := newCountingServer(t)

    order := []string{}
    client := newTestHttpClient(t, HttpClientConfig{
        BaseUrl:                server.URL,
        RoundTripperDecorators: []RoundTripperDecorator{labelDecorator("first", &order), labelDecorator("second", &order)},
    })

    if _, err := client.Get(testRuntime(), "/", RequestOptions{}); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 2 != len(order) || "first" != order[0] || "second" != order[1] {
        t.Fatalf("expected the first decorator to run outermost, got %v", order)
    }
}

func TestNewHttpClient_Decorators_ADecoratorSeesTheClientHeaders(t *testing.T) {
    server, _ := newCountingServer(t)

    recorder := &recordingRoundTripper{}
    client := newTestHttpClient(t, HttpClientConfig{
        BaseUrl:                server.URL,
        Headers:                map[string]string{"X-Client": "client-value"},
        RoundTripperDecorators: []RoundTripperDecorator{recordingDecorator(recorder)},
    })

    if _, err := client.Get(testRuntime(), "/", RequestOptions{Headers: map[string]string{"X-Request": "request-value"}}); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 1 != len(recorder.requests) {
        t.Fatalf("expected the decorator to see one request, got %d", len(recorder.requests))
    }

    header := recorder.requests[0].Header
    if "client-value" != header.Get("X-Client") || "request-value" != header.Get("X-Request") {
        t.Fatalf("expected the decorator to see the headers the client attached, got %v", header)
    }
}

func TestNewHttpClient_Decorators_ADecoratorSeesEveryRedirectHop(t *testing.T) {
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        if "/start" == request.URL.Path {
            http.Redirect(writer, request, "/end", http.StatusFound)
            return
        }

        writer.WriteHeader(http.StatusOK)
    }))
    t.Cleanup(server.Close)

    recorder := &recordingRoundTripper{}
    client := newTestHttpClient(t, HttpClientConfig{
        BaseUrl:                server.URL,
        RoundTripperDecorators: []RoundTripperDecorator{recordingDecorator(recorder)},
    })

    if _, err := client.Get(testRuntime(), "/start", RequestOptions{}); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 2 != len(recorder.requests) || "/start" != recorder.requests[0].URL.Path || "/end" != recorder.requests[1].URL.Path {
        t.Fatalf("expected the decorator to see both hops, got %d requests", len(recorder.requests))
    }
}

func TestNewHttpClient_Decorators_ADecoratorHeaderCrossesARedirectToAnotherOrigin_TheClientsOwnDoesNot(t *testing.T) {
    received := make(chan http.Header, 1)
    target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        received <- request.Header.Clone()
        writer.WriteHeader(http.StatusOK)
    }))
    t.Cleanup(target.Close)

    origin := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        http.Redirect(writer, request, target.URL+"/landing", http.StatusFound)
    }))
    t.Cleanup(origin.Close)

    client := newTestHttpClient(t, HttpClientConfig{
        BaseUrl:                origin.URL,
        Headers:                map[string]string{"X-Client": "client-value"},
        RoundTripperDecorators: []RoundTripperDecorator{headerDecorator("X-Decorator", "decorator-value")},
    })

    if _, err := client.Get(testRuntime(), "/", RequestOptions{}); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    header := <-received
    if "decorator-value" != header.Get("X-Decorator") {
        t.Fatalf("expected the decorator's header to reach the other origin, got %v", header)
    }

    if "" != header.Get("X-Client") {
        t.Fatalf("expected the client's own header to be stripped, got %v", header)
    }
}

func TestNewHttpClient_Decorators_NilDecorator_RefusedNamingTheIndex(t *testing.T) {
    order := []string{}

    _, err := NewHttpClient(HttpClientConfig{
        RoundTripperDecorators: []RoundTripperDecorator{labelDecorator("first", &order), nil},
    })

    assertRefusedField(t, err, "HttpClientConfig.RoundTripperDecorators", "http client round tripper decorator is nil")
    assertRefusedIndex(t, err, 1)
}

func TestNewHttpClient_Decorators_DecoratorAnsweringNil_RefusedNamingTheIndex(t *testing.T) {
    cases := map[string]RoundTripperDecorator{
        "untyped nil": func(next http.RoundTripper) http.RoundTripper {
            return nil
        },
        "typed nil": func(next http.RoundTripper) http.RoundTripper {
            var recorder *recordingRoundTripper

            return recorder
        },
    }

    for name, answeringNil := range cases {
        t.Run(name, func(t *testing.T) {
            order := []string{}

            _, err := NewHttpClient(HttpClientConfig{
                RoundTripperDecorators: []RoundTripperDecorator{labelDecorator("first", &order), answeringNil},
            })

            assertRefusedField(t, err, "HttpClientConfig.RoundTripperDecorators", "http client round tripper decorator answered nil")
            assertRefusedIndex(t, err, 1)
        })
    }
}

func TestNewHttpClient_Decorators_NoDecorator_SendsThroughTheTransportAlone(t *testing.T) {
    server, hits := newCountingServer(t)

    for name, decorators := range map[string][]RoundTripperDecorator{"nil": nil, "empty": {}} {
        t.Run(name, func(t *testing.T) {
            client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL, RoundTripperDecorators: decorators})

            if client.client.Transport != http.RoundTripper(client.transport) {
                t.Fatalf("expected the client to send through its own transport, got %T", client.client.Transport)
            }

            before := hits.Load()
            if _, err := client.Get(testRuntime(), "/", RequestOptions{}); nil != err {
                t.Fatalf("unexpected error: %v", err)
            }

            if before+1 != hits.Load() {
                t.Fatalf("expected the request to reach the server")
            }
        })
    }
}

func TestNewHttpClient_Decorators_LaterChangeOfTheSlice_Ignored(t *testing.T) {
    server, _ := newCountingServer(t)

    order := []string{}
    decorators := []RoundTripperDecorator{labelDecorator("built", &order)}
    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL, RoundTripperDecorators: decorators})

    decorators[0] = labelDecorator("changed", &order)

    if _, err := client.Get(testRuntime(), "/", RequestOptions{}); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 1 != len(order) || "built" != order[0] {
        t.Fatalf("expected the chain built at construction, got %v", order)
    }
}

func TestHttpClientCloseWithContext_UnderADecorator_ReleasesTheBaseTransport(t *testing.T) {
    var dialed int64

    server := httptest.NewUnstartedServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        writer.WriteHeader(http.StatusOK)
    }))
    server.Config.ConnState = func(connection net.Conn, state http.ConnState) {
        if http.StateNew == state {
            atomic.AddInt64(&dialed, 1)
        }
    }
    server.Start()
    t.Cleanup(server.Close)

    recorder := &recordingRoundTripper{}
    client := newTestHttpClient(t, HttpClientConfig{
        BaseUrl:                server.URL,
        RoundTripperDecorators: []RoundTripperDecorator{recordingDecorator(recorder)},
    })

    if _, err := client.Get(testRuntime(), "/", RequestOptions{}); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if err := client.CloseWithContext(t.Context()); nil != err {
        t.Fatalf("unexpected close error: %v", err)
    }

    if _, err := client.Get(testRuntime(), "/", RequestOptions{}); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 2 != atomic.LoadInt64(&dialed) {
        t.Fatalf("expected Close to release the base transport's idle connection under a decorator, %d dialled", atomic.LoadInt64(&dialed))
    }
}

func TestHttpClientRequestStream_SendsThroughTheDecorators(t *testing.T) {
    server, _ := newCountingServer(t)

    recorder := &recordingRoundTripper{}
    client := newTestHttpClient(t, HttpClientConfig{
        BaseUrl:                server.URL,
        RoundTripperDecorators: []RoundTripperDecorator{recordingDecorator(recorder)},
    })

    response, err := client.RequestStream(testRuntime(), http.MethodGet, "/", RequestOptions{})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    _ = response.Body().Close()

    if 1 != len(recorder.requests) {
        t.Fatalf("expected the stream to go through the decorator, got %d requests", len(recorder.requests))
    }
}

func TestHttpClient_PerRequestTimeout_KeepsTheDecorators(t *testing.T) {
    server, _ := newCountingServer(t)

    recorder := &recordingRoundTripper{}
    client := newTestHttpClient(t, HttpClientConfig{
        BaseUrl:                server.URL,
        RoundTripperDecorators: []RoundTripperDecorator{recordingDecorator(recorder)},
    })

    if _, err := client.Get(testRuntime(), "/", RequestOptions{Timeout: bound.Of(2 * time.Second)}); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 1 != len(recorder.requests) {
        t.Fatalf("expected the per-request client to keep the decorators, got %d requests", len(recorder.requests))
    }
}

func TestHttpClientCloseWithContext_OfAClientWithoutItsOwnTransport_AnswersNil(t *testing.T) {
    for name, client := range map[string]*HttpClient{
        "zero":              {},
        "a net/http client": {client: &http.Client{}},
    } {
        if closeErr := client.CloseWithContext(t.Context()); nil != closeErr {
            t.Fatalf("%s: expected nil, got %v", name, closeErr)
        }
    }
}

func newTlsTestServer(t *testing.T, http2 bool) (*httptest.Server, *x509.CertPool) {
    t.Helper()

    server := httptest.NewUnstartedServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        _, _ = io.WriteString(writer, request.Proto)
    }))
    server.EnableHTTP2 = http2
    server.StartTLS()
    t.Cleanup(server.Close)

    pool := x509.NewCertPool()
    pool.AddCert(server.Certificate())

    return server, pool
}

func TestHttpClient_TlsConfigReachesTheHandshake(t *testing.T) {
    server, pool := newTlsTestServer(t, false)

    trusting := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/", Transport: TransportConfig{TlsConfig: &tls.Config{RootCAs: pool}}})
    if _, err := trusting.Get(testRuntime(), "", RequestOptions{}); nil != err {
        t.Fatalf("expected the private authority to verify the server, got %v", err)
    }

    defaulted := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/"})
    var unknownAuthority x509.UnknownAuthorityError
    if _, err := defaulted.Get(testRuntime(), "", RequestOptions{}); false == errors.As(err, &unknownAuthority) {
        t.Fatalf("expected the default trust to refuse the private authority, got %v", err)
    }
}

func TestHttpClient_TheTlsConfigIsClonedAtConstruction(t *testing.T) {
    server, pool := newTlsTestServer(t, false)

    tlsConfig := &tls.Config{RootCAs: pool}
    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/", Transport: TransportConfig{TlsConfig: tlsConfig}})

    tlsConfig.RootCAs = x509.NewCertPool()

    if client.transport.TLSClientConfig == tlsConfig {
        t.Fatalf("expected the transport to hold a clone, not the caller's pointer")
    }

    if _, err := client.Get(testRuntime(), "", RequestOptions{}); nil != err {
        t.Fatalf("expected a change after construction not to be observed, got %v", err)
    }
}

/* the environment never proxies a loopback target, so the transport's proxy choice is read directly */
func TestHttpClient_ProxyDisabledIgnoresTheEnvironment(t *testing.T) {
    disabled := newTestHttpClient(t, HttpClientConfig{Transport: TransportConfig{ProxyDisabled: true}})
    if nil != disabled.transport.Proxy {
        t.Fatalf("expected no proxy function with the proxy disabled")
    }

    defaulted := newTestHttpClient(t, HttpClientConfig{})
    if nil == defaulted.transport.Proxy {
        t.Fatalf("expected the environment to be read when nothing is configured")
    }
}

func TestHttpClient_AProxyFunctionIsAsked(t *testing.T) {
    received := make(chan string, 1)
    proxy := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        received <- request.URL.String()
        writer.WriteHeader(http.StatusOK)
    }))
    t.Cleanup(proxy.Close)

    proxyUrl, _ := url.Parse(proxy.URL)
    asked := &atomic.Int64{}
    client := newTestHttpClient(t, HttpClientConfig{Transport: TransportConfig{Proxy: func(request *http.Request) (*url.URL, error) {
        asked.Add(1)

        return proxyUrl, nil
    }}})

    if _, err := client.Get(testRuntime(), "http://service.example/path", RequestOptions{}); nil != err {
        t.Fatalf("expected the request to go through the proxy, got %v", err)
    }

    if 1 != asked.Load() {
        t.Fatalf("expected the proxy function asked once, got %d", asked.Load())
    }

    if target := <-received; "http://service.example/path" != target {
        t.Fatalf("expected the proxy to receive the absolute target, got %q", target)
    }
}

func TestHttpClient_TheProtocolIsUnchangedByATlsConfig(t *testing.T) {
    server, pool := newTlsTestServer(t, true)

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/", Transport: TransportConfig{TlsConfig: &tls.Config{RootCAs: pool}}})

    response, err := client.Get(testRuntime(), "", RequestOptions{})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "HTTP/2.0" != string(response.Body()) {
        t.Fatalf("expected HTTP/2 negotiated beside a TLS configuration, got %q", response.Body())
    }
}

func TestHttpClient_ADecoratorStillWrapsTheConfiguredTransport(t *testing.T) {
    server, pool := newTlsTestServer(t, false)

    recorder := &recordingRoundTripper{}
    client := newTestHttpClient(t, HttpClientConfig{
        BaseUrl:                server.URL + "/",
        Transport:              TransportConfig{TlsConfig: &tls.Config{RootCAs: pool}},
        RoundTripperDecorators: []RoundTripperDecorator{recordingDecorator(recorder)},
    })

    if _, err := client.Get(testRuntime(), "", RequestOptions{}); nil != err {
        t.Fatalf("expected the decorated transport to carry the TLS configuration, got %v", err)
    }

    if 1 != len(recorder.requests) {
        t.Fatalf("expected the decorator to see the request, got %d", len(recorder.requests))
    }
}

func TestHttpClient_TheClientResponseBodyCapIsInheritedAndTheRequestCapWins(t *testing.T) {
    payload := bytes.Repeat([]byte("a"), 20)

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        writer.WriteHeader(http.StatusOK)
        _, _ = writer.Write(payload)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL, MaxResponseBodyBytes: bound.Of(10)})

    _, inheritedErr := client.Get(testRuntime(), "/", RequestOptions{})
    if nil == inheritedErr || false == strings.Contains(inheritedErr.Error(), "response body exceeded max size") {
        t.Fatalf("expected the client's cap to bind a request that sets none, got: %v", inheritedErr)
    }

    _, inheritedPostErr := client.Post(testRuntime(), "/", map[string]any{"quantity": 1}, RequestOptions{})
    if nil == inheritedPostErr || false == strings.Contains(inheritedPostErr.Error(), "response body exceeded max size") {
        t.Fatalf("expected the client's cap to bind a request with a positional body, got: %v", inheritedPostErr)
    }

    response, requestErr := client.Get(testRuntime(), "/", RequestOptions{MaxResponseBodyBytes: bound.Of(20)})
    if nil != requestErr {
        t.Fatalf("expected the request's cap to win over the client's, got: %v", requestErr)
    }
    if 20 != len(response.Body()) {
        t.Fatalf("expected the whole body under the request's cap, got %d bytes", len(response.Body()))
    }

    stream, streamErr := client.RequestStream(testRuntime(), http.MethodGet, "/", RequestOptions{})
    if nil != streamErr {
        t.Fatalf("unexpected error: %v", streamErr)
    }
    defer stream.Close()

    read, readErr := io.ReadAll(stream.Body())
    if nil == readErr || 10 < len(read) {
        t.Fatalf("expected the client's cap to bind the stream, read %d bytes, error %v", len(read), readErr)
    }
}

func TestHttpClient_TheClientResponseBodyCapRefusesBelowOneAndUnlimited(t *testing.T) {
    _, belowErr := NewHttpClient(HttpClientConfig{MaxResponseBodyBytes: bound.Of(0)})
    assertRefusedField(t, belowErr, "HttpClientConfig.MaxResponseBodyBytes", "the limit is below its minimum")

    _, unlimitedErr := NewHttpClient(HttpClientConfig{MaxResponseBodyBytes: bound.UnlimitedCount()})
    assertRefusedField(t, unlimitedErr, "HttpClientConfig.MaxResponseBodyBytes", "the limit does not admit unlimited")
}

func TestHttpClient_AStreamUnderAnUnlimitedCapReadsPastTheDefault(t *testing.T) {
    const bodyBytes = defaultMaxResponseBodyBytes + 1024

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        writer.WriteHeader(http.StatusOK)
        _, _ = writer.Write(bytes.Repeat([]byte("x"), bodyBytes))
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    stream, err := client.RequestStream(testRuntime(), http.MethodGet, "/", RequestOptions{MaxResponseBodyBytes: bound.UnlimitedCount()})
    if nil != err {
        t.Fatalf("expected a stream to admit an unlimited cap, got: %v", err)
    }
    defer stream.Close()

    read, readErr := io.Copy(io.Discard, stream.Body())
    if nil != readErr || int64(bodyBytes) != read {
        t.Fatalf("expected the whole body past the default cap, read %d bytes, error %v", read, readErr)
    }
}

type recordingRequestSigner struct {
    headerName string
    signErr    error
    requests   []httpclientcontract.SignableRequest
}

func (instance *recordingRequestSigner) SignRequest(runtimeInstance containercontract.Runtime, request httpclientcontract.SignableRequest) (httpclientcontract.SignedRequest, error) {
    instance.requests = append(instance.requests, request)
    if nil != instance.signErr {
        return httpclientcontract.SignedRequest{}, instance.signErr
    }

    return signedRequestOf(testSignedHeader{Name: instance.headerName, Value: "signed"}), nil
}

func newSignatureCountingServer(t *testing.T, hits *atomic.Int64, headers chan<- http.Header) *httptest.Server {
    t.Helper()

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        hits.Add(1)
        if nil != headers {
            headers <- request.Header.Clone()
        }
        writer.WriteHeader(200)
    }))
    t.Cleanup(server.Close)

    return server
}

type multiHeaderRequestSigner struct {
    headers  http.Header
    requests []httpclientcontract.SignableRequest
}

func (instance *multiHeaderRequestSigner) SignRequest(runtimeInstance containercontract.Runtime, request httpclientcontract.SignableRequest) (httpclientcontract.SignedRequest, error) {
    instance.requests = append(instance.requests, request)

    return httpclientcontract.SignedRequest{Headers: instance.headers.Clone()}, nil
}

func TestHttpClient_EverySignedHeaderIsSentAndTheSignerSeesTheHostAndTheHeaders(t *testing.T) {
    var hits atomic.Int64
    headers := make(chan http.Header, 1)
    server := newSignatureCountingServer(t, &hits, headers)

    signer := &multiHeaderRequestSigner{headers: http.Header{
        "x-signature":        {"sig-1"},
        "X-Signature-Date":   {"20261215T000000Z"},
        "X-Signature-Header": {"host;x-tenant", "x-signature-date"},
    }}
    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/", Signer: signer})

    if _, getErr := client.Get(testRuntime(), "orders", RequestOptions{Headers: map[string]string{"X-Tenant": "acme"}}); nil != getErr {
        t.Fatalf("unexpected error: %v", getErr)
    }

    received := <-headers
    if "sig-1" != received.Get("X-Signature") || "20261215T000000Z" != received.Get("X-Signature-Date") || 2 != len(received.Values("X-Signature-Header")) {
        t.Fatalf("expected every signed header and each of its values sent, got %v", received)
    }

    if 1 != len(signer.requests) || strings.TrimPrefix(server.URL, "http://") != signer.requests[0].Host || "acme" != signer.requests[0].Headers.Get("X-Tenant") {
        t.Fatalf("expected the signer handed the host and the headers set before signing, got %+v", signer.requests)
    }
}

func TestHttpClient_ASignerAnsweringOneRefusedHeaderAmongOthersSendsNothing(t *testing.T) {
    var hits atomic.Int64
    server := newSignatureCountingServer(t, &hits, nil)

    for _, signedHeaders := range []http.Header{
        {},
        {"X-Signature": {"sig-1"}, "Host": {"signed"}},
        {"X-Signature": {"sig-1"}, "X-Signature-Date": {}},
        {"X-Signature": {"sig-1"}, "x-signature": {"sig-2"}},
    } {
        client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/", Signer: &multiHeaderRequestSigner{headers: signedHeaders}})

        _, getErr := client.Get(testRuntime(), "orders", RequestOptions{})

        var refusal *exception.Error
        if false == errors.As(getErr, &refusal) || "HttpClientConfig.Signer" != refusal.Context()["field"] {
            t.Fatalf("%v: expected the answer refused naming the signer, got %v", signedHeaders, getErr)
        }
    }

    if 0 != hits.Load() {
        t.Fatalf("expected no request sent, got %d", hits.Load())
    }
}

func TestHttpClient_ASignedRequestCarriesTheHeaderOverTheExactBytesAndQuerySent(t *testing.T) {
    secrets := security.NewStaticHmacSecretProvider(security.HmacKeyRing{
        CurrentKeyId: "key-current",
        Keys:         map[string]security.HmacKey{"key-current": {Application: "wms-service", Secret: []byte("current-shared-secret-value-0001")}},
    })
    source := security.NewHmacTokenSource(secrets, security.NewStaticHmacApplicationRegistry(map[string][]string{"wms-service": {"ROLE_SERVICE"}}), security.HmacTokenSourceConfig{})

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        token, resolveErr := source.Resolve(testRuntime(), testhelper.NewHttpTestRequestFromHttpRequest(request))
        if nil != resolveErr || false == token.IsAuthenticated() {
            writer.WriteHeader(401)
            return
        }
        writer.WriteHeader(200)
    }))
    defer server.Close()

    signer := security.NewHmacRequestSigner(security.NewHmacEnvelopeSigner(testRuntime(), secrets, "wms-service", security.HmacEnvelopeSignerConfig{}), security.HmacRequestSignerConfig{})
    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/", Signer: signer})

    posted, postErr := client.Post(testRuntime(), "internal/caf%C3%A9/orders?b=2", map[string]any{"sku": "X-1"}, RequestOptions{Query: map[string]string{"a": "1 2"}})
    if nil != postErr || 200 != posted.StatusCode() {
        t.Fatalf("expected the callee to accept the signed post, got %v %v", posted, postErr)
    }

    streamed, streamErr := client.RequestStream(testRuntime(), "PUT", "internal/raw", RequestOptions{Body: []byte("raw body"), Query: map[string]string{"page": "3"}})
    if nil != streamErr {
        t.Fatalf("unexpected stream error: %v", streamErr)
    }
    defer streamed.Close()

    if 200 != streamed.StatusCode() {
        t.Fatalf("expected the callee to accept the signed stream request, got %d", streamed.StatusCode())
    }

    unsigned := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/"})
    refused, refusedErr := unsigned.Get(testRuntime(), "internal/orders", RequestOptions{})
    if nil != refusedErr || 401 != refused.StatusCode() {
        t.Fatalf("expected the callee to refuse an unsigned request, got %v %v", refused, refusedErr)
    }
}

func TestHttpClient_TheSignerSeesTheEncodedBodyAndThePathAsSent(t *testing.T) {
    var hits atomic.Int64
    server := newSignatureCountingServer(t, &hits, nil)

    signer := &recordingRequestSigner{headerName: "X-Signature"}
    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/", Signer: signer})

    if _, postErr := client.Post(testRuntime(), "orders/a%2Fb?b=2", map[string]any{"sku": "X-1"}, RequestOptions{Query: map[string]string{"a": "1"}}); nil != postErr {
        t.Fatalf("unexpected error: %v", postErr)
    }

    if 1 != len(signer.requests) || "POST" != signer.requests[0].Method || "/orders/a%2Fb?b=2&a=1" != signer.requests[0].Path || `{"sku":"X-1"}` != string(signer.requests[0].Body) {
        t.Fatalf("expected the signer to see the request as sent, got %+v", signer.requests)
    }
}

func TestHttpClient_APerCallSignerOverridesTheClients(t *testing.T) {
    var hits atomic.Int64
    headers := make(chan http.Header, 1)
    server := newSignatureCountingServer(t, &hits, headers)

    clientSigner := &recordingRequestSigner{headerName: "X-Client-Signature"}
    callSigner := &recordingRequestSigner{headerName: "X-Call-Signature"}
    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/", Signer: clientSigner})

    if _, getErr := client.Get(testRuntime(), "orders", RequestOptions{Signer: callSigner}); nil != getErr {
        t.Fatalf("unexpected error: %v", getErr)
    }

    received := <-headers
    if 0 != len(clientSigner.requests) || 1 != len(callSigner.requests) || "signed" != received.Get("X-Call-Signature") || "" != received.Get("X-Client-Signature") {
        t.Fatalf("expected the call's signer alone, got client %d call %d headers %v", len(clientSigner.requests), len(callSigner.requests), received)
    }
}

func TestHttpClient_AReaderBodyBesideASignerIsTheUnsupportedBodyItIsWithoutOne(t *testing.T) {
    var hits atomic.Int64
    server := newSignatureCountingServer(t, &hits, nil)

    signer := &recordingRequestSigner{headerName: "X-Signature"}
    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/", Signer: signer})

    _, requestErr := client.Request(testRuntime(), "POST", "orders", RequestOptions{Body: strings.NewReader("streamed")})

    var refusal *exception.Error
    if false == errors.As(requestErr, &refusal) || "unsupported body type" != refusal.Message() {
        t.Fatalf("expected the reader body refused as an unsupported body, got %v", requestErr)
    }

    if 0 != hits.Load() || 0 != len(signer.requests) {
        t.Fatalf("expected nothing dialled and nothing signed, got %d hits %d signatures", hits.Load(), len(signer.requests))
    }
}

func TestHttpClient_ACallerHeaderOfTheSignersNameIsRefused(t *testing.T) {
    var hits atomic.Int64
    server := newSignatureCountingServer(t, &hits, nil)

    signer := &recordingRequestSigner{headerName: "X-Signature"}

    for name, config := range map[string]struct {
        client        HttpClientConfig
        options       RequestOptions
        conflictsWith string
    }{
        "the request's header": {client: HttpClientConfig{BaseUrl: server.URL + "/", Signer: signer}, options: RequestOptions{Headers: map[string]string{"x-signature": "forged"}}, conflictsWith: "RequestOptions.Headers"},
        "the client's header":  {client: HttpClientConfig{BaseUrl: server.URL + "/", Signer: signer, Headers: map[string]string{"X-Signature": "forged"}}, conflictsWith: "HttpClientConfig.Headers"},
    } {
        _, getErr := newTestHttpClient(t, config.client).Get(testRuntime(), "orders", config.options)

        var refusal *exception.Error
        if false == errors.As(getErr, &refusal) || "X-Signature" != refusal.Context()["headerName"] || "HttpClientConfig.Signer" != refusal.Context()["field"] || config.conflictsWith != refusal.Context()["conflictsWith"] {
            t.Fatalf("%s: expected the header refused naming the signer and %s, got %v %v", name, config.conflictsWith, getErr, refusal)
        }
    }

    if 0 != hits.Load() {
        t.Fatalf("expected nothing dialled, got %d hits", hits.Load())
    }
}

func TestHttpClient_ASignerErrorFailsTheCallAndDialsNothing(t *testing.T) {
    var hits atomic.Int64
    server := newSignatureCountingServer(t, &hits, nil)

    signErr := errors.New("key store down")
    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/", Signer: &recordingRequestSigner{headerName: "X-Signature", signErr: signErr}})

    _, getErr := client.Get(testRuntime(), "orders", RequestOptions{})
    if false == errors.Is(getErr, signErr) {
        t.Fatalf("expected the signer's error in the chain, got %v", getErr)
    }

    if 0 != hits.Load() {
        t.Fatalf("expected nothing dialled, got %d hits", hits.Load())
    }
}

func TestHttpClient_ASignedHeaderIsStrippedOnACrossOriginRedirect(t *testing.T) {
    headers := make(chan http.Header, 1)
    target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        headers <- request.Header.Clone()
        writer.WriteHeader(200)
    }))
    defer target.Close()

    origin := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        http.Redirect(writer, request, target.URL+"/landing", http.StatusFound)
    }))
    defer origin.Close()

    signer := &recordingRequestSigner{headerName: "X-Signature"}
    client := newTestHttpClient(t, HttpClientConfig{Signer: signer})
    if _, getErr := client.Get(testRuntime(), origin.URL+"/start", RequestOptions{}); nil != getErr {
        t.Fatalf("unexpected error: %v", getErr)
    }

    if received := <-headers; "" != received.Get("X-Signature") || 1 != len(signer.requests) {
        t.Fatalf("expected the signature stripped and never signed again at the other origin, got %q after %d signatures", received.Get("X-Signature"), len(signer.requests))
    }
}

func TestHttpClient_AHopComingBackToTheOriginAfterTheChainLeftItCarriesNoCredential(t *testing.T) {
    returnHeaders := make(chan http.Header, 1)
    var foreignUrl string
    origin := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        if "/start" == request.URL.Path {
            http.Redirect(writer, request, foreignUrl+"/hop", http.StatusTemporaryRedirect)
            return
        }

        returnHeaders <- request.Header.Clone()
        writer.WriteHeader(200)
    }))
    defer origin.Close()

    foreign := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        http.Redirect(writer, request, origin.URL+"/admin/delete?chosen=by-foreign", http.StatusTemporaryRedirect)
    }))
    defer foreign.Close()
    foreignUrl = foreign.URL

    signer := &recordingRequestSigner{headerName: "X-Signature"}
    client := newTestHttpClient(t, HttpClientConfig{Signer: signer, Headers: map[string]string{"X-Api-Key": "client-secret"}, CrossOriginBodyRedirectAdmitted: true})

    _, postErr := client.Post(
        testRuntime(),
        origin.URL+"/start",
        map[string]any{"sku": "X-1"},
        RequestOptions{Headers: map[string]string{"X-Call-Key": "call-secret"}, BearerToken: "bearer-secret"},
    )
    if nil != postErr {
        t.Fatalf("unexpected error: %v", postErr)
    }

    received := <-returnHeaders
    for _, headerName := range []string{"X-Signature", "X-Api-Key", "X-Call-Key", "Authorization"} {
        if "" != received.Get(headerName) {
            t.Fatalf("expected no %s on the hop back to the origin, got %q", headerName, received.Get(headerName))
        }
    }

    if 1 != len(signer.requests) {
        t.Fatalf("expected the first hop signed alone, got %d signatures", len(signer.requests))
    }
}

func TestNewHttpClient_RefusesATypedNilSigner(t *testing.T) {
    var typedNil *recordingRequestSigner

    _, configErr := NewHttpClient(HttpClientConfig{Signer: typedNil})
    var refusal *exception.Error
    if false == errors.As(configErr, &refusal) || "HttpClientConfig.Signer" != refusal.Context()["field"] {
        t.Fatalf("expected the typed nil signer refused naming the field, got %v", configErr)
    }

    _, optionErr := NewDefaultHttpClient().Get(testRuntime(), "http://127.0.0.1:1/", RequestOptions{Signer: typedNil})
    if false == errors.As(optionErr, &refusal) || "RequestOptions.Signer" != refusal.Context()["field"] {
        t.Fatalf("expected the typed nil per-call signer refused naming the field, got %v", optionErr)
    }
}

/* testSignedHeader is one header a test signer answers, its name written as given */
type testSignedHeader struct {
    Name  string
    Value string
}

func signedRequestOf(header testSignedHeader) httpclientcontract.SignedRequest {
    return httpclientcontract.SignedRequest{Headers: http.Header{header.Name: {header.Value}}}
}

type answeringRequestSigner struct {
    header     testSignedHeader
    signatures int
}

func (instance *answeringRequestSigner) SignRequest(runtimeInstance containercontract.Runtime, request httpclientcontract.SignableRequest) (httpclientcontract.SignedRequest, error) {
    instance.signatures++

    return signedRequestOf(instance.header), nil
}

type bodyOverwritingRequestSigner struct{}

func (instance *bodyOverwritingRequestSigner) SignRequest(runtimeInstance containercontract.Runtime, request httpclientcontract.SignableRequest) (httpclientcontract.SignedRequest, error) {
    for index := range request.Body {
        request.Body[index] = 'x'
    }

    return signedRequestOf(testSignedHeader{Name: "X-Signature", Value: "signed"}), nil
}

/* newHmacCalleeServer answers 200 to a request its HmacTokenSource accepts and 401 otherwise, and redirects /r307 to /landing?x=1 with a 307 and /r302 to /landing with a 302 */
func newHmacCalleeServer(t *testing.T) (*httptest.Server, *security.HmacRequestSigner, *atomic.Int64) {
    t.Helper()

    secrets := security.NewStaticHmacSecretProvider(security.HmacKeyRing{
        CurrentKeyId: "key-current",
        Keys:         map[string]security.HmacKey{"key-current": {Application: "wms-service", Secret: []byte("current-shared-secret-value-0001")}},
    })
    source := security.NewHmacTokenSource(secrets, security.NewStaticHmacApplicationRegistry(map[string][]string{"wms-service": {"ROLE_SERVICE"}}), security.HmacTokenSourceConfig{})

    var accepted atomic.Int64
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        switch request.URL.Path {
        case "/r307":
            http.Redirect(writer, request, "/landing?x=1", http.StatusTemporaryRedirect)
            return
        case "/r302":
            http.Redirect(writer, request, "/landing", http.StatusFound)
            return
        }

        token, resolveErr := source.Resolve(testRuntime(), testhelper.NewHttpTestRequestFromHttpRequest(request))
        if nil != resolveErr || false == token.IsAuthenticated() {
            writer.WriteHeader(401)
            return
        }

        accepted.Add(1)
        writer.WriteHeader(200)
    }))
    t.Cleanup(server.Close)

    signer := security.NewHmacRequestSigner(security.NewHmacEnvelopeSigner(testRuntime(), secrets, "wms-service", security.HmacEnvelopeSignerConfig{}), security.HmacRequestSignerConfig{})

    return server, signer, &accepted
}

func TestHttpClient_TheSignerSeesTheTargetTheRequestLineCarries(t *testing.T) {
    requestTargets := make(chan string, 1)
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        requestTargets <- request.RequestURI
        writer.WriteHeader(200)
    }))
    defer server.Close()

    for _, target := range []string{"", "?a=1", "/p?", "/p?a=1&a=2", "/a%2Fb/caf%C3%A9?q=a+b%20c", "/a/../b", "//double", "/;v=1"} {
        signer := &recordingRequestSigner{headerName: "X-Signature"}
        client := newTestHttpClient(t, HttpClientConfig{Signer: signer})

        if _, getErr := client.Get(testRuntime(), server.URL+target, RequestOptions{}); nil != getErr {
            t.Fatalf("%q: unexpected error: %v", target, getErr)
        }

        requestTarget := <-requestTargets
        if 1 != len(signer.requests) || requestTarget != signer.requests[0].Path {
            t.Fatalf("%q: expected the signer to see %q, got %+v", target, requestTarget, signer.requests)
        }
    }
}

func TestHttpClient_TheHmacCalleeAcceptsTheBareOriginAndAnEmptyQuery(t *testing.T) {
    server, signer, _ := newHmacCalleeServer(t)
    client := newTestHttpClient(t, HttpClientConfig{Signer: signer})

    for _, target := range []string{"", "?a=1", "/p?"} {
        response, getErr := client.Get(testRuntime(), server.URL+target, RequestOptions{})
        if nil != getErr || 200 != response.StatusCode() {
            t.Fatalf("%q: expected the callee to accept the signed request, got %v %v", target, response, getErr)
        }
    }
}

func TestHttpClient_ASameOriginRedirectIsSignedAgainForItsOwnHop(t *testing.T) {
    server, signer, accepted := newHmacCalleeServer(t)
    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/", Signer: signer})

    for _, path := range []string{"r307", "r302"} {
        response, postErr := client.Post(testRuntime(), path, map[string]any{"sku": "X-1"}, RequestOptions{})
        if nil != postErr || 200 != response.StatusCode() {
            t.Fatalf("%s: expected the landing hop accepted under its own signature, got %v %v", path, response, postErr)
        }
    }

    if 2 != accepted.Load() {
        t.Fatalf("expected two accepted landings, got %d", accepted.Load())
    }
}

func TestHttpClient_EachRedirectHopIsSignedWithItsOwnMethodPathAndBody(t *testing.T) {
    signatures := make(chan string, 4)
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        signatures <- request.Header.Get("X-Signature")
        switch request.URL.Path {
        case "/r307":
            http.Redirect(writer, request, "/landing?x=1", http.StatusTemporaryRedirect)
        case "/r303":
            http.Redirect(writer, request, "/landing", http.StatusSeeOther)
        default:
            writer.WriteHeader(200)
        }
    }))
    defer server.Close()

    for path, expected := range map[string]httpclientcontract.SignableRequest{
        "r307": {Method: "POST", Path: "/landing?x=1", Body: []byte(`{"sku":"X-1"}`)},
        "r303": {Method: "GET", Path: "/landing"},
    } {
        signer := &recordingRequestSigner{headerName: "X-Signature"}
        client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/", Signer: signer})

        if _, postErr := client.Post(testRuntime(), path, map[string]any{"sku": "X-1"}, RequestOptions{}); nil != postErr {
            t.Fatalf("%s: unexpected error: %v", path, postErr)
        }

        <-signatures
        if landingSignature := <-signatures; "signed" != landingSignature {
            t.Fatalf("%s: expected the landing hop to carry a signature, got %q", path, landingSignature)
        }

        if 2 != len(signer.requests) || expected.Method != signer.requests[1].Method || expected.Path != signer.requests[1].Path || string(expected.Body) != string(signer.requests[1].Body) {
            t.Fatalf("%s: expected the landing hop signed as %+v, got %+v", path, expected, signer.requests)
        }
    }
}

func TestHttpClient_ASignerRefusingARedirectHopFailsTheCall(t *testing.T) {
    var landings atomic.Int64
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        if "/start" == request.URL.Path {
            http.Redirect(writer, request, "/landing", http.StatusFound)
            return
        }

        landings.Add(1)
        writer.WriteHeader(200)
    }))
    defer server.Close()

    signErr := errors.New("key store down")
    signer := &failingSecondSignatureRequestSigner{signErr: signErr}
    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/", Signer: signer})

    if _, getErr := client.Get(testRuntime(), "start", RequestOptions{}); false == errors.Is(getErr, signErr) {
        t.Fatalf("expected the signer's error in the chain, got %v", getErr)
    }

    if 0 != landings.Load() {
        t.Fatalf("expected the landing hop never sent, got %d", landings.Load())
    }
}

type failingSecondSignatureRequestSigner struct {
    signErr    error
    signatures int
}

func (instance *failingSecondSignatureRequestSigner) SignRequest(runtimeInstance containercontract.Runtime, request httpclientcontract.SignableRequest) (httpclientcontract.SignedRequest, error) {
    instance.signatures++
    if 1 < instance.signatures {
        return httpclientcontract.SignedRequest{}, instance.signErr
    }

    return signedRequestOf(testSignedHeader{Name: "X-Signature", Value: "signed"}), nil
}

func TestHttpClient_ASignedHeaderTheTransportWouldDropOrRewriteIsRefusedBeforeTheDial(t *testing.T) {
    var hits atomic.Int64
    server := newSignatureCountingServer(t, &hits, nil)

    for _, header := range []testSignedHeader{
        {Name: "", Value: "signed"},
        {Name: "   ", Value: "signed"},
        {Name: "X Signature", Value: "signed"},
        {Name: "X-Signature:", Value: "signed"},
        {Name: "X-Sign\u00e9", Value: "signed"},
        {Name: "Host", Value: "signed"},
        {Name: "content-length", Value: "signed"},
        {Name: "Transfer-Encoding", Value: "signed"},
        {Name: "Connection", Value: "signed"},
        {Name: "Keep-Alive", Value: "signed"},
        {Name: "Proxy-Connection", Value: "signed"},
        {Name: "Proxy-Authorization", Value: "signed"},
        {Name: "Te", Value: "signed"},
        {Name: "Trailer", Value: "signed"},
        {Name: "Upgrade", Value: "signed"},
        {Name: "X-Signature", Value: ""},
        {Name: "X-Signature", Value: "  "},
        {Name: "X-Signature", Value: "signed\r\nX-Injected: 1"},
        {Name: "X-Signature", Value: "signed\x7f"},
    } {
        signer := &answeringRequestSigner{header: header}
        client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/", Signer: signer})

        _, getErr := client.Get(testRuntime(), "orders", RequestOptions{})

        var refusal *exception.Error
        if false == errors.As(getErr, &refusal) || "HttpClientConfig.Signer" != refusal.Context()["field"] {
            t.Fatalf("%+v: expected the signed header refused naming the signer, got %v", header, getErr)
        }

        _, callErr := NewDefaultHttpClient().Get(testRuntime(), server.URL+"/orders", RequestOptions{Signer: signer})
        if false == errors.As(callErr, &refusal) || "RequestOptions.Signer" != refusal.Context()["field"] {
            t.Fatalf("%+v: expected the per-call signer named, got %v", header, callErr)
        }
    }

    if 0 != hits.Load() {
        t.Fatalf("expected nothing dialled, got %d hits", hits.Load())
    }
}

func TestHttpClient_ASignedHeaderValueHoldingATabIsSent(t *testing.T) {
    var hits atomic.Int64
    headers := make(chan http.Header, 1)
    server := newSignatureCountingServer(t, &hits, headers)

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/", Signer: &answeringRequestSigner{header: testSignedHeader{Name: "X-Signature", Value: "key-1\tsigned"}}})
    if _, getErr := client.Get(testRuntime(), "orders", RequestOptions{}); nil != getErr {
        t.Fatalf("unexpected error: %v", getErr)
    }

    if received := <-headers; "key-1\tsigned" != received.Get("X-Signature") {
        t.Fatalf("expected the tab kept in the signed value, got %q", received.Get("X-Signature"))
    }
}

func TestHttpClient_ASignedHeaderNamingTheClientsOwnCredentialOrContentTypeNamesTheSigner(t *testing.T) {
    var hits atomic.Int64
    server := newSignatureCountingServer(t, &hits, nil)

    for conflictsWith, call := range map[string]func(client *HttpClient) error{
        "RequestOptions.BearerToken": func(client *HttpClient) error {
            _, err := client.Get(testRuntime(), "orders", RequestOptions{BearerToken: "token"})
            return err
        },
        "RequestOptions.BasicAuth": func(client *HttpClient) error {
            _, err := client.Get(testRuntime(), "orders", RequestOptions{BasicAuth: &BasicAuth{Username: "user", Password: "password"}})
            return err
        },
        "RequestOptions.Json": func(client *HttpClient) error {
            _, err := client.Post(testRuntime(), "orders", map[string]any{"sku": "X-1"}, RequestOptions{})
            return err
        },
    } {
        headerName := "Authorization"
        if "RequestOptions.Json" == conflictsWith {
            headerName = "content-type"
        }

        client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/", Signer: &answeringRequestSigner{header: testSignedHeader{Name: headerName, Value: "signed"}}})

        callErr := call(client)

        var refusal *exception.Error
        if false == errors.As(callErr, &refusal) || "HttpClientConfig.Signer" != refusal.Context()["field"] || conflictsWith != refusal.Context()["conflictsWith"] {
            t.Fatalf("%s: expected the signer named beside %s, got %v %v", conflictsWith, conflictsWith, callErr, refusal)
        }
    }

    if 0 != hits.Load() {
        t.Fatalf("expected nothing dialled, got %d hits", hits.Load())
    }
}

func TestHttpClient_TheSignedHeaderNameIsTrimmedAndCanonicalBeforeItIsJudged(t *testing.T) {
    var hits atomic.Int64
    headers := make(chan http.Header, 1)
    server := newSignatureCountingServer(t, &hits, headers)

    signer := &answeringRequestSigner{header: testSignedHeader{Name: " x-signature ", Value: "signed"}}
    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/", Signer: signer})

    _, collisionErr := client.Get(testRuntime(), "orders", RequestOptions{Headers: map[string]string{"X-Signature": "forged"}})

    var refusal *exception.Error
    if false == errors.As(collisionErr, &refusal) || "X-Signature" != refusal.Context()["headerName"] {
        t.Fatalf("expected the trimmed name to collide with the caller's header, got %v", collisionErr)
    }

    if _, getErr := client.Get(testRuntime(), "orders", RequestOptions{}); nil != getErr {
        t.Fatalf("unexpected error: %v", getErr)
    }

    if received := <-headers; "signed" != received.Get("X-Signature") {
        t.Fatalf("expected the signature under its canonical name, got %v", received)
    }
}

func TestHttpClient_TheSignerCannotChangeTheBodySent(t *testing.T) {
    bodies := make(chan string, 1)
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        body, _ := io.ReadAll(request.Body)
        bodies <- string(body)
        writer.WriteHeader(200)
    }))
    defer server.Close()

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL + "/", Signer: &bodyOverwritingRequestSigner{}})
    if _, postErr := client.Post(testRuntime(), "orders", map[string]any{"sku": "X-1"}, RequestOptions{}); nil != postErr {
        t.Fatalf("unexpected error: %v", postErr)
    }

    if body := <-bodies; `{"sku":"X-1"}` != body {
        t.Fatalf("expected the body as encoded, got %q", body)
    }
}

func TestHttpClient_ACrossOriginRedirectThatWouldSendTheBodyAgainIsRefusedUnlessAdmitted(t *testing.T) {
    received := make(chan string, 2)
    target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        body, _ := io.ReadAll(request.Body)
        received <- request.Method + " " + string(body)
        writer.WriteHeader(http.StatusOK)
    }))
    defer target.Close()

    for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
        origin := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
            http.Redirect(writer, request, target.URL+"/elsewhere", status)
        }))

        refusing := newTestHttpClient(t, HttpClientConfig{})
        _, refusedErr := refusing.Post(testRuntime(), origin.URL+"/start", map[string]any{"secret": "s-1"}, RequestOptions{})
        if false == errors.Is(refusedErr, ErrCrossOriginBodyRedirect) {
            t.Fatalf("%d: expected the hop refused with ErrCrossOriginBodyRedirect, got %v", status, refusedErr)
        }

        select {
        case reached := <-received:
            t.Fatalf("%d: expected the other origin never reached, got %q", status, reached)
        default:
        }

        admitting := newTestHttpClient(t, HttpClientConfig{CrossOriginBodyRedirectAdmitted: true})
        if _, admittedErr := admitting.Post(testRuntime(), origin.URL+"/start", map[string]any{"secret": "s-1"}, RequestOptions{}); nil != admittedErr {
            t.Fatalf("%d: expected the door to follow the hop, got %v", status, admittedErr)
        }

        if reached := <-received; false == strings.Contains(reached, "s-1") {
            t.Fatalf("%d: expected the body sent again through the door, got %q", status, reached)
        }

        origin.Close()
    }

    foundOrigin := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        http.Redirect(writer, request, target.URL+"/elsewhere", http.StatusFound)
    }))
    defer foundOrigin.Close()

    if _, foundErr := newTestHttpClient(t, HttpClientConfig{}).Post(testRuntime(), foundOrigin.URL+"/start", map[string]any{"secret": "s-1"}, RequestOptions{}); nil != foundErr {
        t.Fatalf("expected a hop turned into a GET followed, got %v", foundErr)
    }

    if reached := <-received; "GET " != reached {
        t.Fatalf("expected the 302 hop sent as a bodiless GET, got %q", reached)
    }
}

func TestHttpClient_AChainThatNeverLeavesTheOriginKeepsEveryCredential(t *testing.T) {
    doors := map[string]func(client *HttpClient, urlString string, options RequestOptions) (int, error){
        "buffered": func(client *HttpClient, urlString string, options RequestOptions) (int, error) {
            response, requestErr := client.Get(testRuntime(), urlString, options)
            if nil != requestErr {
                return 0, requestErr
            }

            return response.StatusCode(), nil
        },
        "stream": func(client *HttpClient, urlString string, options RequestOptions) (int, error) {
            streamResponse, requestErr := client.RequestStream(testRuntime(), http.MethodGet, urlString, options)
            if nil != requestErr {
                return 0, requestErr
            }
            defer streamResponse.Close()

            return streamResponse.StatusCode(), nil
        },
    }

    authorizations := map[string]struct {
        options       RequestOptions
        authorization string
    }{
        "bearer": {options: RequestOptions{BearerToken: "bearer-secret"}, authorization: "Bearer bearer-secret"},
        "basic":  {options: RequestOptions{BasicAuth: &BasicAuth{Username: "user", Password: "basic-secret"}}, authorization: "Basic " + base64.StdEncoding.EncodeToString([]byte("user:basic-secret"))},
    }

    for doorName, door := range doors {
        for authorizationName, authorizationCase := range authorizations {
            t.Run(doorName+"/"+authorizationName, func(t *testing.T) {
                finalHop := make(chan http.Header, 1)
                origin := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
                    switch request.URL.Path {
                    case "/hop/0":
                        http.Redirect(writer, request, "/hop/1", http.StatusFound)
                    case "/hop/1":
                        http.Redirect(writer, request, "/hop/2", http.StatusFound)
                    default:
                        finalHop <- request.Header.Clone()
                        writer.WriteHeader(http.StatusOK)
                    }
                }))
                defer origin.Close()

                client := newTestHttpClient(t, HttpClientConfig{Headers: map[string]string{"X-Api-Key": "client-secret"}})
                options := authorizationCase.options
                options.Headers = map[string]string{
                    "X-Call-Key":          "call-secret",
                    "Proxy-Authorization": "Basic proxy-secret",
                    "Cookie":              "session=cookie-secret",
                }

                statusCode, requestErr := door(client, origin.URL+"/hop/0", options)
                if nil != requestErr || http.StatusOK != statusCode {
                    t.Fatalf("expected the chain answered, got %d %v", statusCode, requestErr)
                }

                received := <-finalHop
                for headerName, value := range map[string]string{
                    "X-Api-Key":           "client-secret",
                    "X-Call-Key":          "call-secret",
                    "Proxy-Authorization": "Basic proxy-secret",
                    "Authorization":       authorizationCase.authorization,
                    "Cookie":              "session=cookie-secret",
                } {
                    if value != received.Get(headerName) {
                        t.Fatalf("expected %s %q to survive a chain on the origin, got %q", headerName, value, received.Get(headerName))
                    }
                }
            })
        }
    }
}

func TestNewRequestFailedError_RedactsAUrlItsCauseQuotes(t *testing.T) {
    requestUrl, _ := url.Parse("http://h/p")
    inner := &url.Error{Op: "Get", URL: "http://h/token?client_secret=SECRET", Err: context.DeadlineExceeded}

    for name, cause := range map[string]error{
        "a transport's own request": inner,
        "wrapped":                   fmt.Errorf("oauth2: %w", inner),
        "joined":                    errors.Join(errors.New("oauth2"), inner),
        "formatted into a text":     fmt.Errorf("oauth2: %v", inner),
        "beside the text":           fmt.Errorf("calling http://h/token?client_secret=SECRET: %w", context.DeadlineExceeded),
        "in a url of its own":       &url.Error{Op: "parse", URL: "/callback?token=SECRET%zz", Err: url.EscapeError("%zz")},
        "a location with a quote":   fmt.Errorf("failed to parse Location header %q: %v", `/a"b%zz?token=SECRET`, &url.Error{Op: "parse", URL: `/a"b%zz?token=SECRET`, Err: url.EscapeError("%zz")}),
        "an unparsable location":    errors.New(`failed to parse Location header "/callback?token=SECRET%zz": parse "/callback?token=SECRET%zz": invalid URL escape "%zz"`),
    } {
        err := newRequestFailedError("GET", requestUrl, &url.Error{Op: "Get", URL: "http://h/p", Err: cause})
        if record := fmt.Sprint(exception.LogContext(err, exception.LogContextOptions{})); true == strings.Contains(record, "SECRET") {
            t.Fatalf("%s: expected no secret in the record, got %s", name, record)
        }

        var urlErr *url.Error
        times := errors.Is(cause, context.DeadlineExceeded)
        if false == errors.As(err, &urlErr) || times != errors.Is(err, context.DeadlineExceeded) || (&url.Error{Err: cause}).Timeout() != urlErr.Timeout() {
            t.Fatalf("%s: expected the chain to answer as its cause does, got %v", name, err)
        }
    }

    refused := &url.Error{Op: "Get", URL: "http://h/p", Err: errors.New(`lookup "h": no such host`)}
    if err := newRequestFailedError("GET", requestUrl, refused); false == errors.Is(err, refused.Err) || false == strings.Contains(fmt.Sprint(exception.LogContext(err, exception.LogContextOptions{})), `lookup \"h\"`) && false == strings.Contains(fmt.Sprint(exception.LogContext(err, exception.LogContextOptions{})), `lookup "h"`) {
        t.Fatalf("expected a cause that quotes no url handed on whole, got %v", err)
    }
}

func TestNewRequestFailedError_KeepsWhatTheRedactedLinksSay(t *testing.T) {
    requestUrl, _ := url.Parse("http://h/p")
    inner := &url.Error{Op: "Get", URL: "http://h/token?client_secret=SECRET", Err: errors.New("connection refused")}
    cause := exception.NewError("could not renew the token", map[string]any{"attempt": 2}, inner)

    record := fmt.Sprint(exception.LogContext(newRequestFailedError("GET", requestUrl, &url.Error{Op: "Get", URL: "http://h/p", Err: cause}), exception.LogContextOptions{}))
    for _, expected := range []string{"could not renew the token", "attempt:2", "connection refused", "http://h/token"} {
        if false == strings.Contains(record, expected) {
            t.Fatalf("expected %q in the record, got %s", expected, record)
        }
    }

    if true == strings.Contains(record, "SECRET") {
        t.Fatalf("expected no secret in the record, got %s", record)
    }
}

type panickingTextError struct{ text *string }

func (instance panickingTextError) Error() string { return *instance.text }

func TestWithoutQuotedUrl_ACauseWhoseTextPanicsIsAnswered(t *testing.T) {
    for _, cause := range []error{panickingTextError{}, panickingUnwrapError{}} {
        if answered := withoutQuotedUrl(cause); nil == answered {
            t.Fatalf("expected %T answered", cause)
        }
    }
}

type panickingUnwrapError struct{ cause *error }

func (instance panickingUnwrapError) Error() string { return "canceled" }

func (instance panickingUnwrapError) Unwrap() error { return *instance.cause }

type wrappingError struct{ cause error }

func (instance wrappingError) Error() string { return "wrap " + instance.cause.Error() }

func (instance wrappingError) Unwrap() error { return instance.cause }

func TestWithoutQuotedUrl_ARelativeUrlIsRedactedInTheTextOfTheErrorsAroundIt(t *testing.T) {
    cause := &url.Error{Op: "Get", URL: "/y?secret=1", Err: io.EOF}
    nested := &url.Error{Op: "Get", URL: "/y?secret=1&next=https://a.example/b", Err: io.EOF}

    for _, failure := range []error{wrappingError{cause}, wrappingError{wrappingError{cause}}, nested, wrappingError{nested}} {
        redacted := withoutQuotedUrl(failure)
        if true == strings.Contains(redacted.Error(), "secret") || false == errors.Is(redacted, io.EOF) {
            t.Fatalf("expected the relative url redacted and the cause kept, got %v", redacted)
        }
    }
}

type typedNilErrorRequestSigner struct{}

func (instance *typedNilErrorRequestSigner) SignRequest(runtimeInstance containercontract.Runtime, request httpclientcontract.SignableRequest) (httpclientcontract.SignedRequest, error) {
    var signErr *exception.Error

    return signedRequestOf(testSignedHeader{Name: "X-Signature", Value: "signed"}), signErr
}

func TestHttpClient_ASignerAnsweringATypedNilErrorSignedTheRequest(t *testing.T) {
    hits := atomic.Int64{}
    headers := make(chan http.Header, 1)
    server := newSignatureCountingServer(t, &hits, headers)

    client := newTestHttpClient(t, HttpClientConfig{BaseUrl: server.URL})

    _, err := client.Get(testRuntime(), "/", RequestOptions{Signer: &typedNilErrorRequestSigner{}})
    if nil != err || 1 != hits.Load() {
        t.Fatalf("expected the signed request sent, got %d requests and %v", hits.Load(), err)
    }

    if signature := (<-headers).Get("X-Signature"); "signed" != signature {
        t.Fatalf("expected the signature sent, got %q", signature)
    }
}
