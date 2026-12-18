package debugcommand

import (
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

/* clockOfRuntime answers the kernel's clock, so an envelope's start and duration read the application's time; a runtime that carries none answers the system clock */
func clockOfRuntime(runtimeInstance containercontract.Runtime) clockcontract.Clock {
    if nil != runtimeInstance {
        if clockInstance, clockErr := clock.ClockFromRuntime(runtimeInstance); nil == clockErr && nil != clockInstance {
            return clockInstance
        }
    }

    return clock.NewSystemClock()
}
