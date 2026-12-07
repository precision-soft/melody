package internal

import (
    "sync/atomic"
)

var inMemoryTotpReplayGuardsBuilt atomic.Int64

/* RecordInMemoryTotpReplayGuardBuilt counts a TOTP authenticator built on its default in-process replay guard; the boot reads the count to warn of one outside the development environment */
func RecordInMemoryTotpReplayGuardBuilt() {
    inMemoryTotpReplayGuardsBuilt.Add(1)
}

/* ForgetInMemoryTotpReplayGuardBuilt takes back one count, for a test whose recorded authenticator leaves with the test */
func ForgetInMemoryTotpReplayGuardBuilt() {
    inMemoryTotpReplayGuardsBuilt.Add(-1)
}

/* InMemoryTotpReplayGuardsBuilt is process-wide, as LogTransportsBuilt is */
func InMemoryTotpReplayGuardsBuilt() int64 {
    return inMemoryTotpReplayGuardsBuilt.Load()
}
