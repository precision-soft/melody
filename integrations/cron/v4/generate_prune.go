package cron

import (
    "bytes"
    "errors"
    "fmt"
    "io"
    "io/fs"
    "os"
    "path/filepath"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/atomicfile"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* pruneStaleDestinations empties the destinations this generator wrote earlier that this run does not produce, so a retired or moved entry does not keep running under crond. Because emptying is irreversible it is opt-in, reads only the output directory without recursing or following an absolute destination, and empties only a file whose leading lines carry, as an exact line, the ownership line of the template generating now for this application; a run with no application name cannot sweep. Emptying renders the template with no entries, so the file keeps its header and marker and stays recognisable to the next run. */
func pruneStaleDestinations(options *runOptions, writes []destinationWrite) ([]string, error) {
    if false == options.prune {
        return nil, nil
    }

    /* without a name no line separates this application's destinations from another's, so the sweep is refused before the directory is read */
    if "" == options.applicationName {
        return nil, exception.NewError(
            "cron: --prune needs the name the application runs under to tell its own destinations from another application's, and the cli configuration carries none",
            exceptioncontract.Context{"flag": PruneFlagName},
            nil,
        )
    }

    marker := options.template.OwnershipMarker(options.applicationName)
    if "" == strings.TrimSpace(marker) {
        return nil, nil
    }

    /* a dialect that ignores the name answers lines another application may write, so its sweep is refused */
    if false == strings.HasSuffix(marker, " for "+options.applicationName) {
        return nil, exception.NewError(
            "cron: --prune sweeps only on an ownership line that names this application, and the template's line does not; give the dialect a line ending in \" for \" and the application's cli name, or generate without --prune",
            exceptioncontract.Context{"flag": PruneFlagName, "ownershipMarker": marker, "application": options.applicationName},
            nil,
        )
    }

    written := make(map[string]bool, len(writes))
    for _, write := range writes {
        written[write.Destination] = true
    }

    outputDirectory := filepath.Dir(options.outputPath)

    directoryEntries, readDirErr := os.ReadDir(outputDirectory)
    if true == errors.Is(readDirErr, fs.ErrNotExist) {
        /* every destination was absolute, or there was none: a directory that is not there holds nothing to prune */
        return nil, nil
    }

    if nil != readDirErr {
        return nil, exception.NewError(
            "cron: could not read the output directory to prune it",
            exceptioncontract.Context{"directory": outputDirectory},
            readDirErr,
        )
    }

    emptyContent, renderErr := options.template.Render(nil, RenderOptions{ApplicationName: options.applicationName})
    if nil != renderErr {
        return nil, exception.NewError(
            fmt.Sprintf("cron: could not render the empty %s content used to prune", options.template.Name()),
            exceptioncontract.Context{"template": options.template.Name()},
            renderErr,
        )
    }

    pruned := make([]string, 0)

    for _, directoryEntry := range directoryEntries {
        /* only a regular file is a candidate: opening a fifo with no writer blocks forever, and a device, socket or symlink is not something this generator wrote */
        if false == directoryEntry.Type().IsRegular() {
            continue
        }

        candidate := filepath.Join(outputDirectory, directoryEntry.Name())
        if true == written[candidate] {
            continue
        }

        /* a temporary file a generator writes beside its destination carries the marker too; a young one may belong to a run still in flight, which would rename the emptied file over its live destination */
        temporary := isGeneratorTemporaryFile(directoryEntry.Name())
        if true == temporary {
            info, infoErr := directoryEntry.Info()
            if nil != infoErr || time.Since(info.ModTime()) < pruneTemporaryFileGrace {
                continue
            }
        }

        owned, ownershipErr := fileCarriesOwnershipMarker(candidate, marker)
        if nil != ownershipErr {
            return pruned, ownershipErr
        }

        if false == owned {
            continue
        }

        /* a leftover of a killed run is no destination crond reads, so it is removed rather than emptied */
        if true == temporary {
            if removeErr := os.Remove(candidate); nil != removeErr && false == errors.Is(removeErr, fs.ErrNotExist) {
                return pruned, exception.NewError("cron: could not remove a leftover temporary file while pruning", exceptioncontract.Context{"destination": candidate}, removeErr)
            }

            pruned = append(pruned, candidate)

            continue
        }

        /* a destination an earlier prune emptied already is left alone, so a run reports only what it changed */
        alreadyEmpty, emptyErr := fileHoldsExactly(candidate, emptyContent)
        if nil != emptyErr {
            return pruned, emptyErr
        }

        if true == alreadyEmpty {
            continue
        }

        if writeErr := atomicWriteFile(candidate, []byte(emptyContent), 0o644); nil != writeErr {
            /* emptied on disk before the failed directory fsync, so the report names it */
            if true == errors.Is(writeErr, atomicfile.ErrDirectorySync) {
                pruned = append(pruned, candidate)
            }

            return pruned, writeErr
        }

        pruned = append(pruned, candidate)
    }

    return pruned, nil
}

/* pruneTemporaryFileGrace is how old a generator's temporary file must be before a prune treats it as a leftover: a run writes and renames within seconds, so one younger than this may still be in flight */
const pruneTemporaryFileGrace = 5 * time.Minute

/* the temporary file atomicWriteFile leaves beside a destination is named by these, so --prune recognises its own leftovers */
const (
    generatorTemporaryPrefix = ".melody-cron-"
    generatorTemporarySuffix = ".tmp"
)

/* isGeneratorTemporaryFile answers whether a name is one atomicWriteFile creates beside a destination */
func isGeneratorTemporaryFile(name string) bool {
    return true == strings.HasPrefix(name, generatorTemporaryPrefix) && true == strings.HasSuffix(name, generatorTemporarySuffix)
}

/* ownershipMarkerReadLimit bounds what is read to decide ownership: the marker rides in the header block every rendered destination opens with, and a file large enough to push it past this is not one this generator wrote. */
const ownershipMarkerReadLimit = 8 * 1024

/* ownershipMarkerLineLimit bounds where in that head the marker may stand: every builtin template renders it inside the leading comment block, so a file that merely quotes the marker further down is not emptied. */
const ownershipMarkerLineLimit = 10

/* fileCarriesOwnershipMarker recognises ownership by an exact marker line among the file's leading lines. Exactness keeps apart a marker that extends another, a custom dialect suffixing the builtin marker, one application's line and another's, and the bare prefix of a line that names no application. */
func fileCarriesOwnershipMarker(path string, marker string) (bool, error) {
    fileInstance, openErr := os.Open(path)
    if nil != openErr {
        return false, exception.NewError(
            "cron: could not read a candidate destination while pruning",
            exceptioncontract.Context{"destination": path},
            openErr,
        )
    }
    defer fileInstance.Close()

    head := make([]byte, ownershipMarkerReadLimit)

    read, readErr := io.ReadFull(fileInstance, head)
    if nil != readErr && io.ErrUnexpectedEOF != readErr && io.EOF != readErr {
        return false, exception.NewError(
            "cron: could not read a candidate destination while pruning",
            exceptioncontract.Context{"destination": path},
            readErr,
        )
    }

    remaining := head[:read]
    for lineIndex := 0; lineIndex < ownershipMarkerLineLimit; lineIndex++ {
        line, rest, _ := bytes.Cut(remaining, []byte("\n"))
        if marker == string(bytes.TrimSpace(line)) {
            return true, nil
        }

        if 0 == len(rest) {
            break
        }

        remaining = rest
    }

    return false, nil
}

/* fileHoldsExactly answers whether the file's content is the given one, reading it only when the sizes agree */
func fileHoldsExactly(path string, content string) (bool, error) {
    information, statErr := os.Stat(path)
    if nil != statErr {
        return false, exception.NewError("cron: could not read a candidate destination while pruning", exceptioncontract.Context{"destination": path}, statErr)
    }

    if int64(len(content)) != information.Size() {
        return false, nil
    }

    held, readErr := os.ReadFile(path)
    if nil != readErr {
        return false, exception.NewError("cron: could not read a candidate destination while pruning", exceptioncontract.Context{"destination": path}, readErr)
    }

    return content == string(held), nil
}
