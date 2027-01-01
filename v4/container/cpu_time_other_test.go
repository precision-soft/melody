//go:build !unix

package container

import (
    "time"
)

func measuredCpuTime(work func()) time.Duration {
    startedAt := time.Now()
    work()

    return time.Since(startedAt)
}
