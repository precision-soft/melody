package messagebus

import (
    "slices"

    "github.com/precision-soft/melody/v4/exception"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

/* NewEnvelope wraps the message with the stamps, copied; nil is an envelope with no stamp. A framework stamp handed by pointer is kept by value, the form its readers and LastStampOfType look for. */
func NewEnvelope(message any, stamps []messagebuscontract.Stamp) messagebuscontract.Envelope {
    return &envelope{
        message: message,
        stamps:  appendNormalizedStamps(nil, stamps),
    }
}

/* appendNormalizedStamps appends the stamps, a non-nil pointer to a framework stamp as the value it points to: every framework stamp implements Stamp on its value, so a pointer one compiles, and its readers, which assert the value type, would never see it while withReplacedStamp, matching by name, would replace it. */
func appendNormalizedStamps(target []messagebuscontract.Stamp, stamps []messagebuscontract.Stamp) []messagebuscontract.Stamp {
    for _, stamp := range stamps {
        target = append(target, normalizedStamp(stamp))
    }

    return target
}

func normalizedStamp(stamp messagebuscontract.Stamp) messagebuscontract.Stamp {
    switch typed := stamp.(type) {
    case *BusNameStamp:
        if nil != typed {
            return *typed
        }
    case *SentStamp:
        if nil != typed {
            return *typed
        }
    case *ReceivedStamp:
        if nil != typed {
            return *typed
        }
    case *HandledStamp:
        if nil != typed {
            return *typed
        }
    case *RedeliveryStamp:
        if nil != typed {
            return *typed
        }
    case *DelayStamp:
        if nil != typed {
            return *typed
        }
    case *DeadLetterAttemptStamp:
        if nil != typed {
            return *typed
        }
    case *OutageRetryStamp:
        if nil != typed {
            return *typed
        }
    case *MessageIdStamp:
        if nil != typed {
            return *typed
        }
    case *HeadersStamp:
        if nil != typed {
            return *typed
        }
    }

    return stamp
}

func EnsureEnvelope(message any) messagebuscontract.Envelope {
    existing, isEnvelope := message.(messagebuscontract.Envelope)
    if true == isEnvelope {
        return existing
    }

    return NewEnvelope(message, nil)
}

type envelope struct {
    message any
    stamps  []messagebuscontract.Stamp
}

func (instance *envelope) Message() any {
    return instance.message
}

/* Stamps answers a copy of the envelope's stamps, so a caller appending to it cannot change the envelope. */
func (instance *envelope) Stamps() []messagebuscontract.Stamp {
    return append([]messagebuscontract.Stamp(nil), instance.stamps...)
}

func (instance *envelope) WithStamps(stamps []messagebuscontract.Stamp) messagebuscontract.Envelope {
    combined := make([]messagebuscontract.Stamp, 0, len(instance.stamps)+len(stamps))
    combined = append(combined, instance.stamps...)
    combined = appendNormalizedStamps(combined, stamps)

    return &envelope{
        message: instance.message,
        stamps:  combined,
    }
}

/* withReplacedStamp answers the envelope carrying stamp in place of every earlier stamp of its name, or appended where it carries none: the redelivery, delay and dead-letter counters are read from their last stamp, so a message requeued for ever carries one of each, not one per cycle. An Envelope implemented outside the package gets the stamp appended. */
func withReplacedStamp(envelopeInstance messagebuscontract.Envelope, stamp messagebuscontract.Stamp) messagebuscontract.Envelope {
    stamp = normalizedStamp(stamp)

    concrete, isConcrete := envelopeInstance.(*envelope)
    if false == isConcrete || nil == concrete {
        return envelopeInstance.WithStamps([]messagebuscontract.Stamp{stamp})
    }

    kept := make([]messagebuscontract.Stamp, 0, len(concrete.stamps)+1)
    for _, existing := range concrete.stamps {
        if false == exception.IsNil(existing) && stamp.StampName() == existing.StampName() {
            continue
        }

        kept = append(kept, existing)
    }

    return &envelope{
        message: concrete.message,
        stamps:  append(kept, stamp),
    }
}

/* withoutStamps answers an envelope of the same message carrying every stamp but those of the given names. */
func withoutStamps(envelopeInstance messagebuscontract.Envelope, stampNames ...string) messagebuscontract.Envelope {
    kept := make([]messagebuscontract.Stamp, 0, len(envelopeInstance.Stamps()))
    for _, existing := range envelopeInstance.Stamps() {
        if false == exception.IsNil(existing) && true == slices.Contains(stampNames, existing.StampName()) {
            continue
        }

        kept = append(kept, existing)
    }

    return NewEnvelope(envelopeInstance.Message(), kept)
}

var _ messagebuscontract.Envelope = (*envelope)(nil)
