package amqp

import (
    "context"
    "errors"
    "fmt"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    amqp091 "github.com/rabbitmq/amqp091-go"
)

type replayFixture struct {
    transport       *Transport
    runtimeInstance containercontract.Runtime
    channel         *amqp091.Channel
    queue           string
    deadLetterQueue string
}

func newReplayFixture(t *testing.T) *replayFixture {
    t.Helper()

    dsn := amqpDsnOrSkip(t)

    return newReplayFixtureOver(t, dsn, FromDialer(func(context.Context) (*Connection, error) { return ownedDial(dsn) }), TransportConfig{})
}

func newReplayFixtureOver(t *testing.T, dsn string, source ConnectionSource, config TransportConfig) *replayFixture {
    t.Helper()

    connection, dialErr := amqp091.Dial(dsn)
    if nil != dialErr {
        t.Fatalf("dial: %v", dialErr)
    }

    t.Cleanup(func() {
        _ = connection.Close()
    })

    channel, channelErr := connection.Channel()
    if nil != channelErr {
        t.Fatalf("open channel: %v", channelErr)
    }

    queue := fmt.Sprintf("melody.amqp.v4.test.replay.%d", time.Now().UnixNano())
    if "" != config.Exchange {
        config.Exchange = queue + config.Exchange
    }

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.replay.message")

    transport := newTestTransport(queue, registry, source, config)

    t.Cleanup(func() {
        _ = transport.CloseWithContext(context.Background())
        _, _ = channel.QueueDelete(queue, false, false, false)
        _, _ = channel.QueueDelete(queue+DefaultDeadLetterQueueSuffix, false, false, false)
        _, _ = channel.QueueDelete(queue+DefaultDelaySuffix, false, false, false)
        for _, bucket := range transport.delayBuckets {
            _, _ = channel.QueueDelete(delayBucketQueueName(queue+DefaultDelaySuffix, bucket), false, false, false)
        }
        _ = channel.ExchangeDelete(queue+DefaultDeadLetterExchangeSuffix, false, false)
        if "" != config.Exchange {
            _ = channel.ExchangeDelete(config.Exchange, false, false)
        }
        _ = channel.Close()
    })

    if _, declareErr := channel.QueueDeclare(queue+DefaultDeadLetterQueueSuffix, true, false, false, false, nil); nil != declareErr {
        t.Fatalf("declare the dead-letter queue: %v", declareErr)
    }

    return &replayFixture{
        transport:       transport,
        runtimeInstance: runtime.NewRun(context.Background(), container.NewContainer(container.ContainerConfig{}).NewScope()),
        channel:         channel,
        queue:           queue,
        deadLetterQueue: queue + DefaultDeadLetterQueueSuffix,
    }
}

func (instance *replayFixture) deadLetter(t *testing.T, messageType string, body string, headers amqp091.Table) {
    t.Helper()

    table := amqp091.Table{HeaderMessageType: messageType, HeaderRedeliveryCount: int64(5), HeaderDeadLetterAttemptCount: int64(2)}
    for name, value := range headers {
        table[name] = value
    }

    if publishErr := instance.channel.PublishWithContext(context.Background(), "", instance.deadLetterQueue, false, false, amqp091.Publishing{ContentType: "application/json", MessageId: "message-" + body, Headers: table, Body: []byte(body)}); nil != publishErr {
        t.Fatalf("publish a dead letter: %v", publishErr)
    }

    instance.awaitDepth(t, instance.deadLetterQueue, -1)
}

/* a negative depth accepts any depth */
func (instance *replayFixture) awaitDepth(t *testing.T, queue string, depth int) int {
    t.Helper()

    deadline := time.Now().Add(3 * time.Second)
    for {
        inspected, inspectErr := instance.channel.QueueDeclarePassive(queue, true, false, false, false, nil)
        if nil != inspectErr {
            t.Fatalf("inspect %s: %v", queue, inspectErr)
        }

        if 0 > depth || depth == inspected.Messages || time.Now().After(deadline) {
            return inspected.Messages
        }

        time.Sleep(20 * time.Millisecond)
    }
}

