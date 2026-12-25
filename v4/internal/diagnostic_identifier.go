package internal

import (
    "crypto/sha256"
    "encoding/hex"
)

/* DiagnosticIdentifierDigest answers the first 16 hex digits of the sha-256 of an identifier, so an error context can tell two identifiers apart without quoting either */
func DiagnosticIdentifierDigest(identifier string) string {
    digest := sha256.Sum256([]byte(identifier))

    return hex.EncodeToString(digest[:8])
}
