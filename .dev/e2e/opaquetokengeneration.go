package main

import (
    "context"
    "encoding/base64"
    "encoding/json"
    "net/http"
    "strconv"
    "strings"
    "time"

    "github.com/redis/rueidis"
)

type exampleRevocationGeneration struct {
    User   uint64 `json:"user"`
    Device uint64 `json:"device"`
}

type exampleGenerationRevocation struct {
    UserIdentifier   string                      `json:"userIdentifier"`
    DeviceIdentifier string                      `json:"deviceIdentifier"`
    Generation       exampleRevocationGeneration `json:"generation"`
}

/* runOpaqueTokenGenerationRevocationCheck is the revocation section of a major that revokes by a generation counter: a revoke-all raises a counter in redis, a token carries the generation current at its issue and is refused once the counter moved, so no clock takes part: a token issued right after a revocation works at once, with no wait for a skew to pass */
func runOpaqueTokenGenerationRevocationCheck(target supervisedExample, redisAddress string) {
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

    anonymous := bearer.call("device identity without a credential", liveExampleRequest{
        method:     "GET",
        path:       "/device/identity/",
        headerList: map[string]string{"Accept": "application/json"},
    })
    if http.StatusUnauthorized != anonymous.statusCode {
        fail("GET /device/identity/ without a credential answered %d, not 401 — a stateless json firewall did not match it, so every 200 below could be earned by something other than a bearer token", anonymous.statusCode)
    }
    pass("the device route refuses an unauthenticated call with 401, so it is guarded by the opaque-token firewall")

    tokenA := issueExampleAccessToken(editor, baseUrl, deviceA)
    if deviceA != tokenA.DeviceIdentifier {
        fail("the issued token names device %q, expected %q", tokenA.DeviceIdentifier, deviceA)
    }

    assertExampleDeviceIdentity(bearer, tokenA.Token, http.StatusOK, "the freshly issued token")
    storedBefore := readExampleStoredEntry(target, redisClient, tokenA.Token)
    if exampleRevocationEditorIdentifier != storedBefore.claims.UserIdentifier || deviceA != storedBefore.claims.DeviceIdentifier || exampleRevocationEditorIdentifier != storedBefore.user || deviceA != storedBefore.device {
        fail("the stored entry says user=%q device=%q (fields %q/%q), expected %q/%q — the store dropped a field the revocation is decided on", storedBefore.claims.UserIdentifier, storedBefore.claims.DeviceIdentifier, storedBefore.user, storedBefore.device, exampleRevocationEditorIdentifier, deviceA)
    }
    pass("a token issued for %q resolves the device route as %q, its entry a hash carrying its user, its device and the generations it was issued under", deviceA, exampleRevocationEditorIdentifier)

    revokedA := revokeExampleDeviceByGeneration(editor, baseUrl, deviceA)
    if revokedA.Generation.Device != storedBefore.deviceGeneration+1 {
        fail("the device revocation answered the device generation %d, expected the token's %d raised by one", revokedA.Generation.Device, storedBefore.deviceGeneration)
    }

    assertExampleDeviceIdentity(bearer, tokenA.Token, http.StatusUnauthorized, "the revoked token")
    assertExampleTokenKeyPresent(target, redisClient, tokenA.Token, "revoked device token")
    if stored := readExampleGeneration(target, redisClient, exampleRevocationEditorIdentifier, deviceA); stored != revokedA.Generation.Device {
        fail("redis holds the generation %d for device %q but the route reported %d — the refusal is not tied to the counter RevokeAll raised", stored, deviceA, revokedA.Generation.Device)
    }

    /* the defect the counter removes: no wait between the revocation and the next issue */
    tokenA2 := issueExampleAccessToken(editor, baseUrl, deviceA)
    assertExampleDeviceIdentity(bearer, tokenA2.Token, http.StatusOK, "a token minted right after the revocation on the same device")
    pass("a revoked token is refused while its entry is still in redis, the generation matches what the route reported, and a token minted right after it works at once")

    tokenOld := liveExampleUnique("planted-old-generation")
    tokenCurrent := liveExampleUnique("planted-current-generation")
    defer deleteExampleTokenKeys(target, redisClient, tokenOld, tokenCurrent)

    plantExampleGenerationEntry(target, redisClient, tokenOld, exampleRevocationEditorIdentifier, deviceA, storedBefore.userGeneration, revokedA.Generation.Device-1)
    plantExampleGenerationEntry(target, redisClient, tokenCurrent, exampleRevocationEditorIdentifier, deviceA, storedBefore.userGeneration, revokedA.Generation.Device)

    assertExampleDeviceIdentity(bearer, tokenOld, http.StatusUnauthorized, "an entry written after the revocation but stamped with the generation before it")
    assertExampleTokenKeyPresent(target, redisClient, tokenOld, "the refused planted entry")
    assertExampleDeviceIdentity(bearer, tokenCurrent, http.StatusOK, "an entry identical to the refused one except for its generation")
    pass("an entry written into the store after the revocation is refused for carrying the generation before it, while one differing only in its generation is honoured")

    tokenB := issueExampleAccessToken(editor, baseUrl, deviceB)
    revokeExampleDeviceByGeneration(editor, baseUrl, deviceB)

    assertExampleDeviceIdentity(bearer, tokenB.Token, http.StatusUnauthorized, "the token of the second revoked device")
    assertExampleDeviceIdentity(bearer, tokenA2.Token, http.StatusOK, "the first device's token after the second device was revoked")
    assertExampleTokenKeyPresent(target, redisClient, tokenB.Token, "the second device's revoked token")
    assertExampleTokenKeyPresent(target, redisClient, tokenA2.Token, "the first device's surviving token")

    if unchanged := readExampleGeneration(target, redisClient, exampleRevocationEditorIdentifier, deviceA); unchanged != revokedA.Generation.Device {
        fail("revoking device %q moved device %q's generation from %d to %d, so the generations are not per-device at all", deviceB, deviceA, revokedA.Generation.Device, unchanged)
    }
    pass("revoking one device refuses only that device's token, both entries still present, and the other device's generation is untouched")

    runExampleJwtGenerationRevocationCheck(target, baseUrl, bearer, editor, redisClient, liveExampleUnique("device-jwt"), liveExampleUnique("device-jwt-other"))

    if editorForbidden := postExampleJson(editor, baseUrl, "/access-token/revoke/user/", map[string]any{
        "userIdentifier": exampleRevocationEditorIdentifier,
    }); http.StatusForbidden != editorForbidden.statusCode {
        fail("an editor revoking a named user answered %d, expected 403 — an administrator-only route is reachable by an editor", editorForbidden.statusCode)
    }

    tokenBFresh := issueExampleAccessToken(editor, baseUrl, deviceB)
    revokedUser := decodeExampleGenerationRevocation(postExampleJson(administrator, baseUrl, "/access-token/revoke/user/", map[string]any{
        "userIdentifier": exampleRevocationEditorIdentifier,
    }), "/access-token/revoke/user/")

    assertExampleDeviceIdentity(bearer, tokenA2.Token, http.StatusUnauthorized, "the first device's token after a user-wide revocation")
    assertExampleDeviceIdentity(bearer, tokenBFresh.Token, http.StatusUnauthorized, "the second device's token after a user-wide revocation")
    assertExampleTokenKeyPresent(target, redisClient, tokenA2.Token, "the first device's token after a user-wide revocation")
    assertExampleTokenKeyPresent(target, redisClient, tokenBFresh.Token, "the second device's token after a user-wide revocation")

    if stored := readExampleGeneration(target, redisClient, exampleRevocationEditorIdentifier, ""); stored != revokedUser.Generation.User {
        fail("redis holds the user generation %d but the route reported %d", stored, revokedUser.Generation.User)
    }

    tokenAfterUserRevocation := issueExampleAccessToken(editor, baseUrl, deviceA)
    assertExampleDeviceIdentity(bearer, tokenAfterUserRevocation.Token, http.StatusOK, "a token minted right after the user-wide revocation")
    pass("a user-wide revocation refuses every device's token while every entry is still in redis — nothing enumerated or deleted anything — and a token minted right after it works")

    assertDeletedAccountReleasesItsTokens(administrator, bearer, redisClient, target, target.mysqlDsn(), tokenAfterUserRevocation.Token)
    assertConsoleCreatedAccountSignsIn(administrator, target)
    assertAccountCapsHold(administrator, target)
}

