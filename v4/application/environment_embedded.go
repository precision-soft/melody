//go:build melody_env_embedded

package application

import (
    "io/fs"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

func newEnvironmentSource(
    projectDirectory string,
    embeddedEnvironmentFiles fs.FS,
    maxLineBytes bound.Count,
) configcontract.EnvironmentSource {
    _ = projectDirectory

    /* read through the interface: a typed-nil fs.FS passes the plain comparison and would die later inside fs.Stat instead of in this refusal that names the argument */
    if true == exception.IsNil(embeddedEnvironmentFiles) {
        exception.Panic(
            exception.NewError(
                "embedded environment files are not provided",
                exceptioncontract.Context{"buildTag": "melody_env_embedded", "projectDirectory": projectDirectory},
                nil,
            ),
        )
    }

    return config.NewEnvironmentSource(embeddedEnvironmentFiles, config.EnvironmentSourceConfig{BaseDirectory: ".", MaxLineBytes: maxLineBytes})
}

const environmentFilesEmbedded = true

/* missingEnvironmentFileHint has no on-disk .env to point at in the embedded build: the environment is read from the embedded fs. */
func missingEnvironmentFileHint(projectDirectory string) string {
    _ = projectDirectory

    return ""
}
