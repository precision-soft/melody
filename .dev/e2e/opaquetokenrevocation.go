package main

import (
    "context"
    "encoding/base64"
    "encoding/json"
    "io"
    "net/http"
    "strconv"
    "strings"
    "time"

    "github.com/redis/rueidis"
)

const (
    exampleRevocationUserField        = "user"
    exampleRevocationDeviceFieldPre   = "device:"
    exampleRevocationEditorIdentifier = "user-2"
)

type exampleIssuedToken struct {
    Token            string    `json:"token"`
    DeviceIdentifier string    `json:"deviceIdentifier"`
    IssuedAt         time.Time `json:"issuedAt"`
}

type exampleRevocation struct {
    UserIdentifier   string    `json:"userIdentifier"`
    DeviceIdentifier string    `json:"deviceIdentifier"`
    RevokedBefore    time.Time `json:"revokedBefore"`
}

type exampleStoredClaims struct {
    UserIdentifier   string    `json:"UserIdentifier"`
    Roles            []string  `json:"Roles"`
    DeviceIdentifier string    `json:"DeviceIdentifier"`
    IssuedAt         time.Time `json:"IssuedAt"`
}

func runOpaqueTokenRevocationCheck(target supervisedExample, redisAddress string) {
    if true == target.revocationByGeneration {
        runOpaqueTokenGenerationRevocationCheck(target, redisAddress)

        return
    }

    baseUrl := target.baseUrl

    redisClient := openRedis(redisAddress)
    defer redisClient.Close()
    bearer := newLiveExampleClient(baseUrl)

    editor := newExampleHttpClient()
    signInExampleHttpEditor(editor, target, "")

    administrator := newExampleHttpClient()
    signInExampleHttpAdmin(administrator, target)

    if 0 < target.deviceIdentifierMaxBytes {
        assertExampleIssueRefusesALongDeviceIdentifier(target, editor)
        assertExampleIssueRefusesABodyNotStatedAsJson(target, editor)
    }

    deviceA := liveExampleUnique("device-a")
    deviceB := liveExampleUnique("device-b")
    deviceJwt := liveExampleUnique("device-jwt")
    deviceJwtOther := liveExampleUnique("device-jwt-other")
    anonymous := bearer.call("device identity without a credential", liveExampleRequest{
        method:     "GET",
        path:       "/device/identity/",
        headerList: map[string]string{"Accept": "application/json"},
    })
    if http.StatusUnauthorized != anonymous.statusCode {
        fail(
            "GET /device/identity/ without a credential answered %d, not 401 — a stateless json firewall did not match it, so every 200 below could be earned by something other than a bearer token",
            anonymous.statusCode,
        )
    }
    pass("the device route refuses an unauthenticated call with 401, so it is guarded by the opaque-token firewall")
    tokenA := issueExampleAccessToken(editor, baseUrl, deviceA)
    if deviceA != tokenA.DeviceIdentifier {
        fail("the issued token names device %q, expected %q", tokenA.DeviceIdentifier, deviceA)
    }
    if true == tokenA.IssuedAt.IsZero() {
        fail("the issued token carries no issue instant, so nothing downstream can compare it against a revocation boundary")
    }
    if time.Since(tokenA.IssuedAt) > time.Minute {
        fail("the issued token claims to have been issued at %v, which is not now — the store stamped it from the wrong clock", tokenA.IssuedAt)
    }

    assertExampleDeviceIdentity(bearer, tokenA.Token, http.StatusOK, "the freshly issued token")
    pass("a token issued for %q resolves the device route as %q", deviceA, exampleRevocationEditorIdentifier)
    storedBefore := readExampleStoredClaims(target, redisClient, tokenA.Token)
    if exampleRevocationEditorIdentifier != storedBefore.UserIdentifier || deviceA != storedBefore.DeviceIdentifier {
        fail(
            "the stored entry says user=%q device=%q, expected %q/%q — the store dropped a field the revocation is decided on",
            storedBefore.UserIdentifier, storedBefore.DeviceIdentifier, exampleRevocationEditorIdentifier, deviceA,
        )
    }
    if false == storedBefore.IssuedAt.Equal(tokenA.IssuedAt) {
        fail("the stored issue instant %v differs from the one the route reported, %v", storedBefore.IssuedAt, tokenA.IssuedAt)
    }

    revokedA := revokeExampleDevice(editor, baseUrl, deviceA)
    if false == revokedA.RevokedBefore.After(tokenA.IssuedAt) {
        fail(
            "the boundary %v is not after the token's issue instant %v, so refusing the token would prove nothing about the boundary",
            revokedA.RevokedBefore, tokenA.IssuedAt,
        )
    }

    assertExampleDeviceIdentity(bearer, tokenA.Token, http.StatusUnauthorized, "the revoked token")
    assertExampleTokenKeyPresent(target, redisClient, tokenA.Token, "revoked device token")
    storedEpochA := readExampleEpoch(target, redisClient, exampleRevocationEditorIdentifier, deviceA)
    if storedEpochA != revokedA.RevokedBefore.UnixNano() {
        fail(
            "redis holds the boundary %d for device %q but the route reported %d — the refusal is not tied to the value RevokeBefore wrote",
            storedEpochA, deviceA, revokedA.RevokedBefore.UnixNano(),
        )
    }
    tokenA2 := issueExampleAccessToken(editor, baseUrl, deviceA)
    assertExampleDeviceIdentity(bearer, tokenA2.Token, http.StatusOK, "a token minted after the revocation on the same device")

    pass("a revoked token is refused while its entry is still in redis, the boundary matches what the route reported, and a token minted after it works")
    plantedAt := time.Now()
    if false == plantedAt.After(revokedA.RevokedBefore) {
        fail("the harness reached the planting step before the boundary instant, so it cannot construct the case it exists to check")
    }

    tokenPast := liveExampleUnique("planted-before")
    tokenFuture := liveExampleUnique("planted-after")
    defer deleteExampleTokenKeys(target, redisClient, tokenPast, tokenFuture)

    plantExampleTokenEntry(target, redisClient, tokenPast, deviceA, revokedA.RevokedBefore.Add(-time.Second))
    plantExampleTokenEntry(target, redisClient, tokenFuture, deviceA, revokedA.RevokedBefore.Add(2*time.Second))

    assertExampleTokenKeyPresent(target, redisClient, tokenPast, "the entry planted with an instant before the boundary")
    assertExampleTokenKeyPresent(target, redisClient, tokenFuture, "the entry planted with an instant after the boundary")

    assertExampleDeviceIdentity(bearer, tokenPast, http.StatusUnauthorized, "an entry written after the revocation but stamped before it")
    assertExampleTokenKeyPresent(target, redisClient, tokenPast, "the refused planted entry")
    assertExampleDeviceIdentity(bearer, tokenFuture, http.StatusOK, "an entry identical to the refused one except for its issue instant")

    pass("an entry written into the store AFTER the revocation returned is still refused for predating it, while one differing only in its issue instant is honoured")
    tokenB := issueExampleAccessToken(editor, baseUrl, deviceB)
    revokedB := revokeExampleDevice(editor, baseUrl, deviceB)

    assertExampleDeviceIdentity(bearer, tokenB.Token, http.StatusUnauthorized, "the token of the second revoked device")
    assertExampleDeviceIdentity(bearer, tokenA2.Token, http.StatusOK, "the first device's token after the second device was revoked")

    assertExampleTokenKeyPresent(target, redisClient, tokenB.Token, "the second device's revoked token")
    assertExampleTokenKeyPresent(target, redisClient, tokenA2.Token, "the first device's surviving token")

    if unchanged := readExampleEpoch(target, redisClient, exampleRevocationEditorIdentifier, deviceA); unchanged != storedEpochA {
        fail(
            "revoking device %q moved device %q's boundary from %d to %d, so the boundaries are not per-device at all",
            deviceB, deviceA, storedEpochA, unchanged,
        )
    }

    if readExampleEpoch(target, redisClient, exampleRevocationEditorIdentifier, deviceB) != revokedB.RevokedBefore.UnixNano() {
        fail("the second device's boundary in redis does not match what the route reported")
    }

    pass("revoking one device refuses only that device's token, both entries still present, and the other device's boundary is untouched")
    runExampleJwtRevocationCheck(target, baseUrl, bearer, editor, redisClient, deviceJwt, deviceJwtOther)
    if editorForbidden := postExampleJson(editor, baseUrl, "/access-token/revoke/user/", map[string]any{
        "userIdentifier": exampleRevocationEditorIdentifier,
    }); http.StatusForbidden != editorForbidden.statusCode {
        fail(
            "an editor revoking a named user answered %d, expected 403 — an administrator-only route is reachable by an editor",
            editorForbidden.statusCode,
        )
    }

    tokenBFresh := issueExampleAccessToken(editor, baseUrl, deviceB)

    revokeExampleUser(administrator, baseUrl, exampleRevocationEditorIdentifier)

    assertExampleDeviceIdentity(bearer, tokenA2.Token, http.StatusUnauthorized, "the first device's token after a user-wide revocation")
    assertExampleDeviceIdentity(bearer, tokenBFresh.Token, http.StatusUnauthorized, "the second device's token after a user-wide revocation")

    assertExampleTokenKeyPresent(target, redisClient, tokenA2.Token, "the first device's token after a user-wide revocation")
    assertExampleTokenKeyPresent(target, redisClient, tokenBFresh.Token, "the second device's token after a user-wide revocation")

    tokenAfterUserRevocation := issueExampleAccessToken(editor, baseUrl, deviceA)
    assertExampleDeviceIdentity(bearer, tokenAfterUserRevocation.Token, http.StatusOK, "a token minted after the user-wide revocation")

    pass("a user-wide revocation refuses every device's token while every entry is still in redis — nothing enumerated or deleted anything")

    assertDeletedAccountReleasesItsTokens(administrator, bearer, redisClient, target, target.mysqlDsn(), tokenAfterUserRevocation.Token)
    assertConsoleCreatedAccountSignsIn(administrator, target)
    assertAccountCapsHold(administrator, target)
}