func runExampleJwtGenerationRevocationCheck(target supervisedExample, baseUrl string, bearer *liveExampleClient, editor *http.Client, redisClient rueidis.Client, deviceJwt string, otherDevice string) {
    mint := func(device string) string {
        output, _ := runExampleMintCommand(target, "opaque token revocation", "auth:token", "--user", exampleRevocationEditorIdentifier, "--role", "ROLE_USER", "--device", device)

        return exampleMintedToken("opaque token revocation", output)
    }

    revocableToken := mint(deviceJwt)
    survivorToken := mint(otherDevice)

    carried := exampleJwtRevocationGeneration(revocableToken)
    assertExampleSecureIdentity(bearer, revocableToken, http.StatusOK, "a freshly minted json web token")

    revoked := revokeExampleDeviceByGeneration(editor, baseUrl, deviceJwt)
    if revoked.Generation.Device != carried.Device+1 {
        fail("the device revocation answered the generation %d, expected the minted token's %d raised by one", revoked.Generation.Device, carried.Device)
    }

    assertExampleSecureIdentity(bearer, revocableToken, http.StatusUnauthorized, "a json web token issued before its device's revocation")
    if stored := readExampleGeneration(target, redisClient, exampleRevocationEditorIdentifier, deviceJwt); stored != revoked.Generation.Device {
        fail("redis holds the generation %d for device %q but the route reported %d", stored, deviceJwt, revoked.Generation.Device)
    }

    if expiry := exampleJwtExpiry(revocableToken); false == expiry.After(time.Now()) {
        fail("the refused json web token had already expired at %v, so the 401 says nothing about revocation", expiry)
    }

    assertExampleSecureIdentity(bearer, survivorToken, http.StatusOK, "a json web token minted for another device before the revocation")

    /* minted at once, in the very second of the revocation: no skew to wait out */
    replacement := mint(deviceJwt)
    if exampleJwtRevocationGeneration(replacement).Device != revoked.Generation.Device {
        fail("the json web token minted after the revocation carries the device generation %d, expected %d", exampleJwtRevocationGeneration(replacement).Device, revoked.Generation.Device)
    }

    assertExampleSecureIdentity(bearer, replacement, http.StatusOK, "a json web token minted right after its device's revocation")
    pass("a signed, unexpired json web token is refused once its device's generation moved and redis holds the generation the route reported, and one minted right after it, in the same second, works")
}

