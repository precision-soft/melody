package main

import (
    "io"
    "net/http"
    "strings"
    "time"
)

const exampleSupervisedReachableTimeout = 5 * time.Second

/* supervisedReachableContainer names the compose service a target answers from, for a failure to point at what is down */
func supervisedReachableContainer(target supervisedExample) string {
    if "v3" == target.label {
        return "dev"
    }

    return "dev-" + target.label
}

/* runSupervisedReachableCheck proves the harness reaches a supervised target before any family drives it: the health probe answers, the seeded editor signs in through the target's sign-in door and reads a route behind the firewall, and the sign-out ends the session the client still names */
func runSupervisedReachableCheck(target supervisedExample) {
    label := "supervised " + target.label

    response, responseErr := (&http.Client{Timeout: exampleSupervisedReachableTimeout}).Get(strings.TrimRight(target.baseUrl, "/") + exampleHealthRoute)
    if nil != responseErr {
        fail("%s: %s did not answer at %s — is the %s container up? %v", label, exampleHealthRoute, target.baseUrl, supervisedReachableContainer(target), responseErr)
    }
    _, _ = io.Copy(io.Discard, response.Body)
    _ = response.Body.Close()

    if http.StatusOK != response.StatusCode {
        fail("%s: %s answered %d, wanted 200", label, exampleHealthRoute, response.StatusCode)
    }
    pass("%s: %s answered 200 at %s", label, exampleHealthRoute, target.baseUrl)

    client := newExampleHttpClient()
    signInExampleHttpEditor(client, target, "")

    if status := requestExample(client, "GET", target.baseUrl, exampleUserRoute, "", "", ""); http.StatusOK != status {
        fail("%s: %s answered %d to the signed-in editor, wanted 200", label, exampleUserRoute, status)
    }
    pass("%s: the seeded editor signed in through %s and read %s", label, target.signInRoute(), exampleUserRoute)

    signOutMethod := "GET"
    if true == target.firewallDoors {
        signOutMethod = "POST"
    }

    request, requestErr := http.NewRequest(signOutMethod, strings.TrimRight(target.baseUrl, "/")+exampleLogoutRoute, nil)
    if nil != requestErr {
        fail("%s: build the sign-out request: %v", label, requestErr)
    }
    request.Header.Set("Accept", "text/html")

    signedOut, signedOutErr := client.Do(request)
    if nil != signedOutErr {
        fail("%s: sign out: %v", label, signedOutErr)
    }
    _, _ = io.Copy(io.Discard, signedOut.Body)
    _ = signedOut.Body.Close()

    if http.StatusFound != signedOut.StatusCode || "/" != signedOut.Header.Get("Location") {
        fail("%s: %s %s answered %d to %q, wanted 302 to /", label, signOutMethod, exampleLogoutRoute, signedOut.StatusCode, signedOut.Header.Get("Location"))
    }

    if status := requestExample(client, "GET", target.baseUrl, exampleUserRoute, "", "", ""); http.StatusUnauthorized != status {
        fail("%s: %s answered %d after the sign-out, wanted 401 — the session the client still names still authenticates", label, exampleUserRoute, status)
    }
    pass("%s: %s %s ended the session the client still names", label, signOutMethod, exampleLogoutRoute)
}

/* resetSupervisedExample restores the target's seed through its own example:db:reset, run by the target's command binary against the configuration the serving application reads, and empties its rate-limit counters, which an earlier run's sign-ins spent */
func resetSupervisedExample(target supervisedExample, redisAddress string) {
    _, elapsed := runExampleMintCommand(target, "supervised "+target.label+" reset", "example:db:reset", "--force")

    pass("supervised %s: example:db:reset --force restored the seed (%s)", target.label, elapsed.Round(time.Millisecond))

    if "" != redisAddress {
        resetExampleRateLimitCounters("supervised "+target.label+" reset", redisAddress, target.rateLimitPrefix())
    }
}