func (instance *replayFixture) get(t *testing.T, queue string) amqp091.Delivery {
    t.Helper()

    delivery, found, getErr := instance.channel.Get(queue, true)
    if nil != getErr || false == found {
        t.Fatalf("expected a message in %s, got %v", queue, getErr)
    }

    return delivery
}

func TestTransport_ReplayDeadLetters_RepublishesWithTheAttemptCountersResetAndAcksAfterTheConfirm(t *testing.T) {
    fixture := newReplayFixture(t)

    fixture.deadLetter(t, "amqp.test.replay.message", `{"id":1}`, amqp091.Table{
        ApplicationHeaderPrefix + "request-id": "abc",
        HeaderDeath:                            []any{amqp091.Table{"count": int64(1)}},
        HeaderFirstDeathPrefix + "queue":       fixture.queue,
    })

    result, replayErr := fixture.transport.ReplayDeadLetters(fixture.runtimeInstance, ReplayDeadLettersOptions{})
    if nil != replayErr || (ReplayDeadLettersResult{Replayed: 1}) != result {
        t.Fatalf("expected one dead letter replayed and none remaining, got %+v %v", result, replayErr)
    }

    if 1 != fixture.awaitDepth(t, fixture.queue, 1) || 0 != fixture.awaitDepth(t, fixture.deadLetterQueue, 0) {
        t.Fatalf("expected the dead letter moved to the queue")
    }

    replayed := fixture.get(t, fixture.queue)
    if `{"id":1}` != string(replayed.Body) || "message-{\"id\":1}" != replayed.MessageId || "application/json" != replayed.ContentType {
        t.Fatalf("expected the body, the message id and the content type intact, got %+v", replayed)
    }

    if int64(0) != replayed.Headers[HeaderRedeliveryCount] || int64(0) != replayed.Headers[HeaderDeadLetterAttemptCount] {
        t.Fatalf("expected the counters reset, got %v", replayed.Headers)
    }

    if "amqp.test.replay.message" != replayed.Headers[HeaderMessageType] || "abc" != replayed.Headers[ApplicationHeaderPrefix+"request-id"] {
        t.Fatalf("expected the type and the application headers kept, got %v", replayed.Headers)
    }

    for name := range replayed.Headers {
        if HeaderDeath == name || true == strings.HasPrefix(name, HeaderFirstDeathPrefix) || true == strings.HasPrefix(name, HeaderLastDeathPrefix) {
            t.Fatalf("expected the death headers removed, got %v", replayed.Headers)
        }
    }
}

func TestTransport_ReplayDeadLetters_AFailedRepublishLeavesTheDeadLetterInItsQueue(t *testing.T) {
    fixture := newReplayFixture(t)

    fixture.deadLetter(t, "amqp.test.replay.message", `{"id":1}`, nil)
    fixture.deadLetter(t, "amqp.test.replay.message", `{"id":2}`, nil)

    fixture.transport.mutex.Lock()
    fixture.transport.wedged = true
    fixture.transport.mutex.Unlock()

    result, replayErr := fixture.transport.ReplayDeadLetters(fixture.runtimeInstance, ReplayDeadLettersOptions{})
    if nil == replayErr || 0 != result.Replayed || 2 != result.Remaining {
        t.Fatalf("expected the failed republish to end the run with both dead letters kept, got %+v %v", result, replayErr)
    }

    if 2 != fixture.awaitDepth(t, fixture.deadLetterQueue, 2) {
        t.Fatalf("expected both dead letters still in their queue")
    }
}

