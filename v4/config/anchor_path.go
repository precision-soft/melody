package config

import (
    "path/filepath"
)

/* AnchorPath anchors a relative path to the project directory, an absolute or empty one passing through. */
func AnchorPath(path string, projectDirectory string) string {
    if "" == path || "" == projectDirectory {
        return path
    }

    if true == filepath.IsAbs(path) {
        return path
    }

    return filepath.Join(projectDirectory, path)
}
