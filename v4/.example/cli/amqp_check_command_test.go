package cli

import (
    "bytes"
    "context"
    "errors"
    "net"
    neturl "net/url"
    "os"
    "strconv"
    "strings"
    "testing"
    "time"

    amqp "github.com/precision-soft/melody/integrations/amqp/v4"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    amqp091 "github.com/rabbitmq/amqp091-go"
)

type fakeAmqpBroker struct {
    depths map[string]int
    closed bool
}

func (instance *fakeAmqpBroker) Product() string {
    return "RabbitMQ"
}

func (instance *fakeAmqpBroker) Version() string {
    return "4.1.0"
}

func (instance *fakeAmqpBroker) QueueDepth(runtimeInstance melodycontainercontract.Runtime, queue string, timeout time.Duration) (int, bool, error) {
    depth, exists := instance.depths[queue]

    return depth, exists, nil
}

func (instance *fakeAmqpBroker) Close(runtimeInstance melodycontainercontract.Runtime) error {
    instance.closed = true

    return nil
}

func runAmqpCheck(t *testing.T, command *AmqpCheckCommand) (string, error) {
    t.Helper()

    buffer := &bytes.Buffer{}
    runErr := command.Run(exampleTestRuntime(), &melodyclicontract.CommandContext{Writer: buffer})

    return buffer.String(), runErr
}

func TestAmqpCheckCommand_ReportsTheBrokerAndTheQueueDepths(t *testing.T) {
    broker := &fakeAmqpBroker{depths: map[string]int{"welcome_email": 3, "welcome_email.dlq": 1}}
    command := newAmqpCheckCommand("amqp://guest:guest@rabbitmq:5672/", []string{"welcome_email"}, func(melodycontainercontract.Runtime) (amqpBroker, error) {
        return broker, nil
    })

    output, runErr := runAmqpCheck(t, command)
    if nil != runErr {
        t.Fatalf("expected the check to pass, got %v", runErr)
    }

    for _, expected := range []string{"RabbitMQ 4.1.0", "queue welcome_email depth=3\n", "queue welcome_email.dlq depth=1\n"} {
        if false == strings.Contains(output, expected) {
            t.Errorf("expected %q in the report, got %q", expected, output)
        }
    }

    if false == broker.closed {
        t.Errorf("expected the connection closed after the check")
    }

    if AmqpCheckCommandName != command.Name() || "example:amqp:check" != AmqpCheckCommandName {
        t.Errorf("expected the command named example:amqp:check, got %q", command.Name())
    }
}

func TestAmqpCheckCommand_NeverPrintsTheDsnPassword(t *testing.T) {
    for _, dsn := range []string{"amqp://guest:zz-secret@rabbitmq:5672/", "guest:zz-secret@rabbitmq:5672", "amqp://guest:zz/secret@rabbitmq:5672/"} {
        command := newAmqpCheckCommand(dsn, []string{"welcome_email"}, func(melodycontainercontract.Runtime) (amqpBroker, error) {
            return nil, errors.New("dial refused")
        })

        output, runErr := runAmqpCheck(t, command)
        if nil == runErr {
            t.Fatalf("expected the refused dial to fail the check")
        }

        text := output + exception.FromError(runErr).Error() + " " + strings.Join(contextValues(runErr), " ")
        if true == strings.Contains(text, "zz-secret") || true == strings.Contains(text, "zz/secret") {
            t.Errorf("the password of %q reached the report: %q", dsn, text)
        }
    }

    if "amqp://guest@rabbitmq:5672/" != redactAmqpDsn("amqp://guest:zz-secret@rabbitmq:5672/") {
        t.Errorf("expected the user kept and the password dropped, got %q", redactAmqpDsn("amqp://guest:zz-secret@rabbitmq:5672/"))
    }
}

func contextValues(runErr error) []string {
    values := []string{}
    for key, value := range exception.FromError(runErr).Context() {
        if valueText, isText := value.(string); true == isText {
            values = append(values, key+"="+valueText)
        }
    }

    return values
}

func TestAmqpCheckCommand_AnUnreachableBrokerExitsNonZeroWithTheCause(t *testing.T) {
    listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
    if nil != listenErr {
        t.Fatalf("listen: %v", listenErr)
    }
    closedAddress := listener.Addr().String()
    _ = listener.Close()

    provider := amqp.NewProvider("example", amqp.ProviderConfig{DialTimeout: melodybound.Of(2 * time.Second)})
    command := NewAmqpCheckCommand(provider, "amqp://guest:zz-secret@"+closedAddress+"/", []string{"welcome_email"})

    output, runErr := runAmqpCheck(t, command)
    if nil == runErr {
        t.Fatalf("expected an unreachable broker to fail the check, got %q", output)
    }

    if false == strings.Contains(runErr.Error(), "could not be reached") {
        t.Errorf("expected the refusal to say the broker could not be reached, got %v", runErr)
    }

    if nil == errors.Unwrap(runErr) {
        t.Errorf("expected the dial failure carried as the cause, got %v", runErr)
    }

    if true == strings.Contains(output+runErr.Error(), "zz-secret") {
        t.Errorf("the password reached the report: %q %v", output, runErr)
    }
}