func TestTransport_ReplayDeadLetters_StopsAtTheDepthReadAtTheStart(t *testing.T) {
    fixture := newReplayFixture(t)

    for index := range 3 {
        fixture.deadLetter(t, "amqp.test.replay.message", fmt.Sprintf(`{"id":%d}`, index), nil)
    }

    moved := 0
    fixture.transport.deadLetterReplayed = func() {
        if 10 <= moved {
            return
        }

        moved++

        delivery, found, getErr := fixture.channel.Get(fixture.queue, true)
        if nil != getErr || false == found {
            return
        }

        _ = fixture.channel.PublishWithContext(context.Background(), "", fixture.deadLetterQueue, false, false, amqp091.Publishing{Headers: delivery.Headers, Body: delivery.Body})
        fixture.awaitDepth(t, fixture.deadLetterQueue, -1)
    }

    result, replayErr := fixture.transport.ReplayDeadLetters(fixture.runtimeInstance, ReplayDeadLettersOptions{Limit: bound.UnlimitedCount()})
    if nil != replayErr || 3 != result.Replayed {
        t.Fatalf("expected exactly the three dead letters of the start taken, got %+v %v", result, replayErr)
    }

    if 3 != fixture.awaitDepth(t, fixture.deadLetterQueue, 3) {
        t.Fatalf("expected the three that died again left in the queue")
    }
}

func TestTransport_ReplayDeadLetters_ADryRunPublishesNothingAndLeavesTheQueueAsItWas(t *testing.T) {
    fixture := newReplayFixture(t)

    for index := range 3 {
        fixture.deadLetter(t, "amqp.test.replay.message", fmt.Sprintf(`{"id":%d}`, index), nil)
    }

    result, replayErr := fixture.transport.ReplayDeadLetters(fixture.runtimeInstance, ReplayDeadLettersOptions{DryRun: true})
    if nil != replayErr || (ReplayDeadLettersResult{Replayed: 3, Remaining: 3}) != result {
        t.Fatalf("expected three counted and three remaining, got %+v %v", result, replayErr)
    }

    if 0 != fixture.awaitDepth(t, fixture.queue, 0) || 3 != fixture.awaitDepth(t, fixture.deadLetterQueue, 3) {
        t.Fatalf("expected nothing published and the queue as it was")
    }

    first := fixture.get(t, fixture.deadLetterQueue)
    if `{"id":0}` != string(first.Body) {
        t.Fatalf("expected the queue's order kept, got %s first", first.Body)
    }
}

func TestTransport_ReplayDeadLetters_SkipsTheTypesNotNamed(t *testing.T) {
    fixture := newReplayFixture(t)

    fixture.deadLetter(t, "amqp.test.replay.message", `{"id":1}`, nil)
    fixture.deadLetter(t, "amqp.test.replay.other", `{"id":2}`, nil)
    fixture.deadLetter(t, "amqp.test.replay.message", `{"id":3}`, nil)

    result, replayErr := fixture.transport.ReplayDeadLetters(fixture.runtimeInstance, ReplayDeadLettersOptions{MessageTypes: []string{"amqp.test.replay.message"}})
    if nil != replayErr || (ReplayDeadLettersResult{Replayed: 2, Skipped: 1, Remaining: 1}) != result {
        t.Fatalf("expected two replayed and one skipped, got %+v %v", result, replayErr)
    }

    if 2 != fixture.awaitDepth(t, fixture.queue, 2) {
        t.Fatalf("expected the two named dead letters in the queue")
    }

    if skipped := fixture.get(t, fixture.deadLetterQueue); "amqp.test.replay.other" != skipped.Headers[HeaderMessageType] {
        t.Fatalf("expected the other type left in the dead-letter queue, got %v", skipped.Headers)
    }
}

func TestTransport_ReplayDeadLetters_TheLimitBoundsTheRun(t *testing.T) {
    fixture := newReplayFixture(t)

    for index := range 3 {
        fixture.deadLetter(t, "amqp.test.replay.message", fmt.Sprintf(`{"id":%d}`, index), nil)
    }

    result, replayErr := fixture.transport.ReplayDeadLetters(fixture.runtimeInstance, ReplayDeadLettersOptions{Limit: bound.Of(2)})
    if nil != replayErr || (ReplayDeadLettersResult{Replayed: 2, Remaining: 1}) != result {
        t.Fatalf("expected two replayed and one remaining, got %+v %v", result, replayErr)
    }
}

