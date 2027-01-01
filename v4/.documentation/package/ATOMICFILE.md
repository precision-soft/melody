# ATOMICFILE

The [`atomicfile`](../../atomicfile) package replaces a file so that a crash leaves either the previous file or the new one, never a truncated mix.

## Scope

[`Write(path, payload, config)`](../../atomicfile/atomicfile.go) writes the payload to a temporary file in the destination's directory, fsyncs it, renames it over the destination and fsyncs the directory, so the rename survives a power loss. The framework's generated artifacts, the cron generator's crontabs and the migrate integration's `db:create` files are written through it; an application writing a file it must not lose half of uses the same door.

## Responsibilities

- [`Write(path string, payload []byte, config WriteConfig) error`](../../atomicfile/atomicfile.go) — the replacement; the destination's directory must exist
- [`WriteConfig`](../../atomicfile/atomicfile.go):
    - `NewFileMode` — the permission a destination that does not exist yet is created with, [`DefaultNewFileMode`](../../atomicfile/atomicfile.go) (0640) when left out, handed to the kernel at creation so the process umask applies (umask 077 gives 0600); an existing destination always keeps its own permission bits, without setuid, setgid and sticky, so a file narrowed to 0600 is never widened
    - `TemporaryPattern` — the `os.CreateTemp`-style pattern of the temporary file, the last `*` replaced by a random part, [`DefaultTemporaryPattern`](../../atomicfile/atomicfile.go) (`.melody-atomicfile-*.tmp`) when left out, a pattern carrying a path separator refused; a caller that prunes its own leftovers names them by it
    - `DirectorySyncDisabled` — skips the directory fsync, for a filesystem that refuses one; the file is fsynced before the rename either way
- [`ErrDirectorySync`](../../atomicfile/atomicfile.go) — in the chain of the error answered when only the directory fsync failed: the destination already holds the new payload, so a caller may report the failure as a warning

## Usage

```go
package main

import (
    "github.com/precision-soft/melody/v4/atomicfile"
)

func writeReport(path string, payload []byte) error {
    return atomicfile.Write(path, payload, atomicfile.WriteConfig{NewFileMode: 0o600})
}
```

## Footguns & caveats

- **A failed write leaves no temporary file**, and the destination untouched; a process killed between the temporary file's creation and the rename leaves one, named by `TemporaryPattern`.
- **The rename replaces a symlink**, not its target: the destination path then names a regular file, at the mode of the target it pointed to, or at `NewFileMode` for a dangling one.
- **The owner and group are not kept.** The rename replaces the inode, so the destination belongs to the writing process: a root run replacing an application's file leaves it root-owned with its previous permission bits.
- **A failure on the directory fsync is not a failed write.** Check `errors.Is(err, atomicfile.ErrDirectorySync)` before treating the destination as unchanged.

## Userland API

- [`Write`](../../atomicfile/atomicfile.go), [`WriteConfig`](../../atomicfile/atomicfile.go), [`DefaultNewFileMode`](../../atomicfile/atomicfile.go), [`DefaultTemporaryPattern`](../../atomicfile/atomicfile.go), [`ErrDirectorySync`](../../atomicfile/atomicfile.go)
