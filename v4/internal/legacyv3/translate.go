package legacyv3

import (
    "encoding/json"

    "github.com/precision-soft/melody/v4/exception"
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

/* translateHmacEnvelope renames the keys of the actor, the one part of the envelope the third major wrote in another case */
func translateHmacEnvelope(object map[string]json.RawMessage) (map[string]json.RawMessage, error) {
    actor, carried := object["actor"]
    if false == carried {
        return object, nil
    }

    translatedActor, translateErr := translateActor(actor, 0)
    if nil != translateErr {
        return nil, translateErr
    }
    object["actor"] = translatedActor

    return object, nil
}

/* translateActor renames an actor's keys, and its impersonator's, which is itself an actor */
func translateActor(raw json.RawMessage, depth int) (json.RawMessage, error) {
    if "null" == string(raw) {
        return raw, nil
    }

    if maximumActorDepth <= depth {
        return nil, exception.NewError("the actor of the third major's format nests too deep", nil, nil)
    }

    actor := map[string]json.RawMessage{}
    if unmarshalErr := json.Unmarshal(raw, &actor); nil != unmarshalErr {
        return nil, unmarshalErr
    }

    translated := renameKeys(actor, actorKeys)
    if impersonator, carried := translated["impersonator"]; true == carried {
        translatedImpersonator, translateErr := translateActor(impersonator, depth+1)
        if nil != translateErr {
            return nil, translateErr
        }
        translated["impersonator"] = translatedImpersonator
    }

    return json.Marshal(translated)
}

/* maximumActorDepth bounds an impersonation chain the translation walks, far above any chain the third major wrote */
const maximumActorDepth = 64

/* translateSessionSnapshot moves the third major's snapshot, the sessions by id at the top level, under the sessions key this major writes them under */
func translateSessionSnapshot(object map[string]json.RawMessage) (map[string]json.RawMessage, error) {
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
    object["event"] = translatedEvent

    return object, nil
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
