package twofactor

import (
    "context"
    "encoding/json"
    "errors"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    "regexp"
    "strings"
    "testing"
    "time"

    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    examplesecurity "github.com/precision-soft/melody/v4/.example/security"
    store2fa "github.com/precision-soft/melody/v4/.example/twofactor"
    "github.com/precision-soft/melody/v4/bound"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
    "github.com/precision-soft/melody/v4/security/totp"
)

func TestEnrollHandlerRefusesACallerWithoutAToken(t *testing.T) {
    request, runtimeInstance := twoFactorRequest(t, "/twofactor/enroll?user=admin")

    response, handlerErr := EnrollHandler(nil, nil, nil, fixturePasswordCheck)(runtimeInstance, httptest.NewRecorder(), request)
    assertTwoFactorUnauthorized(t, "the enrollment door", response, handlerErr)
}

func TestVerifyHandlerRefusesACallerWithoutAToken(t *testing.T) {
    request, runtimeInstance := twoFactorRequest(t, "/twofactor/verify?user=admin")

    response, handlerErr := VerifyHandler(nil, nil, nil)(runtimeInstance, httptest.NewRecorder(), request)
    assertTwoFactorUnauthorized(t, "the verification door", response, handlerErr)
}

func assertTwoFactorUnauthorized(t *testing.T, door string, response melodyhttpcontract.Response, handlerErr error) {
    t.Helper()

    if nil != handlerErr {
        t.Fatalf("expected %s to answer the refusal itself, got %v", door, handlerErr)
    }

    if nil == response {
        t.Fatalf("expected %s to refuse a caller with no token", door)
    }

    if nethttp.StatusUnauthorized != response.StatusCode() {
        t.Fatalf("expected %s to refuse with 401, got %d", door, response.StatusCode())
    }
}

func TestEnrollHandlerWritesTheTokensRowWhateverTheRequestNames(t *testing.T) {
    store, connector := enrolledStore(t, "", "")
    request, runtimeInstance := authenticatedTwoFactorRequest(t, "/twofactor/enroll?user=admin", "alice", nil)

    response, handlerErr := EnrollHandler(fixedStore(store), nil, nil, fixturePasswordCheck)(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected the enrollment to answer 200, got %v, %v", response, handlerErr)
    }

    statements := connector.recorded()
    insertList := insertStatements(statements)
    if 1 != len(insertList) {
        t.Fatalf("expected the enrollment to write one row, got %q", statements)
    }

    for _, statement := range statements {
        if true == isExpiredSetUpPurge(statement) && false == strings.Contains(statement, "'admin'") {
            continue
        }

        if false == strings.Contains(statement, "'alice'") || true == strings.Contains(statement, "'admin'") {
            t.Fatalf("expected the enrollment to read and write the token's row and never the one the request named, got %q", statement)
        }
    }

    body, readErr := io.ReadAll(response.BodyReader())
    if nil != readErr {
        t.Fatalf("reading the enrollment's answer failed: %v", readErr)
    }

    var envelope struct {
        Payload struct {
            UserIdentifier string `json:"userIdentifier"`
        } `json:"payload"`
    }
    if decodeErr := json.Unmarshal(body, &envelope); nil != decodeErr || "alice" != envelope.Payload.UserIdentifier {
        t.Fatalf("expected the enrollment to answer for the token's account, got %s (%v)", body, decodeErr)
    }
}

func TestVerifyHandlerChecksTheTokensEnrollmentWhateverTheRequestNames(t *testing.T) {
    secret, secretErr := totp.GenerateSecret()
    if nil != secretErr {
        t.Fatalf("generating the fixture secret failed: %v", secretErr)
    }

    code, codeErr := totp.GenerateCodeAt(secret, time.Now(), totp.Options{})
    if nil != codeErr {
        t.Fatalf("generating the fixture code failed: %v", codeErr)
    }

    store, connector := enrolledStore(t, "alice", secret)
    request, runtimeInstance := authenticatedTwoFactorRequest(
        t,
        "/twofactor/verify?user=admin",
        "alice",
        map[string]string{melodysecurity.DefaultTotpCodeHeaderName: code},
    )

    response, handlerErr := VerifyHandler(fixedStore(store), nil, nil)(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected the token's own code to verify with 200, got %v, %v, reads %q", response, handlerErr, connector.recorded())
    }

    for _, statement := range connector.recorded() {
        if true == strings.Contains(statement, "'admin'") {
            t.Fatalf("expected the verification never to read the account the request named, got %q", statement)
        }
    }
}

