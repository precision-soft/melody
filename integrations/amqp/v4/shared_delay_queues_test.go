package amqp

import (
    "context"
    "errors"
    "strconv"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/exception"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
    amqp091 "github.com/rabbitmq/amqp091-go"
)

func TestTransport_DelayTargetNamesItsOwnQueuesUnlessTheyAreShared(t *testing.T) {
    own := newTestTransport("orders", NewMessageRegistry(), refusingSource(), TransportConfig{})
    shared := newTestTransport("orders", NewMessageRegistry(), refusingSource(), TransportConfig{SharedDelayQueues: "shop.delay"})
    longer := newTestTransport("orders", NewMessageRegistry(), refusingSource(), TransportConfig{SharedDelayQueues: "shop.delay", DelayBuckets: []time.Duration{time.Hour}})

    for name, testCase := range map[string]struct {
        transport  *Transport
        delay      time.Duration
        exchange   string
        routingKey string
        expiration string
    }{
        "own, below the smallest bucket":             {own, 1500 * time.Millisecond, "", "orders.delay", "1500"},
        "own, in a bucket":                           {own, 90 * time.Second, "", "orders.delay.60000ms", ""},
        "shared, below the smallest bucket":          {shared, 1500 * time.Millisecond, "shop.delay.below-5000ms", "orders", "1500"},
        "shared, in a bucket":                        {shared, 90 * time.Second, "shop.delay.60000ms", "orders", ""},
        "shared, below a longer list's first bucket": {longer, 90 * time.Second, "shop.delay.below-3600000ms", "orders", "90000"},
    } {
        t.Run(name, func(t *testing.T) {
            exchange, routingKey, expiration := testCase.transport.delayTarget(testCase.delay)
            if testCase.exchange != exchange || testCase.routingKey != routingKey || testCase.expiration != expiration {
                t.Fatalf("expected %q %q %q, got %q %q %q", testCase.exchange, testCase.routingKey, testCase.expiration, exchange, routingKey, expiration)
            }
        })
    }
}

func TestNewTransport_RefusesSharedDelayQueuesThatTakeANameOfTheTransport(t *testing.T) {
    expectPanicNamingField(t, "TransportConfig.QueueSuffixes.Delay", func() {
        newTestTransport("orders", NewMessageRegistry(), refusingSource(), TransportConfig{SharedDelayQueues: "shop.delay", QueueSuffixes: QueueSuffixConfig{Delay: ".later"}})
    })

    for name, testCase := range map[string]struct {
        queue  string
        config TransportConfig
    }{
        "its own delay queues":     {"orders", TransportConfig{SharedDelayQueues: "orders.delay"}},
        "its queue":                {"shop.delay.5000ms", TransportConfig{SharedDelayQueues: "shop.delay"}},
        "its dead-letter queue":    {"orders", TransportConfig{SharedDelayQueues: "orders.dead", QueueSuffixes: QueueSuffixConfig{DeadLetterQueue: ".dead.below-5000ms"}}},
        "its dead-letter exchange": {"orders", TransportConfig{SharedDelayQueues: "orders.dead", QueueSuffixes: QueueSuffixConfig{DeadLetterExchange: ".dead.60000ms"}}},
        "its exchange":             {"orders", TransportConfig{SharedDelayQueues: "shop", Exchange: "shop.3600000ms"}},
    } {
        t.Run(name, func(t *testing.T) {
            expectPanicNamingField(t, "TransportConfig.SharedDelayQueues", func() {
                newTestTransport(testCase.queue, NewMessageRegistry(), refusingSource(), testCase.config)
            })
        })
    }

    newTestTransport("orders", NewMessageRegistry(), refusingSource(), TransportConfig{SharedDelayQueues: "shop", Exchange: "shop.3600000ms", DelayBuckets: []time.Duration{time.Second}})
}

func sharedDelayTestName() string {
    return "melody.amqp.v4.test.shared-delay." + strconv.FormatInt(time.Now().UnixNano(), 10)
}

/* deleteSharedDelayTestTopology deletes the queues and the exchanges of the names; the broker answers success for one that does not exist */
func deleteSharedDelayTestTopology(t *testing.T, connection *amqp091.Connection, names ...string) {
    t.Helper()

    for _, name := range names {
        deleteQueue(t, connection, name)
        deleteTestExchange(t, connection, name)
    }
}