/* an account deleted through the admin door takes its device tokens with it: a probe editor signs in, mints a device token that resolves the device route, and once the account is deleted the token's entry is gone from redis, read out of band, and the token is refused. The editor's own token, another account's, is the control left standing. The probe account's audit trail leaves with it, on a failure too: the trail of a deleted account names an identifier no account holds, and the next run would read it otherwise */
func assertDeletedAccountReleasesItsTokens(administrator *http.Client, bearer *liveExampleClient, redisClient rueidis.Client, target supervisedExample, mysqlDsn string, otherAccountToken string) {
    baseUrl := target.baseUrl

    if "" == mysqlDsn {
        skip("opaque token revocation: MYSQL_DSN is cleared, so the deleted probe account's audit trail could not be removed with it — the deletion's token release was NOT checked")

        return
    }

    database := openMysql("opaque token revocation", mysqlDsn)
    defer database.Close()

    username := liveExampleUnique("token-owner")
    created := postExampleJson(administrator, baseUrl, "/users/api/create/", map[string]any{"username": username, "email": username + "@example.test", "password": "probe-pass", "roles": []string{"ROLE_EDITOR"}})
    if http.StatusCreated != created.statusCode {
        fail("opaque token revocation: creating the probe account answered %d: %s", created.statusCode, created.body)
    }

    createdUser := struct {
        Id string `json:"id"`
    }{}
    decodeExampleData("opaque token revocation", "/users/api/create/", created.body, &createdUser)
    if "" == createdUser.Id {
        fail("opaque token revocation: the probe account's create answered no id: %s", created.body)
    }

    removeTrailOnFailure := pushFailureCleanup(func() {
        removeExampleAuditTrail(target, "opaque token revocation", database, "user", createdUser.Id)
    })
    defer removeTrailOnFailure()

    owner := newExampleHttpClient()
    signInExampleHttp(owner, target, "", username, "probe-pass")
    issued := issueExampleAccessToken(owner, baseUrl, liveExampleUnique("device-deleted"))

    identity := bearer.call("device identity of the probe account", liveExampleRequest{method: "GET", path: "/device/identity/", headerList: map[string]string{"Accept": "application/json", "Authorization": "Bearer " + issued.Token}})
    if http.StatusOK != identity.statusCode {
        fail("opaque token revocation: the probe account's token answered %d before the deletion: %s", identity.statusCode, identity.bodyText())
    }

    request, requestErr := http.NewRequest("DELETE", strings.TrimRight(baseUrl, "/")+"/users/api/delete/"+createdUser.Id+"/", nil)
    if nil != requestErr {
        fail("opaque token revocation: build the account deletion: %v", requestErr)
    }
    request.Header.Set("Accept", "application/json")
    deleted, deleteErr := administrator.Do(request)
    if nil != deleteErr {
        fail("opaque token revocation: delete the probe account: %v", deleteErr)
    }
    _ = deleted.Body.Close()
    if http.StatusOK != deleted.StatusCode {
        fail("opaque token revocation: deleting the probe account answered %d", deleted.StatusCode)
    }

    exists, existsErr := redisClient.Do(context.Background(), redisClient.B().Exists().Key(target.tokenKey(issued.Token)).Build()).AsInt64()
    if nil != existsErr || 0 != exists {
        fail("opaque token revocation: the deleted account's token entry is still in redis (exists %d, %v)", exists, existsErr)
    }

    refused := bearer.call("device identity of the deleted account", liveExampleRequest{method: "GET", path: "/device/identity/", headerList: map[string]string{"Accept": "application/json", "Authorization": "Bearer " + issued.Token}})
    if http.StatusUnauthorized != refused.statusCode {
        fail("opaque token revocation: the deleted account's token answered %d, wanted 401", refused.statusCode)
    }

    assertExampleTokenKeyPresent(target, redisClient, otherAccountToken, "another account's token after the deletion")

    /* the release also raises the account's revocation, which refuses the tokens no store holds — the bearer tokens */
    if true == target.revocationByGeneration {
        if 0 == readExampleGeneration(target, redisClient, createdUser.Id, "") {
            fail("opaque token revocation: the deletion raised no account-wide generation for %q", createdUser.Id)
        }
    } else if 0 == readExampleEpoch(target, redisClient, createdUser.Id, "") {
        fail("opaque token revocation: the deletion published no account-wide boundary for %q", createdUser.Id)
    }

    /* a token that outlived its account carries the current revocation, so only the account check refuses it */
    time.Sleep(50 * time.Millisecond)
    survivor := liveExampleUnique("survivor")
    if true == target.revocationByGeneration {
        plantExampleGenerationEntry(target, redisClient, survivor, createdUser.Id, "survivor", readExampleGeneration(target, redisClient, createdUser.Id, ""), 0)
    }
    survivorPayload, survivorMarshalErr := json.Marshal(exampleStoredClaims{
        UserIdentifier:   createdUser.Id,
        Roles:            []string{"ROLE_USER"},
        DeviceIdentifier: "survivor",
        IssuedAt:         time.Now(),
    })
    if nil != survivorMarshalErr {
        fail("opaque token revocation: encode the surviving entry: %v", survivorMarshalErr)
    }

    if false == target.revocationByGeneration {
        if setErr := redisClient.Do(
            context.Background(),
            redisClient.B().Set().Key(target.tokenKey(survivor)).Value(string(survivorPayload)).Px(5*time.Minute).Build(),
        ).Error(); nil != setErr {
            fail("opaque token revocation: plant the surviving entry: %v", setErr)
        }
    }
    defer deleteExampleTokenKeys(target, redisClient, survivor)

    survived := bearer.call("device identity of a token that outlived its account", liveExampleRequest{method: "GET", path: "/device/identity/", headerList: map[string]string{"Accept": "application/json", "Authorization": "Bearer " + survivor}})
    if http.StatusUnauthorized != survived.statusCode {
        fail("opaque token revocation: a token stored after its account was deleted answered %d, wanted 401 — the device firewall honours a token whose account is gone", survived.statusCode)
    }

    removeExampleAuditTrail(target, "opaque token revocation", database, "user", createdUser.Id)

    pass("a deleted account's device token is gone from redis and refused, its account-wide revocation is published, a token stored after the deletion is refused by the account check, and another account's token stands")
}