func TestVerifyHandlerRefusesARecoveryCodeBeforeItIsRead(t *testing.T) {
    store, connector := enrolledStore(t, "alice", "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP")
    request, runtimeInstance := authenticatedTwoFactorRequest(
        t,
        "/twofactor/verify",
        "alice",
        map[string]string{melodysecurity.DefaultTotpRecoveryHeaderName: "recovery-one"},
    )

    response, handlerErr := VerifyHandler(fixedStore(store), nil, nil)(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusBadRequest != response.StatusCode() {
        t.Fatalf("expected the recovery code refused 400 at the verification door, got %v, %v", response, handlerErr)
    }

    if statements := connector.recorded(); 0 != len(statements) {
        t.Fatalf("expected the recovery code neither read nor redeemed, got %q", statements)
    }
}

func healingStore(store *store2fa.Store, refusal error) (store2fa.StoreSource, *int) {
    calls := 0

    return func(runtimeInstance melodycontainercontract.Runtime) (*store2fa.Store, error) {
        calls = calls + 1
        if 1 == calls {
            return nil, refusal
        }

        return store, nil
    }, &calls
}

func TestEnrollHandlerAnswersAStoreRefusalWith503AndEnrollsOnceItHeals(t *testing.T) {
    store, connector := enrolledStore(t, "", "")
    storeSource, calls := healingStore(store, errors.New("the catalogue database refused the migration"))
    handler := EnrollHandler(storeSource, nil, nil, fixturePasswordCheck)

    request, runtimeInstance := authenticatedTwoFactorRequest(t, "/twofactor/enroll", "alice", nil)
    response, handlerErr := handler(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusServiceUnavailable != response.StatusCode() {
        t.Fatalf("expected a refused store to answer 503, got %v, %v", response, handlerErr)
    }

    if 0 != len(connector.recorded()) {
        t.Fatalf("expected no statement while the store is refused, got %q", connector.recorded())
    }

    request, runtimeInstance = authenticatedTwoFactorRequest(t, "/twofactor/enroll", "alice", nil)
    response, handlerErr = handler(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected the next request to enroll once the store resolves, got %v, %v", response, handlerErr)
    }

    if 2 != *calls || 1 != len(insertStatements(connector.recorded())) {
        t.Fatalf("expected the store asked once per request and one row written, got %d asks and %q", *calls, connector.recorded())
    }
}

func TestVerifyHandlerAnswersAStoreRefusalWith503AndVerifiesOnceItHeals(t *testing.T) {
    secret, secretErr := totp.GenerateSecret()
    if nil != secretErr {
        t.Fatalf("generating the fixture secret failed: %v", secretErr)
    }

    code, codeErr := totp.GenerateCodeAt(secret, time.Now(), totp.Options{})
    if nil != codeErr {
        t.Fatalf("generating the fixture code failed: %v", codeErr)
    }

    store, _ := enrolledStore(t, "alice", secret)
    storeSource, _ := healingStore(store, errors.New("the catalogue database refused the migration"))
    handler := VerifyHandler(storeSource, nil, nil)

    headers := map[string]string{melodysecurity.DefaultTotpCodeHeaderName: code}

    request, runtimeInstance := authenticatedTwoFactorRequest(t, "/twofactor/verify", "alice", headers)
    response, handlerErr := handler(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusServiceUnavailable != response.StatusCode() {
        t.Fatalf("expected a refused store to answer 503, got %v, %v", response, handlerErr)
    }

    request, runtimeInstance = authenticatedTwoFactorRequest(t, "/twofactor/verify", "alice", headers)
    response, handlerErr = handler(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected the next request to verify once the store resolves, got %v, %v", response, handlerErr)
    }
}

func TestVerifyHandlerRefusesACodeTheSignInAlreadyBurnedInTheSharedGuard(t *testing.T) {
    secret, secretErr := totp.GenerateSecret()
    if nil != secretErr {
        t.Fatalf("generating the fixture secret failed: %v", secretErr)
    }

    code, codeErr := totp.GenerateCodeAt(secret, time.Now(), totp.Options{})
    if nil != codeErr {
        t.Fatalf("generating the fixture code failed: %v", codeErr)
    }

    store, _ := enrolledStore(t, "alice", secret)
    request, runtimeInstance := authenticatedTwoFactorRequest(
        t,
        "/twofactor/verify",
        "alice",
        map[string]string{melodysecurity.DefaultTotpCodeHeaderName: code},
    )

    sharedGuard := melodysecurity.NewInMemoryNonceGuard(melodysecurity.InMemoryNonceGuardConfig{})
    if seen, rememberErr := sharedGuard.Remember(runtimeInstance, "2fa:alice:"+totp.NormalizeCode(code), bound.Of(time.Minute)); nil != rememberErr || true == seen {
        t.Fatalf("burning the code as the sign-in does failed: %v %v", seen, rememberErr)
    }

    response, handlerErr := VerifyHandler(fixedStore(store), sharedGuard, nil)(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusUnauthorized != response.StatusCode() {
        t.Fatalf("expected a code the shared guard holds refused with 401, got %v, %v", response, handlerErr)
    }
}

func TestEnrollHandlerRefusesToReplaceAnEnrollmentWithoutACurrentFactor(t *testing.T) {
    secret, secretErr := totp.GenerateSecret()
    if nil != secretErr {
        t.Fatalf("generating the fixture secret failed: %v", secretErr)
    }

    for _, headers := range []map[string]string{
        nil,
        {melodysecurity.DefaultTotpCodeHeaderName: "000000"},
        {melodysecurity.DefaultTotpRecoveryHeaderName: "not-a-recovery-code"},
    } {
        store, connector := enrolledStore(t, "alice", secret)
        request, runtimeInstance := authenticatedTwoFactorRequest(t, "/twofactor/enroll", "alice", headers)

        response, handlerErr := EnrollHandler(fixedStore(store), nil, nil, fixturePasswordCheck)(runtimeInstance, httptest.NewRecorder(), request)
        if nil != handlerErr || nil == response || nethttp.StatusUnauthorized != response.StatusCode() {
            t.Fatalf("%v: expected a replacement without a current factor refused with 401, got %v, %v", headers, response, handlerErr)
        }

        if 0 != len(insertStatements(connector.recorded())) {
            t.Fatalf("%v: expected the stored secret left unwritten, got %q", headers, connector.recorded())
        }

        if nil == headers {
            body, _ := io.ReadAll(response.BodyReader())
            if false == strings.Contains(string(body), `"factor":"totp"`) || false == strings.Contains(string(body), "second factor required") {
                t.Fatalf("expected the challenge naming the factor, got %s", body)
            }
        }
    }
}

func TestEnrollHandlerReplacesWithACurrentCodeAndBurnsItAcrossTheDoors(t *testing.T) {
    secret, secretErr := totp.GenerateSecret()
    if nil != secretErr {
        t.Fatalf("generating the fixture secret failed: %v", secretErr)
    }

    code, codeErr := totp.GenerateCodeAt(secret, time.Now(), totp.Options{})
    if nil != codeErr {
        t.Fatalf("generating the fixture code failed: %v", codeErr)
    }

    sharedGuard := melodysecurity.NewInMemoryNonceGuard(melodysecurity.InMemoryNonceGuardConfig{})
    headers := map[string]string{melodysecurity.DefaultTotpCodeHeaderName: code}

    store, connector := enrolledStore(t, "alice", secret)
    request, runtimeInstance := authenticatedTwoFactorRequest(t, "/twofactor/enroll", "alice", headers)
    response, handlerErr := EnrollHandler(fixedStore(store), sharedGuard, nil, fixturePasswordCheck)(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected a current code to replace the enrollment with 200, got %v, %v", response, handlerErr)
    }

    if 1 != len(insertStatements(connector.recorded())) {
        t.Fatalf("expected the enrollment rewritten once, got %q", connector.recorded())
    }

    request, runtimeInstance = authenticatedTwoFactorRequest(t, "/twofactor/verify", "alice", headers)
    response, handlerErr = VerifyHandler(fixedStore(store), sharedGuard, nil)(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusUnauthorized != response.StatusCode() {
        t.Fatalf("expected the code the replacement spent refused at the verification door, got %v, %v", response, handlerErr)
    }
}

func TestEnrollHandlerReplacesWithARecoveryCodeRedeemedFirst(t *testing.T) {
    store, connector := enrolledStore(t, "alice", "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP")
    request, runtimeInstance := authenticatedTwoFactorRequest(t, "/twofactor/enroll", "alice", map[string]string{melodysecurity.DefaultTotpRecoveryHeaderName: "recovery-one"})

    response, handlerErr := EnrollHandler(fixedStore(store), nil, nil, fixturePasswordCheck)(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected a recovery code to replace the enrollment with 200, got %v, %v, statements %q", response, handlerErr, connector.recorded())
    }

    statements := connector.recorded()
    redeemedAt, insertedAt := -1, -1
    for position, statement := range statements {
        if -1 == redeemedAt && true == strings.HasPrefix(statement, "UPDATE ") {
            redeemedAt = position
        }

        if true == strings.HasPrefix(statement, "INSERT INTO ") {
            insertedAt = position
        }
    }

    if -1 == redeemedAt || redeemedAt > insertedAt {
        t.Fatalf("expected the recovery code redeemed before the enrollment was rewritten, got %q", statements)
    }
}

func TestEnrollHandler_ARefusedReplacementLeavesTheRecoveryCodeUnspent(t *testing.T) {
    store, connector := enrolledStore(t, "alice", "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP")
    connector.insertErr = errors.New("the pending enrollment could not be written")
    request, runtimeInstance := authenticatedTwoFactorRequest(t, "/twofactor/enroll", "alice", map[string]string{melodysecurity.DefaultTotpRecoveryHeaderName: "recovery-one"})

    response, handlerErr := EnrollHandler(fixedStore(store), nil, nil, fixturePasswordCheck)(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusInternalServerError != response.StatusCode() {
        t.Fatalf("expected a refused write answered 500, got %v, %v", response, handlerErr)
    }

    connector.mutex.Lock()
    commits, rollbacks := connector.commits, connector.rollbacks
    connector.mutex.Unlock()
    if 0 != commits || 1 != rollbacks {
        t.Fatalf("expected the redemption rolled back with the refused write, got %d commits and %d rollbacks, statements %q", commits, rollbacks, connector.recorded())
    }
}

func TestEnrollHandler_RefundsTheRecoveryCodesBudgetUnitWhenTheReplacementWriteFails(t *testing.T) {
    store, connector := enrolledStore(t, "alice", "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP")
    connector.insertErr = errors.New("the pending enrollment could not be written")
    budget := &countingFactorBudget{allowance: 5}
    request, runtimeInstance := authenticatedTwoFactorRequest(t, "/twofactor/enroll", "alice", map[string]string{melodysecurity.DefaultTotpRecoveryHeaderName: "recovery-one"})

    response, handlerErr := EnrollHandler(fixedStore(store), nil, budget, fixturePasswordCheck)(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusInternalServerError != response.StatusCode() {
        t.Fatalf("expected a refused write answered 500, got %v, %v", response, handlerErr)
    }

    if 1 != budget.refunds || 1 != budget.spent {
        t.Fatalf("expected the recovery code's unit refunded and the password's kept, got %d refunds and %d spent", budget.refunds, budget.spent)
    }
}

func TestEnrollHandler_RefundsTheBudgetUnitWhenThePasswordCheckFails(t *testing.T) {
    store, _ := enrolledStore(t, "", "")
    budget := &countingFactorBudget{allowance: 5}
    failingCheck := func(melodycontainercontract.Runtime, string, string) (bool, error) {
        return false, errors.New("the directory is unreachable")
    }

    request, runtimeInstance := authenticatedTwoFactorRequest(t, "/twofactor/enroll", "alice", nil)
    response, handlerErr := EnrollHandler(fixedStore(store), nil, budget, failingCheck)(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusInternalServerError != response.StatusCode() {
        t.Fatalf("expected a failed password check answered 500, got %v, %v", response, handlerErr)
    }

    if 1 != budget.refunds || 0 != budget.spent {
        t.Fatalf("expected the unit refunded, got %d refunds and %d spent", budget.refunds, budget.spent)
    }
}

type recordingNonceGuard struct {
    ttlList []bound.Duration
}

func (instance *recordingNonceGuard) Remember(runtimeInstance melodycontainercontract.Runtime, nonce string, ttl bound.Duration) (bool, error) {
    instance.ttlList = append(instance.ttlList, ttl)

    return false, nil
}

func TestVerifyHandler_BurnsTheCodeForTheWholeValidityWindow(t *testing.T) {
    secret, secretErr := totp.GenerateSecret()
    if nil != secretErr {
        t.Fatalf("generating the fixture secret failed: %v", secretErr)
    }

    code, codeErr := totp.GenerateCodeAt(secret, time.Now(), totp.Options{})
    if nil != codeErr {
        t.Fatalf("generating the fixture code failed: %v", codeErr)
    }

    store, _ := enrolledStore(t, "alice", secret)
    request, runtimeInstance := authenticatedTwoFactorRequest(
        t,
        "/twofactor/verify",
        "alice",
        map[string]string{melodysecurity.DefaultTotpCodeHeaderName: code},
    )

    guard := &recordingNonceGuard{}

    response, handlerErr := VerifyHandler(fixedStore(store), guard, nil)(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected the code accepted, got %v, %v", response, handlerErr)
    }

    window, windowErr := totpCodeValidityWindow()
    if nil != windowErr || 1 != len(guard.ttlList) || bound.Of(window) != guard.ttlList[0] || bound.Of(120*time.Second) != guard.ttlList[0] {
        t.Fatalf("expected the code burned once for the 90 s validity window and one period more, got %v", guard.ttlList)
    }
}

type countingFactorBudget struct {
    allowance int
    spent     int
    releases  int
    refunds   int
    spendErr  error
}

func (instance *countingFactorBudget) Spend(melodycontainercontract.Runtime, string) (melodyhttpcontract.RateLimitDecision, error) {
    instance.spent++
    if nil != instance.spendErr {
        return melodyhttpcontract.RateLimitDecision{}, instance.spendErr
    }

    if instance.allowance < instance.spent {
        return melodyhttpcontract.RateLimitDecision{}, &examplesecurity.SecondFactorBudgetSpentError{RetryAfter: 30 * time.Second}
    }

    return melodyhttpcontract.RateLimitDecision{Allowed: true}, nil
}

func (instance *countingFactorBudget) Refund(_ melodycontainercontract.Runtime, _ string, decision melodyhttpcontract.RateLimitDecision) error {
    if true == decision.Allowed {
        instance.refunds++
        instance.spent--
    }

    return nil
}

func (instance *countingFactorBudget) Release(melodycontainercontract.Runtime, string) error {
    instance.releases++
    instance.spent = 0

    return nil
}

func TestTheSecondFactorDoorsSpendTheAccountsBudgetOnEveryPresentedFactor(t *testing.T) {
    secret, secretErr := totp.GenerateSecret()
    if nil != secretErr {
        t.Fatalf("generating the fixture secret failed: %v", secretErr)
    }

    enroll := func(storeSource store2fa.StoreSource, replayGuard melodysecuritycontract.NonceGuard, budget FactorBudget) melodyhttpcontract.Handler {
        return EnrollHandler(storeSource, replayGuard, budget, fixturePasswordCheck)
    }

    for name, door := range map[string]struct {
        build     func(store2fa.StoreSource, melodysecuritycontract.NonceGuard, FactorBudget) melodyhttpcontract.Handler
        allowance int
    }{
        "verify": {build: VerifyHandler, allowance: 2},
        "enroll": {build: enroll, allowance: 4},
    } {
        store, _ := enrolledStore(t, "alice", secret)
        budget := &countingFactorBudget{allowance: door.allowance}
        handler := door.build(fixedStore(store), nil, budget)

        statuses := make([]int, 0, 3)
        for range 3 {
            request, runtimeInstance := authenticatedTwoFactorRequest(t, "/twofactor/"+name, "alice", map[string]string{melodysecurity.DefaultTotpCodeHeaderName: "000000"})

            response, handlerErr := handler(runtimeInstance, httptest.NewRecorder(), request)
            if nil != handlerErr || nil == response {
                t.Fatalf("%s: unexpected answer %v, %v", name, response, handlerErr)
            }

            statuses = append(statuses, response.StatusCode())
        }

        if nethttp.StatusUnauthorized != statuses[0] || nethttp.StatusUnauthorized != statuses[1] || nethttp.StatusTooManyRequests != statuses[2] {
            t.Fatalf("%s: expected two refused guesses then 429, got %v", name, statuses)
        }

        if 0 != budget.releases {
            t.Fatalf("%s: expected a refused factor to give nothing back, got %d releases", name, budget.releases)
        }
    }
}

func pendingFixture(t *testing.T) (*store2fa.Store, *enrollmentConnector, string) {
    t.Helper()

    secret, secretErr := totp.GenerateSecret()
    if nil != secretErr {
        t.Fatalf("generating the fixture secret failed: %v", secretErr)
    }

    store, connector := enrolledStore(t, "", "")
    withPending(t, connector, "alice", secret)

    return store, connector, secret
}

func confirmWith(t *testing.T, handler melodyhttpcontract.Handler, headers map[string]string) melodyhttpcontract.Response {
    t.Helper()

    request, runtimeInstance := authenticatedTwoFactorRequest(t, "/twofactor/enroll/confirm", "alice", headers)
    response, handlerErr := handler(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response {
        t.Fatalf("confirm: %v, %v", response, handlerErr)
    }

    return response
}

func TestEnrollHandlerWritesThePendingEnrollmentOnly(t *testing.T) {
    store, connector := enrolledStore(t, "", "")

    request, runtimeInstance := authenticatedTwoFactorRequest(t, "/twofactor/enroll", "alice", nil)
    response, handlerErr := EnrollHandler(fixedStore(store), nil, nil, fixturePasswordCheck)(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("enroll: %v, %v", response, handlerErr)
    }

    inserts := insertStatements(connector.recorded())
    if 1 != len(inserts) || false == strings.HasPrefix(inserts[0], "INSERT INTO `melody_example_v4_two_factor_pending`") {
        t.Fatalf("expected one write, to the pending table, got %q", inserts)
    }
}

func TestConfirmHandlerMovesThePendingEnrollmentOnItsCode(t *testing.T) {
    store, connector, secret := pendingFixture(t)

    code, codeErr := totp.GenerateCodeAt(secret, time.Now(), totp.Options{})
    if nil != codeErr {
        t.Fatalf("code: %v", codeErr)
    }

    response := confirmWith(t, ConfirmHandler(fixedStore(store), nil, nil), map[string]string{melodysecurity.DefaultTotpCodeHeaderName: code})
    if nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected 200, got %d", response.StatusCode())
    }

    lockIndex, insertIndex, deleteIndex := -1, -1, -1
    for index, statement := range connector.recorded() {
        switch {
        case strings.Contains(statement, "melody_example_v4_two_factor_pending") && strings.Contains(statement, "FOR UPDATE") && -1 == lockIndex:
            lockIndex = index
        case true == strings.HasPrefix(statement, "INSERT INTO `melody_example_v4_two_factor` ") && false == strings.Contains(statement, "pending-one"):
            insertIndex = index
        case strings.HasPrefix(statement, "DELETE FROM `melody_example_v4_two_factor_pending`"):
            deleteIndex = index
        }
    }

    if -1 == lockIndex || lockIndex > insertIndex || insertIndex > deleteIndex {
        t.Fatalf("expected the pending row locked, then moved, then deleted, got %q", connector.recorded())
    }
}

func TestConfirmHandlerLocksTheActiveFactorBeforeThePendingEnrollment(t *testing.T) {
    store, connector, secret := pendingFixture(t)

    code, codeErr := totp.GenerateCodeAt(secret, time.Now(), totp.Options{})
    if nil != codeErr {
        t.Fatalf("code: %v", codeErr)
    }

    response := confirmWith(t, ConfirmHandler(fixedStore(store), nil, nil), map[string]string{melodysecurity.DefaultTotpCodeHeaderName: code})
    if nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected 200, got %d", response.StatusCode())
    }

    recorded := connector.recorded()
    firstLockIndex := -1
    for index, statement := range recorded {
        if true == strings.Contains(statement, "FOR UPDATE") {
            firstLockIndex = index

            break
        }
    }

    if -1 == firstLockIndex || true == strings.Contains(recorded[firstLockIndex], "melody_example_v4_two_factor_pending") || len(recorded) <= firstLockIndex+1 || false == strings.HasPrefix(recorded[firstLockIndex+1], "DELETE FROM `melody_example_v4_two_factor_pending`") {
        t.Fatalf("expected the active factor locked first and the pending enrollment purged and locked after it, got %q", recorded)
    }
}

func TestConfirmHandlerRefusesAWrongCodeWritingNothing(t *testing.T) {
    store, connector, _ := pendingFixture(t)

    response := confirmWith(t, ConfirmHandler(fixedStore(store), nil, nil), map[string]string{melodysecurity.DefaultTotpCodeHeaderName: "000000"})
    if nethttp.StatusUnauthorized != response.StatusCode() {
        t.Fatalf("expected 401, got %d", response.StatusCode())
    }

    for _, statement := range connector.recorded() {
        if true == isExpiredSetUpPurge(statement) {
            continue
        }

        if true == strings.HasPrefix(statement, "INSERT") || true == strings.HasPrefix(statement, "DELETE") {
            t.Fatalf("expected nothing written, got %q", statement)
        }
    }
}

func TestConfirmHandlerRefusesAReplayedCode(t *testing.T) {
    store, _, secret := pendingFixture(t)
    code, _ := totp.GenerateCodeAt(secret, time.Now(), totp.Options{})
    guard := melodysecurity.NewInMemoryNonceGuard(melodysecurity.InMemoryNonceGuardConfig{})
    handler := ConfirmHandler(fixedStore(store), guard, nil)

    if first := confirmWith(t, handler, map[string]string{melodysecurity.DefaultTotpCodeHeaderName: code}); nethttp.StatusOK != first.StatusCode() {
        t.Fatalf("expected the first confirmation accepted, got %d", first.StatusCode())
    }

    if second := confirmWith(t, handler, map[string]string{melodysecurity.DefaultTotpCodeHeaderName: code}); nethttp.StatusUnauthorized != second.StatusCode() {
        t.Fatalf("expected the replay refused, got %d", second.StatusCode())
    }
}

func TestConfirmHandlerAnswersConflictWhenNothingIsPending(t *testing.T) {
    store, _ := enrolledStore(t, "", "")

    if response := confirmWith(t, ConfirmHandler(fixedStore(store), nil, nil), map[string]string{melodysecurity.DefaultTotpCodeHeaderName: "123456"}); nethttp.StatusConflict != response.StatusCode() {
        t.Fatalf("expected 409, got %d", response.StatusCode())
    }
}

func TestConfirmHandlerAsksForACode(t *testing.T) {
    store, _, _ := pendingFixture(t)

    if response := confirmWith(t, ConfirmHandler(fixedStore(store), nil, nil), nil); nethttp.StatusBadRequest != response.StatusCode() {
        t.Fatalf("expected 400, got %d", response.StatusCode())
    }
}

func TestConfirmHandlerSpendsTheFactorBudget(t *testing.T) {
    store, _, _ := pendingFixture(t)
    budget := &countingFactorBudget{allowance: 0}

    response := confirmWith(t, ConfirmHandler(fixedStore(store), nil, budget), map[string]string{melodysecurity.DefaultTotpCodeHeaderName: "123456"})
    if nethttp.StatusTooManyRequests != response.StatusCode() || 1 != budget.spent {
        t.Fatalf("expected 429 after one spend, got %d and %d spends", response.StatusCode(), budget.spent)
    }

    if "30" != response.Headers().Get("Retry-After") {
        t.Fatalf("expected the budget's Retry-After on the 429, got %q", response.Headers().Get("Retry-After"))
    }
}

func TestConfirmHandlerAnswersABudgetFailureByWhetherItIsAnOutage(t *testing.T) {
    for name, testCase := range map[string]struct {
        spendErr error
        status   int
    }{
        "outage":        {spendErr: melodyexception.MarkInfrastructureFailure(errors.New("connection refused")), status: nethttp.StatusServiceUnavailable},
        "other failure": {spendErr: errors.New("runtime is nil"), status: nethttp.StatusInternalServerError},
    } {
        store, _, _ := pendingFixture(t)
        budget := &countingFactorBudget{spendErr: testCase.spendErr}

        if response := confirmWith(t, ConfirmHandler(fixedStore(store), nil, budget), map[string]string{melodysecurity.DefaultTotpCodeHeaderName: "123456"}); testCase.status != response.StatusCode() {
            t.Fatalf("%s: expected %d, got %d", name, testCase.status, response.StatusCode())
        }
    }
}

func TestStatusHandlerAnswersBothStates(t *testing.T) {
    store, _, _ := pendingFixture(t)

    request, runtimeInstance := authenticatedTwoFactorRequest(t, "/twofactor/status", "alice", nil)
    response, handlerErr := StatusHandler(fixedStore(store))(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("status: %v, %v", response, handlerErr)
    }

    bodyBytes, _ := io.ReadAll(response.BodyReader())
    body := string(bodyBytes)
    if false == strings.Contains(body, `"enrolled":false`) || false == strings.Contains(body, `"pending":true`) {
        t.Fatalf("expected not enrolled and pending, got %s", body)
    }
}

func TestConfirmEnrollmentRefusesAPendingSecretReplacedSinceTheCodeWasVerified(t *testing.T) {
    store, connector, _ := pendingFixture(t)

    outcome, confirmErr := store.ConfirmEnrollment(exampleTestRuntime(), "alice", "ANOTHERSECRETTHANTHEPENDINGONE22")
    if nil != confirmErr || store2fa.ConfirmReplaced != outcome {
        t.Fatalf("expected the move refused as replaced, got %v, %v", outcome, confirmErr)
    }

    for _, statement := range connector.recorded() {
        if true == isExpiredSetUpPurge(statement) {
            continue
        }

        if true == strings.HasPrefix(statement, "INSERT") || true == strings.HasPrefix(statement, "DELETE") {
            t.Fatalf("expected nothing written, got %q", statement)
        }
    }
}

func TestConfirmEnrollmentUnderAUnitOfWorkJoinsItsTransaction(t *testing.T) {
    store, connector, secret := pendingFixture(t)

    unitErr := melodybunorm.RunInTransaction(exampleTestRuntime(), connector.database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
        outcome, confirmErr := store.ConfirmEnrollment(transactionRuntime, "alice", secret)
        if nil == confirmErr && store2fa.ConfirmMoved != outcome {
            return errors.New("the pending enrollment was not moved")
        }

        return confirmErr
    })
    if nil != unitErr {
        t.Fatalf("unit: %v", unitErr)
    }

    connector.mutex.Lock()
    defer connector.mutex.Unlock()
    if 1 != connector.begins {
        t.Fatalf("expected the confirmation inside the caller's one transaction, got %d begins", connector.begins)
    }
}

func TestConfirmEnrollmentOnAPoolOfOneRunsEveryStatementInItsUnitAloneAndJoined(t *testing.T) {
    for name, confirm := range map[string]func(store *store2fa.Store, connector *enrollmentConnector, secret string, runtimeInstance melodycontainercontract.Runtime) (store2fa.ConfirmOutcome, error){
        "alone": func(store *store2fa.Store, connector *enrollmentConnector, secret string, runtimeInstance melodycontainercontract.Runtime) (store2fa.ConfirmOutcome, error) {
            return store.ConfirmEnrollment(runtimeInstance, "alice", secret)
        },
        "joined": func(store *store2fa.Store, connector *enrollmentConnector, secret string, runtimeInstance melodycontainercontract.Runtime) (store2fa.ConfirmOutcome, error) {
            var outcome store2fa.ConfirmOutcome
            unitErr := melodybunorm.RunInTransaction(runtimeInstance, connector.database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
                var confirmErr error
                outcome, confirmErr = store.ConfirmEnrollment(transactionRuntime, "alice", secret)

                return confirmErr
            })

            return outcome, unitErr
        },
    } {
        t.Run(name, func(t *testing.T) {
            store, connector, secret := pendingFixture(t)
            connector.database.DB.SetMaxOpenConns(1)

            outcome, confirmErr := confirm(store, connector, secret, deadlineTestRuntime(t))
            if nil != confirmErr || store2fa.ConfirmMoved != outcome {
                t.Fatalf("expected the enrollment moved on the unit's one connection, got %v, %v", outcome, confirmErr)
            }

            if 0 == len(insertStatements(connector.recorded())) {
                t.Fatalf("expected the active enrollment written, got %q", connector.recorded())
            }
        })
    }
}

func TestConfirmHandlerKeepsAFactorThatBecameActiveSinceAnUngrantedSetUp(t *testing.T) {
    store, connector, secret := pendingFixture(t)
    connector.enrolledIdentifier = "alice"
    connector.sealedSecret = connector.pendingSealedSecret

    code, _ := totp.GenerateCodeAt(secret, time.Now(), totp.Options{})
    response := confirmWith(t, ConfirmHandler(fixedStore(store), nil, nil), map[string]string{melodysecurity.DefaultTotpCodeHeaderName: code})
    if nethttp.StatusConflict != response.StatusCode() {
        t.Fatalf("expected 409, got %d", response.StatusCode())
    }

    for _, statement := range connector.recorded() {
        if true == isExpiredSetUpPurge(statement) {
            continue
        }

        if true == strings.HasPrefix(statement, "INSERT") || true == strings.HasPrefix(statement, "DELETE") {
            t.Fatalf("expected nothing written, got %q", statement)
        }
    }
}

func TestConfirmHandlerReplacesTheFactorAGrantedSetUpPresented(t *testing.T) {
    store, connector, secret := pendingFixture(t)
    connector.enrolledIdentifier = "alice"
    connector.pendingReplaces = true

    code, _ := totp.GenerateCodeAt(secret, time.Now(), totp.Options{})
    if response := confirmWith(t, ConfirmHandler(fixedStore(store), nil, nil), map[string]string{melodysecurity.DefaultTotpCodeHeaderName: code}); nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected 200, got %d", response.StatusCode())
    }
}

func TestConfirmHandlerAnswersConflictForASetUpReplacedSince(t *testing.T) {
    store, _, secret := pendingFixture(t)

    code, _ := totp.GenerateCodeAt(secret, time.Now(), totp.Options{})
    response := confirmWith(t, ConfirmHandler(fixedStore(store), nil, nil), map[string]string{melodysecurity.DefaultTotpCodeHeaderName: code, PendingHeaderName: "0000000000000000"})
    if nethttp.StatusConflict != response.StatusCode() {
        t.Fatalf("expected 409, got %d", response.StatusCode())
    }

    if response := confirmWith(t, ConfirmHandler(fixedStore(store), nil, nil), map[string]string{melodysecurity.DefaultTotpCodeHeaderName: code, PendingHeaderName: pendingIdentifierOf(secret)}); nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected the set-up it names confirmed, got %d", response.StatusCode())
    }
}

func TestEnrollHandlerRecordsTheReplacementGrant(t *testing.T) {
    store, connector := enrolledStore(t, "", "")

    request, runtimeInstance := authenticatedTwoFactorRequest(t, "/twofactor/enroll", "alice", nil)
    if _, handlerErr := EnrollHandler(fixedStore(store), nil, nil, fixturePasswordCheck)(runtimeInstance, httptest.NewRecorder(), request); nil != handlerErr {
        t.Fatalf("enroll: %v", handlerErr)
    }

    inserts := insertStatements(connector.recorded())
    if 1 != len(inserts) || false == strings.Contains(inserts[0], "replaces_factor = VALUES(replaces_factor)") || false == strings.Contains(inserts[0], ", FALSE, ") {
        t.Fatalf("expected a pending row without the grant, got %q", inserts)
    }
}

func TestPendingReadsAskForARowWithinItsLifetime(t *testing.T) {
    store, connector, secret := pendingFixture(t)

    _, _, _ = store.FindPendingSecret(context.Background(), "alice")
    _, _ = store.ConfirmEnrollment(exampleTestRuntime(), "alice", secret)
    _, _, _ = store.EnrollmentState(context.Background(), "alice")

    cutoffPattern := regexp.MustCompile(`created_at > '([0-9-]+ [0-9:.]+)'`)
    expected := time.Now().UTC().Add(-store2fa.DefaultPendingEnrollmentLifetime)
    reads := 0
    for _, statement := range connector.recorded() {
        if false == strings.Contains(statement, "melody_example_v4_two_factor_pending") || true == strings.HasPrefix(statement, "INSERT") || true == strings.HasPrefix(statement, "DELETE") {
            continue
        }

        match := cutoffPattern.FindStringSubmatch(statement)
        if nil == match {
            t.Fatalf("expected the read bounded by the lifetime, got %q", statement)
        }

        cutoff, parseErr := time.Parse("2006-01-02 15:04:05.999999", match[1])
        if nil != parseErr || time.Minute < cutoff.Sub(expected).Abs() {
            t.Fatalf("expected the cutoff near %v, got %q (%v)", expected, match[1], parseErr)
        }

        reads++
    }

    if 3 != reads {
        t.Fatalf("expected the three pending reads bounded, got %d in %q", reads, connector.recorded())
    }
}

var storeClockInstant = time.Date(2031, 3, 4, 5, 6, 7, 0, time.UTC)

func TestVerifyHandlerVerifiesTheCodeOnTheStoresClock(t *testing.T) {
    secret, secretErr := totp.GenerateSecret()
    if nil != secretErr {
        t.Fatalf("generating the fixture secret failed: %v", secretErr)
    }

    code, codeErr := totp.GenerateCodeAt(secret, storeClockInstant, totp.Options{})
    if nil != codeErr {
        t.Fatalf("generating the fixture code failed: %v", codeErr)
    }

    store, connector := enrolledStoreWith(t, "alice", secret, store2fa.StoreConfig{Clock: melodyclock.NewFrozenClock(storeClockInstant)})
    request, runtimeInstance := authenticatedTwoFactorRequest(t, "/twofactor/verify", "alice", map[string]string{melodysecurity.DefaultTotpCodeHeaderName: code})

    response, handlerErr := VerifyHandler(fixedStore(store), nil, nil)(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected the code of the store's instant to verify with 200, got %v, %v, statements %q", response, handlerErr, connector.recorded())
    }
}

func TestConfirmHandlerVerifiesTheCodeOnTheStoresClock(t *testing.T) {
    secret, secretErr := totp.GenerateSecret()
    if nil != secretErr {
        t.Fatalf("generating the fixture secret failed: %v", secretErr)
    }

    store, connector := enrolledStoreWith(t, "", "", store2fa.StoreConfig{Clock: melodyclock.NewFrozenClock(storeClockInstant)})
    withPending(t, connector, "alice", secret)

    code, _ := totp.GenerateCodeAt(secret, storeClockInstant, totp.Options{})
    if response := confirmWith(t, ConfirmHandler(fixedStore(store), nil, nil), map[string]string{melodysecurity.DefaultTotpCodeHeaderName: code}); nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected the code of the store's instant to confirm with 200, got %d", response.StatusCode())
    }
}

func TestPendingReadsDeleteTheAccountsExpiredSetUpAndJudgeItOnTheStoresClockAndLifetime(t *testing.T) {
    store, connector := enrolledStoreWith(t, "", "", store2fa.StoreConfig{Clock: melodyclock.NewFrozenClock(storeClockInstant), PendingEnrollmentLifetime: time.Hour})

    _, _, _ = store.FindPendingSecret(context.Background(), "alice")
    _, _, _ = store.EnrollmentState(context.Background(), "alice")
    _, _ = store.ConfirmEnrollment(exampleTestRuntime(), "alice", "unused")

    cutoff := storeClockInstant.Add(-time.Hour).Format("2006-01-02 15:04:05")
    deletes, reads := 0, 0
    for _, statement := range connector.recorded() {
        if false == strings.Contains(statement, "melody_example_v4_two_factor_pending") {
            continue
        }

        if true == strings.HasPrefix(statement, "DELETE") {
            if false == strings.Contains(statement, "user_identifier = 'alice'") || false == strings.Contains(statement, "created_at <= '"+cutoff) {
                t.Fatalf("expected the delete of alice's set-up expired at %s, got %q", cutoff, statement)
            }
            deletes++

            continue
        }

        if false == strings.Contains(statement, "created_at > '"+cutoff) {
            t.Fatalf("expected the read bounded at %s, got %q", cutoff, statement)
        }
        reads++
    }

    if 3 != deletes || 3 != reads {
        t.Fatalf("expected each of the three reads preceded by the delete of the expired set-up, got %d deletes and %d reads in %q", deletes, reads, connector.recorded())
    }
}

func TestEnrollDeletesEverySetUpPastItsLifetimeAndStampsTheStoresClock(t *testing.T) {
    store, connector := enrolledStoreWith(t, "", "", store2fa.StoreConfig{Clock: melodyclock.NewFrozenClock(storeClockInstant), PendingEnrollmentLifetime: time.Hour})

    if _, _, _, enrollErr := store.Enroll(context.Background(), "alice", "issuer", false); nil != enrollErr {
        t.Fatalf("enroll: %v", enrollErr)
    }

    cutoff := storeClockInstant.Add(-time.Hour).Format("2006-01-02 15:04:05")
    purged, stamped := false, false
    for _, statement := range connector.recorded() {
        if true == isExpiredSetUpPurge(statement) && true == strings.HasSuffix(statement, "WHERE (created_at <= '"+cutoff+"')") {
            purged = true
        }

        if true == strings.HasPrefix(statement, "INSERT") && true == strings.Contains(statement, storeClockInstant.Format("2006-01-02 15:04:05")) {
            stamped = true
        }
    }

    if false == purged || false == stamped {
        t.Fatalf("expected every expired set-up deleted and the new one stamped on the store's clock, purged %v stamped %v in %q", purged, stamped, connector.recorded())
    }
}

func TestEnrollHandler_RefusesWithoutTheCurrentPasswordAndWritesNothing(t *testing.T) {
    for name, testCase := range map[string]struct {
        password      string
        headerOnly    bool
        passwordCheck PasswordCheck
    }{
        "absent":         {password: "", passwordCheck: fixturePasswordCheck},
        "blank":          {password: "   ", passwordCheck: fixturePasswordCheck},
        "wrong":          {password: "not-the-password", passwordCheck: fixturePasswordCheck},
        "no check wired": {password: fixturePassword, passwordCheck: nil},
        "in a header":    {password: "", headerOnly: true, passwordCheck: fixturePasswordCheck},
    } {
        store, connector := enrolledStore(t, "", "")
        request, runtimeInstance := authenticatedTwoFactorRequest(t, "/twofactor/enroll", "alice", nil)
        withCurrentPassword(request, testCase.password)
        if true == testCase.headerOnly {
            request.HttpRequest().Header.Set("X-Current-Password", fixturePassword)
        }

        response, handlerErr := EnrollHandler(fixedStore(store), nil, nil, testCase.passwordCheck)(runtimeInstance, httptest.NewRecorder(), request)
        if nil != handlerErr || nil == response || nethttp.StatusUnauthorized != response.StatusCode() {
            t.Fatalf("%s: expected 401, got %v, %v", name, response, handlerErr)
        }

        if insertList := insertStatements(connector.recorded()); 0 != len(insertList) {
            t.Fatalf("%s: expected no enrollment written, got %q", name, insertList)
        }
    }
}

func TestEnrollHandler_TrimsTheCurrentPasswordAsTheSignInDoes(t *testing.T) {
    store, _ := enrolledStore(t, "", "")
    request, runtimeInstance := authenticatedTwoFactorRequest(t, "/twofactor/enroll", "alice", nil)
    withCurrentPassword(request, " "+fixturePassword+"\t")

    response, handlerErr := EnrollHandler(fixedStore(store), nil, nil, fixturePasswordCheck)(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected the padded password accepted as the sign-in accepts it, got %v, %v", response, handlerErr)
    }
}

func TestStore_EveryConfirmedEnrollmentAndRedeemedRecoveryCodeIsRecordedInItsTransaction(t *testing.T) {
    type recorded struct {
        userIdentifier string
        change         store2fa.Change
    }

    recordingConfig := func(records *[]recorded, recordErr error) store2fa.StoreConfig {
        return store2fa.StoreConfig{ChangeRecord: func(transactionRuntime melodycontainercontract.Runtime, userIdentifier string, change store2fa.Change) error {
            *records = append(*records, recorded{userIdentifier: userIdentifier, change: change})

            return recordErr
        }}
    }

    t.Run("a first factor confirmed", func(t *testing.T) {
        var records []recorded
        secret, _ := totp.GenerateSecret()
        store, connector := enrolledStoreWith(t, "", "", recordingConfig(&records, nil))
        withPending(t, connector, "alice", secret)

        outcome, confirmErr := store.ConfirmEnrollment(exampleTestRuntime(), "alice", secret)
        if nil != confirmErr || store2fa.ConfirmMoved != outcome || 1 != len(records) || (recorded{"alice", store2fa.ChangeFactorEnrolled}) != records[0] {
            t.Fatalf("expected the enrollment recorded as enrolled, got %v %v %v", outcome, confirmErr, records)
        }
    })

    t.Run("a factor replaced", func(t *testing.T) {
        var records []recorded
        activeSecret, _ := totp.GenerateSecret()
        pendingSecret, _ := totp.GenerateSecret()
        store, connector := enrolledStoreWith(t, "alice", activeSecret, recordingConfig(&records, nil))
        withPending(t, connector, "alice", pendingSecret)
        connector.pendingReplaces = true

        outcome, confirmErr := store.ConfirmEnrollment(exampleTestRuntime(), "alice", pendingSecret)
        if nil != confirmErr || store2fa.ConfirmMoved != outcome || 1 != len(records) || (recorded{"alice", store2fa.ChangeFactorReplaced}) != records[0] {
            t.Fatalf("expected the enrollment recorded as replaced, got %v %v %v", outcome, confirmErr, records)
        }
    })

    t.Run("a recovery code redeemed", func(t *testing.T) {
        var records []recorded
        activeSecret, _ := totp.GenerateSecret()
        store, _ := enrolledStoreWith(t, "alice", activeSecret, recordingConfig(&records, nil))

        redeemed, redeemErr := store.RedeemRecoveryCode(exampleTestRuntime(), "alice", "recovery-one")
        if nil != redeemErr || false == redeemed || 1 != len(records) || (recorded{"alice", store2fa.ChangeRecoveryCodeRedeemed}) != records[0] {
            t.Fatalf("expected the redemption recorded, got %v %v %v", redeemed, redeemErr, records)
        }
    })

    t.Run("a refused record refuses the redemption", func(t *testing.T) {
        var records []recorded
        activeSecret, _ := totp.GenerateSecret()
        refusal := errors.New("audit trail down")
        store, _ := enrolledStoreWith(t, "alice", activeSecret, recordingConfig(&records, refusal))

        redeemed, redeemErr := store.RedeemRecoveryCode(exampleTestRuntime(), "alice", "recovery-one")
        if false == errors.Is(redeemErr, refusal) || true == redeemed {
            t.Fatalf("expected the redemption refused with the record's error, got %v %v", redeemed, redeemErr)
        }
    })
}

func TestEnrollAndConfirmStampCreatedAtInUtcUnderAClockEastOfUtc(t *testing.T) {
    eastInstant := storeClockInstant.In(time.FixedZone("UTC+3", 3*60*60))
    store, connector := enrolledStoreWith(t, "", "", store2fa.StoreConfig{Clock: melodyclock.NewFrozenClock(eastInstant)})
    if _, _, _, enrollErr := store.Enroll(context.Background(), "alice", "melody", false); nil != enrollErr {
        t.Fatalf("enroll: %v", enrollErr)
    }

    secret, secretErr := totp.GenerateSecret()
    if nil != secretErr {
        t.Fatalf("generating the fixture secret failed: %v", secretErr)
    }
    withPending(t, connector, "alice", secret)
    if outcome, confirmErr := store.ConfirmEnrollment(exampleTestRuntime(), "alice", secret); nil != confirmErr || store2fa.ConfirmMoved != outcome {
        t.Fatalf("confirm: %v, %v", outcome, confirmErr)
    }

    utcWallClock := "'" + storeClockInstant.Format("2006-01-02 15:04:05")
    localWallClock := "'" + eastInstant.Format("2006-01-02 15:04:05")
    inserts := 0
    for _, statement := range connector.recorded() {
        if false == strings.HasPrefix(statement, "INSERT") {
            continue
        }
        inserts++
        if false == strings.Contains(statement, utcWallClock) || true == strings.Contains(statement, localWallClock) {
            t.Fatalf("expected created_at stamped at the utc wall clock %s, got %q", utcWallClock, statement)
        }
    }
    if 2 != inserts {
        t.Fatalf("expected the pending and the active enrollment inserted, got %d in %q", inserts, connector.recorded())
    }
}

type failingNonceGuard struct{}

func (instance failingNonceGuard) Remember(melodycontainercontract.Runtime, string, bound.Duration) (bool, error) {
    return false, errors.New("the replay guard is unreachable")
}

func TestConfirmHandler_SpendsNothingOnAnAnswerThatJudgesNoCode(t *testing.T) {
    for name, arrange := range map[string]func(t *testing.T) (*store2fa.Store, map[string]string){
        "nothing pending": func(t *testing.T) (*store2fa.Store, map[string]string) {
            store, _ := enrolledStore(t, "", "")

            return store, map[string]string{melodysecurity.DefaultTotpCodeHeaderName: "123456"}
        },
        "a set-up replaced since": func(t *testing.T) (*store2fa.Store, map[string]string) {
            store, _, _ := pendingFixture(t)

            return store, map[string]string{melodysecurity.DefaultTotpCodeHeaderName: "123456", PendingHeaderName: "0000000000000000"}
        },
    } {
        store, headers := arrange(t)
        budget := &countingFactorBudget{allowance: 5}

        if response := confirmWith(t, ConfirmHandler(fixedStore(store), nil, budget), headers); nethttp.StatusConflict != response.StatusCode() {
            t.Fatalf("%s: expected 409, got %d", name, response.StatusCode())
        }

        if 0 != budget.spent {
            t.Fatalf("%s: expected no unit spent on a door that judged no code, got %d", name, budget.spent)
        }
    }
}

func TestConfirmHandler_RefundsTheUnitOfACodeThatWasNotJudgedOrDidNotMoveTheSetUp(t *testing.T) {
    for name, testCase := range map[string]struct {
        arrange func(connector *enrollmentConnector)
        guard   melodysecuritycontract.NonceGuard
        status  int
    }{
        "replay guard unreachable": {arrange: func(*enrollmentConnector) {}, guard: failingNonceGuard{}, status: nethttp.StatusInternalServerError},
        "confirmation write failed": {arrange: func(connector *enrollmentConnector) {
            connector.insertErr = errors.New("the factor could not be written")
        }, status: nethttp.StatusInternalServerError},
        "a factor became active": {arrange: func(connector *enrollmentConnector) {
            connector.enrolledIdentifier = "alice"
            connector.sealedSecret = connector.pendingSealedSecret
        }, status: nethttp.StatusConflict},
    } {
        store, connector, secret := pendingFixture(t)
        testCase.arrange(connector)
        budget := &countingFactorBudget{allowance: 5}

        code, _ := totp.GenerateCodeAt(secret, time.Now(), totp.Options{})
        response := confirmWith(t, ConfirmHandler(fixedStore(store), testCase.guard, budget), map[string]string{melodysecurity.DefaultTotpCodeHeaderName: code})
        if testCase.status != response.StatusCode() {
            t.Fatalf("%s: expected %d, got %d", name, testCase.status, response.StatusCode())
        }

        if 1 != budget.refunds || 0 != budget.spent {
            t.Fatalf("%s: expected the unit refunded, got %d refunds and %d spent", name, budget.refunds, budget.spent)
        }
    }
}

func TestVerifyHandler_SpendsNothingWithoutAnEnrollmentAndRefundsAnUnjudgedCode(t *testing.T) {
    secret, secretErr := totp.GenerateSecret()
    if nil != secretErr {
        t.Fatalf("generating the fixture secret failed: %v", secretErr)
    }

    code, _ := totp.GenerateCodeAt(secret, time.Now(), totp.Options{})

    unenrolled, _ := enrolledStore(t, "", "")
    budget := &countingFactorBudget{allowance: 5}
    request, runtimeInstance := authenticatedTwoFactorRequest(t, "/twofactor/verify", "alice", map[string]string{melodysecurity.DefaultTotpCodeHeaderName: code})
    response, handlerErr := VerifyHandler(fixedStore(unenrolled), nil, budget)(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusUnauthorized != response.StatusCode() || 0 != budget.spent {
        t.Fatalf("expected an account without a factor refused 401 with nothing spent, got %v, %v, %d spent", response, handlerErr, budget.spent)
    }

    enrolled, _ := enrolledStore(t, "alice", secret)
    budget = &countingFactorBudget{allowance: 5}
    request, runtimeInstance = authenticatedTwoFactorRequest(t, "/twofactor/verify", "alice", map[string]string{melodysecurity.DefaultTotpCodeHeaderName: code})
    response, handlerErr = VerifyHandler(fixedStore(enrolled), failingNonceGuard{}, budget)(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response || nethttp.StatusInternalServerError != response.StatusCode() {
        t.Fatalf("expected an unreachable replay guard answered 500, got %v, %v", response, handlerErr)
    }

    if 1 != budget.refunds || 0 != budget.spent {
        t.Fatalf("expected the unjudged code's unit refunded, got %d refunds and %d spent", budget.refunds, budget.spent)
    }
}
