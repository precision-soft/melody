package cli

import (
    "errors"
    "fmt"
    "io"
    "os"
    "strconv"
    "time"

    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/precision-soft/melody/v4/.example/reporting"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    melodylock "github.com/precision-soft/melody/v4/lock"
    melodylockcontract "github.com/precision-soft/melody/v4/lock/contract"
)

type CatalogReportRefreshCommand struct{}

func NewCatalogReportRefreshCommand() *CatalogReportRefreshCommand {
    return &CatalogReportRefreshCommand{}
}

func (instance *CatalogReportRefreshCommand) Name() string {
    return "catalog:report:refresh"
}

func (instance *CatalogReportRefreshCommand) Description() string {
    return "takes a fresh reading of the catalogue and leaves it in the cache"
}

func (instance *CatalogReportRefreshCommand) Flags() []melodyclicontract.Flag {
    return nil
}

/* Run takes the archive's lock first and writes the archive before the export, the durable half. */
func (instance *CatalogReportRefreshCommand) Run(runtimeInstance melodycontainercontract.Runtime, commandContext *melodyclicontract.CommandContext) error {
    reportService, resolveErr := melodyruntime.FromRuntimeByType[*reporting.CatalogReportService](runtimeInstance)
    if nil != resolveErr {
        return resolveErr
    }

    exporter, exporterErr := melodyruntime.FromRuntimeByType[*reporting.CatalogReportExporter](runtimeInstance)
    if nil != exporterErr {
        return exporterErr
    }

    writer := commandContext.Writer
    if nil == writer {
        writer = os.Stdout
    }

    /* an archive that cannot be reached (its locker resolves by opening the postgres handle) does not take the reading and the export with it: the run goes on without the archive, and its failure takes the exit code at the end */
    archiveLocker, lockerErr := archiveLockerOf(runtimeInstance)
    if nil != lockerErr {
        return instance.refresh(runtimeInstance, reportService, exporter, writer, lockerErr)
    }

    /* the lock is held through RunExclusive, which renews it while the run works, hands the run a runtime cancelled before the lease could lapse, and releases it on a runtime the run's cancellation does not reach */
    ran, exclusiveErr := melodylock.RunExclusive(
        runtimeInstance,
        archiveLocker,
        archiveLockName,
        melodylock.ExclusiveOptions{Ttl: melodybound.Of(archiveLockTtl)},
        func(heldRuntime melodycontainercontract.Runtime) error {
            return instance.refresh(heldRuntime, reportService, exporter, writer, nil)
        },
    )
    if true == ran {
        return exclusiveErr
    }

    if nil != exclusiveErr {
        /* a lock error is an unreachable archive: the reading and the export go on, the failure takes the exit code */
        return instance.refresh(runtimeInstance, reportService, exporter, writer, archiveOwnRefusalOrWrapped("catalog report refresh: the archive's lock could not be taken", exclusiveErr))
    }

    /* RunExclusive answers (false, nil) for a stop during the acquire as for a lock held elsewhere: a run that was stopped says so rather than naming a contender that need not exist */
    if stopErr := runtimeInstance.Context().Err(); nil != stopErr {
        return exception.NewError("catalog report refresh: the run was stopped before the archive's lock was taken", nil, stopErr)
    }

    fmt.Fprintln(writer, "another process is taking this reading right now; nothing was read, exported or recorded by this one")

    return nil
}

