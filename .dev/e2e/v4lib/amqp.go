package main

import (
    "context"
    "strconv"
    "sync"
    "time"

    amqp "github.com/precision-soft/melody/integrations/amqp/v4"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
    amqp091 "github.com/rabbitmq/amqp091-go"
)

type amqpOrder struct {
    Id   int    `json:"id"`
    Name string `json:"name"`
}

const amqpRedeliveryDelay = 2 * time.Second

func runAmqpCheck(dsn string) {
    runtimeInstance := newRuntime()

    registry := amqp.NewMessageRegistry()
    amqp.RegisterMessage[amqpOrder](registry, "amqp.e2e.v4.order")

    provider := amqp.NewProvider("melody-e2e-v4", amqp.ProviderConfig{})
    queueName := "melody-e2e-v4-" + strconv.FormatInt(time.Now().UnixNano(), 10)
    transport := provider.NewTransport(queueName, registry, amqp.FromDialer(provider.Dialer(dsn)), amqp.TransportConfig{DelayBuckets: []time.Duration{amqpRedeliveryDelay}})

    teardown := amqpProbeTeardown(dsn, transport, []string{queueName, queueName + ".delay", queueName + ".delay." + strconv.FormatInt(amqpRedeliveryDelay.Milliseconds(), 10) + "ms", queueName + ".dlq"}, []string{queueName + ".dlx"})
    defer teardown()

    sent := map[int]string{1: "widget", 2: "gadget"}
    for id, name := range sent {
        envelope := melodymessagebus.NewEnvelope(amqpOrder{Id: id, Name: name}, []messagebuscontract.Stamp{melodymessagebus.MessageIdStamp{MessageId: "order-" + strconv.Itoa(id)}})
        if sendErr := transport.Send(runtimeInstance, envelope); nil != sendErr {
            teardown()
            fail("v4 amqp: send order-%d: %v", id, sendErr)
        }
    }
    pass("v4 amqp published 2 orders to %q under stable message ids", queueName)

    subscription, receiveErr := transport.Receive(runtimeInstance)
    if nil != receiveErr {
        teardown()
        fail("v4 amqp: receive: %v", receiveErr)
    }

    received := map[int]string{}
    ids := map[int]string{}
    for len(received) < len(sent) {
        envelope := receiveAmqpOrder(subscription, 15*time.Second, "the published orders", teardown)
        order := envelope.Message().(amqpOrder)
        received[order.Id] = order.Name
        ids[order.Id], _ = melodymessagebus.MessageId(envelope)

        if ackErr := transport.Ack(runtimeInstance, envelope); nil != ackErr {
            teardown()
            fail("v4 amqp: ack order-%d: %v", order.Id, ackErr)
        }
    }
    for id, name := range sent {
        if received[id] != name || "order-"+strconv.Itoa(id) != ids[id] {
            teardown()
            fail("v4 amqp: order-%d came back as %q under id %q", id, received[id], ids[id])
        }
    }
    pass("v4 amqp consumed and acked 2 orders; payloads and message ids round-tripped %v", ids)

    if sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(amqpOrder{Id: 3, Name: "retried"}, []messagebuscontract.Stamp{melodymessagebus.MessageIdStamp{MessageId: "order-3"}})); nil != sendErr {
        teardown()
        fail("v4 amqp redelivery: send: %v", sendErr)
    }

    first := receiveAmqpOrder(subscription, 15*time.Second, "the first delivery", teardown)
    requeuedAt := time.Now()
    retried := first.WithStamps([]messagebuscontract.Stamp{melodymessagebus.RedeliveryStamp{Count: 1}, melodymessagebus.DelayStamp{Delay: amqpRedeliveryDelay}})
    if nackErr := transport.Nack(runtimeInstance, retried, messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
        teardown()
        fail("v4 amqp redelivery: requeue with a delay: %v", nackErr)
    }

    select {
    case early := <-subscription.Envelopes():
        teardown()
        fail("v4 amqp redelivery: the requeued delivery came back after %s, before the %s delay: %v", time.Since(requeuedAt), amqpRedeliveryDelay, early.Message())
    case <-time.After(amqpRedeliveryDelay - 500*time.Millisecond):
    }

    second := receiveAmqpOrder(subscription, 15*time.Second, "the delayed redelivery", teardown)
    if messageId, _ := melodymessagebus.MessageId(second); 1 != melodymessagebus.RedeliveryCount(second) || "order-3" != messageId {
        teardown()
        fail("v4 amqp redelivery: the redelivery carries count %d under id %q, wanted 1 under order-3", melodymessagebus.RedeliveryCount(second), messageId)
    }
    pass("v4 amqp: a delivery requeued with a %s delay came back after %s, not before, with redelivery count 1 and its message id", amqpRedeliveryDelay, time.Since(requeuedAt).Round(10*time.Millisecond))

    if nackErr := transport.Nack(runtimeInstance, second, messagebuscontract.NackOptions{}); nil != nackErr {
        teardown()
        fail("v4 amqp redelivery: refuse without requeue: %v", nackErr)
    }

    deadLetterDepth, mainDepth := amqpQueueDepths(dsn, queueName, transport, teardown)
    if 1 != deadLetterDepth || 0 != mainDepth {
        teardown()
        fail("v4 amqp redelivery: read %d messages in %s.dlq and %d in the main queue out of band, wanted the refused one and none", deadLetterDepth, queueName, mainDepth)
    }
    pass("v4 amqp: refused without requeue, the delivery is the one message of %s.dlq and the main queue is empty, both read out of band", queueName)

    replayAmqpDeadLetter(runtimeInstance, provider, dsn, queueName, registry, teardown)
}

