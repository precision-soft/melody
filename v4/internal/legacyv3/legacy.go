package legacyv3

import (
    "encoding/json"
    "slices"
    "sync"
    "time"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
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
    PayloadKindStorageMetadata      PayloadKind = "storage.metadata"
    PayloadKindServerSentEvent      PayloadKind = "http.serverSentEvent"
)

/* LegacyReadWarningMessage is the warning a read of a payload in the third major's shape writes, at most once per LegacyReadWarningInterval per kind */
const LegacyReadWarningMessage = "a payload in an earlier major's format was read and translated; the next write stores it in the current format"

/* LegacyReadWarningInterval is how long the legacy read warning of one kind stays quiet after it was written */
const LegacyReadWarningInterval = time.Minute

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
    warnedAt      = map[PayloadKind]time.Time{}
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

/* Decode decodes a payload of kind into target. A payload marked with the current version is decoded by its exact keys. A payload without the marker was written by the third major: when supported admits FormatVersion3 and the kind has a third-major shape it is translated, the warning is written to logger at most once per LegacyReadWarningInterval per kind, and the translation is decoded by its exact keys; otherwise, and for a marker naming any other version, the payload is refused with serializercontract.ErrFormatVersionRefused. A nil supported is DefaultSupportedFormatVersions; a nil logger writes no warning. */
func Decode(
    kind PayloadKind,
    payload []byte,
    target any,
    supported []serializercontract.FormatVersion,
    logger loggingcontract.Logger,
) error {
    object, splitErr := exactjson.SplitObject(payload)
    if nil != splitErr {
        return splitErr
    }

    return DecodeObject(kind, object, target, supported, logger)
}

/* DecodeObject is Decode over a payload already split into its top-level keys */
func DecodeObject(
    kind PayloadKind,
    object map[string]json.RawMessage,
    target any,
    supported []serializercontract.FormatVersion,
    logger loggingcontract.Logger,
) error {
    version, marked, markerErr := exactjson.ReadMarker(object, serializercontract.FormatMarkerKey)
    if nil != markerErr {
        return exception.NewError("the payload's format marker is unreadable", exceptioncontract.Context{"kind": string(kind)}, markerErr)
    }

    if true == marked {
        if int(serializercontract.FormatVersionCurrent) != version {
            return refused(kind, version)
        }

        delete(object, serializercontract.FormatMarkerKey)

        return exactjson.DecodeObject(object, target)
    }

    if nil == supported {
        supported = DefaultSupportedFormatVersions()
    }

    translate, translated := translators[kind]
    if false == translated || false == slices.Contains(supported, serializercontract.FormatVersion3) {
        return refused(kind, int(serializercontract.FormatVersion3))
    }

    translatedObject, translateErr := translate(object)
    if nil != translateErr {
        return exception.NewError("the payload in the third major's format is unreadable", exceptioncontract.Context{"kind": string(kind)}, translateErr)
    }

    warnLegacyRead(kind, logger)

    return exactjson.DecodeObject(translatedObject, target)
}

func refused(kind PayloadKind, version int) error {
    return exception.NewError(
        "the payload's format version is not supported",
        exceptioncontract.Context{"kind": string(kind), "version": version},
        serializercontract.ErrFormatVersionRefused,
    )
}

func warnLegacyRead(kind PayloadKind, logger loggingcontract.Logger) {
    if true == internal.IsNilInterface(logger) || false == claimLegacyReadWarning(kind) {
        return
    }

    logger.Warning(
        LegacyReadWarningMessage,
        loggingcontract.Context{"kind": string(kind), "version": int(serializercontract.FormatVersion3)},
    )
}

/* claimLegacyReadWarning answers whether this read writes the warning of its kind, true at most once per LegacyReadWarningInterval; the kinds are a fixed handful, so the map stays bounded */
func claimLegacyReadWarning(kind PayloadKind) bool {
    warnedAtMutex.Lock()
    defer warnedAtMutex.Unlock()

    current := now()
    if lastWarnedAt, warned := warnedAt[kind]; true == warned && LegacyReadWarningInterval > current.Sub(lastWarnedAt) {
        return false
    }

    warnedAt[kind] = current

    return true
}