func TestTransport_ReplayDeadLetters_IsRefusedOnATransportWithDeadLetteringDisabled(t *testing.T) {
    transport := newTestTransport("orders", NewMessageRegistry(), refusingSource(), TransportConfig{DeadLetterDisabled: true})

    _, replayErr := transport.ReplayDeadLetters(runtime.NewRun(context.Background(), container.NewContainer(container.ContainerConfig{}).NewScope()), ReplayDeadLettersOptions{})
    expectErrorNamingField(t, replayErr, "TransportConfig.DeadLetterDisabled")
}

func TestTransport_ReplayDeadLetters_RefusesALimitOutsideItsRuleAndANilRuntimeBeforeTheBroker(t *testing.T) {
    transport := newTestTransport("orders", NewMessageRegistry(), refusingSource(), TransportConfig{})

    _, limitErr := transport.ReplayDeadLetters(runtime.NewRun(context.Background(), container.NewContainer(container.ContainerConfig{}).NewScope()), ReplayDeadLettersOptions{Limit: bound.Of(0)})
    expectErrorNamingField(t, limitErr, "ReplayDeadLettersOptions.Limit")

    _, holdLimitErr := transport.ReplayDeadLetters(runtime.NewRun(context.Background(), container.NewContainer(container.ContainerConfig{}).NewScope()), ReplayDeadLettersOptions{HoldLimit: bound.Of(0)})
    expectErrorNamingField(t, holdLimitErr, "ReplayDeadLettersOptions.HoldLimit")

    if _, nilErr := transport.ReplayDeadLetters(nil, ReplayDeadLettersOptions{}); nil == nilErr || false == strings.Contains(nilErr.Error(), "the runtime is nil or carries no context") {
        t.Fatalf("expected a nil runtime refused, got %v", nilErr)
    }
}

func TestTransport_ReplayDeadLetters_AnUnreachableBrokerIsAnInfrastructureFailure(t *testing.T) {
    transport := newTestTransport("orders", NewMessageRegistry(), refusingSource(), TransportConfig{})

    _, replayErr := transport.ReplayDeadLetters(runtime.NewRun(context.Background(), container.NewContainer(container.ContainerConfig{}).NewScope()), ReplayDeadLettersOptions{})
    if nil == replayErr || false == exception.IsInfrastructureFailure(replayErr) {
        t.Fatalf("expected an unreachable broker marked an infrastructure failure, got %v", replayErr)
    }
}

func TestTransport_ReplayDeadLetters_RepublishesToItsOwnQueueAloneOnAnExchangeSharedWithAnotherQueue(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    fixture := newReplayFixtureOver(t, dsn, FromDialer(func(context.Context) (*Connection, error) { return ownedDial(dsn) }), TransportConfig{Exchange: ".exchange", RoutingKey: "orders"})

    if declareErr := fixture.channel.ExchangeDeclare(fixture.transport.exchange, DefaultExchangeKind, true, false, false, false, nil); nil != declareErr {
        t.Fatalf("declare the exchange: %v", declareErr)
    }

    otherQueue := fixture.queue + ".other"
    t.Cleanup(func() {
        _, _ = fixture.channel.QueueDelete(otherQueue, false, false, false)
    })

    if _, declareErr := fixture.channel.QueueDeclare(otherQueue, true, false, false, false, nil); nil != declareErr {
        t.Fatalf("declare the other queue: %v", declareErr)
    }

    if bindErr := fixture.channel.QueueBind(otherQueue, "orders", fixture.transport.exchange, false, nil); nil != bindErr {
        t.Fatalf("bind the other queue: %v", bindErr)
    }

    fixture.deadLetter(t, "amqp.test.replay.message", `{"id":1}`, nil)
    fixture.deadLetter(t, "amqp.test.replay.message", `{"id":2}`, nil)

    result, replayErr := fixture.transport.ReplayDeadLetters(fixture.runtimeInstance, ReplayDeadLettersOptions{})
    if nil != replayErr || 2 != result.Replayed {
        t.Fatalf("expected two dead letters replayed, got %+v %v", result, replayErr)
    }

    if 2 != fixture.awaitDepth(t, fixture.queue, 2) {
        t.Fatalf("expected both dead letters in the transport's queue")
    }

    time.Sleep(200 * time.Millisecond)

    if 0 != fixture.awaitDepth(t, otherQueue, 0) {
        t.Fatalf("expected the other queue bound to the exchange to receive nothing")
    }
}

