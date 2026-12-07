package internal

import (
    "sync/atomic"
)

var inMemoryHmacNonceGuardsBuilt atomic.Int64

/* RecordInMemoryHmacNonceGuardBuilt counts an HMAC token source built on its default in-process nonce guard; the boot reads the count to warn of one outside the development environment */
func RecordInMemoryHmacNonceGuardBuilt() {
    inMemoryHmacNonceGuardsBuilt.Add(1)
}

/* ForgetInMemoryHmacNonceGuardBuilt takes back one count, for a test whose recorded source leaves with the test */
func ForgetInMemoryHmacNonceGuardBuilt() {
    inMemoryHmacNonceGuardsBuilt.Add(-1)
}

/* InMemoryHmacNonceGuardsBuilt is process-wide, as InMemoryTotpReplayGuardsBuilt is */
func InMemoryHmacNonceGuardsBuilt() int64 {
    return inMemoryHmacNonceGuardsBuilt.Load()
}
