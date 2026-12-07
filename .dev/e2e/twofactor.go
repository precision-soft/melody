package main

import (
    "bytes"
    "context"
    "encoding/json"
    "fmt"
    "net/http"
    "strings"
    "time"

    "github.com/precision-soft/melody/v3/security/totp"
)

const twoFactorLabel = "two-factor over http"

const (
    twoFactorEnrollRoute = "/twofactor/enroll"
    twoFactorVerifyRoute = "/twofactor/verify"

    /* twoFactorConfirmRoute turns a pending enrollment into the factor, on a target whose enrollment waits for a code */
    twoFactorConfirmRoute = "/twofactor/enroll/confirm"
)

/* target.table(exampleTwoFactorTableName) and twoFactorPrimaryKeyColumn name the demo enrollment table (.example/twofactor/store.go). The primary key is the USER IDENTIFIER, and the identifier is no longer the section's to choose: both routes take it from the authenticated token, so the row this section writes is the seeded editor's own and the same one on every run. That is only re-runnable because enrolling replaces an enrollment that is already there — until it did, this section had to mint a throwaway identifier per run, and the workaround was the shape of the defect. */
const (
    twoFactorPrimaryKeyColumn  = "user_identifier"
    twoFactorCodeHeader        = "X-2FA-Code"
    twoFactorRecoveryHeader    = "X-2FA-Recovery-Code"
    twoFactorExpiredPeriodBack = 5
)

/* twoFactorCollisionRetryCount is how many further periods the expired-code search may walk back when a candidate happens to render the same six digits as the current code. */
const twoFactorCollisionRetryCount = 5

type twoFactorEnrollPayload struct {
    UserIdentifier string   `json:"userIdentifier"`
    Secret         string   `json:"secret"`
    OtpauthUri     string   `json:"otpauthUri"`
    RecoveryCodes  []string `json:"recoveryCodes"`
}

/* runTwoFactorCheck enrolls the signed-in editor, verifies a code its own authenticator-app stand-in produced (totp:code), and then attacks the verification four ways. The replay pair is the interesting one: an accepted TOTP code stays arithmetically valid for its whole window, so the only thing stopping a captured code from being reused inside that window is the replay guard — and the SECOND replay proves the guard keys on the NORMALIZED code, which is what makes "409 643" fail to buy a second use of a code already spent as "409643".

   Two arms guard the door rather than the codes. The anonymous one is the reason the route is not public any more: unauthenticated, the enrollment door handed out a secret for any identifier the caller named, the administrator's included. The re-enrollment one is what makes an account whose authenticator is lost recoverable, behind a current factor: a session alone is refused with the challenge, a code of the stored secret replaces it — and the cleanup at the end is what lets this section run twice against the same seeded identifier.

   The section signs in, so it goes through the throttled login door: the budget the EXAMPLE OVER HTTP section deliberately exhausts is reset first. Once the editor is enrolled, the login door itself asks for the second factor (assertTwoFactorSignIn). */
func runTwoFactorCheck(target supervisedExample, redisAddress string) {
    baseUrl := target.baseUrl

    resetExampleRateLimitCounters(twoFactorLabel, redisAddress, target.rateLimitPrefix())

    assertTwoFactorAnonymousEnrollmentRefused(baseUrl)

    client := newSignedInLiveExampleClient(target, exampleHttpEditorUsername, exampleHttpEditorPassword)

    first := assertTwoFactorEnrollment(target, client)

    /* os.Exit runs no deferred function, and an editor left enrolled answers every later sign-in of this run and of the next one with the second-factor challenge */
    removeEnrollmentOnFailure := pushFailureCleanup(func() {
        cleanUpTwoFactorEnrollment(target, first.UserIdentifier)
    })
    defer removeEnrollmentOnFailure()

    enrollment := assertTwoFactorReEnrollmentReplacesTheSecret(target, client, first)

    user := enrollment.UserIdentifier

    assertTwoFactorNeverEnrolledFailsClosed(target)
    assertTwoFactorExpiredCodeRefused(client, enrollment.Secret)

    code := assertTwoFactorCodeAccepted(target, client, enrollment.Secret)

    assertTwoFactorVerifyRefused(client, code, "the same code replayed verbatim")
    assertTwoFactorVerifyRefused(client, twoFactorSpacedCode(code), "the same code replayed with whitespace inserted")

    assertTwoFactorRecoveryCodeRedeemsOnce(target, client, user, enrollment.RecoveryCodes[0])

    assertTwoFactorSignIn(target, redisAddress, enrollment, code)

    cleanUpTwoFactorEnrollment(target, user)
}

