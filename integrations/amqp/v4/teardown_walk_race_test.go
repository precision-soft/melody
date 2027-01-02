package amqp

import (
    "context"
    "errors"
    "testing"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
)

type serverSentEventLink struct {
    hub       *melodyhttp.ServerSentEventHub
    backplane *ServerSentEventBackplane
}

/* the race detector is the judge: the container walks the holder while the listener records its dial */
func TestServerSentEventBackplane_AServiceHoldingItIsFiledWhileTheListenerDials(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    dialer := func(dialContext context.Context) (*Connection, error) {
        return nil, errors.New("no broker")
    }

    container.MustRegister[*serverSentEventLink](serviceContainer, "service.link", func(resolver containercontract.Resolver) (*serverSentEventLink, error) {
        hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})

        return &serverSentEventLink{
            hub:       hub,
            backplane: newTestServerSentEventBackplane(hub, FromDialer(dialer), ServerSentEventBackplaneConfig{}),
        }, nil
    }, containercontract.RegisterOptions{})

    link := container.MustFromResolver[*serverSentEventLink](t.Context(), serviceContainer, "service.link")

    if closeErr := link.backplane.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("expected the backplane to close, got %v", closeErr)
    }
}
