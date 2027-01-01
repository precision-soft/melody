package bunorm

import (
    "encoding/json"
    "fmt"
    "log/slog"
)

const redactedPassword = "<redacted>"

type ConnectionParameters struct {
    Host     string
    Port     string
    Database string
    User     string
    Password string
}

func (instance *ConnectionParameters) SafeContext() map[string]any {
    return map[string]any{
        "host":     instance.Host,
        "port":     instance.Port,
        "database": instance.Database,
        "user":     instance.User,
    }
}

/* Format renders the parameters under every verb with the password redacted, an empty one left empty; a struct holding them in an unexported field is walked by reflection with no method called, so it prints the password */
func (instance ConnectionParameters) Format(state fmt.State, verb rune) {
    _, _ = fmt.Fprintf(state, "{Host:%s Port:%s Database:%s User:%s Password:%s}", instance.Host, instance.Port, instance.Database, instance.User, instance.redactedPassword())
}

func (instance ConnectionParameters) LogValue() slog.Value {
    return slog.GroupValue(
        slog.String("host", instance.Host),
        slog.String("port", instance.Port),
        slog.String("database", instance.Database),
        slog.String("user", instance.User),
        slog.String("password", instance.redactedPassword()),
    )
}

/* MarshalJSON writes the password redacted, so a document of the parameters does not carry it back in */
func (instance ConnectionParameters) MarshalJSON() ([]byte, error) {
    type plain ConnectionParameters

    redacted := plain(instance)
    redacted.Password = instance.redactedPassword()

    return json.Marshal(redacted)
}

func (instance ConnectionParameters) redactedPassword() string {
    if "" == instance.Password {
        return ""
    }

    return redactedPassword
}
