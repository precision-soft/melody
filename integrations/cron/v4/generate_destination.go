package cron

import (
    "errors"
    "fmt"
    "os"
    "path/filepath"
    "sort"
    "strings"

    "github.com/precision-soft/melody/v4/atomicfile"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* writeDestinations answers what it wrote, what there was to say about an empty run and what stopped it, and leaves the report to the caller's defer: destinations are written one by one with no rollback, so the writes before a failure tell the consumer what a partial run left on disk. */
func (instance *GenerateCommand) writeDestinations(
    options *runOptions,
    entries []Entry,
) ([]destinationWrite, []string, string, error) {
    /* the k8s namespace is a single global option, so resource-name collisions span every destination file; catch them across the whole set before any manifest is rendered or written */
    if true == options.rendersK8s() {
        if uniqueErr := ensureK8sNamesUnique(entries); nil != uniqueErr {
            return nil, nil, "", uniqueErr
        }
    }

    entriesByDestination, groupErr := groupEntriesByDestination(entries, options.outputPath)
    if nil != groupErr {
        return nil, nil, "", groupErr
    }

    /* an empty configuration still sweeps, since every destination an earlier configuration wrote is then stale; it stays a success */
    if 0 == len(entriesByDestination) && false == options.heartbeatEnabled {
        pruned, pruneErr := pruneStaleDestinations(options, nil)

        return nil, pruned, "the cron Configuration is empty and no --heartbeat-path or --heartbeat-command was provided; nothing to write", pruneErr
    }

    if 0 == len(entriesByDestination) && true == options.heartbeatEnabled {
        /* the k8s template renders no heartbeat, so an empty configuration leaves nothing to render, but the sweep still runs */
        if true == options.rendersK8s() {
            pruned, pruneErr := pruneStaleDestinations(options, nil)

            return nil, pruned, "the cron Configuration is empty and the k8s template does not emit heartbeat CronJobs; nothing to write", pruneErr
        }

        entriesByDestination[options.outputPath] = nil
    }

    destinationPaths := make([]string, 0, len(entriesByDestination))
    for destination := range entriesByDestination {
        destinationPaths = append(destinationPaths, destination)
    }
    sort.Strings(destinationPaths)

    /* the k8s template ignores heartbeat options, so the requested heartbeat destinations are dropped for it rather than resolved against the written destinations and refused */
    heartbeatRequested := options.heartbeatRequested
    if true == options.rendersK8s() {
        heartbeatRequested = nil
    }

    heartbeatDestinations, heartbeatDestinationsErr := resolveHeartbeatDestinations(
        heartbeatRequested,
        options.outputPath,
        destinationPaths,
    )
    if nil != heartbeatDestinationsErr {
        return nil, nil, "", heartbeatDestinationsErr
    }

    /* every destination renders before the first is written, so a refused render leaves the manifests as they were */
    contents := make([]string, 0, len(destinationPaths))
    for _, destination := range destinationPaths {
        destinationEntries := entriesByDestination[destination]

        renderOptions := RenderOptions{
            Image:           options.image,
            Namespace:       options.namespace,
            RestartPolicy:   options.restartPolicy,
            ApplicationName: options.applicationName,
        }
        if true == options.heartbeatEnabled && true == heartbeatDestinations[destination] {
            renderOptions.HeartbeatUser = options.defaultUserName
            renderOptions.HeartbeatPath = options.heartbeatPath
            renderOptions.HeartbeatCommand = options.heartbeatCommand
        }

        content, renderErr := options.template.Render(destinationEntries, renderOptions)
        if nil != renderErr {
            return nil, nil, "", exception.NewError(
                fmt.Sprintf("cron: could not render %s content for %s: %s", options.template.Name(), destination, renderErr.Error()),
                exceptioncontract.Context{
                    "template":    options.template.Name(),
                    "destination": destination,
                },
                renderErr,
            )
        }

        contents = append(contents, content)
    }

    writes := make([]destinationWrite, 0, len(destinationPaths))
    for position, destination := range destinationPaths {
        destinationEntries := entriesByDestination[destination]
        content := contents[position]

        if mkdirErr := os.MkdirAll(filepath.Dir(destination), options.directoryMode); nil != mkdirErr {
            return writes, nil, "", exception.NewError(
                "cron: could not create the output directory",
                exceptioncontract.Context{"directory": filepath.Dir(destination)},
                mkdirErr,
            )
        }

        written := destinationWrite{
            Destination:   destination,
            Entries:       len(destinationEntries),
            HeartbeatOnly: 0 == len(destinationEntries) && true == options.heartbeatEnabled,
        }

        if writeErr := atomicWriteFile(destination, []byte(content), 0o644); nil != writeErr {
            /* a failed directory fsync comes after the rename, so the destination is on disk and the report names it */
            if true == errors.Is(writeErr, atomicfile.ErrDirectorySync) {
                writes = append(writes, written)
            }

            return writes, nil, "", writeErr
        }

        writes = append(writes, written)
    }

    pruned, pruneErr := pruneStaleDestinations(options, writes)

    return writes, pruned, "", pruneErr
}

/* the door atomicWriteFile writes through, so a pin can answer the directory fsync failure that comes after the rename */
var atomicWrite = atomicfile.Write

/* atomicWriteFile writes the content through atomicfile.Write: a temporary file beside the destination, renamed into place and removed on every failure before the rename. The mode applies to a new destination; an existing one keeps its permission bits, without setuid, setgid and sticky, so a crontab narrowed to 0600 is not widened. A process killed before the rename leaves the temporary file, which a later --prune removes and reports once it carries this application's marker or none. */
func atomicWriteFile(destination string, content []byte, mode os.FileMode) error {
    writeErr := atomicWrite(destination, content, atomicfile.WriteConfig{NewFileMode: mode, TemporaryPattern: generatorTemporaryPrefix + "*" + generatorTemporarySuffix})
    if true == errors.Is(writeErr, atomicfile.ErrDirectorySync) {
        return exception.NewError(
            "cron: the destination was written and its directory could not be fsynced",
            exceptioncontract.Context{"destination": destination},
            writeErr,
        )
    }

    if nil != writeErr {
        return exception.NewError(
            "cron: could not write the destination atomically",
            exceptioncontract.Context{"destination": destination},
            writeErr,
        )
    }

    return nil
}

func groupEntriesByDestination(entries []Entry, defaultDestination string) (map[string][]Entry, error) {
    grouped := make(map[string][]Entry)
    defaultDirectory := filepath.Dir(defaultDestination)

    for _, entry := range entries {
        destination, resolveErr := resolveEntryDestination(entry.DestinationFile, defaultDestination, defaultDirectory)
        if nil != resolveErr {
            return nil, resolveErr
        }

        grouped[destination] = append(grouped[destination], entry)
    }

    return grouped, nil
}

func resolveEntryDestination(entryDestination string, defaultDestination string, defaultDirectory string) (string, error) {
    if "" == entryDestination {
        return defaultDestination, nil
    }

    if true == filepath.IsAbs(entryDestination) {
        return filepath.Clean(entryDestination), nil
    }

    joined := filepath.Join(defaultDirectory, entryDestination)
    cleanedDirectory := filepath.Clean(defaultDirectory)

    if false == isWithinDirectory(joined, cleanedDirectory) {
        return "", exception.NewError(
            "cron: EntryConfig.DestinationFile escapes the default destination directory; use an absolute path if the destination must live elsewhere",
            exceptioncontract.Context{
                "destinationFile":  entryDestination,
                "resolvedPath":     joined,
                "defaultDirectory": cleanedDirectory,
            },
            ErrDestinationEscape,
        )
    }

    return joined, nil
}

/* isWithinDirectory answers on the cleaned names deliberately: it refuses a DestinationFile that walks out of dir(--out) with "..", while a symbolic link inside the directory is the operator's layout and is allowed, as an absolute path is. */
func isWithinDirectory(candidate string, parent string) bool {
    if candidate == parent {
        return true
    }

    parentWithSeparator := parent
    if false == strings.HasSuffix(parentWithSeparator, string(filepath.Separator)) {
        parentWithSeparator += string(filepath.Separator)
    }

    return strings.HasPrefix(candidate, parentWithSeparator)
}

func resolveHeartbeatDestinations(
    requested []string,
    outputPath string,
    destinationPaths []string,
) (map[string]bool, error) {
    selected := make(map[string]bool, len(destinationPaths))

    if 0 == len(requested) {
        for _, destination := range destinationPaths {
            selected[destination] = true
        }

        return selected, nil
    }

    destinationSet := make(map[string]bool, len(destinationPaths))
    for _, destination := range destinationPaths {
        destinationSet[destination] = true
    }

    defaultDirectory := filepath.Dir(outputPath)

    for _, value := range requested {
        if heartbeatDestinationDefault == value {
            if false == destinationSet[outputPath] {
                return nil, exception.NewError(
                    "cron: --heartbeat-destination=default requested but the default destination has no entries and would not be written",
                    exceptioncontract.Context{"defaultDestination": outputPath},
                    ErrHeartbeatDestinationDefaultMissing,
                )
            }

            selected[outputPath] = true
            continue
        }

        candidate := value
        if false == filepath.IsAbs(candidate) {
            candidate = filepath.Join(defaultDirectory, candidate)
        } else {
            candidate = filepath.Clean(candidate)
        }

        if false == destinationSet[candidate] {
            return nil, exception.NewError(
                fmt.Sprintf("cron: --%s=%q resolves to %q, which is not among the destinations being written (%s)", HeartbeatDestinationFlagName, value, candidate, strings.Join(destinationPaths, ", ")),
                exceptioncontract.Context{
                    "requested":         value,
                    "resolved":          candidate,
                    "validDestinations": destinationPaths,
                },
                ErrHeartbeatDestinationUnmatched,
            )
        }

        selected[candidate] = true
    }

    return selected, nil
}