/* assertTwoFactorRecoveryCodeRedeemsOnce spends one of the recovery codes the enrollment handed out: it verifies once and is refused the second time. The codes are stored encrypted, so the out-of-band half reads the stored column as opaque bytes: the redemption must rewrite it, since the spent code leaves the set, and the refused second use must leave it as the first use left it. A 401 on the second use with the column unchanged by the first would be a code that was never redeemed at all. */
func assertTwoFactorRecoveryCodeRedeemsOnce(target supervisedExample, client *liveExampleClient, user string, recoveryCode string) {
    before := readTwoFactorRecoveryColumn(target, user)

    first := twoFactorRecover(client, recoveryCode)
    requireLiveExampleStatus(twoFactorLabel, twoFactorVerifyRoute+" with an unused recovery code", first, http.StatusOK)

    redeemed := struct {
        Factor   string `json:"factor"`
        Redeemed bool   `json:"redeemed"`
    }{}
    decodeLiveExamplePayload(twoFactorLabel, first, &redeemed)

    if "recovery" != redeemed.Factor || false == redeemed.Redeemed {
        fail("%s: the recovery code verified as factor %q redeemed=%v, wanted recovery redeemed=true", twoFactorLabel, redeemed.Factor, redeemed.Redeemed)
    }

    afterFirst := readTwoFactorRecoveryColumn(target, user)

    second := twoFactorRecover(client, recoveryCode)
    if http.StatusUnauthorized != second.statusCode {
        fail("%s: the recovery code spent once answered %d the second time, wanted 401", twoFactorLabel, second.statusCode)
    }

    afterSecond := readTwoFactorRecoveryColumn(target, user)

    if nil == before {
        fmt.Printf("NOTE  %s: MYSQL_DSN is not set, so the stored recovery codes were NOT re-read out of band\n", twoFactorLabel)
        pass("an unused recovery code verified once and was refused 401 the second time")

        return
    }

    if true == bytes.Equal(before, afterFirst) {
        fail("%s: the stored recovery codes of %q are unchanged by the redemption, so the spent code was not removed from the set", twoFactorLabel, user)
    }
    if false == bytes.Equal(afterFirst, afterSecond) {
        fail("%s: the refused second use of the recovery code rewrote the stored recovery codes of %q", twoFactorLabel, user)
    }

    pass("an unused recovery code verified once and was refused 401 the second time; out of band the redemption rewrote the stored set and the refusal left it untouched")
}

func twoFactorRecover(client *liveExampleClient, recoveryCode string) liveExampleResponse {
    return client.call(twoFactorLabel, liveExampleRequest{
        method:     "POST",
        path:       twoFactorVerifyRoute,
        headerList: map[string]string{twoFactorRecoveryHeader: recoveryCode},
    })
}

/* readTwoFactorRecoveryColumn reads the stored, encrypted recovery codes of one enrollment through the harness's own connection; nil when MYSQL_DSN is not set. */
func readTwoFactorRecoveryColumn(target supervisedExample, user string) []byte {
    dsn := target.mysqlDsn()
    if "" == dsn {
        return nil
    }

    database := openMysql(twoFactorLabel, dsn)
    defer func() {
        _ = database.Close()
    }()

    stored := []byte{}
    query := fmt.Sprintf("SELECT recovery_codes FROM %s WHERE %s = ?", target.table(exampleTwoFactorTableName), twoFactorPrimaryKeyColumn)
    if scanErr := database.QueryRowContext(context.Background(), query, user).Scan(&stored); nil != scanErr {
        fail("%s: read the stored recovery codes of %q out of band: %v", twoFactorLabel, user, scanErr)
    }

    return stored
}