func TestTransport_ReplayDeadLetters_KeepsTheReplyToThePriorityAndTheAppId(t *testing.T) {
    fixture := newReplayFixture(t)

    if publishErr := fixture.channel.PublishWithContext(context.Background(), "", fixture.deadLetterQueue, false, false, amqp091.Publishing{
        Headers:       amqp091.Table{HeaderMessageType: "amqp.test.replay.message"},
        ReplyTo:       "reply.queue",
        Priority:      7,
        AppId:         "billing",
        CorrelationId: "correlation",
        Body:          []byte(`{"id":1}`),
    }); nil != publishErr {
        t.Fatalf("publish a dead letter: %v", publishErr)
    }

    fixture.awaitDepth(t, fixture.deadLetterQueue, 1)

    if _, replayErr := fixture.transport.ReplayDeadLetters(fixture.runtimeInstance, ReplayDeadLettersOptions{}); nil != replayErr {
        t.Fatalf("replay: %v", replayErr)
    }

    fixture.awaitDepth(t, fixture.queue, 1)

    replayed := fixture.get(t, fixture.queue)
    if "reply.queue" != replayed.ReplyTo || 7 != replayed.Priority || "billing" != replayed.AppId || "correlation" != replayed.CorrelationId {
        t.Fatalf("expected the reply-to, the priority, the app id and the correlation id kept, got %+v", replayed)
    }
}

func TestTransport_ReplayDeadLetters_TheLimitCountsTheReplayedOnly(t *testing.T) {
    fixture := newReplayFixture(t)

    fixture.deadLetter(t, "amqp.test.replay.other", `{"id":1}`, nil)
    fixture.deadLetter(t, "amqp.test.replay.other", `{"id":2}`, nil)
    fixture.deadLetter(t, "amqp.test.replay.message", `{"id":3}`, nil)
    fixture.deadLetter(t, "amqp.test.replay.message", `{"id":4}`, nil)

    result, replayErr := fixture.transport.ReplayDeadLetters(fixture.runtimeInstance, ReplayDeadLettersOptions{Limit: bound.Of(1), MessageTypes: []string{"amqp.test.replay.message"}})
    if nil != replayErr || (ReplayDeadLettersResult{Replayed: 1, Skipped: 2, Remaining: 3}) != result {
        t.Fatalf("expected one replayed past two skipped, got %+v %v", result, replayErr)
    }
}

func TestTransport_ReplayDeadLetters_AnInterruptDuringTheRepublishLeavesTheMessageInOneQueue(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)
    fixture := newReplayFixtureOver(t, dsn, borrowedSource(connection), TransportConfig{CallTimeout: bound.Of(5 * time.Second)})
    defer gated.ReleaseReplies()

    fixture.deadLetter(t, "amqp.test.replay.message", `{"id":1}`, nil)
    fixture.deadLetter(t, "amqp.test.replay.message", `{"id":2}`, nil)

    runContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    fixture.transport.deadLetterRepublishing = func() {
        gated.HoldReplies()

        go func() {
            time.Sleep(150 * time.Millisecond)
            cancel()
            time.Sleep(150 * time.Millisecond)
            gated.ReleaseReplies()
        }()
    }

    result, replayErr := fixture.transport.ReplayDeadLetters(runtime.WithContext(fixture.runtimeInstance, runContext), ReplayDeadLettersOptions{})
    if false == exception.ChainIs(replayErr, context.Canceled) || 1 != result.Replayed {
        t.Fatalf("expected the dead letter in hand replayed and the run ended by the interrupt, got %+v %v", result, replayErr)
    }

    if 1 != fixture.awaitDepth(t, fixture.queue, 1) || 1 != fixture.awaitDepth(t, fixture.deadLetterQueue, 1) {
        t.Fatalf("expected the replayed one in the queue alone and the other left dead")
    }
}

