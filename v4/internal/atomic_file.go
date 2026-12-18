package internal

import (
    "encoding/json"
    "errors"
    "os"
    "path/filepath"
    "strings"

    "github.com/precision-soft/melody/v4/atomicfile"
    "github.com/precision-soft/melody/v4/exception"
)

/* RefuseNonJsonOutputTarget refuses to replace an existing non-empty file that is not a JSON object document, an array or a scalar included, since a generated json artifact replaces its target whole and such a file is someone's source. */
func RefuseNonJsonOutputTarget(outputPath string, artifactName string) *exception.Error {
    existingContent, readErr := os.ReadFile(outputPath)
    if nil != readErr && false == os.IsNotExist(readErr) {
        return exception.NewError(
            "could not inspect the existing output file",
            map[string]any{"out": outputPath},
            readErr,
        )
    }

    if nil != readErr {
        return nil
    }

    trimmedContent := strings.TrimSpace(string(existingContent))
    if "" == trimmedContent {
        return nil
    }

    /* the opening brace alone does not make a JSON document: "{ notes", an object followed by prose and two concatenated objects are someone's source too */
    if true == strings.HasPrefix(trimmedContent, "{") && true == json.Valid([]byte(trimmedContent)) {
        return nil
    }

    return exception.NewError(
        "the output file exists and is not a JSON object; remove it or choose another path",
        map[string]any{
            "out":      outputPath,
            "artifact": artifactName,
        },
        nil,
    )
}

/* WriteFileAtomically writes through atomicfile.Write, so a write that dies partway leaves the previous artifact intact. The parent directories are created. Its modes are fixed, not configured: a generated artifact is source the repository commits, so its directories take 0755 and a new file 0644, the repository's own modes, and an existing file keeps its own. */
func WriteFileAtomically(outputPath string, payload []byte, artifactName string) *exception.Error {
    makeDirectoryErr := os.MkdirAll(filepath.Dir(outputPath), 0o755)
    if nil != makeDirectoryErr {
        return exception.NewError(
            "could not create the output directory of the "+artifactName,
            map[string]any{"out": outputPath},
            makeDirectoryErr,
        )
    }

    writeErr := atomicfile.Write(outputPath, payload, atomicfile.WriteConfig{NewFileMode: 0o644, TemporaryPattern: ".melody-artifact-*.tmp"})
    if nil == writeErr {
        return nil
    }

    /* the artifact is already in place when only the directory fsync failed, so the failure is only reported */
    if true == errors.Is(writeErr, atomicfile.ErrDirectorySync) {
        return exception.NewError(
            "could not fsync the output directory of the "+artifactName,
            map[string]any{"out": outputPath},
            writeErr,
        )
    }

    return exception.NewError(
        "could not write the "+artifactName,
        map[string]any{"out": outputPath},
        writeErr,
    )
}
