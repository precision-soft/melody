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

/* ArmInMemoryTotpReplayGuardBuiltAfterBoot is ArmLogTransportBuiltAfterBoot for the TOTP replay guard */
func ArmInMemoryTotpReplayGuardBuiltAfterBoot(hook func()) func() {
    return inMemoryTotpReplayGuardRecord.armAfterBoot(hook)
}
