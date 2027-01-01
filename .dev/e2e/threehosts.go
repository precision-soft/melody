package main

import (
    "context"
    "io"
    "net/http"
    "strings"

    "github.com/uptrace/bun"
)

var threeHostCatalog = []struct {
    label    string
    hostName string
    table    string
    /* the three examples keep their catalogues in databases of their own */
    major int
}{
    {label: "v1", hostName: "v1-example.melody.localhost.precision-soft.com", table: "melody_example_v1_product", major: 1},
    {label: "v2", hostName: "v2-example.melody.localhost.precision-soft.com", table: "melody_example_v2_product", major: 2},
    {label: "v3", hostName: "example.melody.localhost.precision-soft.com", table: "melody_example_v3_product", major: 3},
    {label: "v4", hostName: "v4-example.melody.localhost.precision-soft.com", table: "melody_example_v4_product", major: 4},
}

/* the three majors number their products independently, so an identifier alone cannot name the writer */
func threeHostProbeName(label string) string {
    return "e2e three-host probe " + label
}

/* every host answers 200 on every shared route, so the routing is proved by where each write lands */
func runThreeHostsCheck(target supervisedExample, loadBalancerUrl string, mysqlDsn string, redisAddress string) {
    if "" == mysqlDsn {
        skip("three hosts: MYSQL_DSN is cleared, so which application answered cannot be told apart out of band")

        return
    }

    if "" == redisAddress {
        skip("three hosts: REDIS_ADDRESS is cleared, so the write budget a previous section spent cannot be reset first")

        return
    }

    databaseByLabel := map[string]*bun.DB{}
    for _, host := range threeHostCatalog {
        major, exists := exampleMajorByNumber(host.major)
        if false == exists {
            fail("three hosts: %s names major %d, which the harness does not know", host.hostName, host.major)
        }

        database := openMysql("three hosts "+host.label, exampleMysqlDsn(major, mysqlDsn))
        defer func() {
            _ = database.Close()
        }()

        databaseByLabel[host.label] = database
    }

    /* a run that failed midway leaves its probe behind */
    for _, host := range threeHostCatalog {
        for _, other := range threeHostCatalog {
            removeThreeHostProbe(target, databaseByLabel[other.label], other.table, host.label)
        }
    }

    for _, host := range threeHostCatalog {
        /* EXAMPLE OVER HTTP spends the v3 budget through this load balancer from this address just before */
        resetExampleRateLimitCounters("three hosts", redisAddress, exampleRateLimitPrefixOf(host.label, host.major))

        client := newExampleHttpClient()

        readiness := requestExample(client, "GET", loadBalancerUrl, "/routes/", host.hostName, "", "")
        if http.StatusOK != readiness {
            fail("three hosts: %s answered %d on /routes/ — the vhost reaches no application", host.hostName, readiness)
        }

        major, exists := exampleMajorByNumber(host.major)
        if false == exists {
            fail("three hosts: %s names major %d, which the harness does not know", host.hostName, host.major)
        }

        signInExampleHttpMajorEditor(client, major, loadBalancerUrl, host.hostName)

        productId := createThreeHostProbe(client, loadBalancerUrl, host.hostName, host.label)

        for _, other := range threeHostCatalog {
            found := threeHostProbeExists(databaseByLabel[other.label], other.table, productId, host.label)

            if other.label == host.label && false == found {
                fail(
                    "three hosts: the product %s created through %s is not in %s — the vhost reached another major",
                    productId, host.hostName, other.table,
                )
            }

            if other.label != host.label && true == found {
                fail(
                    "three hosts: the product %s created through %s turned up in %s as well — two vhosts share one application",
                    productId, host.hostName, other.table,
                )
            }
        }

        removeThreeHostProbe(target, databaseByLabel[host.label], host.table, host.label)

        pass("[%s] %s reached the application that writes to %s, and no other", host.label, host.hostName, host.table)
    }
}

func createThreeHostProbe(client *http.Client, loadBalancerUrl string, hostName string, label string) string {
    body := `{"name":"` + threeHostProbeName(label) + `","description":"probe","categoryId":"cat-1","price":3,"currencyId":"cur-eur","stock":1}`

    request, requestErr := http.NewRequest(
        "POST",
        strings.TrimRight(loadBalancerUrl, "/")+"/products/api/create/",
        strings.NewReader(body),
    )
    if nil != requestErr {
        fail("three hosts: build the create request: %v", requestErr)
    }

    request.Host = hostName
    request.Header.Set("Content-Type", "application/json")
    request.Header.Set("Accept", "application/json")

    response, responseErr := client.Do(request)
    if nil != responseErr {
        fail("three hosts: create through %s: %v", hostName, responseErr)
    }
    defer response.Body.Close()

    payload, readErr := io.ReadAll(response.Body)
    if nil != readErr {
        fail("three hosts: read the create response from %s: %v", hostName, readErr)
    }

    if http.StatusOK != response.StatusCode && http.StatusCreated != response.StatusCode {
        fail("three hosts: %s refused the probe write with %d: %s", hostName, response.StatusCode, string(payload))
    }

    created := exampleProduct{}
    decodeExampleData("three hosts", hostName, string(payload), &created)

    if "" == created.Id {
        fail("three hosts: %s accepted the probe write without reporting an identifier: %s", hostName, string(payload))
    }

    return created.Id
}

/* a table that does not exist holds nothing, which is the answer, not a failure */
func threeHostProbeExists(database *bun.DB, table string, productId string, label string) bool {
    if false == exampleTableExists("three hosts", database, table) {
        return false
    }

    count, countErr := database.
        NewSelect().
        Table(table).
        Where("id = ?", productId).
        Where("name = ?", threeHostProbeName(label)).
        Count(context.Background())
    if nil != countErr {
        fail("three hosts: count %s in %s: %v", productId, table, countErr)
    }

    return 0 < count
}

/* the example hands a freed identifier to the next probe, so its trail is removed with the row */
func removeThreeHostProbe(target supervisedExample, database *bun.DB, table string, label string) {
    if target.table(exampleProductTableName) == table {
        removeExampleProductProbes(target, "three hosts", database, []string{threeHostProbeName(label)})

        return
    }

    if false == exampleTableExists("three hosts", database, table) {
        return
    }

    _, deleteErr := database.
        NewDelete().
        Table(table).
        Where("name = ?", threeHostProbeName(label)).
        Exec(context.Background())
    if nil != deleteErr {
        fail("three hosts: the probe row this run created could not be removed from %s (%v)", table, deleteErr)
    }
}
