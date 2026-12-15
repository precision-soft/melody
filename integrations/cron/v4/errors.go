package cron

import (
    "errors"

    "github.com/precision-soft/melody/v4/exception"
)

var (
    ErrNoOutputPath                       = errors.New("cron: no output path configured")
    ErrNoLogsDirectory                    = errors.New("cron: no logs directory configured")
    ErrTemplateNotFound                   = errors.New("cron: template not registered")
    ErrHeartbeatUserMissing               = errors.New("cron: heartbeat is configured but no user is set")
    ErrHeartbeatDestinationUnmatched      = errors.New("cron: heartbeat destination does not match any written destination")
    ErrHeartbeatDestinationDefaultMissing = errors.New("cron: heartbeat destination 'default' requested but the default destination has no entries")
    ErrHeartbeatPathUnresolved            = errors.New("cron: the heartbeat is enabled but neither a heartbeat path nor a logs directory to derive it from is set")
    ErrHeartbeatCommandEmpty              = errors.New("cron: the heartbeat command names no program")
    ErrDestinationEscape                  = errors.New("cron: path escapes the allowed directory")
    ErrEntryEmptyUser                     = errors.New("cron: entry has empty user")
    ErrLogsDirectoryNotWritable           = errors.New("cron: the logs directory cannot be written by an entry's user")
    ErrLogDirectoryReplaced               = errors.New("cron: a log directory component is a link or not a directory, which the generator never follows")
    ErrEntryEmptyCommand                  = errors.New("cron: entry has no command to run")
    ErrShellScriptArguments               = errors.New("cron: entry arguments follow a shell -c script, which reads them as its positional parameters")
    ErrForbiddenCharacter                 = errors.New("cron: token contains forbidden character")
    ErrFieldContainsWhitespace            = errors.New("cron: field contains whitespace")
    ErrSteppedSingleValue                 = errors.New("cron: field steps a single value, which the target schedulers read differently")
    ErrBusyboxDivergentDaySchedule        = errors.New("cron: day fields mean a different schedule under busybox crond")
    ErrK8sImageMissing                    = errors.New("cron: the k8s template requires a container image")
    ErrK8sInvalidName                     = errors.New("cron: command name does not yield a valid k8s resource name")
    ErrK8sDuplicateName                   = errors.New("cron: two commands map to the same k8s resource name")
    ErrK8sInvalidRestartPolicy            = errors.New("cron: k8s restartPolicy must be OnFailure or Never")
    ErrK8sInvalidNamespace                = errors.New("cron: k8s namespace is not a valid RFC 1123 label")
    ErrInvalidSchedule                    = errors.New("cron: schedule field is not a valid cron expression")
    ErrUnknownScheduledCommand            = errors.New("cron: scheduled command has no matching registered command")
    ErrUnsupportedRunnerEntry             = errors.New("cron: the in-process runner supports only name-scheduled single-instance entries")
    ErrUnknownRunnerDialect               = errors.New("cron: unknown runner dialect")
    ErrUnknownTimezone                    = errors.New("cron: unknown timezone")
    ErrDuplicateRunnerCommand             = errors.New("cron: two runner commands share one name")
    ErrNilRunnerCommand                   = errors.New("cron: a runner command is nil")
    ErrNilRunnerCommandFlag               = errors.New("cron: runner command answers a nil flag")
    ErrCommandTimeout                     = errors.New("cron: scheduled command exceeded its timeout")
    ErrInvalidApplicationName             = errors.New("cron: application name contains a control character")
    ErrTickDedupUnavailable               = errors.New("cron: the tick dedup locker could not be reached")
    ErrUnknownTickDedupFailureMode        = errors.New("cron: unknown tick dedup failure mode")
)

/* commandTimeoutFailure is the single-valued link that lets one error answer both errors.Is against ErrCommandTimeout and errors.Is against the command's own sentinel. errors.Join is not used because its Unwrap is []error and exception.LogContext follows only the branch a deep errors.As reaches, which would drop the command's own context from the record. */
type commandTimeoutFailure struct {
    cause error
}

func (instance *commandTimeoutFailure) Error() string {
    return ErrCommandTimeout.Error()
}

func (instance *commandTimeoutFailure) Is(target error) bool {
    return ErrCommandTimeout == target
}

func (instance *commandTimeoutFailure) Unwrap() error {
    return instance.cause
}

/* commandTimeoutCause answers the cause a timeout error wraps: the sentinel alone when the command reported nothing, and the sentinel over the command's own failure when it did, so both stay reachable down one chain. */
func commandTimeoutCause(runErr error) error {
    if true == exception.IsNil(runErr) {
        return ErrCommandTimeout
    }

    return &commandTimeoutFailure{cause: runErr}
}
