package http

import (
    "github.com/precision-soft/melody/v4/internal/exactjson"
    "github.com/precision-soft/melody/v4/internal/legacyv3"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

/* ServerSentEventBackplaneMessage is what a backplane carries between instances: the instance that published it, the topic and the event */
type ServerSentEventBackplaneMessage struct {
    Origin string          `json:"origin"`
    Topic  string          `json:"topic"`
    Event  ServerSentEvent `json:"event"`
}

/* EncodeServerSentEventBackplaneMessage writes the message with the format marker before its keys, the shape DecodeServerSentEventBackplaneMessage reads */
func EncodeServerSentEventBackplaneMessage(message ServerSentEventBackplaneMessage) ([]byte, error) {
    return exactjson.EncodeMarked(message, serializercontract.FormatMarkerKey, int(serializercontract.FormatVersionCurrent))
}

/* DecodeServerSentEventBackplaneMessage reads a marked message by its exact keys; a message without the marker was published by an instance of the third major, its event under the Go field names, and is translated when supported lists serializercontract.FormatVersion3, the legacy read warning written on logger, and refused with serializercontract.ErrFormatVersionRefused otherwise. A nil supported is the current version alone; resolve a declared list through serializer.ResolveSupportedFormatVersions. */
func DecodeServerSentEventBackplaneMessage(payload []byte, supported []serializercontract.FormatVersion, logger loggingcontract.Logger) (ServerSentEventBackplaneMessage, error) {
    message := ServerSentEventBackplaneMessage{}
    if decodeErr := legacyv3.Decode(legacyv3.PayloadKindServerSentEvent, payload, &message, supported, logger); nil != decodeErr {
        return ServerSentEventBackplaneMessage{}, decodeErr
    }

    return message, nil
}