func TestTransport_ReplayDeadLetters_AFailedAckAfterTheConfirmedRepublishCountsTheMessageReplayedAndRemaining(t *testing.T) {
    fixture := newReplayFixture(t)

    fixture.deadLetter(t, "amqp.test.replay.message", `{"id":1}`, nil)
    fixture.deadLetter(t, "amqp.test.replay.message", `{"id":2}`, nil)

    ackRefused := errors.New("ack refused")
    fixture.transport.deadLetterAcking = func() error {
        return ackRefused
    }

    result, replayErr := fixture.transport.ReplayDeadLetters(fixture.runtimeInstance, ReplayDeadLettersOptions{})
    if false == exception.ChainIs(replayErr, ackRefused) || (ReplayDeadLettersResult{Replayed: 1, Remaining: 2}) != result {
        t.Fatalf("expected the republished one counted replayed and remaining, got %+v %v", result, replayErr)
    }

    if 1 != fixture.awaitDepth(t, fixture.queue, 1) || 2 != fixture.awaitDepth(t, fixture.deadLetterQueue, 2) {
        t.Fatalf("expected the republished one in the queue and both still dead")
    }
}

func TestTransport_ReplayDeadLetters_TheHoldLimitBoundsWhatAFilteredRunAndADryRunTake(t *testing.T) {
    fixture := newReplayFixture(t)

    for index := range 4 {
        fixture.deadLetter(t, "amqp.test.replay.other", fmt.Sprintf(`{"id":%d}`, index), nil)
    }

    fixture.deadLetter(t, "amqp.test.replay.message", `{"id":4}`, nil)

    filtered, filteredErr := fixture.transport.ReplayDeadLetters(fixture.runtimeInstance, ReplayDeadLettersOptions{HoldLimit: bound.Of(2), MessageTypes: []string{"amqp.test.replay.message"}})
    if nil != filteredErr || (ReplayDeadLettersResult{Skipped: 2, Remaining: 5}) != filtered {
        t.Fatalf("expected the run ended after two held, got %+v %v", filtered, filteredErr)
    }

    dryRun, dryRunErr := fixture.transport.ReplayDeadLetters(fixture.runtimeInstance, ReplayDeadLettersOptions{HoldLimit: bound.Of(3), Limit: bound.UnlimitedCount(), DryRun: true})
    if nil != dryRunErr || (ReplayDeadLettersResult{Replayed: 3, Remaining: 5}) != dryRun {
        t.Fatalf("expected the dry run ended after three held, got %+v %v", dryRun, dryRunErr)
    }

    if 0 != fixture.awaitDepth(t, fixture.queue, 0) || 5 != fixture.awaitDepth(t, fixture.deadLetterQueue, 5) {
        t.Fatalf("expected nothing replayed and every dead letter left queued")
    }

    if first := fixture.get(t, fixture.deadLetterQueue); `{"id":0}` != string(first.Body) {
        t.Fatalf("expected the queue's order kept, got %s first", first.Body)
    }
}