/* assertTwoFactorAnonymousEnrollmentRefused is the door's own guard, not the codes'. While the route was public and the identifier came from a query parameter, this request answered 200 and bound a second factor the caller held to whatever identifier it named — and the account was then stuck with it, because a second enrollment collided with the row. Both halves are the same repair, so both are asserted here. */
func assertTwoFactorAnonymousEnrollmentRefused(baseUrl string) {
    anonymous := newLiveExampleClient(baseUrl)

    for _, path := range []string{twoFactorEnrollRoute, twoFactorEnrollRoute + "?user=" + exampleHttpAdminUsername} {
        response := anonymous.call(twoFactorLabel, liveExampleRequest{method: "POST", path: path})

        if http.StatusUnauthorized != response.statusCode {
            fail(
                "%s: an unauthenticated POST %s answered %d, wanted 401 — the enrollment door hands back the secret that satisfies the factor, so an anonymous caller must not reach it: %s",
                twoFactorLabel,
                path,
                response.statusCode,
                exampleTruncate(response.bodyText()),
            )
        }
    }

    pass("the enrollment door refuses an unauthenticated caller, with and without a named identifier")
}

/* assertTwoFactorReEnrollmentReplacesTheSecret proves the door an account needs when its authenticator is lost, and its guard. Enrolling again REPLACES the factor, so it asks for a current one: a session alone is answered 401 with the challenge, since a stolen session must not become the thief's second factor; with a code the stored secret produces, it answers a NEW secret for the SAME identifier. A plain insert once answered an opaque 500 here and left the account bound to its first secret for good. */
func assertTwoFactorReEnrollmentReplacesTheSecret(target supervisedExample, client *liveExampleClient, previous twoFactorEnrollPayload) twoFactorEnrollPayload {
    refused := client.call(twoFactorLabel, twoFactorEnrollRequest(client.password, nil))
    if http.StatusUnauthorized != refused.statusCode || false == strings.Contains(string(refused.body), `"factor":"totp"`) {
        fail(
            "%s: enrolling again on the session alone answered %d, wanted 401 with the totp challenge — a replacement must ask for a current factor: %s",
            twoFactorLabel,
            refused.statusCode,
            string(refused.body),
        )
    }

    pass("enrolling again without a current factor was refused with the challenge (401)")

    output, elapsed := mintSupervisedTotpCode(target, twoFactorLabel, previous.Secret)
    code := exampleMintedTotpCode(twoFactorLabel, output)

    response := client.call(twoFactorLabel, twoFactorEnrollRequest(client.password, map[string]string{twoFactorCodeHeader: code}))
    if http.StatusOK != response.statusCode {
        fail(
            "%s: enrolling again with a code of the stored secret answered %d, wanted 200%s: %s",
            twoFactorLabel,
            response.statusCode,
            exampleMintDelayDiagnostic(elapsed),
            string(response.body),
        )
    }

    enrollment := twoFactorEnrollPayload{}
    decodeLiveExamplePayload(twoFactorLabel, response, &enrollment)

    if previous.UserIdentifier != enrollment.UserIdentifier {
        fail(
            "%s: the second enrollment answered identifier %q, wanted the caller's own %q",
            twoFactorLabel,
            enrollment.UserIdentifier,
            previous.UserIdentifier,
        )
    }

    if "" == enrollment.Secret || previous.Secret == enrollment.Secret {
        fail("%s: enrolling again answered the SAME or an empty secret, so a lost authenticator still satisfies the factor", twoFactorLabel)
    }

    confirmSupervisedTwoFactor(target, twoFactorLabel, client, enrollment.Secret)

    pass("enrolling again with a current code replaced the secret for %q", enrollment.UserIdentifier)

    return enrollment
}