type fakePassiveChannel struct {
    depths map[string]int
    closed bool
}

func (instance *fakePassiveChannel) QueueDeclarePassive(name string, durable bool, autoDelete bool, exclusive bool, noWait bool, arguments amqp091.Table) (amqp091.Queue, error) {
    if true == instance.closed {
        return amqp091.Queue{}, amqp091.ErrClosed
    }

    depth, exists := instance.depths[name]
    if false == exists {
        instance.closed = true

        return amqp091.Queue{}, &amqp091.Error{Code: amqp091.NotFound, Reason: "NOT_FOUND - no queue '" + name + "' in vhost '/'", Server: true}
    }

    return amqp091.Queue{Name: name, Messages: depth}, nil
}

func (instance *fakePassiveChannel) Close() error {
    instance.closed = true

    return nil
}

func passiveBrokerOver(depths map[string]int, channelErr error) amqpBrokerOpener {
    return func(melodycontainercontract.Runtime) (amqpBroker, error) {
        return newAmqpConnectionBroker(
            amqp091.Table{"product": "RabbitMQ", "version": "3.13.7"},
            func() (amqpPassiveChannel, error) {
                if nil != channelErr {
                    return nil, channelErr
                }

                return &fakePassiveChannel{depths: depths}, nil
            },
            func(melodycontainercontract.Runtime) error {
                return nil
            },
        ), nil
    }
}

func TestAmqpCheckCommand_APassiveDeclareOfAMissingQueueIsReportedNotFatal(t *testing.T) {
    command := newAmqpCheckCommand("amqp://guest:guest@rabbitmq:5672/", []string{"welcome_email", "outbox_notice"}, passiveBrokerOver(map[string]int{"welcome_email": 2, "outbox_notice": 0, "outbox_notice.dlq": 4}, nil))

    output, runErr := runAmqpCheck(t, command)
    if nil != runErr {
        t.Fatalf("expected a missing queue reported, not fatal, got %v", runErr)
    }

    for _, expected := range []string{"RabbitMQ 3.13.7", "queue welcome_email depth=2\n", "queue welcome_email.dlq missing\n", "queue outbox_notice depth=0\n", "queue outbox_notice.dlq depth=4\n"} {
        if false == strings.Contains(output, expected) {
            t.Errorf("expected %q in the report, got %q", expected, output)
        }
    }

    failing := newAmqpCheckCommand("amqp://guest:guest@rabbitmq:5672/", []string{"welcome_email"}, passiveBrokerOver(nil, &amqp091.Error{Code: amqp091.ChannelError, Reason: "channel refused"}))
    if _, failingErr := runAmqpCheck(t, failing); nil == failingErr {
        t.Errorf("expected a queue the broker could not inspect to fail the check")
    }
}

