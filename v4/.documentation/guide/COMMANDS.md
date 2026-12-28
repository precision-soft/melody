# Commands

Add a command with arguments and flags, a readable or JSON output, and an exit code a script can check.

Start from the application of [Installation and first application](INSTALLATION.md).

The same binary serves HTTP and runs commands. Without arguments it starts the server; with a command name it runs that command and stops.

## Write the command

Create `report/command.go`:

```go
package report

import (
    "encoding/json"
    "fmt"

    melodyclioutput "github.com/precision-soft/melody/v4/cli/output"
    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
)

const flagDays = "days"

type salesCommand struct{}

func (instance *salesCommand) Name() string {
    return "report:sales"
}

func (instance *salesCommand) Description() string {
    return "prints the sales of a shop: report:sales <shop> --days 7"
}

func (instance *salesCommand) Flags() []melodyclicontract.Flag {
    return append(
        melodyclioutput.StandardFlags(),
        &melodyclicontract.IntFlag{Name: flagDays, Usage: "how many days back", Value: 1},
    )
}

func (instance *salesCommand) Run(
    runtimeInstance melodycontainercontract.Runtime,
    commandContext *melodyclicontract.CommandContext,
) error {
    shop := commandContext.Args().First()
    if "" == shop {
        return fmt.Errorf("name the shop: report:sales <shop>")
    }

    days := int(commandContext.Int(flagDays))
    if 1 > days {
        return fmt.Errorf("--%s is at least 1", flagDays)
    }

    if true == melodyclioutput.IsJsonFormat(melodyclioutput.ParseOptionsFromCommand(commandContext).Format) {
        return json.NewEncoder(commandContext.Writer).Encode(map[string]any{"shop": shop, "days": days})
    }

    _, writeErr := fmt.Fprintf(commandContext.Writer, "sales of %s, last %d day(s)\n", shop, days)

    return writeErr
}
```

`StandardFlags` adds the flags Melody's own commands have, `--format` among them. With them the command prints only its own output. Without them Melody frames it with a line at the start and one at the end, and JSON between them is not valid JSON.

Write to `commandContext.Writer`, not to `os.Stdout`, so a test can read the output.

## Register it

Create `report/module.go`:

```go
package report

import (
    melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
    melodykernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

type Module struct{}

var _ melodyapplicationcontract.CliModule = (*Module)(nil)

func NewModule() *Module {
    return &Module{}
}

func (instance *Module) Name() string {
    return "report"
}

func (instance *Module) Description() string {
    return "the reports of the shop"
}

func (instance *Module) RegisterCliCommands(
    kernelInstance melodykernelcontract.Kernel,
    registrar melodyapplicationcontract.CliCommandRegistrar,
) {
    registrar.AddCliCommand(melodyapplicationcontract.CliCommandRegistration{Command: &salesCommand{}})
}
```

Replace `main.go`:

```go
package main

import (
    "context"
    nethttp "net/http"

    "example.com/shop/report"
    "github.com/precision-soft/melody/v4/application"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
)

func main() {
    ctx, stop := application.NewSignalContext()
    defer stop()

    newApplication(ctx, application.ApplicationConfig{}).Run()
}

func newApplication(ctx context.Context, applicationConfig application.ApplicationConfig) *application.Application {
    app := application.NewApplication(ctx, applicationConfig)

    app.RegisterModule(report.NewModule())

    app.RegisterHttpRoute(
        "/health",
        healthHandler,
        melodyhttpcontract.RouteOptions{Name: "health", Methods: []string{nethttp.MethodGet}},
    )

    return app
}

func healthHandler(
    runtimeInstance melodycontainercontract.Runtime,
    writer nethttp.ResponseWriter,
    request melodyhttpcontract.Request,
) (melodyhttpcontract.Response, error) {
    return melodyhttp.JsonResponse(nethttp.StatusOK, map[string]string{"status": "ok"})
}
```

## Try it

```bash
go run . report:sales --days 7 bucharest
go run . report:sales --format json bucharest
go run . report:sales
go run . report:sales --help
```

The command that has no shop prints the error and exits with a code other than 0, so a script or a scheduler sees that it failed. `go run` reports it as `exit status`; a built binary returns the code itself.

## Run it on a schedule

The [cron integration](../../../integrations/cron/v4/README.md) writes a crontab from your commands, or runs them inside a long-lived process.

## Next

[CLI.md](../package/CLI.md) describes the standard flags, and how to print a table or a JSON envelope as Melody's own commands do.