func runExampleJwtRevocationCheck(
    target supervisedExample,
    baseUrl string,
    bearer *liveExampleClient,
    editor *http.Client,
    redisClient rueidis.Client,
    deviceJwt string,
    otherDevice string,
) {
    revocable, _ := runExampleMintCommand(
        target,
        "opaque token revocation",
        "auth:token",
        "--user", exampleRevocationEditorIdentifier,
        "--role", "ROLE_USER",
        "--device", deviceJwt,
    )
    revocableToken := exampleMintedToken("opaque token revocation", revocable)

    survivor, _ := runExampleMintCommand(
        target,
        "opaque token revocation",
        "auth:token",
        "--user", exampleRevocationEditorIdentifier,
        "--role", "ROLE_USER",
        "--device", otherDevice,
    )
    survivorToken := exampleMintedToken("opaque token revocation", survivor)

    assertExampleSecureIdentity(bearer, revocableToken, http.StatusOK, "a freshly minted json web token")
    time.Sleep(1100 * time.Millisecond)
    revoked := revokeExampleDevice(editor, baseUrl, deviceJwt)

    assertExampleSecureIdentity(bearer, revocableToken, http.StatusUnauthorized, "a json web token issued before its device's boundary")

    if storedEpoch := readExampleEpoch(target, redisClient, exampleRevocationEditorIdentifier, deviceJwt); storedEpoch != revoked.RevokedBefore.UnixNano() {
        fail("redis holds the boundary %d for device %q but the route reported %d", storedEpoch, deviceJwt, revoked.RevokedBefore.UnixNano())
    }

    /* issued past the boundary but inside the two-second skew, so the skew alone refuses it */
    time.Sleep(time.Until(revoked.RevokedBefore.Add(1100 * time.Millisecond)))

    insideSkew, _ := runExampleMintCommand(
        target,
        "opaque token revocation",
        "auth:token",
        "--user", exampleRevocationEditorIdentifier,
        "--role", "ROLE_USER",
        "--device", deviceJwt,
    )
    insideSkewToken := exampleMintedToken("opaque token revocation", insideSkew)

    insideSkewIssuedAt := exampleJwtIssuedAt(insideSkewToken)
    if false == insideSkewIssuedAt.After(revoked.RevokedBefore) || false == insideSkewIssuedAt.Before(revoked.RevokedBefore.Add(2*time.Second)) {
        fail("the json web token minted inside the skew was issued at %v, outside (%v, %v]: the probe would not isolate the skew", insideSkewIssuedAt, revoked.RevokedBefore, revoked.RevokedBefore.Add(2*time.Second))
    }

    assertExampleSecureIdentity(bearer, insideSkewToken, http.StatusUnauthorized, "a json web token issued after its device's boundary but inside the revocation skew")

    expiry := exampleJwtExpiry(revocableToken)
    if false == expiry.After(time.Now()) {
        fail("the refused json web token had already expired at %v, so the 401 says nothing about revocation", expiry)
    }

    assertExampleSecureIdentity(bearer, survivorToken, http.StatusOK, "a json web token minted for another device before the revocation")

    /* minted more than three seconds after the revocation, past the two-second skew in whole seconds */
    time.Sleep(3200 * time.Millisecond)

    replacement, _ := runExampleMintCommand(
        target,
        "opaque token revocation",
        "auth:token",
        "--user", exampleRevocationEditorIdentifier,
        "--role", "ROLE_USER",
        "--device", deviceJwt,
    )

    assertExampleSecureIdentity(bearer, exampleMintedToken("opaque token revocation", replacement), http.StatusOK, "a json web token minted for the same device after the revocation")

    pass("a signed, unexpired json web token is refused once its device's boundary is published and redis holds the boundary the route reported, one issued inside the two-second skew past it is refused too, and one minted afterwards for the same device works")
}

