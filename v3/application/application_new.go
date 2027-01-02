package application

import (
    "context"
    "io/fs"
    "os"
    "path/filepath"
    "strings"

    applicationcontract "github.com/precision-soft/melody/v3/application/contract"
    clicontract "github.com/precision-soft/melody/v3/cli/contract"
    "github.com/precision-soft/melody/v3/clock"
    "github.com/precision-soft/melody/v3/config"
    "github.com/precision-soft/melody/v3/container"
    "github.com/precision-soft/melody/v3/event"
    "github.com/precision-soft/melody/v3/exception"
    exceptioncontract "github.com/precision-soft/melody/v3/exception/contract"
    "github.com/precision-soft/melody/v3/http"
    "github.com/precision-soft/melody/v3/kernel"
    "github.com/precision-soft/melody/v3/logging"
)

func NewApplication(
    ctx context.Context,
    embeddedEnvFiles fs.FS,
    embeddedPublicFiles fs.FS,
) *Application {
    /* NewApplication is the outermost frame an application error can reach, with nothing above it to log or answer for the failure, so it owns the process boundary and takes the exit itself; logging.LogOnRecover does not exit */
    defer func() {
        logging.LogOnRecoverAndExit(logging.EmergencyLogger(), recover(), 1)
    }()

    if nil == ctx {
        ctx = context.Background()
    }

    projectDirectory, projectDirectoryErr := computeProjectDirectory()
    if nil != projectDirectoryErr {
        exception.Panic(exception.NewError("failed to compute project directory", nil, projectDirectoryErr))
    }

    environmentSource := newEnvironmentSource(
        projectDirectory,
        embeddedEnvFiles,
    )

    environment, newEnvironmentErr := config.NewEnvironment(environmentSource)
    if nil != newEnvironmentErr {
        exception.Panic(
            exception.NewError("failed to create environment", nil, newEnvironmentErr),
        )
    }

    configuration, newConfigurationErr := config.NewConfiguration(environment, projectDirectory)
    if nil != newConfigurationErr {
        /* the wrap names construction, not resolution: NewConfiguration also fails on validation and on building its views, and a resolve failure already carries its own message */
        exception.Panic(
            exception.NewError("could not initialize the configuration", nil, newConfigurationErr),
        )
    }

    routeRegistry := http.NewRouteRegistry()
    httpRouter := http.NewRouterWithRouteRegistry(routeRegistry)

    clockInstance := clock.NewSystemClock()

    kernelInstance := kernel.NewKernel(
        configuration,
        container.NewContainer(),
        httpRouter,
        event.NewEventDispatcher(clockInstance),
        clockInstance,
    )

    httpMiddleware := NewHttpMiddleware(
        newStaticFileServerOptions(embeddedPublicFiles, configuration),
        configuration,
    )

    application := &Application{
        ctx:                  ctx,
        configuration:        configuration,
        runtimeFlags:         ParseRuntimeFlagsWithRole(configuration.Kernel().DefaultMode(), configuration.Kernel().ProcessRole()),
        kernel:               kernelInstance,
        embeddedPublicFiles:  embeddedPublicFiles,
        modules:              make([]applicationcontract.Module, 0),
        cliCommands:          make([]clicontract.Command, 0),
        httpRouteRegistrars:  make([]RouteRegistrar, 0),
        httpMiddlewares:      httpMiddleware,
        routeRegistry:        routeRegistry,
        moduleConfigurations: make(map[string]any),
    }

    return application
}

