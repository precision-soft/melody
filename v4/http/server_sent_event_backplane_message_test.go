package http

import (
    "errors"
    "testing"
    "time"

    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

func TestServerSentEventBackplaneMessage_RoundTripsMarked(t *testing.T) {
    message := ServerSentEventBackplaneMessage{Origin: "o", Topic: "t", Event: ServerSentEvent{Id: "1", Event: "e", Data: "d", Retry: 5 * time.Millisecond}}

    payload, encodeErr := EncodeServerSentEventBackplaneMessage(message)
    if nil != encodeErr || `{"_melody":4,"origin":"o","topic":"t","event":{"id":"1","event":"e","data":"d","retry":5}}` != string(payload) {
        t.Fatalf("unexpected wire %s %v", payload, encodeErr)
    }

    decoded, decodeErr := DecodeServerSentEventBackplaneMessage(payload, nil, nil)
    if nil != decodeErr || message != decoded {
        t.Fatalf("expected the message read back, got %+v %v", decoded, decodeErr)
    }
}

func TestServerSentEventBackplaneMessage_AMarkedMessageReadsNoKeySpelledInAnotherCase(t *testing.T) {
    decoded, decodeErr := DecodeServerSentEventBackplaneMessage([]byte(`{"_melody":4,"Topic":"intruder","topic":"t","event":{"data":"d","Data":"smuggled"}}`), nil, nil)
    if nil != decodeErr || "t" != decoded.Topic || "d" != decoded.Event.Data {
        t.Fatalf("expected the exact keys alone, got %+v %v", decoded, decodeErr)
    }

    otherCase, _ := DecodeServerSentEventBackplaneMessage([]byte(`{"_melody":4,"topic":"t","event":{"Data":"smuggled"}}`), nil, nil)
    if "" != otherCase.Event.Data {
        t.Fatalf("expected a key in another case left out, got %+v", otherCase)
    }
}

func TestServerSentEventBackplaneMessage_AThirdMajorMessageIsTranslatedOnlyWhenSupported(t *testing.T) {
    thirdMajor := []byte(`{"origin":"o","topic":"t","event":{"Id":"1","Event":"e","Data":"d","Retry":5}}`)

    decoded, decodeErr := DecodeServerSentEventBackplaneMessage(thirdMajor, []serializercontract.FormatVersion{serializercontract.FormatVersion4, serializercontract.FormatVersion3}, nil)
    if nil != decodeErr || (ServerSentEvent{Id: "1", Event: "e", Data: "d", Retry: 5 * time.Millisecond}) != decoded.Event || "t" != decoded.Topic {
        t.Fatalf("expected the third major's message translated, got %+v %v", decoded, decodeErr)
    }

    for _, supported := range [][]serializercontract.FormatVersion{nil, {serializercontract.FormatVersion4}} {
        refused, refusedErr := DecodeServerSentEventBackplaneMessage(thirdMajor, supported, nil)
        if false == errors.Is(refusedErr, serializercontract.ErrFormatVersionRefused) || (ServerSentEventBackplaneMessage{}) != refused {
            t.Fatalf("%v: expected the third major's message refused, got %+v %v", supported, refused, refusedErr)
        }
    }
}
