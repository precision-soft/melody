package main

import (
    "crypto/sha256"
    "encoding/hex"
    "os"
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

    /* twoFactorConfirm: an enrollment stays pending until a code computed from its secret confirms it */
    twoFactorConfirm bool

    /* totpSecretOnStdin: totp:code reads the secret from standard input, never from an argument */
    totpSecretOnStdin bool

    /* trimsPathIdentifier: every door trims the path identifier, so a padded one names the same entity */
    trimsPathIdentifier bool

    /* budgetUnderRateLimitPrefix: the second-factor budget is keyed under the rate-limit prefix, by its limiter's name */
    budgetUnderRateLimitPrefix bool

    /* sessionJournal: the file storage appends saves and deletes to a journal beside its snapshot */
    sessionJournal bool

    /* loadBalancerHost is the virtual host the load balancer serves the target under */
    loadBalancerHost string
    /* writesNeedCsrf: the fourth major's main firewall refuses a session write without the session's csrf token */
    writesNeedCsrf bool
    /* errorBodyCarriesObject: the fourth major's json error body nests the message ({"error":{"message":…}}), the third's carries a string */
    errorBodyCarriesObject bool
    /* plainTextStructured: the fourth major's text/plain serializer renders the envelope field by field, the third's prints it with %v */
    plainTextStructured bool
    /* encryptRoundTripBehindRole: the fourth major puts the cipher probe behind the reader role, the third serves it to anyone */
    encryptRoundTripBehindRole bool
    /* prometheusJob is the scrape job the development prometheus reads the target's /metrics under (.dev/docker/prometheus/prometheus.yml) */
    prometheusJob string

    /* deviceIdentifierMaxBytes is the bound the target's issue door holds a device identifier to, 0 for none */
    deviceIdentifierMaxBytes int

    /* tokenKeyDigested: the token store keys an entry by the sha256 of the token, so the token string itself is never a key */
    tokenKeyDigested bool

    /* sessionsInRedis: the example keeps its sessions in the rueidis session storage (APP_SESSION_STORAGE=redis) */
    sessionsInRedis bool

    /* formatVersion is the format version the target's framework writes beside every payload it reads back under the _melody key, 0 for a major that writes none */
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
        formatVersion:    4,
        sessionsInRedis:  true,
        switchTarget:     "user-2",
        loadBalancerHost: "v4-example.melody.localhost.precision-soft.com",
        prometheusJob:    "melody-example-v4",
        encryptRoundTripBehindRole: true,
        plainTextStructured:        true,
        errorBodyCarriesObject:     true,
        writesNeedCsrf:             true,
        nonceLeeway:      5 * time.Second,

        deviceIdentifierMaxBytes: 64,
        twoFactorConfirm:         true,
        totpSecretOnStdin:        true,
        trimsPathIdentifier:      true,
        sessionJournal:           true,

        budgetUnderRateLimitPrefix: true,
    }
}

/* serverSentEventChannel is the redis channel the target's event backplane publishes and listens on: the third major's is the library's fixed one, the fourth's opens with the application namespace */
func (instance supervisedExample) serverSentEventChannel() string {
    if 3 == instance.major {
        return serverSentEventBackplaneChannel
    }

    return instance.redisNamespace + ":sse"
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
    /* the fourth major's limiters share the rate-limit prefix and are told apart by their name after it */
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

/* mysqlDsn is the harness's own connection to the database the target writes through: the MYSQL_DSN the run carries, pointed at the target's database, empty when the run cleared it */
func (instance supervisedExample) mysqlDsn() string {
    mysqlDsn := os.Getenv("MYSQL_DSN")

    major, exists := exampleMajorByNumber(instance.major)
    if false == exists || 3 == instance.major {
        return mysqlDsn
    }

    return exampleMysqlDsn(major, mysqlDsn)
}
