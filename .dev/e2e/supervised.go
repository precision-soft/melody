package main

import (
    "crypto/sha256"
    "encoding/hex"
    "os"
    "time"
)

type supervisedExample struct {
    label            string
    major            int
    baseUrl          string
    redisNamespace   string
    tablePrefix      string
    exampleDirectory string

    /* the sign-in posts to the firewall's own door and the sign-out is a POST */
    firewallDoors bool

    switchTarget string

    /* how long past an envelope's expiry its nonce is still remembered */
    nonceLeeway time.Duration

    /* an enrollment stays pending until a code confirms it */
    twoFactorConfirm bool

    totpSecretOnStdin bool

    trimsPathIdentifier bool

    budgetUnderRateLimitPrefix bool

    sessionJournal bool

    loadBalancerHost       string
    writesNeedCsrf         bool
    errorBodyCarriesObject bool
    plainTextStructured    bool
    prometheusJob          string

    /* 0 for none */
    deviceIdentifierMaxBytes int

    tokenKeyDigested bool

    /* revokes by a generation counter, not by a time boundary */
    revocationByGeneration bool

    sessionsInRedis bool

    catalogueTranslated bool

    /* the generator leaves out a regex ECMA-262 reads otherwise than RE2 and names it in the description */
    ecmaIncompatiblePatternOmitted bool

    accountsCarryAnEmail bool

    /* 0 for a major that writes none */
    formatVersion int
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
        loadBalancerHost: "example.melody.localhost.precision-soft.com",
        prometheusJob:    "melody-example",
        nonceLeeway:      30 * time.Second,
    }
}

func newSupervisedExampleV4(baseUrl string) supervisedExample {
    return supervisedExample{
        label:                          "v4",
        major:                          4,
        baseUrl:                        baseUrl,
        redisNamespace:                 "melody-example-v4",
        tablePrefix:                    "melody_example_v4_",
        exampleDirectory:               "../../v4/.example",
        firewallDoors:                  true,
        tokenKeyDigested:               true,
        revocationByGeneration:         true,
        formatVersion:                  4,
        sessionsInRedis:                true,
        catalogueTranslated:            true,
        ecmaIncompatiblePatternOmitted: true,
        accountsCarryAnEmail:           true,
        switchTarget:                   "user-2",
        loadBalancerHost:               "v4-example.melody.localhost.precision-soft.com",
        prometheusJob:                  "melody-example-v4",
        plainTextStructured:            true,
        errorBodyCarriesObject:         true,
        writesNeedCsrf:                 true,
        nonceLeeway:                    5*time.Second + 30*time.Second,

        deviceIdentifierMaxBytes: 64,
        twoFactorConfirm:         true,
        totpSecretOnStdin:        true,
        trimsPathIdentifier:      true,
        sessionJournal:           true,

        budgetUnderRateLimitPrefix: true,
    }
}

func (instance supervisedExample) serverSentEventChannel() string {
    if 3 == instance.major {
        return serverSentEventBackplaneChannel
    }

    return instance.redisNamespace + ":sse"
}

/* carries the major because the applications share one redis */
func (instance supervisedExample) rateLimitPrefix() string {
    if 3 == instance.major {
        return instance.redisNamespace + ":rate_limit:"
    }

    return instance.redisNamespace + ":rate_limiter:"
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

func (instance supervisedExample) tokenStoreGenerationKey() string {
    return "{" + instance.redisNamespace + ":token}:generation:"
}

func (instance supervisedExample) twoFactorReplayKeyPrefix() string {
    return instance.redisNamespace + ":2fa"
}

func (instance supervisedExample) twoFactorBudgetKeyPrefix() string {
    if true == instance.budgetUnderRateLimitPrefix {
        return instance.rateLimitPrefix() + "second_factor_budget:"
    }

    return instance.redisNamespace + ":second_factor_budget:"
}

func (instance supervisedExample) table(name string) string {
    return instance.tablePrefix + name
}

func (instance supervisedExample) journalPath() string {
    return instance.exampleDirectory + "/var/log/dev.log"
}

func (instance supervisedExample) redisSessionKey(sessionId string) string {
    digest := sha256.Sum256([]byte(sessionId))

    return "{" + instance.redisNamespace + ":session}:" + hex.EncodeToString(digest[:])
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

func (instance supervisedExample) at(baseUrl string) supervisedExample {
    instance.baseUrl = baseUrl

    return instance
}

func (instance supervisedExample) tokenKey(tokenString string) string {
    if true == instance.tokenKeyDigested {
        digest := sha256.Sum256([]byte(tokenString))

        return instance.tokenStoreKeyPrefix() + hex.EncodeToString(digest[:])
    }

    return instance.tokenStoreKeyPrefix() + tokenString
}

/* empty when the run cleared MYSQL_DSN */
func (instance supervisedExample) mysqlDsn() string {
    mysqlDsn := os.Getenv("MYSQL_DSN")

    major, exists := exampleMajorByNumber(instance.major)
    if false == exists || 3 == instance.major {
        return mysqlDsn
    }

    return exampleMysqlDsn(major, mysqlDsn)
}
