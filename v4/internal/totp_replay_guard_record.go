package internal

var inMemoryTotpReplayGuardRecord builtRecord

/* RecordInMemoryTotpReplayGuardBuilt counts a TOTP authenticator built on its default in-process replay guard. */
func RecordInMemoryTotpReplayGuardBuilt() {
    inMemoryTotpReplayGuardRecord.record()
}

/* ForgetInMemoryTotpReplayGuardBuilt takes back one count, for a test whose recorded authenticator leaves with the test */
func ForgetInMemoryTotpReplayGuardBuilt() {
    inMemoryTotpReplayGuardRecord.forget()
}

/* InMemoryTotpReplayGuardsBuilt is process-wide, as LogTransportsBuilt is */
func InMemoryTotpReplayGuardsBuilt() int64 {
    return inMemoryTotpReplayGuardRecord.count()
}

/* ClaimInMemoryTotpReplayGuardsBuilt registers an application's share of the kind; owns answers whether the recording goroutine runs one of its container's providers */
func ClaimInMemoryTotpReplayGuardsBuilt(owns func() bool) *BuiltValueClaim {
    return inMemoryTotpReplayGuardRecord.claim(owns)
}
