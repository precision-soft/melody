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

/* ClaimInMemoryHmacNonceGuardsBuilt registers an application's share of the kind; owns answers whether the recording goroutine runs one of its container's providers */
func ClaimInMemoryHmacNonceGuardsBuilt(owns func() bool) *BuiltValueClaim {
    return inMemoryHmacNonceGuardRecord.claim(owns)
}
