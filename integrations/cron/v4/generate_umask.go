package cron

import (
    "os"
    "strconv"
    "strings"
)

/* processUmask reads the umask from /proc/self/status, since setting it to read it races every file the process creates meanwhile; where it cannot be read it answers none, judging the mode as configured. */
func processUmask() os.FileMode {
    status, readErr := os.ReadFile("/proc/self/status")
    if nil != readErr {
        return 0
    }

    for _, line := range strings.Split(string(status), "\n") {
        value, found := strings.CutPrefix(line, "Umask:")
        if false == found {
            continue
        }

        umask, parseErr := strconv.ParseUint(strings.TrimSpace(value), 8, 32)
        if nil != parseErr {
            return 0
        }

        return os.FileMode(umask).Perm()
    }

    return 0
}
