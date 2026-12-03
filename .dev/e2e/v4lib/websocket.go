package main

import (
    "context"
    "fmt"
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "time"

    coderwebsocket "github.com/coder/websocket"
    melodywebsocket "github.com/precision-soft/melody/integrations/websocket/v4"
    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

/* runWebsocketCheck serves the v4 stream handler on an in-process server and drives it over live sockets: the handshake of two clients and one broadcast reaching both, an inbound frame answered on its own connection through OnMessage, then the keepalive verdict on two sockets that differ only in whether the client answers pings. No backend is needed, so the section always runs */
func runWebsocketCheck() {
    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    defer hub.CloseWithContext(context.Background())

    streamHandler := melodywebsocket.NewStreamHandler(hub, melodywebsocket.StreamHandlerConfig{
        OriginPatterns: []string{"*"},
        IdleTimeout:    bound.Of(30 * time.Second),
        OnMessage: func(runtimeInstance containercontract.Runtime, connection melodywebsocket.StreamConnection, message melodywebsocket.InboundMessage) error {
            return connection.Send(runtimeInstance, melodywebsocket.OutboundMessage{Payload: append([]byte("echo: "), message.Payload...)})
        },
    })

    server := serveWebsocketHandler(streamHandler)
    defer server.Close()

    dialContext, dialCancel := context.WithTimeout(context.Background(), 10*time.Second)
    defer dialCancel()

    first := dialWebsocket(dialContext, websocketUrlOf(server), "first")
    defer first.Close(coderwebsocket.StatusNormalClosure, "")
    second := dialWebsocket(dialContext, websocketUrlOf(server), "second")
    defer second.Close(coderwebsocket.StatusNormalClosure, "")
    pass("v4 websocket handshake accepted for two clients")

    waitForSubscribers(hub, "default", 2)

    payload := "broadcast to every socket"
    if delivered := hub.Broadcast(newRuntime(), "default", melodyhttp.ServerSentEvent{Data: payload}); 2 != delivered {
        fail("v4 websocket: the broadcast reached %d subscribers, wanted 2", delivered)
    }
    for index, client := range []*coderwebsocket.Conn{first, second} {
        if received := readWebsocket(client, "broadcast"); payload != received {
            fail("v4 websocket: client %d read %q, wanted %q", index+1, received, payload)
        }
    }
    pass("v4 websocket broadcast delivered to both clients over the live socket")

    writeContext, writeCancel := context.WithTimeout(context.Background(), 5*time.Second)
    writeErr := first.Write(writeContext, coderwebsocket.MessageText, []byte("hello"))
    writeCancel()
    if nil != writeErr {
        fail("v4 websocket: write an inbound frame: %v", writeErr)
    }
    if received := readWebsocket(first, "the echo"); "echo: hello" != received {
        fail("v4 websocket: the inbound frame was answered %q, wanted %q", received, "echo: hello")
    }
    pass("v4 websocket: an inbound frame reached OnMessage and was answered on its own connection")

    runWebsocketKeepaliveCheck()
}

/* websocketKeepaliveInterval is the handler's IdleTimeout here, the fourth major's minimum: it pings every interval and condemns a peer silent for two, so the verdict lands within a few seconds */
const websocketKeepaliveInterval = time.Second

/* websocketKeepaliveIdleSpan leaves the answering client idle well past the two intervals that condemn a silent one, so surviving it is the pongs' doing */
const websocketKeepaliveIdleSpan = 6 * websocketKeepaliveInterval

/* runWebsocketKeepaliveCheck: coder/websocket answers a ping only inside a read, so a client that reads pongs and one that never reads is a half-open peer as the server sees it. The answering socket stays live indefinitely, the silent one is reaped within a bounded time; each is on a topic of its own so the hub counts them apart */
func runWebsocketKeepaliveCheck() {
    assertSubSecondIdleTimeoutIsRefused()

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    defer hub.CloseWithContext(context.Background())

    streamHandler := melodywebsocket.NewStreamHandler(hub, melodywebsocket.StreamHandlerConfig{
        OriginPatterns: []string{"*"},
        IdleTimeout:    bound.Of(websocketKeepaliveInterval),
        TopicResolver: func(request httpcontract.Request) string {
            return request.HttpRequest().URL.Query().Get("topic")
        },
    })

    server := serveWebsocketHandler(streamHandler)
    defer server.Close()

    dialContext, dialCancel := context.WithTimeout(context.Background(), 10*time.Second)
    defer dialCancel()

    answering := dialWebsocket(dialContext, websocketUrlOf(server)+"?topic=answering", "answering")
    defer answering.Close(coderwebsocket.StatusNormalClosure, "")

    answered := make(chan string, 4)
    go func() {
        for {
            _, payload, readErr := answering.Read(context.Background())
            if nil != readErr {
                close(answered)

                return
            }

            answered <- string(payload)
        }
    }()

    silent := dialWebsocket(dialContext, websocketUrlOf(server)+"?topic=silent", "silent")
    defer silent.CloseNow()

    waitForSubscribers(hub, "answering", 1)
    waitForSubscribers(hub, "silent", 1)
    idleSince := time.Now()

    for disconnectDeadline := idleSince.Add(10 * websocketKeepaliveInterval); 0 < hub.SubscriberCount("silent"); time.Sleep(10 * time.Millisecond) {
        if time.Now().After(disconnectDeadline) {
            fail("v4 websocket keepalive: the client that stopped answering pings was still subscribed %s after it fell silent", time.Since(idleSince).Round(time.Millisecond))
        }
    }
    pass("v4 websocket keepalive disconnected the client that stopped answering pings after %s (idle interval %s)", time.Since(idleSince).Round(time.Millisecond), websocketKeepaliveInterval)

    time.Sleep(websocketKeepaliveIdleSpan - time.Since(idleSince))

    if 1 != hub.SubscriberCount("answering") {
        fail("v4 websocket keepalive: the client that answers pings was dropped within %s of idling", websocketKeepaliveIdleSpan)
    }

    payload := "still here after idling"
    if 1 != hub.Broadcast(newRuntime(), "answering", melodyhttp.ServerSentEvent{Data: payload}) {
        fail("v4 websocket keepalive: the broadcast to the answering client reached no subscriber")
    }

    select {
    case received, open := <-answered:
        if false == open || payload != received {
            fail("v4 websocket keepalive: the answering client read %q (open=%v), wanted %q", received, open, payload)
        }
    case <-time.After(5 * time.Second):
        fail("v4 websocket keepalive: the answering client never received the broadcast")
    }
    pass("v4 websocket keepalive kept the ping-answering client live through %s of idling", websocketKeepaliveIdleSpan)
}

/* serveWebsocketHandler adapts the handler, which upgrades the raw writer, onto net/http so httptest serves it */
func serveWebsocketHandler(streamHandler httpcontract.Handler) *httptest.Server {
    return httptest.NewServer(nethttp.HandlerFunc(func(writer nethttp.ResponseWriter, httpRequest *nethttp.Request) {
        runtimeInstance := newRuntime()
        request := melodyhttp.NewRequest(httpRequest, runtimeInstance, melodyhttp.RequestConfig{RequestContext: melodyhttp.NewRequestContext("e2e-v4", time.Now())})

        _, _ = streamHandler(runtimeInstance, writer, request)
    }))
}

func websocketUrlOf(server *httptest.Server) string {
    return "ws" + strings.TrimPrefix(server.URL, "http")
}

func dialWebsocket(dialContext context.Context, url string, label string) *coderwebsocket.Conn {
    connection, _, dialErr := coderwebsocket.Dial(dialContext, url, nil)
    if nil != dialErr {
        fail("v4 websocket: dial the %s client: %v", label, dialErr)
    }

    return connection
}

func readWebsocket(connection *coderwebsocket.Conn, what string) string {
    readContext, readCancel := context.WithTimeout(context.Background(), 5*time.Second)
    defer readCancel()

    _, received, readErr := connection.Read(readContext)
    if nil != readErr {
        fail("v4 websocket: read %s: %v", what, readErr)
    }

    return string(received)
}

func waitForSubscribers(hub *melodyhttp.ServerSentEventHub, topic string, wanted int) {
    for deadline := time.Now().Add(5 * time.Second); wanted > hub.SubscriberCount(topic); time.Sleep(10 * time.Millisecond) {
        if time.Now().After(deadline) {
            fail("v4 websocket: %d of %d clients subscribed to %q before the deadline", hub.SubscriberCount(topic), wanted, topic)
        }
    }
}

/* assertSubSecondIdleTimeoutIsRefused: a sub-second ping against every connected peer is a storm, so the fourth major refuses it at construction, naming the field */
func assertSubSecondIdleTimeoutIsRefused() {
    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    defer hub.CloseWithContext(context.Background())

    refusal := func() (recovered any) {
        defer func() { recovered = recover() }()

        melodywebsocket.NewStreamHandler(hub, melodywebsocket.StreamHandlerConfig{IdleTimeout: bound.Of(500 * time.Millisecond)})

        return nil
    }()

    refusalErr, isErr := refusal.(error)
    if false == isErr || false == strings.Contains(fmt.Sprintf("%v", exception.LogContext(refusalErr, exception.LogContextOptions{})), "StreamHandlerConfig.IdleTimeout") {
        fail("v4 websocket keepalive: an idle timeout of 500ms answered %v, wanted a refusal naming StreamHandlerConfig.IdleTimeout", refusal)
    }
    pass("v4 websocket keepalive: an idle timeout under a second is refused at construction, naming the field")
}