func assertTwoFactorEnrollment(target supervisedExample, client *liveExampleClient) twoFactorEnrollPayload {
    payload := enrollSupervisedTwoFactor(target, twoFactorLabel, client)

    if "" == payload.UserIdentifier {
        fail("%s: the enrollment echoed no identifier, so it did not read one from the token", twoFactorLabel)
    }
    if "" == payload.Secret {
        fail("%s: the enrollment returned an empty secret, so nothing below can produce a code", twoFactorLabel)
    }
    if 0 == len(payload.RecoveryCodes) {
        fail("%s: the enrollment returned no recovery codes", twoFactorLabel)
    }

    pass("enrolled the signed-in caller %q with a secret and %d recovery codes", payload.UserIdentifier, len(payload.RecoveryCodes))

    return payload
}

func assertTwoFactorCodeAccepted(target supervisedExample, client *liveExampleClient, secret string) string {
    output, elapsed := mintSupervisedTotpCode(target, twoFactorLabel, secret)
    code := exampleMintedTotpCode(twoFactorLabel, output)

    response := twoFactorVerify(client, code)

    if http.StatusUnauthorized == response.statusCode {
        fail(
            "%s: the code the application's own totp:code command produced was refused with 401%s",
            twoFactorLabel,
            exampleMintDelayDiagnostic(elapsed),
        )
    }
    requireLiveExampleStatus(twoFactorLabel, twoFactorVerifyRoute+" with a fresh code", response, http.StatusOK)

    verified := struct {
        Factor   string `json:"factor"`
        Verified bool   `json:"verified"`
    }{}
    decodeLiveExamplePayload(twoFactorLabel, response, &verified)

    if "totp" != verified.Factor {
        fail("%s: the verification reports factor %q, wanted totp", twoFactorLabel, verified.Factor)
    }
    if false == verified.Verified {
        fail("%s: the verification answered 200 with verified=false", twoFactorLabel)
    }

    pass("the code totp:code produced for the stored secret was accepted (factor=%s)", verified.Factor)

    return code
}

func assertTwoFactorVerifyRefused(client *liveExampleClient, code string, what string) {
    response := twoFactorVerify(client, code)

    if http.StatusUnauthorized != response.statusCode {
        fail(
            "%s: %s was answered %d, wanted 401 — a captured code buys a second use for the rest of its window: %s",
            twoFactorLabel,
            what,
            response.statusCode,
            exampleTruncate(response.bodyText()),
        )
    }

    pass("%s was refused with 401", what)
}

/* assertTwoFactorExpiredCodeRefused generates a code for a timestamp several periods in the past. The command has no --at flag, so this is computed in-process through the same totp package the application verifies with, which is what keeps the two from drifting apart on a config change. The generated code is checked against the current one first: on the roughly one-in-a-million chance that they collide, the section would otherwise assert that a VALID code is refused. */
func assertTwoFactorExpiredCodeRefused(client *liveExampleClient, secret string) {
    expired, _, periodsBack, computeErr := twoFactorExpiredCodeAt(secret, time.Now())
    if nil != computeErr {
        fail("%s: compute an expired code: %v", twoFactorLabel, computeErr)
    }

    response := twoFactorVerify(client, expired)
    if http.StatusUnauthorized != response.statusCode {
        fail(
            "%s: a code from %d periods ago was answered %d, wanted 401 — the verification window is unbounded, so any code ever issued stays usable",
            twoFactorLabel,
            periodsBack,
            response.statusCode,
        )
    }

    pass("a code generated %d periods in the past was refused with 401 (the window is bounded)", periodsBack)
}

