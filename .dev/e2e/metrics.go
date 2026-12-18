package main

import (
    "fmt"
    "net/http"
    "net/url"
    "os"
    "regexp"
    "strconv"
    "strings"
    "time"
)

const metricsLabel = "metrics"

const metricsRoute = "/metrics"

/* the APP_METRICS_TOKEN the v3 and v4 examples commit in their .env */
const metricsScrapeToken = "melody-example-metrics-scrape-token-0001"

type metricsSeriesSet struct {
    form               string
    typeLine           string
    handledCountName   string
    lifecycleCountName string
    durationCountName  string
}

/* the v3 exposition: counters suffixed _total, the millisecond unit folded into the histogram name */
var metricsCounterSeriesSet = metricsSeriesSet{
    form:               "the counter form",
    typeLine:           "# TYPE http_server_request_count_total counter",
    handledCountName:   "http_server_request_count_total",
    lifecycleCountName: "http_server_lifecycle_request_count_total",
    durationCountName:  "http_server_request_duration_milliseconds_count",
}

/* the v4 exposition: histograms in seconds, so the handled count and the duration count are one series */
var metricsHistogramSeriesSet = metricsSeriesSet{
    form:               "the histogram form",
    typeLine:           "# TYPE http_server_request_duration_seconds histogram",
    handledCountName:   "http_server_request_duration_seconds_count",
    lifecycleCountName: "melody_http_server_lifecycle_duration_seconds_count",
    durationCountName:  "http_server_request_duration_seconds_count",
}

/* the route label is the matched pattern, which carries no trailing slash */
const (
    metricsProbeRoute      = "/health"
    metricsProbeRouteLabel = "/health"
)

/* a parameterized route, so the control reads a label that is a pattern */
func metricsControlRoute(target supervisedExample) (*liveExampleClient, string, string) {
    if true == target.catalogueTranslated {
        return newSignedInLiveExampleClient(target, exampleHttpUserUsername, exampleHttpUserPassword), "/ro/catalogue/", "/:_locale/catalogue"
    }

    return newLiveExampleClient(target.baseUrl), "/en/i18n/greeting/?count=1", "/:_locale/i18n/greeting"
}

const (
    metricsRefusedRoute        = "/categories/api/read/"
    metricsRefusedRequestCount = 2
)

const metricsProbeRequestCount = 3

/* covers several 5s dev scrape intervals */
const metricsScrapeBudget = 30 * time.Second

