package internal

import (
    "sync/atomic"
)

var logTransportsBuilt atomic.Int64

var logTransportBuiltAfterBoot atomic.Pointer[func()]

/* RecordLogTransportBuilt counts a mailer log transport built in this process; the boot reads the count to warn of one outside the development environment, and a transport built after the boot calls the hook the application armed */
func RecordLogTransportBuilt() {
    logTransportsBuilt.Add(1)

    if hook := logTransportBuiltAfterBoot.Load(); nil != hook {
        (*hook)()
    }
}

/* ForgetLogTransportBuilt takes back one count, for a test whose recorded transport leaves with the test */
func ForgetLogTransportBuilt() {
    logTransportsBuilt.Add(-1)
}

/* LogTransportsBuilt answers how many mailer log transports this process built: one count for the process, not per application, so a transport another application or a dropped probe built counts too */
func LogTransportsBuilt() int64 {
    return logTransportsBuilt.Load()
}

/* ArmLogTransportBuiltAfterBoot installs the hook a transport built after the boot calls, replacing the one armed before; the answer disarms it, unless another was armed since */
func ArmLogTransportBuiltAfterBoot(hook func()) func() {
    armed := &hook
    logTransportBuiltAfterBoot.Store(armed)

    return func() {
        logTransportBuiltAfterBoot.CompareAndSwap(armed, nil)
    }
}