/* twoFactorExpiredCodeAt returns a code that sits outside the verification window at the reference instant, the code that IS current there, and how many periods back it had to reach.

   Two details make it worth its own function. The period comes from the totp package's own resolved config, so the "N periods back" distance can never drift from the window Verify honours. And the candidate is compared against the CURRENT code: a six-digit code repeats about once in a million periods, and on that collision the section would be asserting that a perfectly valid code must be refused — a red run with no defect behind it. The search walks further back until the two differ, and reports a failure rather than returning a colliding code. */
func twoFactorExpiredCodeAt(secret string, reference time.Time) (string, string, int, error) {
    resolved := totp.Config{}.Resolve()
    step := time.Duration(resolved.Period) * time.Second

    current, currentErr := totp.GenerateCodeAt(secret, reference, totp.Config{})
    if nil != currentErr {
        return "", "", 0, currentErr
    }

    for periodsBack := twoFactorExpiredPeriodBack; periodsBack <= twoFactorExpiredPeriodBack+twoFactorCollisionRetryCount; periodsBack++ {
        candidate, candidateErr := totp.GenerateCodeAt(secret, reference.Add(-time.Duration(periodsBack)*step), totp.Config{})
        if nil != candidateErr {
            return "", current, 0, candidateErr
        }

        if candidate != current {
            return candidate, current, periodsBack, nil
        }
    }

    return "", current, 0, fmt.Errorf(
        "every candidate code from %d to %d periods back equals the current one",
        twoFactorExpiredPeriodBack,
        twoFactorExpiredPeriodBack+twoFactorCollisionRetryCount,
    )
}

/* assertTwoFactorNeverEnrolledFailsClosed signs in as a DIFFERENT seeded account, one this section never enrolls, because the identifier is now the token's rather than the request's: an un-enrolled caller is a second session, not a second query parameter. The failure it guards against is fail-OPEN: a lookup that reported "no enrollment" and treated the absent second factor as satisfied would answer 200 and hand every un-enrolled account a free pass through the second factor. */
func assertTwoFactorNeverEnrolledFailsClosed(target supervisedExample) {
    unenrolled := newSignedInLiveExampleClient(target, exampleHttpUserUsername, exampleHttpUserPassword)
    user := exampleHttpUserUsername

    response := twoFactorVerify(unenrolled, "123456")
    if http.StatusUnauthorized != response.statusCode {
        fail(
            "%s: verifying a code for the never-enrolled user %q answered %d, wanted 401 — an account with no second factor must not pass the second-factor check: %s",
            twoFactorLabel,
            user,
            response.statusCode,
            exampleTruncate(response.bodyText()),
        )
    }

    pass("a user that was never enrolled failed closed with 401")
}

func twoFactorVerify(client *liveExampleClient, code string) liveExampleResponse {
    return client.call(twoFactorLabel, liveExampleRequest{
        method:     "POST",
        path:       twoFactorVerifyRoute,
        headerList: map[string]string{twoFactorCodeHeader: code},
    })
}

/* twoFactorSpacedCode splits a six-digit code the way an authenticator app displays it. Verification normalizes before comparing, so this is the SAME code — which is precisely why the replay guard has to key on the normalized form. */
func twoFactorSpacedCode(code string) string {
    if 6 != len(code) {
        return code
    }

    return code[:3] + " " + code[3:]
}