func computeProjectDirectory() (string, error) {
    executablePath, executableErr := os.Executable()
    if nil != executableErr {
        return "",
            exception.NewError(
                "failed to get executable path",
                nil,
                executableErr,
            )
    }

    executablePath, resolveErr := resolveExecutablePath(executablePath)
    if nil != resolveErr {
        return "", resolveErr
    }

    executableDirectory := filepath.Dir(executablePath)

    if true == isGoRunExecutableDirectory(executableDirectory) {
        workingDirectory, getwdErr := os.Getwd()
        if nil != getwdErr {
            return "",
                exception.NewError(
                    "failed to get working directory",
                    nil,
                    getwdErr,
                )
        }

        if true == workingDirectoryHasEnvironmentFile(workingDirectory) {
            absoluteWorkingDirectory, filepathAbsErr := filepath.Abs(workingDirectory)
            if nil != filepathAbsErr {
                return "",
                    exception.NewError(
                        "failed to determine absolute working directory",
                        exceptioncontract.Context{
                            "workingDirectory": workingDirectory,
                        },
                        filepathAbsErr,
                    )
            }

            return absoluteWorkingDirectory, nil
        }

        projectDirectory, findProjectRootStartingFromErr := findProjectRootStartingFrom(workingDirectory)
        if nil == findProjectRootStartingFromErr {
            return projectDirectory, nil
        }

        absoluteWorkingDirectory, filepathAbsErr := filepath.Abs(workingDirectory)
        if nil != filepathAbsErr {
            return "",
                exception.NewError(
                    "failed to determine absolute working directory",
                    exceptioncontract.Context{
                        "workingDirectory": workingDirectory,
                    },
                    filepathAbsErr,
                )
        }

        return absoluteWorkingDirectory, nil
    }

    absoluteExecutableDirectory, filepathAbsErr := filepath.Abs(executableDirectory)
    if nil != filepathAbsErr {
        return "",
            exception.NewError(
                "failed to determine absolute executable directory",
                exceptioncontract.Context{
                    "executableDirectory": executableDirectory,
                },
                filepathAbsErr,
            )
    }

    return absoluteExecutableDirectory, nil
}

/* go run keeps the binary it linked at <GOCACHE>/<hh>/<hash>-d, and GOCACHE may have any name */
func isGoRunCacheEntry(executableDirectory string) bool {
    hash, isDirectoryEntry := strings.CutSuffix(filepath.Base(executableDirectory), "-d")
    if false == isDirectoryEntry || 64 != len(hash) || "" != strings.Trim(hash, "0123456789abcdef") {
        return false
    }

    return hash[:2] == filepath.Base(filepath.Dir(executableDirectory))
}

/* isGoRunExecutableDirectory recognizes the directories the go tool runs a build from: a path segment named go-build followed by digits only, so /opt/go-builder/bin is not one. The digits may be absent: go run caches its executable under the build cache, whose directory is named go-build alone. */
func isGoRunExecutableDirectory(executableDirectory string) bool {
    if true == isGoRunCacheEntry(executableDirectory) {
        return true
    }

    for _, segment := range strings.Split(executableDirectory, string(filepath.Separator)) {
        if false == strings.HasPrefix(segment, "go-build") {
            continue
        }

        suffix := segment[len("go-build"):]

        isNumericSuffix := true
        for _, character := range suffix {
            if character < '0' || character > '9' {
                isNumericSuffix = false
                break
            }
        }

        if true == isNumericSuffix {
            return true
        }
    }

    return false
}

/* workingDirectoryHasEnvironmentFile reports whether the directory holds any environment file the source would load: .env, .env.local, or the development pair that applies when no .env names another environment. A directory named like one is not one, and a stat error other than not-exist counts as present, since both callers act on absence. */
func workingDirectoryHasEnvironmentFile(directoryPath string) bool {
    candidates := []string{
        ".env",
        ".env.local",
        ".env." + config.EnvDevelopment,
        ".env." + config.EnvDevelopment + ".local",
    }

    for _, candidate := range candidates {
        fileInfo, statErr := os.Stat(filepath.Join(directoryPath, candidate))
        if nil == statErr {
            if false == fileInfo.IsDir() {
                return true
            }

            continue
        }

        if false == os.IsNotExist(statErr) {
            return true
        }
    }

    return false
}

func findProjectRootStartingFrom(startDirectory string) (string, error) {
    currentDirectory := startDirectory

    for {
        goModPath := filepath.Join(currentDirectory, "go.mod")
        fileInfo, err := os.Stat(goModPath)
        if nil == err && false == fileInfo.IsDir() {
            return currentDirectory, nil
        }

        parentDirectory := filepath.Dir(currentDirectory)
        if currentDirectory == parentDirectory {
            break
        }

        currentDirectory = parentDirectory
    }

    return "",
        exception.NewError(
            "could not locate project root starting from directory",
            exceptioncontract.Context{
                "startDirectory":       startDirectory,
                "lastCheckedDirectory": currentDirectory,
            },
            nil,
        )
}

/* resolveExecutablePath follows the symlinks of the executable's path; the refusal carries the path handed in, since the resolved one is empty on a failure. */
func resolveExecutablePath(executablePath string) (string, error) {
    resolvedExecutablePath, evalSymlinksErr := filepath.EvalSymlinks(executablePath)
    if nil != evalSymlinksErr {
        return "",
            exception.NewError(
                "failed to resolve executable path",
                exceptioncontract.Context{
                    "executablePath": executablePath,
                },
                evalSymlinksErr,
            )
    }

    return resolvedExecutablePath, nil
}
