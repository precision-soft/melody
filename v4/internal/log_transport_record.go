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

/* LogTransportsBuilt answers how many mailer log transports this process built: one count for the process, not per application, so a transport another application or a dropped probe built counts too */
func LogTransportsBuilt() int64 {
    return logTransportRecord.count()
}

/* ArmLogTransportBuiltAfterBoot installs the hook a transport built after the boot calls, replacing the one armed before; the answer disarms it, unless another was armed since */
func ArmLogTransportBuiltAfterBoot(hook func()) func() {
    return logTransportRecord.armAfterBoot(hook)
}