func TestTransport_ReplayDeadLetters_ABrokerThatStopsAnsweringEndsTheRunWithinTheCallTimeout(t *testing.T) {
    for _, scenario := range []string{"channel open", "get"} {
        dsn := amqpDsnOrSkip(t)
        connection, gated := dialGated(t, dsn)
        fixture := newReplayFixtureOver(t, dsn, borrowedSource(connection), TransportConfig{CallTimeout: bound.Of(time.Second)})

        fixture.deadLetter(t, "amqp.test.replay.message", `{"id":1}`, nil)
        fixture.deadLetter(t, "amqp.test.replay.message", `{"id":2}`, nil)

        silence := func() {
            gated.HoldReplies()
            time.AfterFunc(5*time.Second, gated.ReleaseReplies)
        }

        if "channel open" == scenario {
            silence()
        } else {
            fixture.transport.deadLetterReplayed = func() {
                fixture.transport.deadLetterReplayed = nil
                silence()
            }
        }

        started := time.Now()
        _, replayErr := fixture.transport.ReplayDeadLetters(fixture.runtimeInstance, ReplayDeadLettersOptions{})
        elapsed := time.Since(started)
        gated.ReleaseReplies()

        if 3*time.Second < elapsed {
            t.Fatalf("%s: expected the run ended within the call timeout, it ran %s", scenario, elapsed)
        }

        if false == exception.ChainIs(replayErr, errReplayCallTimedOut) || false == exception.IsInfrastructureFailure(replayErr) || scenario != exception.LogContext(replayErr, exception.LogContextOptions{})["call"] {
            t.Fatalf("%s: expected the unanswered call named and marked, got %v", scenario, replayErr)
        }
    }
}

func TestDeadLetterReplay_TheMessageTypeFilterReadsAByteArrayHeaderAsConsumeDoes(t *testing.T) {
    replay := &deadLetterReplay{options: ReplayDeadLettersOptions{MessageTypes: []string{"order.placed"}}}

    for name, testCase := range map[string]struct {
        header   any
        expected bool
    }{
        "a long string": {header: "order.placed", expected: true},
        "a byte array":  {header: []byte("order.placed"), expected: true},
        "another type":  {header: []byte("order.cancelled"), expected: false},
        "a number":      {header: int32(7), expected: false},
    } {
        if testCase.expected != replay.selected(amqp091.Delivery{Headers: amqp091.Table{HeaderMessageType: testCase.header}}) {
            t.Fatalf("%s: expected selected %v", name, testCase.expected)
        }
    }
}

type uncomparableCause []string

func (instance uncomparableCause) Error() string {
    return "cause " + strings.Join(instance, ",")
}

func TestCallWithinContext_MarksAnAnswerItsContextEndedWithoutComparingTheCause(t *testing.T) {
    ctx, cancel := context.WithCancelCause(context.Background())
    release := make(chan struct{})
    defer close(release)

    go func() {
        time.Sleep(20 * time.Millisecond)
        cancel(uncomparableCause{"first", "second"})
    }()

    _, timedOut, callErr := callWithinContext(ctx, time.Minute, func() (int, error) {
        <-release
        return 0, nil
    }, nil)

    var contextEnded *callContextEndedError
    if true == timedOut || false == errors.As(callErr, &contextEnded) || "cause first,second" != callErr.Error() {
        t.Fatalf("expected the answer marked as its context's end carrying the cause, got %v (timed out %v)", callErr, timedOut)
    }
}

func TestReplayedPublishing_DropsTheSenderSelectedDistributionHeaders(t *testing.T) {
    publishing := replayedPublishing(amqp091.Delivery{Headers: amqp091.Table{"CC": []any{"other-queue"}, "BCC": []any{"hidden-queue"}, "x-trace": "kept"}})

    if _, hasCc := publishing.Headers["CC"]; true == hasCc {
        t.Fatalf("expected the CC header dropped, got %v", publishing.Headers)
    }

    if _, hasBcc := publishing.Headers["BCC"]; true == hasBcc || "kept" != publishing.Headers["x-trace"] {
        t.Fatalf("expected the BCC header dropped and the others kept, got %v", publishing.Headers)
    }
}

func TestReplayedPublishing_DropsTheOutageRetryState(t *testing.T) {
    publishing := replayedPublishing(amqp091.Delivery{Headers: amqp091.Table{HeaderOutageRetryCount: int64(63), HeaderOutageRetrySince: int64(1), "x-trace": "kept"}})

    _, hasCount := publishing.Headers[HeaderOutageRetryCount]
    _, hasSince := publishing.Headers[HeaderOutageRetrySince]
    if true == hasCount || true == hasSince || "kept" != publishing.Headers["x-trace"] {
        t.Fatalf("expected the outage headers dropped and the others kept, got %v", publishing.Headers)
    }
}