func assertExampleDeviceIdentity(bearer *liveExampleClient, tokenString string, expected int, what string) {
    response := bearer.call("device identity", liveExampleRequest{
        method: "GET",
        path:   "/device/identity/",
        headerList: map[string]string{
            "Accept":        "application/json",
            "Authorization": "Bearer " + tokenString,
        },
    })

    if expected != response.statusCode {
        fail("GET /device/identity/ with %s answered %d, expected %d: %s", what, response.statusCode, expected, response.bodyText())
    }

    if http.StatusOK != expected {
        return
    }
    payload := struct {
        UserIdentifier string `json:"userIdentifier"`
    }{}
    decodeLiveExamplePayload("opaque token revocation", response, &payload)

    if exampleRevocationEditorIdentifier != payload.UserIdentifier {
        fail(
            "GET /device/identity/ with %s authenticated as %q, expected %q — a 200 alone would not have said which credential got in",
            what, payload.UserIdentifier, exampleRevocationEditorIdentifier,
        )
    }
}

func assertExampleSecureIdentity(bearer *liveExampleClient, tokenString string, expected int, what string) {
    response := bearer.call("secure identity", liveExampleRequest{
        method: "GET",
        path:   "/secure/me/",
        headerList: map[string]string{
            "Accept":        "application/json",
            "Authorization": "Bearer " + tokenString,
        },
    })

    if expected != response.statusCode {
        fail("GET /secure/me/ with %s answered %d, expected %d: %s", what, response.statusCode, expected, response.bodyText())
    }
}

