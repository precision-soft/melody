//go:build unix

package container

import (
    "syscall"
    "time"
)

/* the process's cpu time, which a loaded machine does not stretch the way it stretches the wall clock */
func measuredCpuTime(work func()) time.Duration {
    before := processCpuTime()
    work()

    return processCpuTime() - before
}

func processCpuTime() time.Duration {
    var usage syscall.Rusage
    if nil != syscall.Getrusage(syscall.RUSAGE_SELF, &usage) {
        return 0
    }

    return time.Duration(usage.Utime.Nano() + usage.Stime.Nano())
}