func newSharedDelayTestTransport(t *testing.T, connection *amqp091.Connection, queueName string, config TransportConfig) *Transport {
    t.Helper()

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.delay.shared")

    transport := newTestTransport(queueName, registry, borrowedSource(connection), config)
    t.Cleanup(func() {
        _ = transport.CloseWithContext(context.Background())
        deleteSharedDelayTestTopology(t, connection, queueName, queueName+DefaultDeadLetterQueueSuffix, queueName+DefaultDeadLetterExchangeSuffix)
    })

    return transport
}

func sendAndReceiveOne(t *testing.T, transport *Transport, id int) (<-chan messagebuscontract.Envelope, messagebuscontract.Envelope) {
    t.Helper()

    runtimeInstance := newReconnectRuntime(t.Context())
    if sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: id, Name: "shared"}, nil)); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    subscriptionInstance, receiveErr := transport.Receive(runtimeInstance)
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    return subscriptionInstance.Envelopes(), receiveWithin(t, subscriptionInstance.Envelopes(), 10*time.Second)
}

func delayedRetry(envelopeInstance messagebuscontract.Envelope, delay time.Duration) messagebuscontract.Envelope {
    return envelopeInstance.WithStamps([]messagebuscontract.Stamp{melodymessagebus.RedeliveryStamp{Count: 1}, melodymessagebus.DelayStamp{Delay: delay}})
}

func TestTransport_SharedDelayQueuesReturnEachMessageToTheQueueItLeft(t *testing.T) {
    connection := openHeadersTestConnection(t)
    name := sharedDelayTestName()
    set := name + ".set"
    t.Cleanup(func() {
        deleteSharedDelayTestTopology(t, connection, set+".below-1000ms", set+".1000ms", set+".2000ms", set+".3000ms")
    })

    orders := newSharedDelayTestTransport(t, connection, name+".orders", TransportConfig{SharedDelayQueues: set, DelayBuckets: []time.Duration{time.Second, 2 * time.Second}})
    invoices := newSharedDelayTestTransport(t, connection, name+".invoices", TransportConfig{SharedDelayQueues: set, DelayBuckets: []time.Duration{time.Second, 3 * time.Second}})

    ordersQueue, order := sendAndReceiveOne(t, orders, 1)
    invoicesQueue, invoice := sendAndReceiveOne(t, invoices, 2)

    runtimeInstance := newReconnectRuntime(t.Context())

    for _, delay := range []time.Duration{500 * time.Millisecond, 1200 * time.Millisecond} {
        startedAt := time.Now()
        if nackErr := orders.Nack(runtimeInstance, delayedRetry(order, delay), messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
            t.Fatalf("nack the order: %v", nackErr)
        }
        if nackErr := invoices.Nack(runtimeInstance, delayedRetry(invoice, delay), messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
            t.Fatalf("nack the invoice: %v", nackErr)
        }

        order = receiveWithin(t, ordersQueue, 10*time.Second)
        invoice = receiveWithin(t, invoicesQueue, 10*time.Second)

        if elapsed := time.Since(startedAt); min(delay, time.Second)-100*time.Millisecond > elapsed {
            t.Fatalf("expected the messages after their tier of a %s delay, got them after %s", delay, elapsed)
        }

        if 1 != order.Message().(testMessage).Id || 2 != invoice.Message().(testMessage).Id {
            t.Fatalf("expected each message back on its own queue, got %+v and %+v", order.Message(), invoice.Message())
        }

        if 1 != melodymessagebus.RedeliveryCount(order) || 1 != melodymessagebus.RedeliveryCount(invoice) {
            t.Fatalf("expected the redelivery counts kept, got %d and %d", melodymessagebus.RedeliveryCount(order), melodymessagebus.RedeliveryCount(invoice))
        }
    }

    if nackErr := orders.Nack(runtimeInstance, order, messagebuscontract.NackOptions{}); nil != nackErr {
        t.Fatalf("reject the order: %v", nackErr)
    }
    if false == drainedToDeadLetter(t, connection, name+".orders.dlq", 5*time.Second) {
        t.Fatal("expected a message back from a shared tier to be dead-lettered on its own queue")
    }

    if ackErr := invoices.Ack(runtimeInstance, invoice); nil != ackErr {
        t.Fatalf("ack the invoice: %v", ackErr)
    }

    for _, own := range []string{name + ".orders.delay", name + ".orders.delay.1000ms", name + ".invoices.delay"} {
        if true == queueExists(t, connection, own) {
            t.Fatalf("expected no delay queue %q of the transport's own", own)
        }
    }
}

