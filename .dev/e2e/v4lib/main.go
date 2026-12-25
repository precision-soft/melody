package main

import (
    "context"
    "fmt"
    "os"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
)

/* a cleared backend variable skips that backend's sections */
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

    section("V4 SESSION OWN TTL")
    runSessionOwnTtlCheck()
    ran++

    section("V4 SESSION TOMBSTONE")
    runSessionTombstoneCheck()
    ran++

    section("V4 SESSION ABSOLUTE LIFETIME")
    runSessionAbsoluteLifetimeCheck()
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

        section("V4 UNIT OF WORK")
        runUnitOfWorkCheck(dsn)
        ran++

        section("V4 ENCRYPT MIGRATE ON POSTGRESQL")
        runEncryptMigratePostgresCheck(dsn)
        ran++
    } else {
        fmt.Println("\nSKIPPED: V4 PGSQL ADVISORY LOCK, V4 MIGRATE, V4 OUTBOX, V4 UNIT OF WORK and V4 ENCRYPT MIGRATE ON POSTGRESQL need POSTGRES_DSN")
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