func replayAmqpDeadLetter(runtimeInstance containercontract.Runtime, provider *amqp.Provider, dsn string, queueName string, registry *amqp.MessageRegistry, teardown func()) {
    replaying := provider.NewTransport(queueName, registry, amqp.FromDialer(provider.Dialer(dsn)), amqp.TransportConfig{DelayBuckets: []time.Duration{amqpRedeliveryDelay}})
    defer replaying.CloseWithContext(context.Background())

    dryRun, dryRunErr := replaying.ReplayDeadLetters(runtimeInstance, amqp.ReplayDeadLettersOptions{DryRun: true})
    if nil != dryRunErr || (amqp.ReplayDeadLettersResult{Replayed: 1, Remaining: 1}) != dryRun {
        teardown()
        fail("v4 amqp replay: the dry run answered %+v (%v), wanted one counted and one remaining", dryRun, dryRunErr)
    }

    result, replayErr := replaying.ReplayDeadLetters(runtimeInstance, amqp.ReplayDeadLettersOptions{MessageTypes: []string{"amqp.e2e.v4.order"}})
    if nil != replayErr || (amqp.ReplayDeadLettersResult{Replayed: 1}) != result {
        teardown()
        fail("v4 amqp replay: answered %+v (%v), wanted one replayed and none remaining", result, replayErr)
    }

    subscription, receiveErr := replaying.Receive(runtimeInstance)
    if nil != receiveErr {
        teardown()
        fail("v4 amqp replay: receive: %v", receiveErr)
    }

    handled := receiveAmqpOrder(subscription, 15*time.Second, "the replayed dead letter", teardown)
    if messageId, _ := melodymessagebus.MessageId(handled); 0 != melodymessagebus.RedeliveryCount(handled) || "order-3" != messageId {
        teardown()
        fail("v4 amqp replay: the replayed delivery carries count %d under id %q, wanted 0 under order-3", melodymessagebus.RedeliveryCount(handled), messageId)
    }

    if ackErr := replaying.Ack(runtimeInstance, handled); nil != ackErr {
        teardown()
        fail("v4 amqp replay: ack: %v", ackErr)
    }

    pass("v4 amqp: the dead letter of %s.dlq was counted by a dry run, replayed, and handled under order-3 with its redelivery count reset to 0", queueName)
}

func receiveAmqpOrder(subscription messagebuscontract.Subscription, within time.Duration, what string, teardown func()) messagebuscontract.Envelope {
    select {
    case envelope := <-subscription.Envelopes():
        if _, isOrder := envelope.Message().(amqpOrder); false == isOrder {
            teardown()
            fail("v4 amqp: %s: unexpected message type %T", what, envelope.Message())
        }

        return envelope
    case <-time.After(within):
        teardown()
        fail("v4 amqp: timed out waiting for %s (subscription error %v)", what, subscription.Err())
    }

    return nil
}

/* the transport is closed before the main queue is read, so a delivery wrongly requeued to its consumer is counted */
func amqpQueueDepths(dsn string, queueName string, transport *amqp.Transport, teardown func()) (int, int) {
    inspection, dialErr := amqp091.Dial(dsn)
    if nil != dialErr {
        teardown()
        fail("v4 amqp: dial the inspection connection: %v", dialErr)
    }
    defer inspection.Close()

    channel, channelErr := inspection.Channel()
    if nil != channelErr {
        teardown()
        fail("v4 amqp: open the inspection channel: %v", channelErr)
    }
    defer channel.Close()

    deadLetterDepth := 0
    for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && 1 > deadLetterDepth; time.Sleep(100 * time.Millisecond) {
        queue, inspectErr := channel.QueueDeclarePassive(queueName+".dlq", true, false, false, false, nil)
        if nil != inspectErr {
            teardown()
            fail("v4 amqp: inspect the dead-letter queue: %v", inspectErr)
        }

        deadLetterDepth = queue.Messages
    }

    if closeErr := transport.CloseWithContext(context.Background()); nil != closeErr {
        teardown()
        fail("v4 amqp: close the transport before reading the main queue: %v", closeErr)
    }

    mainQueue, inspectErr := channel.QueueDeclarePassive(queueName, true, false, false, false, nil)
    if nil != inspectErr {
        teardown()
        fail("v4 amqp: inspect the main queue: %v", inspectErr)
    }

    return deadLetterDepth, mainQueue.Messages
}

/* fail skips deferred functions, so every failure path calls this first; the once keeps it single */
func amqpProbeTeardown(dsn string, transport *amqp.Transport, queueNameList []string, exchangeNameList []string) func() {
    var once sync.Once

    return func() {
        once.Do(func() {
            _ = transport.CloseWithContext(context.Background())

            connection, dialErr := amqp091.Dial(dsn)
            if nil != dialErr {
                return
            }
            defer connection.Close()

            channel, channelErr := connection.Channel()
            if nil != channelErr {
                return
            }
            defer channel.Close()

            for _, name := range queueNameList {
                _, _ = channel.QueueDelete(name, false, false, false)
            }
            for _, name := range exchangeNameList {
                _ = channel.ExchangeDelete(name, false, false)
            }
        })
    }
}