func revokeExampleDeviceByGeneration(client *http.Client, baseUrl string, deviceIdentifier string) exampleGenerationRevocation {
    return decodeExampleGenerationRevocation(postExampleJson(client, baseUrl, "/access-token/revoke/device/", map[string]any{
        "deviceIdentifier": deviceIdentifier,
    }), "/access-token/revoke/device/")
}

func decodeExampleGenerationRevocation(response exampleJsonResponse, route string) exampleGenerationRevocation {
    if http.StatusOK != response.statusCode {
        fail("POST %s answered %d: %s", route, response.statusCode, response.body)
    }

    revoked := exampleGenerationRevocation{}
    if decodeErr := json.Unmarshal([]byte(response.body), &revoked); nil != decodeErr {
        fail("POST %s did not answer json: %v (%s)", route, decodeErr, response.body)
    }

    if 0 == revoked.Generation.User && 0 == revoked.Generation.Device {
        fail("POST %s reported the zero generation, so nothing was raised: %s", route, response.body)
    }

    return revoked
}

type exampleStoredEntry struct {
    claims           exampleStoredClaims
    user             string
    device           string
    userGeneration   uint64
    deviceGeneration uint64
}

func readExampleStoredEntry(target supervisedExample, redisClient rueidis.Client, tokenString string) exampleStoredEntry {
    fields, readErr := redisClient.Do(context.Background(), redisClient.B().Hgetall().Key(target.tokenKey(tokenString)).Build()).AsStrMap()
    if nil != readErr {
        fail("opaque token revocation: read the stored entry out of band: %v", readErr)
    }

    entry := exampleStoredEntry{user: fields["user"], device: fields["device"]}
    if decodeErr := json.Unmarshal([]byte(fields["claims"]), &entry.claims); nil != decodeErr {
        fail("opaque token revocation: the stored claims are not json: %v (%v)", decodeErr, fields)
    }

    var userErr, deviceErr error
    entry.userGeneration, userErr = strconv.ParseUint(fields["userGeneration"], 10, 64)
    entry.deviceGeneration, deviceErr = strconv.ParseUint(fields["deviceGeneration"], 10, 64)
    if nil != userErr || nil != deviceErr {
        fail("opaque token revocation: the stored entry carries no generation: %v", fields)
    }

    return entry
}

