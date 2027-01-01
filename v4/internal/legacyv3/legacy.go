package legacyv3

import (
    "encoding/json"
    "errors"
    "slices"
    "sync"
    "time"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal/exactjson"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

/* PayloadKind names a payload the framework writes and reads back, the unit the format decision and the legacy read warning are made per */
type PayloadKind string

const (
    PayloadKindTokenClaims          PayloadKind = "security.tokenClaims"
    PayloadKindHmacEnvelopeHeader   PayloadKind = "security.hmacEnvelopeHeader"
    PayloadKindHmacEnvelope         PayloadKind = "security.hmacEnvelope"
    PayloadKindSessionSnapshot      PayloadKind = "session.snapshot"
    PayloadKindSessionJournalHeader PayloadKind = "session.journalHeader"
    PayloadKindSessionJournalRecord PayloadKind = "session.journalRecord"
    PayloadKindSessionValues        PayloadKind = "session.values"
    PayloadKindStorageMetadata      PayloadKind = "storage.metadata"
    PayloadKindServerSentEvent      PayloadKind = "http.serverSentEvent"
)

/* LegacyReadWarningInterval is how long the legacy read warning of one kind stays quiet after it was written; the warning is a signal to the operator, not a record of each read, and its state is the process's, shared by every application in it */
const LegacyReadWarningInterval = time.Minute

/* warningKey keeps the read warning and the refusal warning of one kind apart, so the one does not quiet the other */
type warningKey struct {
    kind    PayloadKind
    refused bool
}

/* translator turns the top-level keys of a payload the third major wrote into the keys this major reads */
type translator func(object map[string]json.RawMessage) (map[string]json.RawMessage, error)

/* translators holds the payload kinds the third major wrote; a kind absent here exists in this major only, so an unmarked payload of it is refused */
var translators = map[PayloadKind]translator{
    PayloadKindHmacEnvelopeHeader: translateIdentity,
    PayloadKindHmacEnvelope:       translateHmacEnvelope,
    PayloadKindSessionSnapshot:    translateSessionSnapshot,
    PayloadKindServerSentEvent:    translateServerSentEvent,
}

var (
    /* now is the clock of the legacy read warning, a seam for its tests */
    now = time.Now

    warnedAtMutex sync.Mutex
    warnedAt      = map[warningKey]time.Time{}
)

/* DefaultSupportedFormatVersions answers the versions an application that declares none supports: the current one and the third major's */
func DefaultSupportedFormatVersions() []serializercontract.FormatVersion {
    return []serializercontract.FormatVersion{serializercontract.FormatVersionCurrent, serializercontract.FormatVersion3}
}

/* ResolveSupportedFormatVersions answers the versions an application supports from the ones it declared: nil is DefaultSupportedFormatVersions, the current version is always supported, and a version no translator reads or a version declared twice is refused */
func ResolveSupportedFormatVersions(declared []serializercontract.FormatVersion) ([]serializercontract.FormatVersion, error) {
    if nil == declared {
        return DefaultSupportedFormatVersions(), nil
    }

    resolved := []serializercontract.FormatVersion{serializercontract.FormatVersionCurrent}
    seen := map[serializercontract.FormatVersion]bool{}
    for _, version := range declared {
        if true == seen[version] {
            return nil, exception.NewError(
                "a supported format version is declared twice",
                exceptioncontract.Context{"version": int(version)},
                nil,
            )
        }
        seen[version] = true

        switch version {
        case serializercontract.FormatVersionCurrent:
        case serializercontract.FormatVersion3:
            resolved = append(resolved, version)
        default:
            return nil, exception.NewError(
                "a supported format version has no translator",
                exceptioncontract.Context{"version": int(version), "translated": []int{int(serializercontract.FormatVersion3)}},
                nil,
            )
        }
    }

    return resolved, nil
}

/* Decode decodes a payload of kind into target, a struct. A payload marked with the current version is decoded by its exact keys. A payload without the marker was written by the third major: when supported lists FormatVersion3 and the kind has a third-major shape it is translated and decoded by its exact keys, and once that succeeded serializercontract.LegacyFormatReadWarningMessage is written to logger at most once per LegacyReadWarningInterval per kind; otherwise, for a marker naming another version, a marker that is not an integer and a marker written twice, the payload is refused with serializercontract.ErrFormatVersionRefused, a refused version writing serializercontract.LegacyFormatRefusedWarningMessage at most once per LegacyReadWarningInterval per kind. A nil supported is the current version alone, so a reader that could not learn the application's versions admits no earlier one; a nil logger writes no warning. */
func Decode(
    kind PayloadKind,
    payload []byte,
    target any,
    supported []serializercontract.FormatVersion,
    logger loggingcontract.Logger,
) error {
    legacyRead, decodeErr := decode(kind, payload, target, supported, logger)
    if true == legacyRead {
        warnLegacyRead(kind, logger)
    }

    return decodeErr
}

/* DecodeDeferringWarning decodes as Decode does but answers the warning the read owes, so a caller writes it only once the payload is authenticated */
func DecodeDeferringWarning(
    kind PayloadKind,
    payload []byte,
    target any,
    supported []serializercontract.FormatVersion,
) (func(loggingcontract.Logger), error) {
    legacyRead, decodeErr := decode(kind, payload, target, supported, nil)

    return func(logger loggingcontract.Logger) {
        if true == legacyRead {
            warnLegacyRead(kind, logger)
        }
    }, decodeErr
}

func decode(
    kind PayloadKind,
    payload []byte,
    target any,
    supported []serializercontract.FormatVersion,
    logger loggingcontract.Logger,
) (bool, error) {
    version, marked, markerErr := exactjson.ReadMarker(payload, serializercontract.FormatMarkerKey)
    if nil != markerErr {
        if true == marked {
            return false, exception.NewError("the payload's format marker is unreadable", exceptioncontract.Context{"kind": string(kind)}, errors.Join(serializercontract.ErrFormatVersionRefused, markerErr))
        }

        return false, markerErr
    }

    if true == marked {
        if int(serializercontract.FormatVersionCurrent) != version {
            return false, refused(kind, version, logger)
        }

        return false, exactjson.Decode(payload, target)
    }

    translate, translated := translators[kind]
    if false == translated || false == slices.Contains(supported, serializercontract.FormatVersion3) {
        return false, refused(kind, int(serializercontract.FormatVersion3), logger)
    }

    object := map[string]json.RawMessage{}
    if unmarshalErr := json.Unmarshal(payload, &object); nil != unmarshalErr {
        return false, unmarshalErr
    }

    translatedObject, translateErr := translate(object)
    if nil != translateErr {
        return false, exception.NewError("the payload in the third major's format is unreadable", exceptioncontract.Context{"kind": string(kind)}, translateErr)
    }

    translatedPayload, marshalErr := json.Marshal(translatedObject)
    if nil != marshalErr {
        return false, marshalErr
    }

    if decodeErr := exactjson.Decode(translatedPayload, target); nil != decodeErr {
        return false, decodeErr
    }

    return true, nil
}

/* refused answers the refusal of a payload's version, and writes serializercontract.LegacyFormatRefusedWarningMessage at most once per LegacyReadWarningInterval per kind, so a peer that keeps publishing a refused version is a signal to the operator, not a line per payload */
func refused(kind PayloadKind, version int, logger loggingcontract.Logger) error {
    if false == exception.IsNil(logger) && true == claimWarning(warningKey{kind: kind, refused: true}) {
        logger.Warning(
            serializercontract.LegacyFormatRefusedWarningMessage,
            loggingcontract.Context{"kind": string(kind), "version": version},
        )
    }

    return exception.NewError(
        "the payload's format version is not supported",
        exceptioncontract.Context{"kind": string(kind), "version": version},
        serializercontract.ErrFormatVersionRefused,
    )
}

func warnLegacyRead(kind PayloadKind, logger loggingcontract.Logger) {
    if true == exception.IsNil(logger) || false == claimWarning(warningKey{kind: kind}) {
        return
    }

    logger.Warning(
        serializercontract.LegacyFormatReadWarningMessage,
        loggingcontract.Context{"kind": string(kind), "version": int(serializercontract.FormatVersion3)},
    )
}

/* claimWarning answers whether this read writes the warning of its key, true at most once per LegacyReadWarningInterval; the kinds are a fixed handful, so the map stays bounded */
func claimWarning(key warningKey) bool {
    warnedAtMutex.Lock()
    defer warnedAtMutex.Unlock()

    current := now()
    if lastWarnedAt, warned := warnedAt[key]; true == warned && LegacyReadWarningInterval > current.Sub(lastWarnedAt) {
        return false
    }

    warnedAt[key] = current

    return true
}

/* ForgetLegacyReadWarnings lets the next read of every kind write its warning again; the warning's state is the process's, so a test of a reader resets it first */
func ForgetLegacyReadWarnings() {
    warnedAtMutex.Lock()
    defer warnedAtMutex.Unlock()

    clear(warnedAt)
}
