package contract

/* EnvironmentKey is one .env key a module or the application owns; see .documentation/package/CONFIG.md. */
type EnvironmentKey struct {
    Key       string
    /* Parameter is the parameter the key feeds, required; it is not registered beside the key. */
    Parameter string
    /* Field is the name a refusal of the key is reported under, required. */
    Field     string
    Default   string
    Secret    bool
    Rule      EnvironmentKeyRule

    /* Retired are the spellings this key replaced, refusing the boot when a .env artifact still sets one. */
    Retired []string
}

/* RetiredEnvironmentKey is one retired spelling the .env artifacts still set, with the key that replaced it and the owner that retired it. */
type RetiredEnvironmentKey struct {
    Key       string
    Successor string
    Owner     string
    /* Note says what the rename alone does not, empty for a pure rename */
    Note string
}

/* OverriddenEnvironmentKey is one key the .env artifacts set whose parameter the application overrode with a template that does not read it, with the owner that declared the key. */
type OverriddenEnvironmentKey struct {
    Key       string
    Parameter string
    Owner     string
}

/* EnvironmentKeyRule judges the resolved text of a key; an error names field. Describe is the rule in words, for the documentation of a module. */
type EnvironmentKeyRule interface {
    Check(text string, field string) error

    Describe() string
}

/* EnvironmentKeyDeclarer is the part of a configuration that can hold the keys a module or the application declares; Configuration does not demand it, and the application refuses a module that declares keys over a configuration without it. */
type EnvironmentKeyDeclarer interface {
    DeclareEnvironmentKey(owner string, key EnvironmentKey) error

    CheckEnvironmentKeys() error

    UndeclaredEnvironmentKeys() []string

    /* RetiredEnvironmentKeys answers, sorted by key, every retired spelling the .env artifacts set, the framework's and the declared ones. */
    RetiredEnvironmentKeys() []RetiredEnvironmentKey

    /* RetiredEnvironmentKeySuccessor answers the key that replaced a retired spelling, the framework's or a declared one, whether or not an artifact sets it. */
    RetiredEnvironmentKeySuccessor(key string) (string, bool)

    /* OverriddenEnvironmentKeys answers, sorted by key, every key the .env artifacts set whose parameter the application overrode with a template that does not read it; presence counts, an empty line included. */
    OverriddenEnvironmentKeys() []OverriddenEnvironmentKey

    /* UnappliedParameterOverrides answers, sorted, every override name no declared key's parameter consumed; asked once the modules declared. */
    UnappliedParameterOverrides() []string

    /* EnvironmentKeyParameter answers the parameter a declared key feeds, the framework's keys included. */
    EnvironmentKeyParameter(key string) (string, bool)

    /* EnvironmentValue answers the text a .env artifact loaded for the key, a blank line counted as set, and no declared default. It is raw text and no secret-safe door: a caller compares it and never writes it out. */
    EnvironmentValue(key string) (string, bool)
}
