package cli

import (
    "fmt"
    "math"
    "slices"
    "time"

    examplesecurity "github.com/precision-soft/melody/v4/.example/security"

    melodybound "github.com/precision-soft/melody/v4/bound"
    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodyclioutput "github.com/precision-soft/melody/v4/cli/output"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyexceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* NewAuthenticationTokenCommand mints with the keys the token firewall verifies with, under currentKeyId unless --key-id names another of them */
func NewAuthenticationTokenCommand(keys []melodysecuritycontract.JwtKey, currentKeyId string) *AuthenticationTokenCommand {
    return &AuthenticationTokenCommand{
        keys:         keys,
        currentKeyId: currentKeyId,
    }
}

type AuthenticationTokenCommand struct {
    keys         []melodysecuritycontract.JwtKey
    currentKeyId string
}

func (instance *AuthenticationTokenCommand) Name() string {
    return "auth:token"
}

func (instance *AuthenticationTokenCommand) Description() string {
    return "mints an HS256 JWT for the token-protected secure api, under the current key id or the one --key-id names"
}

func (instance *AuthenticationTokenCommand) Flags() []melodyclicontract.Flag {
    return []melodyclicontract.Flag{
        &melodyclicontract.StringFlag{
            Name:  "user",
            Usage: "subject (user identifier) embedded in the token",
        },
        &melodyclicontract.StringSliceFlag{
            Name:  "role",
            Usage: "role embedded in the token (repeat for multiple)",
        },
        &melodyclicontract.StringSliceFlag{
            Name:  "scope-role",
            Usage: "role carried in the token's scope claim, the way an OAuth-style issuer grants it (repeat for multiple); given alone, the roles claim is left empty",
        },
        &melodyclicontract.StringFlag{
            Name:  "device",
            Usage: "device the token is issued to; a revocation can then end this device without ending the others",
        },
        &melodyclicontract.StringFlag{
            Name:  "key-id",
            Usage: "key id the token is signed under, one the token firewall holds; defaults to the current key, APP_JWT_KEY_ID",
        },
        &melodyclicontract.IntFlag{
            Name:   "ttl",
            Usage:  "token lifetime in seconds; defaults to 3600",
            Config: melodyclioutput.DecimalIntegerConfig,
        },
    }
}

func (instance *AuthenticationTokenCommand) Run(
    runtimeInstance melodycontainercontract.Runtime,
    commandContext *melodyclicontract.CommandContext,
) error {
    user := commandContext.String("user")
    if "" == user {
        user = "example-user"
    }

    /* the scope roles are the issuer's grant, read by the firewall's scope enricher; a token that names only them carries an empty roles claim, so the role it is granted is the scope's and nothing else */
    roles := commandContext.StringSlice("role")
    scopeRoles := commandContext.StringSlice("scope-role")
    if 0 == len(roles) && 0 == len(scopeRoles) {
        roles = []string{"ROLE_USER"}
    }

    if nil == roles {
        roles = []string{}
    }

    ttl := int64(commandContext.Int("ttl"))
    if 0 >= ttl {
        ttl = 3600
    }

    /* the seconds-to-nanoseconds multiplication below wraps for a ttl past MaxInt64 nanoseconds (~292 years), minting a token whose exp sits centuries in the PAST — refused by every verifier as expired the moment it is printed. Saturating keeps an absurdly large ttl meaning "far future". */
    const maxTtlSeconds = math.MaxInt64 / int64(time.Second)
    if maxTtlSeconds < ttl {
        ttl = maxTtlSeconds
    }

    claims := map[string]any{
        "roles": roles,
    }

    if 0 < len(scopeRoles) {
        claims["scope"] = map[string]any{"roles": scopeRoles}
    }

    if device := commandContext.String("device"); "" != device {
        claims[examplesecurity.DeviceClaim] = device
    }

    keyId := commandContext.String("key-id")
    if "" == keyId {
        keyId = instance.currentKeyId
    }

    if false == slices.ContainsFunc(instance.keys, func(key melodysecuritycontract.JwtKey) bool { return keyId == key.KeyId }) {
        return melodyexception.NewError("auth token: the key id is not one the token firewall holds", melodyexceptioncontract.Context{"flag": "key-id", "keyId": keyId}, nil)
    }

    issuer := melodysecurity.NewJwtIssuer(
        melodysecurity.NewJwtKeyRing(melodysecurity.JwtKeyRingConfig{Keys: instance.keys, CurrentKeyId: keyId}),
        melodysecurity.JwtIssuerConfig{},
    )

    tokenString, issueErr := issuer.Issue(
        runtimeInstance,
        melodysecurity.JwtIssueOptions{
            Subject: user,
            Claims:  claims,
            Ttl:     melodybound.Of(time.Duration(ttl) * time.Second),
        },
    )
    if nil != issueErr {
        return issueErr
    }

    _, writeErr := fmt.Fprintln(commandContext.Writer, tokenString)

    return writeErr
}

var _ melodyclicontract.Command = (*AuthenticationTokenCommand)(nil)