func issueExampleAccessToken(client *http.Client, baseUrl string, deviceIdentifier string) exampleIssuedToken {
    response := postExampleJson(client, baseUrl, "/access-token/issue/", map[string]any{
        "deviceIdentifier": deviceIdentifier,
    })

    if http.StatusCreated != response.statusCode && http.StatusOK != response.statusCode {
        fail("POST /access-token/issue/ answered %d: %s", response.statusCode, response.body)
    }

    issued := exampleIssuedToken{}
    if decodeErr := json.Unmarshal([]byte(response.body), &issued); nil != decodeErr {
        fail("POST /access-token/issue/ did not answer json: %v (%s)", decodeErr, response.body)
    }

    if "" == issued.Token {
        fail("POST /access-token/issue/ answered without a token: %s", response.body)
    }

    return issued
}

func revokeExampleDevice(client *http.Client, baseUrl string, deviceIdentifier string) exampleRevocation {
    return decodeExampleRevocation(postExampleJson(client, baseUrl, "/access-token/revoke/device/", map[string]any{
        "deviceIdentifier": deviceIdentifier,
    }), "/access-token/revoke/device/")
}

func revokeExampleUser(client *http.Client, baseUrl string, userIdentifier string) exampleRevocation {
    return decodeExampleRevocation(postExampleJson(client, baseUrl, "/access-token/revoke/user/", map[string]any{
        "userIdentifier": userIdentifier,
    }), "/access-token/revoke/user/")
}

