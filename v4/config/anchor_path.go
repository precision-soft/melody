package config

import (
    "path/filepath"
)

/* AnchorPath anchors a relative path to the project directory, so the one location the configuration names is the one location every working directory reads and writes. An absolute path passes through untouched, and so does the empty one, which means something else to each caller; an empty project directory keeps the working-directory anchoring. */
func AnchorPath(path string, projectDirectory string) string {
    if "" == path || "" == projectDirectory {
        return path
    }

    if true == filepath.IsAbs(path) {
        return path
    }

    return filepath.Join(projectDirectory, path)
}