/* cleanUpTwoFactorEnrollment deletes the row the section created. The identifier is the seeded editor's own, so the row is one and the same on every run and a leftover would not accumulate — but it would leave a seeded account carrying a second factor nobody asked for, which is state this section owes back (the enrollment is what the section wrote, and giving shared state back is the rule). When MYSQL_DSN is cleared the row is announced rather than left silent: a reader who later finds unexplained rows in the demo table must be able to trace them to this section. */
func cleanUpTwoFactorEnrollment(target supervisedExample, user string) {
    dsn := target.mysqlDsn()
    if "" == dsn {
        fmt.Printf(
            "NOTE  %s: MYSQL_DSN is not set, so the enrollment row %s=%q was LEFT BEHIND in %s\n",
            twoFactorLabel,
            twoFactorPrimaryKeyColumn,
            user,
            target.table(exampleTwoFactorTableName),
        )

        return
    }

    database := openMysql(twoFactorLabel, dsn)
    defer func() {
        _ = database.Close()
    }()

    query := fmt.Sprintf("DELETE FROM %s WHERE %s = ?", target.table(exampleTwoFactorTableName), twoFactorPrimaryKeyColumn)

    if _, deleteErr := database.ExecContext(context.Background(), query, user); nil != deleteErr {
        fail("%s: delete the enrollment row for %q: %v", twoFactorLabel, user, deleteErr)
    }

    pass("removed the enrollment row for %q from %s", user, target.table(exampleTwoFactorTableName))
}

/* enrollSupervisedTwoFactor enrolls the signed-in account and, on a target whose enrollment stays pending until a code computed from its secret confirms it, confirms it, so the enrollment answered is the account's factor either way */
func enrollSupervisedTwoFactor(target supervisedExample, label string, client *liveExampleClient) twoFactorEnrollPayload {
    if 4 <= target.major {
        for _, password := range []string{"", client.password + "-wrong"} {
            refused := client.call(label, twoFactorEnrollRequest(password, nil))
            if http.StatusUnauthorized != refused.statusCode || false == strings.Contains(string(refused.body), `"factor":"password"`) {
                fail("%s: an enrollment without the right current password answered %d, wanted 401 with the password challenge: %s", label, refused.statusCode, exampleTruncate(refused.bodyText()))
            }
        }
        pass("an enrollment without the current password, or with a wrong one, is refused with the password challenge (401)")
    }

    response := client.call(label, twoFactorEnrollRequest(client.password, nil))
    requireLiveExampleStatus(label, twoFactorEnrollRoute, response, http.StatusOK)

    enrollment := twoFactorEnrollPayload{}
    decodeLiveExamplePayload(label, response, &enrollment)

    confirmSupervisedTwoFactor(target, label, client, enrollment.Secret)

    return enrollment
}

/* confirmSupervisedTwoFactor turns the pending set-up of the secret into the account's factor, on a target whose enrollment waits for a code; elsewhere the enrollment is the factor already */
func confirmSupervisedTwoFactor(target supervisedExample, label string, client *liveExampleClient, secret string) {
    if false == target.twoFactorConfirm || "" == secret {
        return
    }

    /* the confirmation spends the previous period's code, inside the skew the verification admits, so the current one stays unspent for a section that verifies right after */
    code, codeErr := totp.GenerateCodeAt(secret, time.Now().Add(-time.Duration(totp.Config{}.Resolve().Period)*time.Second), totp.Config{})
    if nil != codeErr {
        fail("%s: compute the confirmation code: %v", label, codeErr)
    }

    confirmed := client.call(label, liveExampleRequest{method: "POST", path: twoFactorConfirmRoute, headerList: map[string]string{twoFactorCodeHeader: code}})
    requireLiveExampleStatus(label, twoFactorConfirmRoute, confirmed, http.StatusOK)
}

/* mintSupervisedTotpCode runs the target's totp:code over the secret, on standard input where the target reads it there and never from an argument */
func mintSupervisedTotpCode(target supervisedExample, label string, secret string) (string, time.Duration) {
    if false == target.totpSecretOnStdin {
        return runExampleMintCommand(target, label, "totp:code", "--secret", secret)
    }

    startedAt := time.Now()
    output := runExampleMintCommandWithInput(target, label, secret, "totp:code")

    return output, time.Since(startedAt)
}

func twoFactorEnrollRequest(password string, headerList map[string]string) liveExampleRequest {
    body, _ := json.Marshal(map[string]string{"currentPassword": password})

    return liveExampleRequest{method: "POST", path: twoFactorEnrollRoute, contentType: "application/json", headerList: headerList, body: body}
}
