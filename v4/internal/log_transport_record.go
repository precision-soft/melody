package internal

import (
    "sync/atomic"
)

var logTransportsBuilt atomic.Int64

/* RecordLogTransportBuilt counts a mailer log transport built in this process; the boot reads the count to warn of one outside the development environment */
func RecordLogTransportBuilt() {
    logTransportsBuilt.Add(1)
}

/* ForgetLogTransportBuilt takes back one count, for a test whose recorded transport leaves with the test */
func ForgetLogTransportBuilt() {
    logTransportsBuilt.Add(-1)
}

/* LogTransportsBuilt answers how many mailer log transports this process built: one count for the process, not per application, so a transport another application or a dropped probe built counts too, and one built after the boot reads too late */
func LogTransportsBuilt() int64 {
    return logTransportsBuilt.Load()
}