func decodeExampleRevocation(response exampleJsonResponse, route string) exampleRevocation {
    if http.StatusOK != response.statusCode {
        fail("POST %s answered %d: %s", route, response.statusCode, response.body)
    }

    revoked := exampleRevocation{}
    if decodeErr := json.Unmarshal([]byte(response.body), &revoked); nil != decodeErr {
        fail("POST %s did not answer json: %v (%s)", route, decodeErr, response.body)
    }

    if true == revoked.RevokedBefore.IsZero() {
        fail("POST %s reported no boundary, so nothing was published: %s", route, response.body)
    }

    return revoked
}

type exampleJsonResponse struct {
    statusCode int
    body       string
}

func postExampleJson(client *http.Client, baseUrl string, path string, payload map[string]any) exampleJsonResponse {
    body, marshalErr := json.Marshal(payload)
    if nil != marshalErr {
        fail("opaque token revocation: encode the request body: %v", marshalErr)
    }

    request, requestErr := http.NewRequest("POST", strings.TrimRight(baseUrl, "/")+path, strings.NewReader(string(body)))
    if nil != requestErr {
        fail("opaque token revocation: build the request for %s: %v", path, requestErr)
    }

    request.Header.Set("Content-Type", "application/json")
    request.Header.Set("Accept", "application/json")

    response, responseErr := client.Do(request)
    if nil != responseErr {
        fail("opaque token revocation: %s: %v", path, responseErr)
    }
    defer response.Body.Close()

    read, readErr := io.ReadAll(response.Body)
    if nil != readErr {
        fail("opaque token revocation: read the response of %s: %v", path, readErr)
    }

    return exampleJsonResponse{statusCode: response.StatusCode, body: string(read)}
}

