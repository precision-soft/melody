package repository

import (
    "time"

    melodyclock "github.com/precision-soft/melody/v4/clock"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
)

/* kernelNow reads the kernel's clock, so a frozen clock dates the rows it writes; a runtime without one, a bare test runtime, reads the system's */
func kernelNow(runtimeInstance melodycontainercontract.Runtime) time.Time {
    if nil != runtimeInstance {
        if clockInstance, clockErr := melodyclock.ClockFromRuntime(runtimeInstance); nil == clockErr && nil != clockInstance {
            return clockInstance.Now()
        }
    }

    return time.Now()
}
