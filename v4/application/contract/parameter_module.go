package contract

type ParameterModule interface {
    Module
    RegisterParameters(registrar ParameterRegistrar)
}

type ParameterRegistrar interface {
    RegisterParameter(name string, value any)

    /* RegisterSecretParameter declares a parameter holding a credential, so the commands that render the configuration redact it and every parameter whose template reads it. */
    RegisterSecretParameter(name string, value any)

    /* MarkParameterSecret marks a parameter by its name; a .env key is no parameter and is marked by declaring it Secret. A name no parameter answers by the end of the boot refuses it. */
    MarkParameterSecret(name string)

    /* MarkParameterSecretOptional marks a parameter by its name, and a name no parameter answers is dropped: a parameter some environments do not define. */
    MarkParameterSecretOptional(name string)

    /* MarkParameterPublic exempts a parameter, and the declared environment key feeding it, from the secret name patterns, for a name a pattern matches that holds no credential; an explicit secret mark stands. A name that names no parameter and no key by the end of the boot refuses it. */
    MarkParameterPublic(name string)

    /* MarkParameterPublicOptional exempts a name as MarkParameterPublic does, and a name that names nothing by the end of the boot is dropped: a parameter or a key some environments do not define. */
    MarkParameterPublicOptional(name string)
}