func assertExampleTokenKeyPresent(target supervisedExample, redisClient rueidis.Client, tokenString string, what string) {
    exists, existsErr := redisClient.Do(
        context.Background(),
        redisClient.B().Exists().Key(target.tokenKey(tokenString)).Build(),
    ).AsInt64()
    if nil != existsErr {
        fail("opaque token revocation: ask redis for %s out of band: %v", what, existsErr)
    }

    if 1 != exists {
        fail(
            "%s is gone from redis, so the 401 proves the entry was DELETED, not that the epoch refused it — this section asserts nothing about the revocation epoch",
            what,
        )
    }
}

func readExampleStoredClaims(target supervisedExample, redisClient rueidis.Client, tokenString string) exampleStoredClaims {
    payload, payloadErr := redisClient.Do(
        context.Background(),
        redisClient.B().Get().Key(target.tokenKey(tokenString)).Build(),
    ).ToString()
    if nil != payloadErr {
        fail("opaque token revocation: read the stored entry out of band: %v", payloadErr)
    }

    stored := exampleStoredClaims{}
    if decodeErr := json.Unmarshal([]byte(payload), &stored); nil != decodeErr {
        fail("opaque token revocation: the stored entry is not json: %v (%s)", decodeErr, payload)
    }

    return stored
}

func readExampleEpoch(target supervisedExample, redisClient rueidis.Client, userIdentifier string, deviceIdentifier string) int64 {
    field := exampleRevocationUserField
    if "" != deviceIdentifier {
        field = exampleRevocationDeviceFieldPre + deviceIdentifier
    }

    value, valueErr := redisClient.Do(
        context.Background(),
        redisClient.B().Hget().Key(target.tokenStoreEpochKey()+userIdentifier).Field(field).Build(),
    ).ToString()
    if nil != valueErr {
        return 0
    }

    parsed, parseErr := strconv.ParseInt(value, 10, 64)
    if nil != parseErr {
        fail("opaque token revocation: the boundary %q in redis is not a decimal instant", value)
    }

    return parsed
}

func plantExampleTokenEntry(target supervisedExample, redisClient rueidis.Client, tokenString string, deviceIdentifier string, issuedAt time.Time) {
    /* the entry is written in the shape the target's own store writes, the names its lookup script reads the epoch by and the format marker its decoding requires */
    fieldNames := [4]string{"UserIdentifier", "Roles", "DeviceIdentifier", "IssuedAt"}
    if true == target.tokenKeyDigested {
        fieldNames = [4]string{"userIdentifier", "roles", "deviceIdentifier", "issuedAt"}
    }

    entry := map[string]any{
        fieldNames[0]: exampleRevocationEditorIdentifier,
        fieldNames[1]: []string{"ROLE_USER"},
        fieldNames[2]: deviceIdentifier,
        fieldNames[3]: issuedAt,
    }
    if 0 < target.formatVersion {
        entry["_melody"] = target.formatVersion
    }

    payload, marshalErr := json.Marshal(entry)
    if nil != marshalErr {
        fail("opaque token revocation: encode the planted entry: %v", marshalErr)
    }

    if setErr := redisClient.Do(
        context.Background(),
        redisClient.B().Set().Key(target.tokenKey(tokenString)).Value(string(payload)).Px(5*time.Minute).Build(),
    ).Error(); nil != setErr {
        fail("opaque token revocation: plant an entry out of band: %v", setErr)
    }
}

