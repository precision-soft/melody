# Installation and first application

Install Melody v4 in an empty folder and serve a first route, with a test that calls it.

You need Go 1.26 or later and `curl`. The commands work in any folder outside an existing Go module.

## Create the module

```bash
mkdir shop
cd shop
go mod init example.com/shop
go get github.com/precision-soft/melody/v4@v4.0.0-rc.1
```

v4 is a release candidate, so the version is written out. For production today, use v3.

## Set the environment

Melody reads its settings from `.env` files. Under `go run` it looks for them in the folder you run from; a built binary looks in the folder the binary is in. It does not start without `MELODY_ENV`, because it would have to guess between development and production.

Create `.env`:

```dotenv
MELODY_ENV=dev
MELODY_CLI_NAME=shop
MELODY_CLI_DESCRIPTION='a small shop'
```

The two `MELODY_CLI_` lines name the application in its command-line help. `dev` turns the debug pages on. A production deployment sets `MELODY_ENV=prod`.

## Write the application

Create `main.go`:

```go
package main

import (
    "context"
    nethttp "net/http"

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

- [`NewSignalContext`](../../application/signal_context.go) stops the application on `Ctrl+C` or `SIGTERM`, after the requests in progress have finished.
- [`NewApplication`](../../application/application_new.go) reads the `.env` files. An empty [`ApplicationConfig`](../../application/application_new.go) keeps every default.
- A handler returns a response and an error. Melody writes the response, and turns an error into an error response.

## Run it

```bash
go mod tidy
go run .
```

The first start compiles the framework and may take a minute. Then the server listens on port 8080 and prints nothing; its log is `var/log/dev.log`. In a second terminal:

```bash
curl http://localhost:8080/health
```

```json
{"status":"ok"}
```

Stop the server with `Ctrl+C`.

## Test it

[`HttpHandler`](../../application/application_http.go) returns the handler that `Run` serves, so a test needs no port. The test writes a `.env` of its own in a temporary folder and moves there, so your `.env.local` and your log stay out of it. It asks for the HTTP mode, because the flags of `go test` would otherwise read as a CLI command.

Create `main_test.go`:

```go
package main

import (
    "context"
    nethttp "net/http"
    "net/http/httptest"
    "os"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/application"
    "github.com/precision-soft/melody/v4/config"
)

func newTestHandler(t *testing.T) nethttp.Handler {
    t.Helper()
    useTestSettings(t)

    app := newApplication(
        context.Background(),
        application.ApplicationConfig{
            RuntimeFlags: application.NewRuntimeFlags(application.RuntimeFlagsConfig{Mode: config.ModeHttp}),
        },
    )
    t.Cleanup(func() {
        if closeErr := app.CloseWithContext(context.Background()); nil != closeErr {
            t.Error(closeErr)
        }
    })

    handler, handlerErr := app.HttpHandler()
    if nil != handlerErr {
        t.Fatal(handlerErr)
    }

    return handler
}

func useTestSettings(t *testing.T) {
    t.Helper()

    t.Chdir(t.TempDir())
    if writeErr := os.WriteFile(".env", []byte("MELODY_ENV=dev\n"), 0o600); nil != writeErr {
        t.Fatal(writeErr)
    }
}

func send(handler nethttp.Handler, method string, path string, body string) *httptest.ResponseRecorder {
    request := httptest.NewRequest(method, path, strings.NewReader(body))
    request.Header.Set("Accept", "application/json")
    if "" != body {
        request.Header.Set("Content-Type", "application/json")
    }

    recorder := httptest.NewRecorder()
    handler.ServeHTTP(recorder, request)

    return recorder
}

func TestHealth(t *testing.T) {
    answer := send(newTestHandler(t), nethttp.MethodGet, "/health", "")

    if nethttp.StatusOK != answer.Code {
        t.Fatalf("expected status 200, got %d: %s", answer.Code, answer.Body.String())
    }
}
```

```bash
go test ./...
```

## If it does not start

| What you see                                          | What to do                                                                                          |
|-------------------------------------------------------|-----------------------------------------------------------------------------------------------------|
| `no .env, .env.local or .env.dev file was found in …` | Put `.env` in the folder the message names: where you ran `go run`, or beside the binary.           |
| `address already in use`                              | Another program uses port 8080. Set another one in `.env`, for example `MELODY_HTTP_ADDRESS=:8081`. |
| An error in the terminal that does not say enough     | Read the last lines of `var/log/dev.log`. They name the file, the route, the service or the key.    |
| `405 method not allowed`                              | The path is right and the method is not: this route answers `GET` only.                             |
| `404 not found`                                       | No route has this path. `go run . debug:router` lists the routes.                                   |

## Next

Build something real in the [tutorial](TUTORIAL.md). Every setting is listed in [CONFIG.md](../package/CONFIG.md).
