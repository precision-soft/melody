package main

import (
    "crypto/sha256"
    "encoding/hex"
    "time"
)

/* supervisedExample is one supervised example application the families of sections drive: where it answers, the names it keeps in redis and in its database, the files it writes, and the doors it signs in and out through. The families take it in place of the v3 constants they held, so two majors' runs differ by their target alone. */
type supervisedExample struct {
    label            string
    major            int
    baseUrl          string
    redisNamespace   string
    tablePrefix      string
    exampleDirectory string

    /* firewallDoors: the sign-in posts to the firewall's own door, off the page's path, and the sign-out is a POST */
    firewallDoors bool

    /* switchTarget is the identity a switch-privileged caller takes on: the account the target's impersonation resolver answers */
    switchTarget string

    /* nonceLeeway is how long past an envelope's expiry its nonce is still remembered: the clock skew an envelope is still honoured within */
    nonceLeeway time.Duration

    /* deviceIdentifierMaxBytes is the bound the target's issue door holds a device identifier to, 0 for none */
    deviceIdentifierMaxBytes int

    /* tokenKeyDigested: the token store keys an entry by the sha256 of the token, so the token string itself is never a key */
    tokenKeyDigested bool
}

const (
    supervisedExampleV3BaseUrlVariable = "EXAMPLE_BASE_URL"
    supervisedExampleV4BaseUrlVariable = "EXAMPLE_V4_BASE_URL"
)

func newSupervisedExampleV3(baseUrl string) supervisedExample {
    return supervisedExample{
        label:            "v3",
        major:            3,
        baseUrl:          baseUrl,
        redisNamespace:   "melody-example-v3",
        tablePrefix:      "melody_example_v3_",
        exampleDirectory: "../../v3/.example",
        firewallDoors:    false,
        switchTarget:     "bob",
    }
}

func newSupervisedExampleV4(baseUrl string) supervisedExample {
    return supervisedExample{
        label:            "v4",
        major:            4,
        baseUrl:          baseUrl,
        redisNamespace:   "melody-example-v4",
        tablePrefix:      "melody_example_v4_",
        exampleDirectory: "../../v4/.example",
        firewallDoors:    true,
        tokenKeyDigested: true,
        switchTarget:     "user-2",
        nonceLeeway:      5 * time.Second,

        deviceIdentifierMaxBytes: 64,
    }
}

/* rateLimitPrefix is the key prefix the application gives its redis rate limiter, carrying the major because the applications share one redis */
func (instance supervisedExample) rateLimitPrefix() string {
    return instance.redisNamespace + ":rate_limit:"
}

func (instance supervisedExample) noncePrefix() string {
    return instance.redisNamespace + ":nonce:"
}

func (instance supervisedExample) tokenStoreKeyPrefix() string {
    return "{" + instance.redisNamespace + ":token}:token:"
}

func (instance supervisedExample) tokenStoreEpochKey() string {
    return "{" + instance.redisNamespace + ":token}:epoch:"
}

func (instance supervisedExample) twoFactorReplayKeyPrefix() string {
    return instance.redisNamespace + ":2fa"
}

func (instance supervisedExample) twoFactorBudgetKeyPrefix() string {
    return instance.redisNamespace + ":second_factor_budget:"
}

func (instance supervisedExample) table(name string) string {
    return instance.tablePrefix + name
}

func (instance supervisedExample) journalPath() string {
    return instance.exampleDirectory + "/var/log/dev.log"
}

func (instance supervisedExample) sessionPath() string {
    return instance.exampleDirectory + "/var/session/session.json"
}

func (instance supervisedExample) signInRoute() string {
    if true == instance.firewallDoors {
        return exampleLoginDoorRoute
    }

    return exampleLoginRoute
}

/* at answers the same application reached through another address, the load balancer's */
func (instance supervisedExample) at(baseUrl string) supervisedExample {
    instance.baseUrl = baseUrl

    return instance
}

/* tokenKey is the redis key the token store keeps a token's entry under */
func (instance supervisedExample) tokenKey(tokenString string) string {
    if true == instance.tokenKeyDigested {
        digest := sha256.Sum256([]byte(tokenString))

        return instance.tokenStoreKeyPrefix() + hex.EncodeToString(digest[:])
    }

    return instance.tokenStoreKeyPrefix() + tokenString
}
