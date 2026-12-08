package cli

import (
    "context"
    "crypto/rand"
    "crypto/sha256"
    "encoding/hex"
    "encoding/json"
    "errors"
    "fmt"
    "strconv"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/.example/message"
    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodyclockcontract "github.com/precision-soft/melody/v4/clock/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
    melodymessagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

const (
    WelcomeResendCommandName = "example:welcome:resend"

    welcomeResendFlagTimeout   = "timeout"
    welcomeResendFlagNoConsume = "no-consume"

    welcomeResendDefaultTimeout = 30 * time.Second
    welcomeResendMinimumTimeout = time.Second
    welcomeResendRunIdBytes     = 16
)

/* WelcomeAccountLookup answers whether an account id names an account. */
type WelcomeAccountLookup func(runtimeInstance melodycontainercontract.Runtime, userId string) (bool, error)

func NewWelcomeResendCommand(
    dispatchBus melodymessagebuscontract.Bus,
    consumeBus melodymessagebuscontract.Bus,
    transport melodymessagebuscontract.Transport,
    clockInstance melodyclockcontract.Clock,
    accountLookup WelcomeAccountLookup,
) *WelcomeResendCommand {
    return &WelcomeResendCommand{
        dispatchBus:   dispatchBus,
        consumeBus:    consumeBus,
        transport:     transport,
        clock:         clockInstance,
        accountLookup: accountLookup,
    }
}

/* WelcomeResendCommand dispatches one message per account named, stamped with its run's id, and consumes until those are handled, never past its timeout; another producer's message is handled uncounted, or handed back when its handler refuses it. */
type WelcomeResendCommand struct {
    dispatchBus   melodymessagebuscontract.Bus
    consumeBus    melodymessagebuscontract.Bus
    transport     melodymessagebuscontract.Transport
    clock         melodyclockcontract.Clock
    accountLookup WelcomeAccountLookup
}

func (instance *WelcomeResendCommand) Name() string {
    return WelcomeResendCommandName
}

func (instance *WelcomeResendCommand) Description() string {
    return "sends the welcome email again to the accounts named as the arguments, through the async transport, and waits until they are handled or the timeout"
}

func (instance *WelcomeResendCommand) Flags() []melodyclicontract.Flag {
    return []melodyclicontract.Flag{
        &melodyclicontract.DurationFlag{
            Name:             welcomeResendFlagTimeout,
            Usage:            "how long to wait for the run's own messages, a go duration of at least 1s",
            Value:            welcomeResendDefaultTimeout,
            Validator:        welcomeResendTimeout,
            ValidateDefaults: true,
        },
        &melodyclicontract.BoolFlag{
            Name:  welcomeResendFlagNoConsume,
            Usage: "dispatch and return, leaving the messages to the transport's consumers",
        },
    }
}

func (instance *WelcomeResendCommand) Run(
    runtimeInstance melodycontainercontract.Runtime,
    commandContext *melodyclicontract.CommandContext,
) error {
    writer := commandContext.Writer

    timeout := commandContext.Duration(welcomeResendFlagTimeout)

    runId, runIdErr := newWelcomeResendRunId()
    if nil != runIdErr {
        return runIdErr
    }

    messages, messagesErr := instance.welcomeMessages(runtimeInstance, commandContext.Args().Slice())
    if nil != messagesErr {
        return messagesErr
    }

    /* false while the message is still owed, true once it was counted, so a redelivery is not counted twice */
    ownMessageIds := make(map[string]bool, len(messages))

    for index, messageInstance := range messages {
        messageId := runId + "-" + strconv.Itoa(index+1)
        ownMessageIds[messageId] = false

        _, dispatchErr := instance.dispatchBus.Dispatch(
            runtimeInstance,
            messageInstance,
            melodymessagebuscontract.DispatchOptions{
                Stamps: []melodymessagebuscontract.Stamp{melodymessagebus.MessageIdStamp{MessageId: messageId}},
            },
        )
        if nil != dispatchErr {
            return dispatchErr
        }

        _, _ = fmt.Fprintln(writer, "dispatched welcome email for user:", messageInstance.UserId)
    }

    if true == commandContext.Bool(welcomeResendFlagNoConsume) {
        return nil
    }

    /* the subscription ends when the command returns, so a delivery it has not taken stays with the queue's other consumers */
    receiveContext, cancelReceive := context.WithCancel(runtimeInstance.Context())
    defer cancelReceive()

    subscription, receiveErr := instance.transport.Receive(melodyruntime.WithContext(runtimeInstance, receiveContext))
    if nil != receiveErr {
        return receiveErr
    }

    timer := instance.clock.NewTimer(timeout)
    defer timer.Stop()

    queue := subscription.Envelopes()
    consumed := 0
    handedBack := map[string]bool{}

    for consumed < len(messages) {
        select {
        case envelopeInstance, open := <-queue:
            if false == open {
                return welcomeResendClosedStream(runtimeInstance, subscription, consumed, len(messages))
            }

            messageId, _ := melodymessagebus.MessageId(envelopeInstance)
            counted, own := ownMessageIds[messageId]

            _, consumeErr := instance.consumeBus.Dispatch(runtimeInstance, envelopeInstance, melodymessagebuscontract.DispatchOptions{})
            if nil != consumeErr && false == own {
                /* another producer's message is handed back for its own consumer's policy to judge, never dead-lettered by this run */
                if requeueErr := instance.transport.Nack(runtimeInstance, envelopeInstance, melodymessagebuscontract.NackOptions{Requeue: true}); nil != requeueErr {
                    return errors.Join(consumeErr, requeueErr)
                }

                /* the queue may hand it straight back to this run, which would loop on it until its timeout */
                handedBackKey := handedBackKeyOf(envelopeInstance)
                if true == handedBack[handedBackKey] {
                    return exception.NewError(
                        WelcomeResendCommandName+" was handed back again a message of another producer its handler refuses",
                        exceptioncontract.Context{"messageId": messageId, "messageType": fmt.Sprintf("%T", envelopeInstance.Message()), "handedBackKey": handedBackKey, "consumed": consumed, "dispatched": len(messages)},
                        consumeErr,
                    )
                }

                handedBack[handedBackKey] = true
                _, _ = fmt.Fprintln(writer, "handed back a message of another producer its handler refused:", consumeErr.Error())

                continue
            }

            if nil != consumeErr {
                /* no requeue: the queue dead-letters by default, so a message its handler refuses is not redelivered to this loop */
                nackErr := instance.transport.Nack(runtimeInstance, envelopeInstance, melodymessagebuscontract.NackOptions{})

                return errors.Join(consumeErr, nackErr)
            }

            ackErr := instance.transport.Ack(runtimeInstance, envelopeInstance)
            if nil != ackErr {
                return ackErr
            }

            if false == own {
                _, _ = fmt.Fprintln(writer, "consumed a message of another producer")

                continue
            }

            if true == counted {
                _, _ = fmt.Fprintln(writer, "consumed a redelivery of an own message")

                continue
            }

            ownMessageIds[messageId] = true
            consumed++
        case <-timer.Channel():
            _, _ = fmt.Fprintf(writer, "consumed own messages: %d of %d; the rest were taken by another consumer or are still queued\n", consumed, len(messages))

            return exception.NewError(
                WelcomeResendCommandName + " reached its timeout before its own messages were consumed",
                exceptioncontract.Context{"timeout": timeout.String(), "consumed": consumed, "dispatched": len(messages)},
                nil,
            )
        case <-runtimeInstance.Context().Done():
            return runtimeInstance.Context().Err()
        }
    }

    _, _ = fmt.Fprintf(writer, "consumed own messages: %d of %d\n", consumed, len(messages))

    return nil
}

/* welcomeMessages refuses the run before the first dispatch when no account is named or one of them names no account */
func (instance *WelcomeResendCommand) welcomeMessages(runtimeInstance melodycontainercontract.Runtime, arguments []string) ([]message.WelcomeEmail, error) {
    if 0 == len(arguments) {
        return nil, exception.NewError("name the accounts whose welcome email to send again, by id, as the arguments", nil, nil)
    }

    messages := make([]message.WelcomeEmail, 0, len(arguments))
    for _, argument := range arguments {
        userId := strings.TrimSpace(argument)

        known, lookupErr := instance.accountLookup(runtimeInstance, userId)
        if nil != lookupErr {
            return nil, lookupErr
        }

        if false == known {
            return nil, exception.NewError("the account does not exist", exceptioncontract.Context{"userId": userId}, nil)
        }

        messages = append(messages, message.WelcomeEmail{UserId: userId})
    }

    return messages, nil
}

func welcomeResendTimeout(timeout time.Duration) error {
    if timeout < welcomeResendMinimumTimeout {
        return exception.NewError(
            "the --timeout flag is below its minimum of 1s",
            exceptioncontract.Context{
                "flag":    welcomeResendFlagTimeout,
                "value":   timeout.String(),
                "minimum": welcomeResendMinimumTimeout.String(),
            },
            nil,
        )
    }

    return nil
}

func newWelcomeResendRunId() (string, error) {
    runIdBytes := make([]byte, welcomeResendRunIdBytes)
    if _, readErr := rand.Read(runIdBytes); nil != readErr {
        return "", readErr
    }

    return hex.EncodeToString(runIdBytes), nil
}

func welcomeResendClosedStream(
    runtimeInstance melodycontainercontract.Runtime,
    subscription melodymessagebuscontract.Subscription,
    consumed int,
    dispatched int,
) error {
    if streamErr := subscription.Err(); nil != streamErr {
        return streamErr
    }

    if contextErr := runtimeInstance.Context().Err(); nil != contextErr {
        return contextErr
    }

    return exception.NewError(
        "the transport closed its stream before the run's own messages were consumed",
        exceptioncontract.Context{"consumed": consumed, "dispatched": dispatched},
        nil,
    )
}

var _ melodyclicontract.Command = (*WelcomeResendCommand)(nil)

/* an unstamped message has no id to tell it from another, so it is keyed on its type and content */
func handedBackKeyOf(envelopeInstance melodymessagebuscontract.Envelope) string {
    if messageId, stamped := melodymessagebus.MessageId(envelopeInstance); true == stamped {
        return "id:" + messageId
    }

    message := envelopeInstance.Message()
    encoded, encodeErr := json.Marshal(message)
    if nil != encodeErr {
        encoded = []byte(fmt.Sprintf("%#v", message))
    }

    digest := sha256.Sum256(append([]byte(fmt.Sprintf("%T\x00", message)), encoded...))

    return "content:" + hex.EncodeToString(digest[:])
}
