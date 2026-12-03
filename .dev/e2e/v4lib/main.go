package main

import (
    "context"
    "fmt"
    "os"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
)

/*
The fourth major's library sections: each drives one v4 module against the live backend it is written for, through
the module's own api, the run-scoped runtime every v4 door takes in place of a bare context. They live in a module of
their own so the third major's harness keeps its dependency graph; run.sh runs both. Each section is gated on the
environment of its backend, as the third major's are, and a cleared variable skips the section by name.

    REDIS_ADDRESS=  skips V4 CACHE, V4 RATE LIMIT, V4 CROSS-APP HMAC AUTH, V4 RUN EXCLUSIVE and V4 LEADER GATE
    SMTP_ADDRESS=   skips V4 MAIL
    POSTGRES_DSN=   skips V4 PGSQL ADVISORY LOCK, V4 MIGRATE and V4 OUTBOX
    AMQP_DSN=       skips V4 AMQP PUBLISH/CONSUME AND DELAYED REDELIVERY
    MINIO_ENDPOINT= skips V4 OBJECT STORAGE PUT

The websocket, encrypt and session sections need no backend and always run.
*/
func main() {
    ran := 0

    section("V4 WEBSOCKET FAN-OUT, INBOUND AND KEEPALIVE")
    runWebsocketCheck()
    ran++

    section("V4 ENCRYPT COMPARTMENTS AND SEAL BINDINGS")
    runEncryptCompartmentCheck()
    ran++

    section("V4 SESSION ID ROTATION")
    runSessionRotationCheck()
    ran++

    section("V4 SESSION TOMBSTONE")
    runSessionTombstoneCheck()
    ran++

    if address := os.Getenv("REDIS_ADDRESS"); "" != address {
        section("V4 CACHE")
        runCacheCheck(address)
        ran++

        section("V4 RATE LIMIT")
        runRateLimitCheck(address)
        ran++

        section("V4 CROSS-APP HMAC AUTH")
        runHmacCheck(address)
        ran++

        section("V4 RUN EXCLUSIVE")
        runRunExclusiveCheck(address)
        ran++

        section("V4 LEADER GATE")
        runLeaderGateCheck(address)
        ran++
    } else {
        fmt.Println("\nSKIPPED: V4 CACHE, V4 RATE LIMIT, V4 CROSS-APP HMAC AUTH, V4 RUN EXCLUSIVE and V4 LEADER GATE need REDIS_ADDRESS")
    }

    if smtpAddress, mailpitApiUrl := os.Getenv("SMTP_ADDRESS"), os.Getenv("MAILPIT_API_URL"); "" != smtpAddress && "" != mailpitApiUrl {
        section("V4 MAIL")
        runMailCheck(smtpAddress, mailpitApiUrl)
        ran++
    } else {
        fmt.Println("\nSKIPPED: V4 MAIL needs SMTP_ADDRESS and MAILPIT_API_URL")
    }

    if dsn := os.Getenv("POSTGRES_DSN"); "" != dsn {
        section("V4 PGSQL ADVISORY LOCK")
        runPgsqlLockCheck(dsn)
        ran++

        section("V4 MIGRATE")
        runMigrateCheck(dsn)
        ran++

        section("V4 OUTBOX")
        runOutboxCheck(dsn)
        ran++
    } else {
        fmt.Println("\nSKIPPED: V4 PGSQL ADVISORY LOCK, V4 MIGRATE and V4 OUTBOX need POSTGRES_DSN")
    }

    if dsn := os.Getenv("AMQP_DSN"); "" != dsn {
        section("V4 AMQP PUBLISH/CONSUME AND DELAYED REDELIVERY")
        runAmqpCheck(dsn)
        ran++
    } else {
        fmt.Println("\nSKIPPED: V4 AMQP PUBLISH/CONSUME AND DELAYED REDELIVERY needs AMQP_DSN")
    }

    if endpoint := os.Getenv("MINIO_ENDPOINT"); "" != endpoint {
        section("V4 OBJECT STORAGE PUT")
        runObjectStorageCheck(endpoint, os.Getenv("MINIO_ACCESS_KEY"), os.Getenv("MINIO_SECRET_KEY"))
        ran++
    } else {
        fmt.Println("\nSKIPPED: V4 OBJECT STORAGE PUT needs MINIO_ENDPOINT")
    }

    fmt.Printf("\nALL V4 LIBRARY SECTIONS PASSED (%d sections)\n", ran)
}

/* newRuntime is a run runtime over a container of its own, the shape a console command hands a v4 door */
func newRuntime() containercontract.Runtime {
    return runtime.NewRun(context.Background(), container.NewContainer(container.ContainerConfig{}).NewScope())
}

func section(title string) {
    fmt.Printf("\n=== %s ===\n", title)
}

func pass(format string, args ...any) {
    fmt.Printf("PASS  "+format+"\n", args...)
}

func fail(format string, args ...any) {
    fmt.Fprintf(os.Stderr, "FAIL  "+format+"\n", args...)
    os.Exit(1)
}
