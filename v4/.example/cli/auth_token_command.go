package cli

import (
    "errors"
    "fmt"
    "math"
    "slices"
    "strconv"
    "strings"
    "time"
    "unicode"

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

/* ErrAuthTokenStoreProcessLocal refuses a mint over the process's own token store, wired when redis is not: the server's store is another incarnation, so it would refuse the token. */
var ErrAuthTokenStoreProcessLocal = errors.New("auth token: the token store is this process's own, no redis is configured, so the server, whose store is another incarnation, would refuse the token; configure redis to mint a token from the cli")

/* NewAuthenticationTokenCommand mints with the keys the token firewall verifies with, under currentKeyId unless --key-id names another of them, holding --device to the bound the access-token doors hold it to */
func NewAuthenticationTokenCommand(keys []melodysecuritycontract.JwtKey, currentKeyId string, deviceIdentifierMaximumBytes int) *AuthenticationTokenCommand {
    return &AuthenticationTokenCommand{
        keys:                         keys,
        currentKeyId:                 currentKeyId,
        deviceIdentifierMaximumBytes: deviceIdentifierMaximumBytes,
    }
}

type AuthenticationTokenCommand struct {
    keys                         []melodysecuritycontract.JwtKey
    currentKeyId                 string
    deviceIdentifierMaximumBytes int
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
            Usage: "subject (user identifier) embedded in the token, as written: no surrounding space, no control character",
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
            Usage: "device the token is issued to, letters, digits, dot, underscore or hyphen within APP_DEVICE_IDENTIFIER_MAX_BYTES; a revocation can then end this device without ending the others",
        },
        &melodyclicontract.StringFlag{
            Name:  "key-id",
            Usage: "key id the token is signed under, one the token firewall holds; defaults to the current key, APP_JWT_KEY_ID",
        },
        &melodyclicontract.IntFlag{
            Name:   "ttl",
            Usage:  "token lifetime in seconds; defaults to 3600",
            Config: melodyclioutput.DecimalIntegerConfig(),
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

    /* a padded subject is another account's revocation key, so the account's password change or deletion would not end the token */
    if strings.TrimSpace(user) != user || true == strings.ContainsFunc(user, unicode.IsControl) {
        return melodyexception.NewError("auth token: the user is padded or carries a control character", melodyexceptioncontract.Context{"flag": "user", "user": strconv.Quote(user)}, nil)
    }

    device := commandContext.String("device")
    if "" != device && false == examplesecurity.ValidDeviceIdentifier(device, instance.deviceIdentifierMaximumBytes) {
        return melodyexception.NewError(
            fmt.Sprintf("auth token: the device must be 1 to %d characters of letters, digits, dot, underscore or hyphen, as revoke/device reads it", instance.deviceIdentifierMaximumBytes),
            melodyexceptioncontract.Context{"flag": "device", "device": strconv.Quote(device)},
            nil,
        )
    }

    /* a token naming only scope roles carries an empty roles claim, so its role is the scope's alone */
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

    /* seconds to nanoseconds wraps past ~292 years into an exp in the past, so the ttl saturates */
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

    if "" != device {
        claims[examplesecurity.DeviceClaim] = device
    }

    tokenStore := examplesecurity.TokenStoreMustFromRuntime(runtimeInstance)
    if _, processLocal := tokenStore.TokenStore().(*melodysecurity.InMemoryTokenStore); true == processLocal {
        return melodyexception.NewError(ErrAuthTokenStoreProcessLocal.Error(), melodyexceptioncontract.Context{"command": "auth:token"}, ErrAuthTokenStoreProcessLocal)
    }

    /* read before the signature, so a revoke-all landing between the read and the signature revokes the token */
    generation, generationErr := tokenStore.RevocationGeneration(user, melodysecuritycontract.RevocationOptions{DeviceIdentifier: device})
    if nil != generationErr {
        return generationErr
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
            Subject:              user,
            Claims:               claims,
            Ttl:                  melodybound.Of(time.Duration(ttl) * time.Second),
            RevocationGeneration: &generation,
        },
    )
    if nil != issueErr {
        return issueErr
    }

    _, writeErr := fmt.Fprintln(commandContext.Writer, tokenString)

    return writeErr
}

var _ melodyclicontract.Command = (*AuthenticationTokenCommand)(nil)