/* runs last of the example-over-http group: its deltas are exact, so a later request would move them */
func runMetricsCheck(target supervisedExample) {
    baseUrl := target.baseUrl

    client := newLiveExampleClient(baseUrl)
    controlClient, metricsControlPath, metricsControlRouteLabel := metricsControlRoute(target)

    for _, headerList := range []map[string]string{{}, {"Authorization": "Bearer not-the-scrape-token"}} {
        refused := client.call(metricsLabel, liveExampleRequest{method: "GET", path: metricsRoute, headerList: headerList})
        if http.StatusUnauthorized != refused.statusCode {
            fail("%s: %s answered %d without the scrape credential (%v), wanted 401", metricsLabel, metricsRoute, refused.statusCode, headerList)
        }
    }
    pass("%s refuses a caller without the scrape credential, or with another one, 401", metricsRoute)

    /* called once before the baseline so its series exists: absent against absent proves nothing */
    requireLiveExampleStatus(metricsLabel, metricsControlPath, controlClient.get(metricsLabel, metricsControlPath), http.StatusOK)

    baseline := readMetricsExposition(client)

    assertMetricsExpositionFormat(baseline)

    seriesSet, seriesSetFound := selectMetricsSeriesSet(baseline)
    if false == seriesSetFound {
        fail(
            "%s: %s carries neither %q nor %q after the control route was called — the request instrumentation is not exposed in a form this section reads: %s",
            metricsLabel,
            metricsRoute,
            metricsHistogramSeriesSet.typeLine,
            metricsCounterSeriesSet.typeLine,
            exampleTruncate(baseline),
        )
    }
    pass("%s exposes the request instrumentation in %s (%s)", metricsRoute, seriesSet.form, seriesSet.handledCountName)

    probeBefore, probeBeforeFound := metricsRequestCount(baseline, seriesSet.handledCountName, metricsProbeRouteLabel)
    if false == probeBeforeFound {
        skip("%s: the probe route %s had no count series before the probe requests (a freshly booted application)", metricsLabel, metricsProbeRouteLabel)
    }

    durationBefore, _ := metricsRequestCount(baseline, seriesSet.durationCountName, metricsProbeRouteLabel)

    controlBefore, controlBeforeFound := metricsRequestCount(baseline, seriesSet.handledCountName, metricsControlRouteLabel)
    if false == controlBeforeFound {
        fail(
            "%s: the control route %s has no count series even after being called once — the control assertion below could not distinguish an unchanged series from a missing one",
            metricsLabel,
            metricsControlRouteLabel,
        )
    }

    for issued := 1; issued <= metricsProbeRequestCount; issued++ {
        response := client.get(metricsLabel, metricsProbeRoute)
        requireLiveExampleStatus(metricsLabel, metricsProbeRoute, response, http.StatusOK)
    }

    lifecycleRefusedBefore, _ := metricsStatusCount(baseline, seriesSet.lifecycleCountName, "401")
    handledRefusedBefore, _ := metricsStatusCount(baseline, seriesSet.handledCountName, "401")

    for issued := 1; issued <= metricsRefusedRequestCount; issued++ {
        response := client.get(metricsLabel, metricsRefusedRoute)
        requireLiveExampleStatus(metricsLabel, metricsRefusedRoute, response, http.StatusUnauthorized)
    }

    final := readMetricsExposition(client)

    probeAfter, probeAfterFound := metricsRequestCount(final, seriesSet.handledCountName, metricsProbeRouteLabel)
    if false == probeAfterFound {
        fail(
            "%s: after %d requests to %s the request count has NO series for it — the metrics middleware recorded nothing",
            metricsLabel,
            metricsProbeRequestCount,
            metricsProbeRouteLabel,
        )
    }

    if metricsProbeRequestCount != int(probeAfter-probeBefore) {
        fail(
            "%s: the request count for %s grew by %g over %d requests, wanted exactly %d (%g -> %g)",
            metricsLabel,
            metricsProbeRouteLabel,
            probeAfter-probeBefore,
            metricsProbeRequestCount,
            metricsProbeRequestCount,
            probeBefore,
            probeAfter,
        )
    }
    pass("the request count for %s grew by exactly %d over %d requests", metricsProbeRouteLabel, metricsProbeRequestCount, metricsProbeRequestCount)

    durationAfter, durationAfterFound := metricsRequestCount(final, seriesSet.durationCountName, metricsProbeRouteLabel)
    if false == durationAfterFound {
        fail(
            "%s: after %d requests to %s the duration histogram has NO series for it — the count is recorded but the timing is not",
            metricsLabel,
            metricsProbeRequestCount,
            metricsProbeRouteLabel,
        )
    }
    if metricsProbeRequestCount != int(durationAfter-durationBefore) {
        fail(
            "%s: the duration histogram count for %s grew by %g, wanted exactly %d (%g -> %g)",
            metricsLabel,
            metricsProbeRouteLabel,
            durationAfter-durationBefore,
            metricsProbeRequestCount,
            durationBefore,
            durationAfter,
        )
    }
    pass("the duration histogram count for %s grew by exactly %d as well", metricsProbeRouteLabel, metricsProbeRequestCount)

    controlAfter, controlAfterFound := metricsRequestCount(final, seriesSet.handledCountName, metricsControlRouteLabel)
    if false == controlAfterFound {
        fail(
            "%s: the control route %s LOST its count series between the two scrapes — a series that disappears makes every delta above unreliable",
            metricsLabel,
            metricsControlRouteLabel,
        )
    }
    if controlBefore != controlAfter {
        fail(
            "%s: the request count for %s moved from %g to %g while only %s was called — requests are being attributed to the wrong route label",
            metricsLabel,
            metricsControlRouteLabel,
            controlBefore,
            controlAfter,
            metricsProbeRouteLabel,
        )
    }
    pass("the control route %s, which was not called, stayed at %g", metricsControlRouteLabel, controlAfter)

    lifecycleRefusedAfter, lifecycleRefusedFound := metricsStatusCount(final, seriesSet.lifecycleCountName, "401")
    if false == lifecycleRefusedFound || metricsRefusedRequestCount != int(lifecycleRefusedAfter-lifecycleRefusedBefore) {
        fail(
            "%s: the lifecycle count's 401 series grew from %g to %g (found %v) over %d refusals of %s, wanted exactly %d — the handler decorator is not counting the firewall's short-circuits",
            metricsLabel,
            lifecycleRefusedBefore,
            lifecycleRefusedAfter,
            lifecycleRefusedFound,
            metricsRefusedRequestCount,
            metricsRefusedRoute,
            metricsRefusedRequestCount,
        )
    }

    handledRefusedAfter, _ := metricsStatusCount(final, seriesSet.handledCountName, "401")
    if handledRefusedBefore != handledRefusedAfter {
        fail(
            "%s: the metrics middleware's 401 series moved from %g to %g over refusals the firewall answers before the middleware runs — the lifecycle count is no longer the only one that sees them",
            metricsLabel,
            handledRefusedBefore,
            handledRefusedAfter,
        )
    }
    pass("%d anonymous refusals of %s grew the lifecycle count's 401 series by exactly %d and left the middleware's 401 series at %g: only the decorator sees a security short-circuit", metricsRefusedRequestCount, metricsRefusedRoute, metricsRefusedRequestCount, handledRefusedAfter)

    assertPrometheusScrapesTheExample(target)
}

func selectMetricsSeriesSet(body string) (metricsSeriesSet, bool) {
    for _, seriesSet := range []metricsSeriesSet{metricsHistogramSeriesSet, metricsCounterSeriesSet} {
        for _, line := range strings.Split(body, "\n") {
            if seriesSet.typeLine == strings.TrimSpace(line) {
                return seriesSet, true
            }
        }
    }

    return metricsSeriesSet{}, false
}

