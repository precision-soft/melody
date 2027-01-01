//go:build !unix

package internal

import (
    "time"
)

func measuredCpuTime(work func()) time.Duration {
    startedAt := time.Now()
    work()

    return time.Since(startedAt)
}