func TestAmqpCheckCommand_NamesWhyTheBrokerWasNotOpened(t *testing.T) {
    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()
    expiredContext, expire := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
    defer expire()

    for name, scenario := range map[string]struct {
        dsn      string
        runtime  melodycontainercontract.Runtime
        openErr  error
        expected string
    }{
        "unreachable": {dsn: "amqp://guest:zz-secret@rabbitmq:5672/", runtime: exampleTestRuntime(), openErr: errors.New("dial tcp: connection refused"), expected: amqpCheckMessageUnreachable},
        "refused":     {dsn: "amqp://guest:zz-secret@rabbitmq:5672/", runtime: exampleTestRuntime(), openErr: exception.NewError("amqp dial failed", nil, amqp091.ErrCredentials), expected: amqpCheckMessageRefused},
        "malformed":   {dsn: "amqp://guest:zz-secret@rabbitmq:notaport/", runtime: exampleTestRuntime(), openErr: errors.New("parse failed"), expected: amqpCheckMessageMalformed},
        "cancelled":   {dsn: "amqp://guest:zz-secret@rabbitmq:5672/", runtime: melodyruntime.WithContext(exampleTestRuntime(), cancelledContext), openErr: context.Canceled, expected: amqpCheckMessageCancelled},
        "timed out":   {dsn: "amqp://guest:zz-secret@rabbitmq:5672/", runtime: melodyruntime.WithContext(exampleTestRuntime(), expiredContext), openErr: context.DeadlineExceeded, expected: amqpCheckMessageTimedOut},
        "deadline":    {dsn: "amqp://guest:zz-secret@rabbitmq:5672/", runtime: exampleTestRuntime(), openErr: exception.NewError("amqp dial failed", nil, context.DeadlineExceeded), expected: amqpCheckMessageTimedOut},
        "vhost":       {dsn: "amqp://guest:zz-secret@rabbitmq:5672/zz_no_vhost", runtime: exampleTestRuntime(), openErr: exception.NewError("amqp dial failed", nil, amqp091.ErrVhost), expected: amqpCheckMessageVhost},
    } {
        t.Run(name, func(t *testing.T) {
            command := newAmqpCheckCommand(scenario.dsn, []string{"welcome_email"}, func(melodycontainercontract.Runtime) (amqpBroker, error) {
                return nil, scenario.openErr
            })

            runErr := command.Run(scenario.runtime, &melodyclicontract.CommandContext{Writer: &bytes.Buffer{}})
            if nil == runErr || false == strings.Contains(runErr.Error(), scenario.expected) || false == errors.Is(runErr, scenario.openErr) {
                t.Fatalf("expected %q over the cause, got %v", scenario.expected, runErr)
            }

            if true == strings.Contains(runErr.Error(), "zz-secret") {
                t.Fatalf("the password reached the message: %v", runErr)
            }
        })
    }
}

func TestAmqpCheckCommand_AgainstTheLiveBroker(t *testing.T) {
    dsn := os.Getenv("AMQP_DSN")
    if "" == dsn {
        t.Skip("AMQP_DSN not set; skipping the live example:amqp:check test")
    }

    present := "zz_amqp_check_present_" + strconv.FormatInt(time.Now().UnixNano(), 10)
    setUp, dialErr := amqp091.Dial(dsn)
    if nil != dialErr {
        t.Fatalf("dial: %v", dialErr)
    }
    t.Cleanup(func() {
        _ = setUp.Close()
    })

    setUpChannel, channelErr := setUp.Channel()
    if nil != channelErr {
        t.Fatalf("channel: %v", channelErr)
    }
    if _, declareErr := setUpChannel.QueueDeclare(present, false, true, false, false, nil); nil != declareErr {
        t.Fatalf("declare: %v", declareErr)
    }
    if publishErr := setUpChannel.PublishWithContext(context.Background(), "", present, false, false, amqp091.Publishing{Body: []byte("probe")}); nil != publishErr {
        t.Fatalf("publish: %v", publishErr)
    }
    t.Cleanup(func() {
        _, _ = setUpChannel.QueueDelete(present, false, false, false)
    })

    provider := amqp.NewProvider("example", amqp.ProviderConfig{DialTimeout: melodybound.Of(5 * time.Second)})

    var output string
    var runErr error
    for attempt := 0; 20 > attempt; attempt++ {
        output, runErr = runAmqpCheck(t, NewAmqpCheckCommand(provider, dsn, []string{present}))
        if nil != runErr || true == strings.Contains(output, "queue "+present+" depth=1\n") {
            break
        }

        time.Sleep(100 * time.Millisecond)
    }
    if nil != runErr {
        t.Fatalf("expected the live check to pass, got %v", runErr)
    }

    for _, expected := range []string{"connected in", "RabbitMQ", "queue " + present + " depth=1\n", "queue " + present + ".dlq missing\n"} {
        if false == strings.Contains(output, expected) {
            t.Errorf("expected %q in the live report, got %q", expected, output)
        }
    }

    wrongPassword, parseErr := neturl.Parse(dsn)
    if nil != parseErr {
        t.Fatalf("parse: %v", parseErr)
    }
    wrongPassword.User = neturl.UserPassword(wrongPassword.User.Username(), "zz-wrong-password")

    _, refusedErr := runAmqpCheck(t, NewAmqpCheckCommand(provider, wrongPassword.String(), []string{present}))
    if nil == refusedErr || false == strings.Contains(refusedErr.Error(), amqpCheckMessageRefused) {
        t.Fatalf("expected the broker's 403 named, got %v", refusedErr)
    }

    missingVhost, _ := neturl.Parse(dsn)
    missingVhost.Path = "/zz_no_vhost_" + strconv.FormatInt(time.Now().UnixNano(), 10)
    _, vhostErr := runAmqpCheck(t, NewAmqpCheckCommand(provider, missingVhost.String(), []string{present}))
    if nil == vhostErr || false == strings.Contains(vhostErr.Error(), amqpCheckMessageVhost) {
        t.Fatalf("expected the missing vhost named apart from the credentials, got %v", vhostErr)
    }

    expiredContext, expire := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
    defer expire()
    expiredErr := NewAmqpCheckCommand(provider, dsn, []string{present}).Run(melodyruntime.WithContext(exampleTestRuntime(), expiredContext), &melodyclicontract.CommandContext{Writer: &bytes.Buffer{}})
    if nil == expiredErr || false == strings.Contains(expiredErr.Error(), amqpCheckMessageTimedOut) {
        t.Fatalf("expected a run past its deadline named as timed out, got %v", expiredErr)
    }
}

