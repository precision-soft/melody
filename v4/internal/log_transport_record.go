package internal

var logTransportRecord builtRecord

/* RecordLogTransportBuilt counts a mailer log transport built in this process; the boot reads the count to warn of one outside the development environment, and a transport built after the boot calls the hook the application armed */
func RecordLogTransportBuilt() {
    logTransportRecord.record()
}

/* ForgetLogTransportBuilt takes back one count, for a test whose recorded transport leaves with the test */
func ForgetLogTransportBuilt() {
    logTransportRecord.forget()
}

/* LogTransportsBuilt answers how many mailer log transports this process built: one count for the process; an application reads its own share through its claim */
func LogTransportsBuilt() int64 {
    return logTransportRecord.count()
}

/* ClaimLogTransportsBuilt registers an application's share of the kind; owns answers whether the recording goroutine runs one of its container's providers */
func ClaimLogTransportsBuilt(owns func() bool) *BuiltValueClaim {
    return logTransportRecord.claim(owns)
}
