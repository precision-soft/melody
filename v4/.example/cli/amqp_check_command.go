package cli

import (
    "context"
    "errors"
    "fmt"
    neturl "net/url"
    "strings"
    "time"

    amqp "github.com/precision-soft/melody/integrations/amqp/v4"
    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    amqp091 "github.com/rabbitmq/amqp091-go"
)

const AmqpCheckCommandName = "example:amqp:check"

const amqpCheckRedactedDsn = "(redacted)"

const (
    amqpCheckFlagTimeout = "timeout"

    amqpCheckDefaultTimeout = 5 * time.Second
    amqpCheckMinimumTimeout = 100 * time.Millisecond
)

type amqpBroker interface {
    Product() string
    Version() string
    QueueDepth(runtimeInstance melodycontainercontract.Runtime, queue string, timeout time.Duration) (int, bool, error)
    Close(runtimeInstance melodycontainercontract.Runtime) error
}

type amqpBrokerOpener func(runtimeInstance melodycontainercontract.Runtime) (amqpBroker, error)

type AmqpCheckCommand struct {
    dsn    string
    queues []string
    open   amqpBrokerOpener
}

func NewAmqpCheckCommand(provider *amqp.Provider, dsn string, queues []string) *AmqpCheckCommand {
    return newAmqpCheckCommand(dsn, queues, func(runtimeInstance melodycontainercontract.Runtime) (amqpBroker, error) {
        connection, openErr := provider.Open(runtimeInstance, dsn)
        if nil != openErr {
            return nil, openErr
        }

        return newAmqpConnectionBroker(
            connection.Raw().Properties,
            func() (amqpPassiveChannel, error) {
                channel, channelErr := connection.Raw().Channel()
                if nil != channelErr {
                    return nil, channelErr
                }

                return channel, nil
            },
            func(runtimeInstance melodycontainercontract.Runtime) error {
                return connection.CloseWithContext(runtimeInstance.Context())
            },
        ), nil
    })
}

func newAmqpCheckCommand(dsn string, queues []string, open amqpBrokerOpener) *AmqpCheckCommand {
    return &AmqpCheckCommand{
        dsn:    dsn,
        queues: append([]string{}, queues...),
        open:   open,
    }
}

func (instance *AmqpCheckCommand) Name() string {
    return AmqpCheckCommandName
}

func (instance *AmqpCheckCommand) Description() string {
    return "dials the amqp broker and reports its version and the depth of each queue and dead-letter queue; declares nothing"
}

func (instance *AmqpCheckCommand) Flags() []melodyclicontract.Flag {
    return []melodyclicontract.Flag{
        &melodyclicontract.DurationFlag{
            Name:             amqpCheckFlagTimeout,
            Usage:            "how long one queue inspection may wait for the broker, a go duration of at least 100ms",
            Value:            amqpCheckDefaultTimeout,
            Validator:        amqpCheckTimeout,
            ValidateDefaults: true,
        },
    }
}

func amqpCheckTimeout(timeout time.Duration) error {
    if amqpCheckMinimumTimeout > timeout {
        return exception.NewError(
            "amqp check: the timeout is shorter than the minimum",
            exceptioncontract.Context{"flag": amqpCheckFlagTimeout, "value": timeout.String(), "minimum": amqpCheckMinimumTimeout.String()},
            nil,
        )
    }

    return nil
}

func (instance *AmqpCheckCommand) Run(runtimeInstance melodycontainercontract.Runtime, commandContext *melodyclicontract.CommandContext) error {
    writer := commandContext.Writer

    if "" == instance.dsn {
        _, writeErr := fmt.Fprintln(writer, "amqp check: no AMQP_DSN is configured, the application runs without a broker")

        return writeErr
    }

    redactedDsn := redactAmqpDsn(instance.dsn)
    if _, writeErr := fmt.Fprintf(writer, "amqp check: dsn=%s\n", redactedDsn); nil != writeErr {
        return writeErr
    }

    /* a context built by hand rather than parsed carries no flag value, and reads the default */
    timeout := commandContext.Duration(amqpCheckFlagTimeout)
    if 0 >= timeout {
        timeout = amqpCheckDefaultTimeout
    }

    startedAt := time.Now()
    broker, openErr := instance.open(runtimeInstance)
    if nil != openErr {
        return exception.NewError(
            amqpOpenFailureMessage(runtimeInstance, instance.dsn, openErr),
            exceptioncontract.Context{"dsn": redactedDsn},
            openErr,
        )
    }
    defer func() {
        _ = broker.Close(runtimeInstance)
    }()

    if _, writeErr := fmt.Fprintf(writer, "amqp check: connected in %s to %s %s\n", time.Since(startedAt).Round(time.Millisecond), broker.Product(), broker.Version()); nil != writeErr {
        return writeErr
    }

    for _, queue := range instance.queues {
        for _, name := range []string{queue, queue + amqp.DefaultDeadLetterQueueSuffix} {
            depth, exists, depthErr := broker.QueueDepth(runtimeInstance, name, timeout)
            if nil != depthErr {
                return exception.NewError(
                    "amqp check: the queue could not be inspected",
                    exceptioncontract.Context{"dsn": redactedDsn, "queue": name},
                    depthErr,
                )
            }

            line := fmt.Sprintf("amqp check: queue %s missing\n", name)
            if true == exists {
                line = fmt.Sprintf("amqp check: queue %s depth=%d\n", name, depth)
            }

            if _, writeErr := fmt.Fprint(writer, line); nil != writeErr {
                return writeErr
            }
        }
    }

    return nil
}