func TestAmqpCheckCommand_WithoutADsnSaysSoAndExitsZero(t *testing.T) {
    opened := false
    command := newAmqpCheckCommand("", []string{"welcome_email"}, func(melodycontainercontract.Runtime) (amqpBroker, error) {
        opened = true

        return nil, errors.New("unexpected dial")
    })

    output, runErr := runAmqpCheck(t, command)
    if nil != runErr {
        t.Fatalf("expected no broker to exit zero, got %v", runErr)
    }

    if true == opened {
        t.Errorf("expected no dial without a dsn")
    }

    if false == strings.Contains(output, "no AMQP_DSN") {
        t.Errorf("expected the report to say no dsn is configured, got %q", output)
    }
}

type stalledPassiveChannel struct {
    released chan struct{}
}

func (instance *stalledPassiveChannel) QueueDeclarePassive(name string, durable bool, autoDelete bool, exclusive bool, noWait bool, arguments amqp091.Table) (amqp091.Queue, error) {
    <-instance.released

    return amqp091.Queue{}, amqp091.ErrClosed
}

func (instance *stalledPassiveChannel) Close() error {
    return nil
}

func TestAmqpCheckCommand_AStalledBrokerEndsWithTheRuntimeAndWithinItsTimeout(t *testing.T) {
    for name, stallOpen := range map[string]bool{"a stalled passive declare": false, "a stalled channel open": true} {
        released := make(chan struct{})
        command := newAmqpCheckCommand("amqp://guest:guest@rabbitmq:5672/", []string{"welcome_email"}, func(melodycontainercontract.Runtime) (amqpBroker, error) {
            return newAmqpConnectionBroker(
                amqp091.Table{"product": "RabbitMQ", "version": "4.1.0"},
                func() (amqpPassiveChannel, error) {
                    if true == stallOpen {
                        <-released
                    }

                    return &stalledPassiveChannel{released: released}, nil
                },
                func(melodycontainercontract.Runtime) error {
                    return nil
                },
            ), nil
        })

        ctx, cancel := context.WithCancel(context.Background())
        time.AfterFunc(100*time.Millisecond, cancel)

        finished := make(chan error, 1)
        go func() {
            finished <- command.Run(melodyruntime.WithContext(exampleTestRuntime(), ctx), &melodyclicontract.CommandContext{Writer: &bytes.Buffer{}})
        }()

        select {
        case runErr := <-finished:
            if nil == runErr || false == errors.Is(runErr, context.Canceled) {
                t.Errorf("%s: expected the check ended by the cancelled runtime, got %v", name, runErr)
            }
        case <-time.After(3 * time.Second):
            t.Errorf("%s: expected the check to end with its runtime, it still waits on the broker", name)
        }

        close(released)
        cancel()
    }
}

func TestAmqpConnectionBroker_AStalledInspectionEndsAtItsTimeout(t *testing.T) {
    released := make(chan struct{})
    t.Cleanup(func() { close(released) })

    broker := newAmqpConnectionBroker(
        amqp091.Table{},
        func() (amqpPassiveChannel, error) {
            return &stalledPassiveChannel{released: released}, nil
        },
        func(melodycontainercontract.Runtime) error {
            return nil
        },
    )

    startedAt := time.Now()
    _, _, depthErr := broker.QueueDepth(exampleTestRuntime(), "welcome_email", 50*time.Millisecond)
    if false == errors.Is(depthErr, context.DeadlineExceeded) || time.Second < time.Since(startedAt) || false == strings.Contains(depthErr.Error(), "did not answer the queue inspection in time") {
        t.Fatalf("expected the inspection ended at its 50ms timeout, got %v after %s", depthErr, time.Since(startedAt))
    }

    if refusal := amqpCheckTimeout(99 * time.Millisecond); nil == refusal {
        t.Fatalf("expected a timeout under the minimum refused")
    }

    if refusal := amqpCheckTimeout(amqpCheckMinimumTimeout); nil != refusal {
        t.Fatalf("expected the minimum admitted, got %v", refusal)
    }
}
