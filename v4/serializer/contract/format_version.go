package contract

import (
    "errors"
)

/* FormatVersion is the major whose shape a payload the framework wrote carries. The framework writes FormatVersionCurrent beside the payload's own keys under FormatMarkerKey and reads a marked payload by its exact keys; a payload without the marker is one an earlier major wrote. */
type FormatVersion int

const (
    /* FormatVersion3 is the shape the third major wrote, without a marker. */
    FormatVersion3 FormatVersion = 3
    /* FormatVersion4 is the shape this major writes. */
    FormatVersion4 FormatVersion = 4
    /* FormatVersionCurrent is the version every payload the framework writes is marked with; it is always supported. */
    FormatVersionCurrent = FormatVersion4
)

/* FormatMarkerKey is the top-level key the format version is written under. */
const FormatMarkerKey = "_melody"

/* ErrFormatVersionRefused answers a payload whose format version the application does not support: a marker naming a version other than the current one, a marker that is not an integer or is written twice, or a payload without the marker when its kind has no earlier shape or FormatVersion3 is not among the supported versions. */
var ErrFormatVersionRefused = errors.New("the payload's format version is refused")

/* LegacyFormatReadWarningMessage is the warning a read of a payload in the third major's format writes once it was translated, at most once a minute per payload kind, its context naming the kind and the version read. */
const LegacyFormatReadWarningMessage = "a payload in the third major's format was read and translated"

/* LegacyFormatRefusedWarningMessage is the warning a read writes when it refuses a payload by its format version, at most once a minute per payload kind, its context naming the kind and the version refused; the read still answers ErrFormatVersionRefused each time. */
const LegacyFormatRefusedWarningMessage = "a payload in a format version this application does not support was refused"