func redactAmqpDsn(dsn string) string {
    parsed, parseErr := neturl.Parse(dsn)
    if nil != parseErr || "" == parsed.Scheme || "" == parsed.Host {
        return amqpCheckRedactedDsn
    }

    if nil == parsed.User {
        if true == strings.Contains(dsn, "@") {
            return amqpCheckRedactedDsn
        }

        return parsed.String()
    }

    parsed.User = neturl.User(parsed.User.Username())

    return parsed.String()
}

const (
    amqpCheckMessageCancelled   = "amqp check: the run was cancelled before the broker answered"
    amqpCheckMessageTimedOut    = "amqp check: the run timed out before the broker answered"
    amqpCheckMessageMalformed   = "amqp check: the dsn is malformed, nothing was dialled"
    amqpCheckMessageRefused     = "amqp check: the broker refused the credentials"
    amqpCheckMessageVhost       = "amqp check: the broker has no such vhost or refused this user access to it"
    amqpCheckMessageUnreachable = "amqp check: the broker could not be reached"
)

func amqpOpenFailureMessage(runtimeInstance melodycontainercontract.Runtime, dsn string, openErr error) string {
    if true == errors.Is(runtimeInstance.Context().Err(), context.DeadlineExceeded) || true == errors.Is(openErr, context.DeadlineExceeded) {
        return amqpCheckMessageTimedOut
    }

    if nil != runtimeInstance.Context().Err() || true == errors.Is(openErr, context.Canceled) {
        return amqpCheckMessageCancelled
    }

    if _, parseErr := amqp091.ParseURI(dsn); nil != parseErr {
        return amqpCheckMessageMalformed
    }

    /* the client answers a missing vhost and refused credentials with the same 403 code, told apart by its own sentinels */
    if true == errors.Is(openErr, amqp091.ErrVhost) {
        return amqpCheckMessageVhost
    }

    var amqpErr *amqp091.Error
    if true == errors.Is(openErr, amqp091.ErrCredentials) || (true == errors.As(openErr, &amqpErr) && amqp091.AccessRefused == amqpErr.Code) {
        return amqpCheckMessageRefused
    }

    return amqpCheckMessageUnreachable
}

type amqpPassiveChannel interface {
    QueueDeclarePassive(name string, durable bool, autoDelete bool, exclusive bool, noWait bool, arguments amqp091.Table) (amqp091.Queue, error)
    Close() error
}

type amqpConnectionBroker struct {
    properties  amqp091.Table
    openChannel func() (amqpPassiveChannel, error)
    close       func(runtimeInstance melodycontainercontract.Runtime) error
}

func newAmqpConnectionBroker(properties amqp091.Table, openChannel func() (amqpPassiveChannel, error), closeConnection func(runtimeInstance melodycontainercontract.Runtime) error) *amqpConnectionBroker {
    return &amqpConnectionBroker{
        properties:  properties,
        openChannel: openChannel,
        close:       closeConnection,
    }
}

func (instance *amqpConnectionBroker) Product() string {
    return amqpServerProperty(instance.properties, "product")
}

func (instance *amqpConnectionBroker) Version() string {
    return amqpServerProperty(instance.properties, "version")
}

type amqpQueueDepth struct {
    depth  int
    exists bool
    err    error
}

/* a channel of its own, since the broker closes the one a missing queue's passive declare ran on */
func (instance *amqpConnectionBroker) QueueDepth(runtimeInstance melodycontainercontract.Runtime, queue string, timeout time.Duration) (int, bool, error) {
    ctx, cancel := context.WithTimeout(runtimeInstance.Context(), timeout)
    defer cancel()

    answered := make(chan amqpQueueDepth, 1)
    go func() {
        answered <- instance.declarePassive(queue)
    }()

    select {
    case result := <-answered:
        return result.depth, result.exists, result.err
    case <-ctx.Done():
        return 0, false, exception.NewError(
            "amqp check: the broker did not answer the queue inspection in time",
            exceptioncontract.Context{"queue": queue, "flag": amqpCheckFlagTimeout, "timeout": timeout.String()},
            context.Cause(ctx),
        )
    }
}

func (instance *amqpConnectionBroker) declarePassive(queue string) amqpQueueDepth {
    channel, channelErr := instance.openChannel()
    if nil != channelErr {
        return amqpQueueDepth{err: channelErr}
    }
    defer func() {
        _ = channel.Close()
    }()

    declared, declareErr := channel.QueueDeclarePassive(queue, true, false, false, false, nil)
    if nil != declareErr {
        var amqpErr *amqp091.Error
        if true == errors.As(declareErr, &amqpErr) && amqp091.NotFound == amqpErr.Code {
            return amqpQueueDepth{}
        }

        return amqpQueueDepth{err: declareErr}
    }

    return amqpQueueDepth{depth: declared.Messages, exists: true}
}

func (instance *amqpConnectionBroker) Close(runtimeInstance melodycontainercontract.Runtime) error {
    return instance.close(runtimeInstance)
}

func amqpServerProperty(properties amqp091.Table, name string) string {
    value, isString := properties[name].(string)
    if false == isString || "" == value {
        return "-"
    }

    return value
}

var _ melodyclicontract.Command = (*AmqpCheckCommand)(nil)
