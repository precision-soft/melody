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

/* opt-in, and only a file whose leading lines carry this application's exact ownership line is emptied, rendered with no entries so the next run still recognises it */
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

    /* keyed on the cleaned path and the file itself, so a destination spelled another way, or reached through a link, is never taken for a stale one */
    written := make(map[string]bool, len(writes))
    writtenFiles := make([]os.FileInfo, 0, len(writes))
    for _, write := range writes {
        written[filepath.Clean(write.Destination)] = true
        if information, statErr := os.Stat(write.Destination); nil == statErr {
            writtenFiles = append(writtenFiles, information)
        }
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
        if true == written[candidate] || true == isWrittenFile(candidate, writtenFiles) {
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

        if false == owned && true == temporary {
            /* a run killed before its header was written leaves a temporary file naming no application, which no other sweep would claim either */
            unclaimed, unclaimedErr := temporaryFileNamesNoApplication(candidate)
            if nil != unclaimedErr {
                return pruned, unclaimedErr
            }

            owned = unclaimed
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

func isWrittenFile(candidate string, writtenFiles []os.FileInfo) bool {
    information, statErr := os.Stat(candidate)
    if nil != statErr {
        return false
    }

    for _, writtenFile := range writtenFiles {
        if true == os.SameFile(information, writtenFile) {
            return true
        }
    }

    return false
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

/* openPruneCandidate is the door a candidate is opened through, so a pin drives a refused open without dropping root */
var openPruneCandidate = os.Open

/* exact lines keep apart a marker extending another, two applications' lines and the bare prefix naming no application */
/* temporaryFileNamesNoApplication answers whether a temporary file's head lacks the ownership prefix every template writes first; a file it may not read is another's */
func temporaryFileNamesNoApplication(path string) (bool, error) {
    fileInstance, openErr := openPruneCandidate(path)
    if true == errors.Is(openErr, fs.ErrPermission) || true == errors.Is(openErr, fs.ErrNotExist) {
        return false, nil
    }

    if nil != openErr {
        return false, exception.NewError("cron: could not read a candidate destination while pruning", exceptioncontract.Context{"destination": path}, openErr)
    }
    defer fileInstance.Close()

    head := make([]byte, ownershipMarkerReadLimit)

    read, readErr := io.ReadFull(fileInstance, head)
    if nil != readErr && io.ErrUnexpectedEOF != readErr && io.EOF != readErr {
        return false, exception.NewError("cron: could not read a candidate destination while pruning", exceptioncontract.Context{"destination": path}, readErr)
    }

    return false == bytes.Contains(head[:read], []byte(CrontabOwnershipMarker)), nil
}

func fileCarriesOwnershipMarker(path string, marker string) (bool, error) {
    fileInstance, openErr := openPruneCandidate(path)
    /* this generator reads what it wrote, so a file it may not open, or one removed since the listing, is another's and the sweep goes on */
    if true == errors.Is(openErr, fs.ErrPermission) || true == errors.Is(openErr, fs.ErrNotExist) {
        return false, nil
    }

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