func TestTransport_AMessageWaitingInTheOwnDelayQueueReturnsAfterTheMoveToSharedOnes(t *testing.T) {
    connection := openHeadersTestConnection(t)
    name := sharedDelayTestName()
    set := name + ".set"
    t.Cleanup(func() {
        deleteSharedDelayTestTopology(t, connection, set+".below-1000ms", set+".1000ms", name+".delay", name+".delay.1000ms")
    })

    buckets := []time.Duration{time.Second}
    before := newSharedDelayTestTransport(t, connection, name, TransportConfig{DelayBuckets: buckets})
    _, waiting := sendAndReceiveOne(t, before, 1)
    if nackErr := before.Nack(newReconnectRuntime(t.Context()), delayedRetry(waiting, time.Second), messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
        t.Fatalf("nack: %v", nackErr)
    }
    if closeErr := before.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    after := newSharedDelayTestTransport(t, connection, name, TransportConfig{SharedDelayQueues: set, DelayBuckets: buckets})
    subscriptionInstance, receiveErr := after.Receive(newReconnectRuntime(t.Context()))
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    returned := receiveWithin(t, subscriptionInstance.Envelopes(), 10*time.Second)
    if 1 != returned.Message().(testMessage).Id || 1 != melodymessagebus.RedeliveryCount(returned) {
        t.Fatalf("expected the waiting message with its count, got %+v", returned.Message())
    }
    if ackErr := after.Ack(newReconnectRuntime(t.Context()), returned); nil != ackErr {
        t.Fatalf("ack: %v", ackErr)
    }
}

func TestTransport_ADelayOntoADeletedSharedQueueIsReturnedAndDeadLettered(t *testing.T) {
    connection := openHeadersTestConnection(t)
    name := sharedDelayTestName()
    set := name + ".set"
    t.Cleanup(func() {
        deleteSharedDelayTestTopology(t, connection, set+".below-1000ms", set+".1000ms")
    })

    transport := newSharedDelayTestTransport(t, connection, name, TransportConfig{SharedDelayQueues: set, DelayBuckets: []time.Duration{time.Second}})
    _, received := sendAndReceiveOne(t, transport, 1)
    deleteQueue(t, connection, set+".1000ms")

    nackErr := transport.Nack(newReconnectRuntime(t.Context()), delayedRetry(received, time.Second), messagebuscontract.NackOptions{Requeue: true})
    if false == exception.ChainIs(nackErr, errBrokerVerdict) {
        t.Fatalf("expected the unroutable publish reported, got %v", nackErr)
    }
    if false == drainedToDeadLetter(t, connection, name+".dlq", 5*time.Second) {
        t.Fatal("expected the message kept in the dead-letter queue")
    }
}

func TestTransport_ASharedDelayQueueHeldWithOtherArgumentsIsRefusedNamingTheField(t *testing.T) {
    connection := openHeadersTestConnection(t)
    name := sharedDelayTestName()
    set := name + ".set"
    t.Cleanup(func() {
        deleteSharedDelayTestTopology(t, connection, set+".below-1000ms", set+".1000ms")
    })

    channel, channelErr := connection.Channel()
    if nil != channelErr {
        t.Fatalf("channel: %v", channelErr)
    }
    defer channel.Close()
    if _, declareErr := channel.QueueDeclare(set+".1000ms", true, false, false, false, nil); nil != declareErr {
        t.Fatalf("declare: %v", declareErr)
    }

    transport := newSharedDelayTestTransport(t, connection, name, TransportConfig{SharedDelayQueues: set, DelayBuckets: []time.Duration{time.Second}})
    sendErr := transport.Send(newReconnectRuntime(t.Context()), melodymessagebus.NewEnvelope(testMessage{Id: 1, Name: "shared"}, nil))

    var brokerErr *amqp091.Error
    if false == errors.As(sendErr, &brokerErr) || amqp091.PreconditionFailed != brokerErr.Code {
        t.Fatalf("expected the broker's refusal, got %v", sendErr)
    }
    expectErrorNamingField(t, sendErr, "TransportConfig.SharedDelayQueues")
}
