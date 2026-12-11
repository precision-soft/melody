package config

import (
    "strings"

    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyexceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* the token firewall signs with the current jwt key and verifies with it or the previous one; the internal firewall signs its envelopes with the internal auth key */
const (
    environmentKeyJwtKeyId                = "APP_JWT_KEY_ID"
    environmentKeyJwtSecret               = "APP_JWT_SECRET"
    environmentKeyJwtPreviousKeyId        = "APP_JWT_PREVIOUS_KEY_ID"
    environmentKeyJwtPreviousSecret       = "APP_JWT_PREVIOUS_SECRET"
    environmentKeyInternalAuthKeyId       = "APP_INTERNAL_AUTH_KEY_ID"
    environmentKeyInternalAuthApplication = "APP_INTERNAL_AUTH_APP"
    environmentKeyInternalAuthSecret      = "APP_INTERNAL_AUTH_SECRET"
)

/* isDevelopment answers whether the kernel runs in development, the one environment that accepts the credentials this example commits and seeds its accounts; the nomenclature is not held to it */
func (instance *Module) isDevelopment() bool {
    return melodyconfig.EnvironmentDevelopment == instance.configuration.Kernel().Environment()
}

/* credential answers the value a credential key holds. In development a blank key takes the value .env commits, so a checkout boots as it is; outside development a blank key, the committed value or any of the other committed values it is handed refuses the boot (see refuseDevelopmentCredential). */
func (instance *Module) credential(environmentKey string, parameter string, developmentValue string, otherCommittedValueList ...string) string {
    value := instance.parameterValue(parameter)

    if true == instance.isDevelopment() {
        if "" == strings.TrimSpace(value) {
            return developmentValue
        }

        return value
    }

    refuseDevelopmentCredential(environmentKey, value, append([]string{developmentValue}, otherCommittedValueList...), nil)

    return value
}

/* optionalCredential answers the value of a credential a deployment may leave out. In development a blank key takes the value .env commits; outside development a blank key answers blank, and the committed value or any of the other committed values it is handed refuses the boot. */
func (instance *Module) optionalCredential(environmentKey string, parameter string, developmentValue string, otherCommittedValueList ...string) string {
    value := instance.parameterValue(parameter)

    if "" == strings.TrimSpace(value) {
        if true == instance.isDevelopment() {
            return developmentValue
        }

        return ""
    }

    if false == instance.isDevelopment() {
        refuseDevelopmentCredential(environmentKey, value, append([]string{developmentValue}, otherCommittedValueList...), nil)
    }

    return value
}

/* refuseDevelopmentCredential panics the boot when a credential outside development is blank or is one of the values this example commits: those values are public, so a token signed, an envelope sealed or a column encrypted with them is open to anyone who read the repository. The refusal names the key and the context it is handed, never a value. */
func refuseDevelopmentCredential(
    environmentKey string,
    value string,
    developmentValueList []string,
    context melodyexceptioncontract.Context,
) {
    refusalContext := melodyexceptioncontract.Context{"environmentKey": environmentKey}
    for contextKey, contextValue := range context {
        refusalContext[contextKey] = contextValue
    }

    if "" == strings.TrimSpace(value) {
        melodyexception.Panic(melodyexception.NewError(
            environmentKey+" is required outside development",
            refusalContext,
            nil,
        ))
    }

    for _, developmentValue := range developmentValueList {
        if developmentValue == value {
            melodyexception.Panic(melodyexception.NewError(
                environmentKey+" holds the development value this example commits, which is public; outside development it needs a value of its own",
                refusalContext,
                nil,
            ))
        }
    }
}
