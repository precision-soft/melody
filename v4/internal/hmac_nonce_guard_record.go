package internal

var inMemoryHmacNonceGuardRecord builtRecord

/* RecordInMemoryHmacNonceGuardBuilt counts an HMAC token source built on its default in-process nonce guard. */
func RecordInMemoryHmacNonceGuardBuilt() {
    inMemoryHmacNonceGuardRecord.record()
}

/* ForgetInMemoryHmacNonceGuardBuilt takes back one count, for a test whose recorded source leaves with the test */
func ForgetInMemoryHmacNonceGuardBuilt() {
    inMemoryHmacNonceGuardRecord.forget()
}

/* InMemoryHmacNonceGuardsBuilt is process-wide, as InMemoryTotpReplayGuardsBuilt is */
func InMemoryHmacNonceGuardsBuilt() int64 {
    return inMemoryHmacNonceGuardRecord.count()
}

/* ArmInMemoryHmacNonceGuardBuiltAfterBoot is ArmLogTransportBuiltAfterBoot for the HMAC nonce guard */
func ArmInMemoryHmacNonceGuardBuiltAfterBoot(hook func()) func() {
    return inMemoryHmacNonceGuardRecord.armAfterBoot(hook)
}