/* the lifecycle family carries no route label */
func metricsStatusCount(body string, seriesName string, statusCode string) (float64, bool) {
    return prometheusSeriesSum(body, seriesName, map[string]string{
        "http_request_method":       "GET",
        "http_response_status_code": statusCode,
    })
}

func readMetricsExposition(client *liveExampleClient) string {
    response := client.call(metricsLabel, liveExampleRequest{
        method:     "GET",
        path:       metricsRoute,
        headerList: map[string]string{"Authorization": "Bearer " + metricsScrapeToken},
    })
    requireLiveExampleStatus(metricsLabel, metricsRoute, response, http.StatusOK)

    return response.bodyText()
}

func assertMetricsExpositionFormat(body string) {
    if false == strings.Contains(body, "# HELP ") || false == strings.Contains(body, "# TYPE ") {
        fail(
            "%s: %s did not answer prometheus exposition (no # HELP / # TYPE lines): %s",
            metricsLabel,
            metricsRoute,
            exampleTruncate(body),
        )
    }

    pass("%s answered a prometheus exposition body (%d bytes)", metricsRoute, len(body))
}

func metricsRequestCount(body string, seriesName string, routeLabel string) (float64, bool) {
    return prometheusSeriesSum(body, seriesName, map[string]string{
        "http_route":                routeLabel,
        "http_request_method":       "GET",
        "http_response_status_code": "200",
    })
}

/* tolerates a backslash escape inside the value */
var prometheusLabelPattern = regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)="((?:[^"\\]|\\.)*)"`)

/* extra labels are ignored (the exporter adds otel_scope_*); found tells a missing series from one at zero */
func prometheusSeriesSum(body string, seriesName string, labelList map[string]string) (float64, bool) {
    total := 0.0
    found := false

    for _, line := range strings.Split(body, "\n") {
        trimmed := strings.TrimSpace(line)
        if "" == trimmed || true == strings.HasPrefix(trimmed, "#") {
            continue
        }

        name, labelBlock, value, parsed := splitPrometheusLine(trimmed)
        if false == parsed {
            continue
        }

        if seriesName != name {
            continue
        }

        if false == prometheusLabelsMatch(labelBlock, labelList) {
            continue
        }

        number, convertErr := strconv.ParseFloat(value, 64)
        if nil != convertErr {
            continue
        }

        total += number
        found = true
    }

    return total, found
}

/* the label block runs from the first { to the last }, since a label value may contain a brace */
func splitPrometheusLine(line string) (string, string, string, bool) {
    open := strings.Index(line, "{")
    if -1 == open {
        fields := strings.Fields(line)
        if 2 > len(fields) {
            return "", "", "", false
        }

        return fields[0], "", fields[1], true
    }

    closeIndex := strings.LastIndex(line, "}")
    if closeIndex < open {
        return "", "", "", false
    }

    fields := strings.Fields(strings.TrimSpace(line[closeIndex+1:]))
    if 0 == len(fields) {
        return "", "", "", false
    }

    return line[:open], line[open+1 : closeIndex], fields[0], true
}

func prometheusLabelsMatch(labelBlock string, labelList map[string]string) bool {
    present := map[string]string{}

    for _, match := range prometheusLabelPattern.FindAllStringSubmatch(labelBlock, -1) {
        present[match[1]] = match[2]
    }

    for name, expected := range labelList {
        if expected != present[name] {
            return false
        }
    }

    return true
}

func assertPrometheusScrapesTheExample(target supervisedExample) {
    prometheusUrl := os.Getenv("PROMETHEUS_URL")
    if "" == prometheusUrl {
        skip("%s: PROMETHEUS_URL is not set — the scrape half did NOT run, so nothing here proves a collector can read the endpoint", metricsLabel)

        return
    }

    client := &http.Client{Timeout: 5 * time.Second}
    query := strings.TrimRight(prometheusUrl, "/") + "/api/v1/query?query=" + url.QueryEscape(`up{job="`+target.prometheusJob+`"}`)

    deadline := time.Now().Add(metricsScrapeBudget)
    lastSeen := "no answer at all"

    for time.Now().Before(deadline) {
        response, responseErr := client.Get(query)
        if nil != responseErr {
            lastSeen = fmt.Sprintf("query failed: %v", responseErr)

            time.Sleep(time.Second)

            continue
        }

        body := make([]byte, 8192)
        read, _ := response.Body.Read(body)
        _ = response.Body.Close()

        answer := string(body[:read])
        lastSeen = exampleTruncate(answer)

        if true == strings.Contains(answer, `"job":"`+target.prometheusJob+`"`) && true == strings.Contains(answer, `"1"`) {
            pass("prometheus reports the %s target up under job %s (a real collector is scraping %s)", target.label, target.prometheusJob, metricsRoute)

            return
        }

        time.Sleep(time.Second)
    }

    fail(
        "%s: prometheus did not report up{job=\"%s\"} = 1 within %s — the last answer was: %s",
        metricsLabel,
        target.prometheusJob,
        metricsScrapeBudget,
        lastSeen,
    )
}