func readExampleGeneration(target supervisedExample, redisClient rueidis.Client, userIdentifier string, deviceIdentifier string) uint64 {
    field := exampleRevocationUserField
    if "" != deviceIdentifier {
        field = exampleRevocationDeviceFieldPre + deviceIdentifier
    }

    value, valueErr := redisClient.Do(context.Background(), redisClient.B().Hget().Key(target.tokenStoreGenerationKey()+userIdentifier).Field(field).Build()).ToString()
    if nil != valueErr {
        return 0
    }

    parsed, parseErr := strconv.ParseUint(value, 10, 64)
    if nil != parseErr {
        fail("opaque token revocation: the generation %q in redis is not a counter", value)
    }

    return parsed
}

/* the entry is written in the shape the target's own store writes: the claims with the format marker its decoding requires, the user and device its scripts match on, the generations it compares and the incarnation of the user's generation hash */
func plantExampleGenerationEntry(target supervisedExample, redisClient rueidis.Client, tokenString string, userIdentifier string, deviceIdentifier string, userGeneration uint64, deviceGeneration uint64) {
    payload, marshalErr := json.Marshal(map[string]any{
        "_melody":          target.formatVersion,
        "userIdentifier":   userIdentifier,
        "roles":            []string{"ROLE_USER"},
        "deviceIdentifier": deviceIdentifier,
        "issuedAt":         time.Now(),
    })
    if nil != marshalErr {
        fail("opaque token revocation: encode the planted entry: %v", marshalErr)
    }

    incarnation, incarnationErr := redisClient.Do(context.Background(), redisClient.B().Hget().Key(target.tokenStoreGenerationKey()+userIdentifier).Field("incarnation").Build()).ToString()
    if nil != incarnationErr {
        fail("opaque token revocation: read the incarnation of %q out of band: %v", userIdentifier, incarnationErr)
    }

    key := target.tokenKey(tokenString)
    plant := redisClient.B().Hset().Key(key).FieldValue().
        FieldValue("claims", string(payload)).
        FieldValue("user", userIdentifier).
        FieldValue("device", deviceIdentifier).
        FieldValue("userGeneration", strconv.FormatUint(userGeneration, 10)).
        FieldValue("deviceGeneration", strconv.FormatUint(deviceGeneration, 10)).
        FieldValue("incarnation", incarnation).
        Build()
    if setErr := redisClient.Do(context.Background(), plant).Error(); nil != setErr {
        fail("opaque token revocation: plant an entry out of band: %v", setErr)
    }

    if expireErr := redisClient.Do(context.Background(), redisClient.B().Pexpire().Key(key).Milliseconds(int64(5*time.Minute/time.Millisecond)).Build()).Error(); nil != expireErr {
        fail("opaque token revocation: bound the planted entry: %v", expireErr)
    }
}

func exampleJwtRevocationGeneration(tokenString string) exampleRevocationGeneration {
    parts := strings.Split(tokenString, ".")
    if 3 != len(parts) {
        fail("opaque token revocation: the minted json web token does not have three parts")
    }

    payload, decodeErr := base64.RawURLEncoding.DecodeString(parts[1])
    if nil != decodeErr {
        fail("opaque token revocation: the json web token payload is not base64url: %v", decodeErr)
    }

    claims := struct {
        Generation *exampleRevocationGeneration `json:"revocation_generation"`
    }{}
    if unmarshalErr := json.Unmarshal(payload, &claims); nil != unmarshalErr || nil == claims.Generation {
        fail("opaque token revocation: the minted json web token carries no revocation_generation claim (%v)", unmarshalErr)
    }

    return *claims.Generation
}