func deleteExampleTokenKeys(target supervisedExample, redisClient rueidis.Client, tokenStringList ...string) {
    for _, tokenString := range tokenStringList {
        _ = redisClient.Do(
            context.Background(),
            redisClient.B().Del().Key(target.tokenKey(tokenString)).Build(),
        ).Error()
    }
}

func exampleJwtExpiry(tokenString string) time.Time {
    claims := exampleJwtTimeClaims(tokenString)

    if 0 == claims.Expiry {
        fail("opaque token revocation: the minted json web token carries no exp, so an expiry cannot be ruled out")
    }

    return time.Unix(claims.Expiry, 0)
}

func exampleJwtIssuedAt(tokenString string) time.Time {
    claims := exampleJwtTimeClaims(tokenString)

    if 0 == claims.IssuedAt {
        fail("opaque token revocation: the minted json web token carries no iat, so its place against the boundary cannot be read")
    }

    return time.Unix(claims.IssuedAt, 0)
}

type exampleJwtTimeClaimList struct {
    Expiry   int64 `json:"exp"`
    IssuedAt int64 `json:"iat"`
}

func exampleJwtTimeClaims(tokenString string) exampleJwtTimeClaimList {
    parts := strings.Split(tokenString, ".")
    if 3 != len(parts) {
        fail("opaque token revocation: the minted json web token does not have three parts")
    }

    payload, decodeErr := base64.RawURLEncoding.DecodeString(parts[1])
    if nil != decodeErr {
        fail("opaque token revocation: the json web token payload is not base64url: %v", decodeErr)
    }

    claims := exampleJwtTimeClaimList{}
    if unmarshalErr := json.Unmarshal(payload, &claims); nil != unmarshalErr {
        fail("opaque token revocation: the json web token payload is not json: %v", unmarshalErr)
    }

    return claims
}

/* assertExampleIssueRefusesALongDeviceIdentifier: the issue door refuses a device identifier one byte past the target's bound, where an unbounded one would grow every revocation hash without limit */
func assertExampleIssueRefusesALongDeviceIdentifier(target supervisedExample, editor *http.Client) {
    response := postExampleJson(editor, target.baseUrl, "/access-token/issue/", map[string]any{
        "deviceIdentifier": strings.Repeat("d", target.deviceIdentifierMaxBytes+1),
    })

    if http.StatusBadRequest != response.statusCode {
        fail("POST /access-token/issue/ with a device identifier of %d bytes answered %d, wanted 400: %s", target.deviceIdentifierMaxBytes+1, response.statusCode, response.body)
    }

    pass("a device identifier one byte past the %d-byte bound is refused 400 at issue", target.deviceIdentifierMaxBytes)
}

/* assertExampleIssueRefusesABodyNotStatedAsJson: a json door answers 415 to a body sent without its json content type, which a form post across origins would carry */
func assertExampleIssueRefusesABodyNotStatedAsJson(target supervisedExample, editor *http.Client) {
    request, requestErr := http.NewRequest("POST", strings.TrimRight(target.baseUrl, "/")+"/access-token/issue/", strings.NewReader(`{"deviceIdentifier":"e2e-plain-text"}`))
    if nil != requestErr {
        fail("opaque token revocation: build the plain-text request: %v", requestErr)
    }
    request.Header.Set("Content-Type", "text/plain")
    request.Header.Set("Accept", "application/json")

    response, responseErr := editor.Do(request)
    if nil != responseErr {
        fail("opaque token revocation: the plain-text request: %v", responseErr)
    }
    _, _ = io.Copy(io.Discard, response.Body)
    _ = response.Body.Close()

    if http.StatusUnsupportedMediaType != response.StatusCode {
        fail("POST /access-token/issue/ with Content-Type text/plain answered %d, wanted 415", response.StatusCode)
    }

    pass("the json issue door answers 415 to a body not stated as application/json")
}
