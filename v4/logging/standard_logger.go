package logging

import (
    "log"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* NewStandardErrorLogger adapts a melody logger to the *log.Logger net/http's Server.ErrorLog wants. */
func NewStandardErrorLogger(logger loggingcontract.Logger, message string) *log.Logger {
    return log.New(&standardLogWriter{logger: logger, message: message}, "", 0)
}

/* netHttpPanicLinePrefix opens the line net/http's server writes for a panic it recovered while serving a connection */
const netHttpPanicLinePrefix = "http: panic serving "

type standardLogWriter struct {
    logger  loggingcontract.Logger
    message string
}

/* Write files one record per write the standard logger makes; see .documentation/package/LOGGING.md. */
func (instance *standardLogWriter) Write(data []byte) (int, error) {
    written := len(data)

    line := strings.TrimRight(string(data), "\n")
    if "" == line {
        return written, nil
    }

    /* a typed nil held in the interface is as inert as an untyped one: net/http calls this on its own goroutines, where a panic would take the connection down with no record */
    if true == exception.IsNil(instance.logger) {
        return written, nil
    }

    context := loggingcontract.Context{
        "line": line,
    }

    if true == strings.HasPrefix(line, netHttpPanicLinePrefix) {
        instance.logger.Error(instance.message, context)

        return written, nil
    }

    instance.logger.Warning(instance.message, context)

    return written, nil
}