/* refresh takes the reading, records it in the archive unless archiveFailure already says the archive is unreachable, exports it and prints what happened */
func (instance *CatalogReportRefreshCommand) refresh(
    runtimeInstance melodycontainercontract.Runtime,
    reportService *reporting.CatalogReportService,
    exporter *reporting.CatalogReportExporter,
    writer io.Writer,
    archiveFailure error,
) (runErr error) {
    reading, refreshErr := reportService.Refresh(runtimeInstance)
    if nil != refreshErr {
        /* a reading that fails after the archive has refused carries both, so the second failure does not hide the first, which is the one that names the database */
        if nil != archiveFailure {
            return exception.NewError(
                "catalog report refresh: "+refreshErr.Error()+"; "+archiveFailure.Error(),
                nil,
                errors.Join(refreshErr, archiveFailure),
            )
        }

        return refreshErr
    }

    archived := false
    if nil == archiveFailure {
        recorded, archiveErr := reportService.Archive(runtimeInstance, reading)
        if nil != archiveErr {
            archiveFailure = archiveOwnRefusalOrWrapped("catalog report refresh: recording the reading in the archive did not complete", archiveErr)
        }

        archived = recorded
    }

    /* the export ships this run's reading, and a refusing sink fails the run */
    exported, exportErr := exporter.Export(runtimeInstance, reading)

    headers := []string{
        "RECORDED_AT",
        "HEADLINE",
        "PAYLOAD",
        "EXPORTED",
        "ARCHIVED",
    }

    rows := [][]string{
        {
            reading.RecordedAt.UTC().Format(time.RFC3339),
            reading.Headline,
            reading.Payload,
            strconv.FormatBool(exported),
            strconv.FormatBool(archived),
        },
    }

    /* printed BEFORE the sink's refusal is returned, so the operator reads that the archive holds the reading the sink did not receive */
    tableErr := fprintTable(writer, headers, rows)

    /* the export's and the archive's failures stay first; a table the writer refused is joined after them */
    defer func() {
        if nil != tableErr {
            runErr = errors.Join(runErr, tableErr)
        }
    }()

    /* ARCHIVED false with no failure: the archive already holds a reading taken in this second */
    if nil == archiveFailure && false == archived {
        fmt.Fprintln(writer, "the archive already holds a reading taken at this instant; nothing new was recorded")
    }

    if nil != exportErr {
        if true == archived {
            fmt.Fprintln(writer, "the archive holds this reading; the sink did not receive it")
        }

        if nil != archiveFailure {
            /* both halves failed: the console and the exit carry both, so neither hides the other */
            fmt.Fprintln(writer, "the archive did not record this reading: "+archiveFailure.Error())
            fmt.Fprintln(writer, "the sink did not receive it either: "+exportErr.Error())

            /* one message on one line, since the cli engine escapes a newline in a failure's message, with the join as the cause, so errors.Is reaches either half */
            return exception.NewError(
                "catalog report refresh: "+archiveFailure.Error()+"; "+exportErr.Error(),
                nil,
                errors.Join(archiveFailure, exportErr),
            )
        }

        return exportErr
    }

    if nil != archiveFailure {
        if true == exported {
            fmt.Fprintln(writer, "the reading was taken and exported; the archive did not record it")
        } else {
            fmt.Fprintln(writer, "the reading was taken; no sink is configured, and the archive did not record it")
        }

        return archiveFailure
    }

    return nil
}

/* the cli engine renders a failure from its message alone, so the refusal's words are carried in it */
func archiveOwnRefusalOrWrapped(headline string, cause error) error {
    return exception.NewError(headline+": "+cause.Error(), nil, cause)
}

var _ melodyclicontract.Command = (*CatalogReportRefreshCommand)(nil)

const archiveLockName = "example.catalog.reading.archive"

/* a postgres advisory lock lives as long as its session; the ttl still drives the renewal cadence */
const archiveLockTtl = 30 * time.Second

/* a lock held in the database being written cannot disagree with the write it guards */
func archiveLockerOf(runtimeInstance melodycontainercontract.Runtime) (melodylockcontract.Locker, error) {
    locker, lockerErr := melodyruntime.FromRuntime[melodylockcontract.Locker](
        runtimeInstance,
        persistence.ServiceArchiveLocker,
    )
    if nil != lockerErr {
        /* a refusal of this application's own — the archive's database named with where it is — is handed back as it is, so the console line names the database; anything else is wrapped with what was being resolved */
        return nil, archiveOwnRefusalOrWrapped("catalog report refresh: the archive's locker could not be resolved", lockerErr)
    }

    return locker, nil
}
