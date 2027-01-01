package migrate

import (
    "os"

    "github.com/precision-soft/melody/v4/atomicfile"
)

/* migrationFileMode is the permission a migration file the rewrite finds missing is created with; the mode the destination carries, bun's request narrowed by the process umask, is what the rewrite keeps. */
const migrationFileMode = os.FileMode(0o644)

/* finishFileAtomically replaces a file with the same content through atomicfile.Write: bun writes a Go migration with a single os.WriteFile, which a crash can leave truncated, so this finishes the job over the file it produced. A failure whose chain holds atomicfile.ErrDirectorySync leaves the destination whole. */
func finishFileAtomically(destination string, content []byte) error {
    return atomicfile.Write(destination, content, atomicfile.WriteConfig{NewFileMode: migrationFileMode, TemporaryPattern: ".melody-migrate-*.tmp"})
}
