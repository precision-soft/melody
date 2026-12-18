package main

import (
    "github.com/precision-soft/melody/v4/.example/config"
    "github.com/precision-soft/melody/v4/application"
    melodylogging "github.com/precision-soft/melody/v4/logging"
)

/* applicationVersion is this application's own version, set by the build: go build -ldflags "-X main.applicationVersion=<version>". A build that sets nothing reports dev. */
var applicationVersion = "dev"

func main() {
    /* the signal context gives the application a graceful shutdown window on the first SIGINT or SIGTERM; a second signal during a hung shutdown forces the process down */
    ctx, stop := application.NewSignalContext()
    defer stop()

    /* a refusal before Boot reaches no recovery, so it is recorded here and exits 1 like one inside Run */
    defer func() {
        melodylogging.LogOnRecoverAndExit(melodylogging.EmergencyLogger(), recover(), 1, melodylogging.ExitOptions{})
    }()

    app := application.NewApplication(
        ctx,
        application.ApplicationConfig{
            Version:            applicationVersion,
            EnvironmentFiles:   embeddedEnvironmentFiles,
            PublicFiles:        embeddedPublicFiles,
            EnvironmentKeys:    config.EnvironmentKeys(),
            ParameterOverrides: config.ParameterOverrides(),
            SecurityHeaders:    config.SecurityHeaders(),
            HttpKernel:         config.HttpKernelConfig(),
        },
    )

    config.Configure(ctx, app, applicationVersion)

    /* the teardown closes in waves every service nothing orders, so a declared edge must name a service */
    app.Boot()

    app.Run()
}
