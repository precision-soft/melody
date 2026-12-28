package amqp

import (
    "bufio"
    "context"
    "fmt"
    "os"
    "os/exec"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
    amqp091 "github.com/rabbitmq/amqp091-go"
)

const killedWorkerQueueKey = "MELODY_AMQP_KILLED_WORKER_QUEUE"

func openKilledWorkerTransport(t *testing.T, queueName string) (*Transport, *amqp091.Connection) {
    t.Helper()

    connectionOwner, openErr := NewProvider("melody", ProviderConfig{}).Open(newReconnectRuntime(t.Context()), os.Getenv("AMQP_DSN"))
    if nil != openErr {
        t.Fatalf("open connection: %v", openErr)
    }
    t.Cleanup(func() { _ = connectionOwner.CloseWithContext(context.Background()) })

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.killed")

    transport := newTestTransport(queueName, registry, borrowedSource(connectionOwner.Raw()), TransportConfig{Prefetch: bound.Of(2)})
    t.Cleanup(func() { _ = transport.CloseWithContext(context.Background()) })

    return transport, connectionOwner.Raw()
}

func TestTransport_AWorkerKilledInTheMiddleOfAMessageLosesNone(t *testing.T) {
    if "" == os.Getenv("AMQP_DSN") {
        t.Skip("AMQP_DSN not set; skipping amqp integration test")
    }

    if queueName := os.Getenv(killedWorkerQueueKey); "" != queueName {
        workUntilKilled(t, queueName)

        return
    }

    queueName := fmt.Sprintf("melody.amqp.v4.killed.%d", time.Now().UnixNano())
    transport, connection := openKilledWorkerTransport(t, queueName)
    t.Cleanup(func() { deleteKilledWorkerQueues(connection, queueName) })

    runtimeInstance := newReconnectRuntime(t.Context())
    for id := 1; id <= 3; id++ {
        if sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: id, Name: "killed"}, nil)); nil != sendErr {
            t.Fatalf("send %d: %v", id, sendErr)
        }
    }

    workerContext, stopWorker := context.WithTimeout(t.Context(), 30*time.Second)
    defer stopWorker()
    worker := exec.CommandContext(workerContext, os.Args[0], "-test.run=^"+t.Name()+"$")
    worker.Env = append(os.Environ(), killedWorkerQueueKey+"="+queueName)
    output, pipeErr := worker.StdoutPipe()
    if nil != pipeErr {
        t.Fatalf("read the worker's output: %v", pipeErr)
    }
    if startErr := worker.Start(); nil != startErr {
        t.Fatalf("start the worker: %v", startErr)
    }

    holding := false
    for lines := bufio.NewScanner(output); false == holding && true == lines.Scan(); {
        holding = strings.Contains(lines.Text(), "holding 2")
    }
    _ = worker.Process.Kill()
    _ = worker.Wait()
    if false == holding {
        t.Fatalf("the worker never held the second message")
    }

    subscription, receiveErr := transport.Receive(runtimeInstance)
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    received := map[int]bool{}
    for range 2 {
        delivered := receiveWithin(t, subscription.Envelopes(), 20*time.Second)
        received[delivered.Message().(testMessage).Id] = true
        if ackErr := transport.Ack(runtimeInstance, delivered); nil != ackErr {
            t.Fatalf("ack: %v", ackErr)
        }
    }

    if false == received[2] || false == received[3] {
        t.Fatalf("expected the message in hand and the one prefetched delivered again, and the acknowledged one not, got %v", received)
    }
}

func workUntilKilled(t *testing.T, queueName string) {
    transport, _ := openKilledWorkerTransport(t, queueName)
    runtimeInstance := newReconnectRuntime(t.Context())

    subscription, receiveErr := transport.Receive(runtimeInstance)
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    first := receiveWithin(t, subscription.Envelopes(), 10*time.Second)
    if ackErr := transport.Ack(runtimeInstance, first); nil != ackErr {
        t.Fatalf("ack: %v", ackErr)
    }

    second := receiveWithin(t, subscription.Envelopes(), 10*time.Second)
    fmt.Printf("\nholding %d\n", second.Message().(testMessage).Id)

    time.Sleep(time.Minute)
}

func deleteKilledWorkerQueues(connection *amqp091.Connection, queueName string) {
    channel, channelErr := connection.Channel()
    if nil != channelErr {
        return
    }
    defer channel.Close()

    for _, suffix := range []string{"", ".dlq", ".delay", ".delay.5000ms", ".delay.60000ms", ".delay.600000ms", ".delay.3600000ms"} {
        _, _ = channel.QueueDelete(queueName+suffix, false, false, false)
    }
}
