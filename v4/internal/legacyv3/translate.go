package legacyv3

import (
    "bytes"
    "encoding/json"
    "maps"
    "slices"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal/exactjson"
)

/* the keys the third major wrote an actor under, its ActorData tags, and this major's for each */
var actorKeys = map[string]string{
    "Identifier":   "identifier",
    "Type":         "type",
    "Roles":        "roles",
    "Attributes":   "attributes",
    "Impersonator": "impersonator",
}

/* the keys the third major wrote a server-sent event under, its untagged ServerSentEvent fields, and this major's for each */
var serverSentEventKeys = map[string]string{
    "Id":    "id",
    "Event": "event",
    "Data":  "data",
    "Retry": "retry",
}

func translateIdentity(object map[string]json.RawMessage) (map[string]json.RawMessage, error) {
    return object, nil
}

/* translateHmacEnvelope renames the keys of the actor, the one part of the envelope the third major wrote in another case, decoding the actor once whatever its impersonation chain */
func translateHmacEnvelope(object map[string]json.RawMessage) (map[string]json.RawMessage, error) {
    actor, carried := object["actor"]
    if false == carried {
        return object, nil
    }

    decoder := json.NewDecoder(bytes.NewReader(actor))
    decoder.UseNumber()

    var decoded any
    if decodeErr := decoder.Decode(&decoded); nil != decodeErr {
        return nil, decodeErr
    }

    translatedActor, marshalErr := json.Marshal(renameActor(decoded))
    if nil != marshalErr {
        return nil, marshalErr
    }

    translated := maps.Clone(object)
    translated["actor"] = translatedActor

    return translated, nil
}

/* renameActor renames an actor's keys and its impersonator's, which is itself an actor, along the chain the decoding already built */
func renameActor(decoded any) any {
    actor, isObject := decoded.(map[string]any)
    if false == isObject {
        return decoded
    }

    renamed := renameAnyKeys(actor, actorKeys)
    if impersonator, carried := renamed["impersonator"]; true == carried {
        renamed["impersonator"] = renameActor(impersonator)
    }

    return renamed
}

/* translateSessionSnapshot moves the third major's snapshot, the sessions by id at the top level, under the sessions key this major writes them under; an entry that is not the third major's session, its data and its expiry, refuses the snapshot, so an object of another shape is never read as sessions */
func translateSessionSnapshot(object map[string]json.RawMessage) (map[string]json.RawMessage, error) {
    /* read in id order, and a refusal names the entry by its position, never by its id or a key it carries, either of which may be a live session id */
    sessionIds := slices.Sorted(maps.Keys(object))

    for entryIndex, sessionId := range sessionIds {
        refusalContext := exceptioncontract.Context{"entry": entryIndex, "entries": len(sessionIds)}

        keys, keysErr := exactjson.TopLevelKeys(object[sessionId])
        if nil != keysErr {
            return nil, exception.NewError("a third-major session entry is not an object", refusalContext, keysErr)
        }

        for _, key := range keys {
            if "data" != key && "expiresAt" != key {
                return nil, exception.NewError("a third-major session entry carries a key the third major never wrote", refusalContext, nil)
            }
        }
    }

    sessions, marshalErr := json.Marshal(object)
    if nil != marshalErr {
        return nil, marshalErr
    }

    return map[string]json.RawMessage{"sessions": sessions}, nil
}

/* translateServerSentEvent renames the keys of the event the third major wrote by its untagged field names */
func translateServerSentEvent(object map[string]json.RawMessage) (map[string]json.RawMessage, error) {
    event, carried := object["event"]
    if false == carried || "null" == string(event) {
        return object, nil
    }

    fields := map[string]json.RawMessage{}
    if unmarshalErr := json.Unmarshal(event, &fields); nil != unmarshalErr {
        return nil, unmarshalErr
    }

    translatedEvent, marshalErr := json.Marshal(renameKeys(fields, serverSentEventKeys))
    if nil != marshalErr {
        return nil, marshalErr
    }

    translated := maps.Clone(object)
    translated["event"] = translatedEvent

    return translated, nil
}

/* renameKeys answers the object with each key the third major wrote under its current name; a key it did not write is kept as it is, for the exact decoding to judge */
func renameKeys(object map[string]json.RawMessage, renames map[string]string) map[string]json.RawMessage {
    renamed := make(map[string]json.RawMessage, len(object))
    for key, value := range object {
        if current, known := renames[key]; true == known {
            renamed[current] = value
            continue
        }

        if _, taken := renamed[key]; true == taken {
            continue
        }
        renamed[key] = value
    }

    return renamed
}

func renameAnyKeys(object map[string]any, renames map[string]string) map[string]any {
    renamed := make(map[string]any, len(object))
    for key, value := range object {
        if current, known := renames[key]; true == known {
            renamed[current] = value
            continue
        }

        if _, taken := renamed[key]; true == taken {
            continue
        }
        renamed[key] = value
    }

    return renamed
}
