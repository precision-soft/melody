package bunorm

import (
    "bytes"
    "encoding/json"
    "fmt"
    "log/slog"
    "strings"
    "testing"
)

func TestConnectionParametersSafeContextNamesTheConnection(t *testing.T) {
    connectionParameters := ConnectionParameters{
        Host:     "db.internal",
        Port:     "3306",
        Database: "melody",
        User:     "melody_user",
        Password: "melody_password",
    }

    safeContext := connectionParameters.SafeContext()

    if "db.internal" != safeContext["host"] {
        t.Fatalf("expected host in the safe context, got %v", safeContext["host"])
    }
    if "3306" != safeContext["port"] {
        t.Fatalf("expected port in the safe context, got %v", safeContext["port"])
    }
    if "melody" != safeContext["database"] {
        t.Fatalf("expected database in the safe context, got %v", safeContext["database"])
    }
    if "melody_user" != safeContext["user"] {
        t.Fatalf("expected user in the safe context, got %v", safeContext["user"])
    }
}

func TestConnectionParametersSafeContextOmitsPassword(t *testing.T) {
    connectionParameters := ConnectionParameters{
        Host:     "db.internal",
        Port:     "3306",
        Database: "melody",
        User:     "melody_user",
        Password: "melody_password",
    }

    safeContext := connectionParameters.SafeContext()

    if _, found := safeContext["password"]; true == found {
        t.Fatalf("expected the password to be redacted from the safe context")
    }

    for key, value := range safeContext {
        if "melody_password" == value {
            t.Fatalf("expected no safe context value to leak the password, found it under %q", key)
        }
    }
}

func TestConnectionParameters_FormatLogValueAndMarshalJsonRedactThePassword(t *testing.T) {
    parameters := ConnectionParameters{Host: "db.internal", Port: "3306", Database: "melody", User: "melody_user", Password: "s3cret-password"}

    var logged bytes.Buffer
    slog.New(slog.NewJSONHandler(&logged, nil)).Info("open", "parameters", parameters)

    encoded, marshalErr := json.Marshal(parameters)
    if nil != marshalErr {
        t.Fatalf("marshal: %v", marshalErr)
    }

    renderings := []string{logged.String(), string(encoded)}
    for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
        renderings = append(renderings, fmt.Sprintf(verb, parameters), fmt.Sprintf(verb, &parameters))
    }

    for _, rendering := range renderings {
        if true == strings.Contains(rendering, "s3cret-password") {
            t.Fatalf("expected the password redacted, got %s", rendering)
        }

        if false == strings.Contains(rendering, "db.internal") || false == strings.Contains(rendering, "redacted") {
            t.Fatalf("expected the host and the redaction marker, got %s", rendering)
        }
    }

    if "" != (ConnectionParameters{}).redactedPassword() {
        t.Fatal("expected an empty password left empty")
    }
}
