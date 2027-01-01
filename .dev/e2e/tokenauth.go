package main

import (
    "crypto/hmac"
    "crypto/sha256"
    "encoding/base64"
    "encoding/json"
    "net/http"
    "os"
    "path/filepath"
    "strings"
    "time"
)

const tokenAuthLabel = "token auth over http"

/* the token firewall guards /secure (config/security.go); /secure/me/ echoes the authenticated principal (handler/secure/me_handler.go), which is what lets the section assert the IDENTITY the token carried and not merely that a 200 came back. */
const tokenAuthRoute = "/secure/me/"

/* tokenAuthPayload mirrors handler/secure.mePayload. */
type tokenAuthPayload struct {
    UserIdentifier string   `json:"userIdentifier"`
    Roles          []string `json:"roles"`
    Impersonator   *struct {
        UserIdentifier string   `json:"userIdentifier"`
        Roles          []string `json:"roles"`
    } `json:"impersonator,omitempty"`
}

/* tokenAuthForeignSecret is the harness's OWN signing key and it is deliberately not the example's. The wrong-key negative has to prove that a structurally perfect, unexpired, correctly-claimed token signed by someone else is refused. */
const tokenAuthForeignSecret = "melody-e2e-harness-key-not-the-application-secret"

/* runTokenAuthCheck mints a real credential with the example's own auth:token command and drives the token firewall with it, then attacks it four ways. Minting through the application is the point: the positive proves the firewall accepts what the application itself issues rather than what the harness thinks the application should accept. */
func runTokenAuthCheck(target supervisedExample) {
    baseUrl := target.baseUrl

    client := newLiveExampleClient(baseUrl)

    output, elapsed := runExampleMintCommand(target, tokenAuthLabel, "auth:token", "--user", "e2e-token-user", "--role", "ROLE_USER")
    token := exampleMintedToken(tokenAuthLabel, output)

    assertTokenAuthAccepted(client, token, elapsed)
    assertTokenAuthRejected(client, "no Authorization header at all", "")
    assertTokenAuthRejected(client, "a token signed with the harness's own secret", tokenAuthForeignToken("e2e-token-user", []string{"ROLE_USER"}))
    assertTokenAuthRejected(client, "a token whose signature was flipped", tokenAuthTamperedSignature(token))
    assertTokenAuthRejected(client, "an alg:none token", tokenAuthAlgorithmNoneToken("e2e-token-user", []string{"ROLE_USER"}))
    assertTokenAuthScopeRolesGrant(target, client)

    if 4 <= target.major {
        assertTokenAuthKeyRotation(target, client, token)
    }
}

/* the previous key .env keeps for verification, and a key id the firewall does not hold */
const (
    tokenAuthPreviousKeyId = "example-jwt-1"
    tokenAuthRemovedKeyId  = "example-jwt-0"
)

/* the unknown-kid token is signed with the server's CURRENT secret, read from the .env the example runs with, under a kid the firewall does not hold, so only the kid can refuse it; the control, the same claims and secret under the current kid, verifies, which proves the secret is the server's. A presented and refused token is challenged with error="invalid_token", where no token at all answers the bare scheme. */
func assertTokenAuthKeyRotation(target supervisedExample, client *liveExampleClient, token string) {
    output, elapsed := runExampleMintCommand(target, tokenAuthLabel, "auth:token", "--user", "e2e-token-user", "--role", "ROLE_USER", "--key-id", tokenAuthPreviousKeyId)
    previousToken := exampleMintedToken(tokenAuthLabel, output)

    if tokenAuthPreviousKeyId != tokenAuthKeyIdOf(previousToken) {
        fail("%s: auth:token --key-id %s minted a token under kid %q", tokenAuthLabel, tokenAuthPreviousKeyId, tokenAuthKeyIdOf(previousToken))
    }

    assertTokenAuthAccepted(client, previousToken, elapsed)
    pass("%s: a token signed under the previous kid %s still verifies", tokenAuthLabel, tokenAuthPreviousKeyId)

    currentKeyId := tokenAuthExampleEnvironmentValue(target, "APP_JWT_KEY_ID")
    currentSecret := tokenAuthExampleEnvironmentValue(target, "APP_JWT_SECRET")

    control := client.call(tokenAuthLabel, liveExampleRequest{method: "GET", path: tokenAuthRoute, headerList: map[string]string{"Authorization": "Bearer " + tokenAuthTokenWithKeyId(token, currentKeyId, currentSecret)}})
    requireLiveExampleStatus(tokenAuthLabel, tokenAuthRoute+" with a token the harness signed with the current secret under the current kid", control, http.StatusOK)
    pass("%s: a token the harness signs with the server's current secret under the current kid %s verifies", tokenAuthLabel, currentKeyId)

    unknownKeyIdToken := tokenAuthTokenWithKeyId(token, tokenAuthRemovedKeyId, currentSecret)
    assertTokenAuthRejected(client, "a token signed with the current secret under a kid the firewall does not hold", unknownKeyIdToken)

    refused := client.call(tokenAuthLabel, liveExampleRequest{method: "GET", path: tokenAuthRoute, headerList: map[string]string{"Authorization": "Bearer " + unknownKeyIdToken}})
    if challenge := refused.headerList.Get("WWW-Authenticate"); `Bearer error="invalid_token"` != challenge {
        fail("%s: a refused bearer token was challenged with %q, wanted Bearer error=\"invalid_token\"", tokenAuthLabel, challenge)
    }
    pass("%s: a refused bearer token is challenged with error=\"invalid_token\"", tokenAuthLabel)
}

/* tokenAuthTokenWithKeyId re-signs the claims of a token the application minted, so the claims the server requires (the revocation generation among them) are the server's own and only the key id and the secret decide */
func tokenAuthTokenWithKeyId(mintedToken string, keyId string, secret string) string {
    parts := strings.Split(mintedToken, ".")
    if 3 != len(parts) {
        fail("%s: the minted token does not have three parts", tokenAuthLabel)
    }

    payload, decodeErr := base64.RawURLEncoding.DecodeString(parts[1])
    if nil != decodeErr {
        fail("%s: the minted token's payload is not base64url: %v", tokenAuthLabel, decodeErr)
    }

    claims := map[string]any{}
    if unmarshalErr := json.Unmarshal(payload, &claims); nil != unmarshalErr {
        fail("%s: the minted token's payload is not json: %v", tokenAuthLabel, unmarshalErr)
    }

    now := time.Now()
    claims["iat"] = now.Unix()
    claims["exp"] = now.Add(time.Hour).Unix()

    return tokenAuthSign(
        map[string]any{"alg": "HS256", "typ": "JWT", "kid": keyId},
        claims,
        []byte(secret),
    )
}

/* tokenAuthExampleEnvironmentValue reads a key of the .env the example's workspace copies and runs with */
func tokenAuthExampleEnvironmentValue(target supervisedExample, key string) string {
    environmentFile, readErr := os.ReadFile(filepath.Join(target.exampleDirectory, ".env"))
    if nil != readErr {
        fail("%s: read %s/.env: %v", tokenAuthLabel, target.exampleDirectory, readErr)
    }

    for _, line := range strings.Split(string(environmentFile), "\n") {
        if value, found := strings.CutPrefix(strings.TrimSpace(line), key+"="); true == found && "" != value {
            return value
        }
    }

    fail("%s: %s/.env holds no %s", tokenAuthLabel, target.exampleDirectory, key)

    return ""
}

func tokenAuthKeyIdOf(token string) string {
    headerJson, decodeErr := base64.RawURLEncoding.DecodeString(strings.SplitN(token, ".", 2)[0])
    if nil != decodeErr {
        return ""
    }

    header := map[string]any{}
    if unmarshalErr := json.Unmarshal(headerJson, &header); nil != unmarshalErr {
        return ""
    }

    keyId, _ := header["kid"].(string)

    return keyId
}

/* a token an OAuth-style issuer mints carries its grant in the scope claim, which the firewall's scope enricher reads: minted with --scope-role alone, its roles claim is empty, so the role the principal holds on the route can only be the scope's. The control is a token whose roles claim names no role the route admits and that carries no scope, refused 403 on the same route */
func assertTokenAuthScopeRolesGrant(target supervisedExample, client *liveExampleClient) {
    output, _ := runExampleMintCommand(target, tokenAuthLabel, "auth:token", "--user", "e2e-scope-user", "--scope-role", "ROLE_USER")
    scoped := client.call(tokenAuthLabel, liveExampleRequest{method: "GET", path: tokenAuthRoute, headerList: map[string]string{"Authorization": "Bearer " + exampleMintedToken(tokenAuthLabel, output)}})
    requireLiveExampleStatus(tokenAuthLabel, tokenAuthRoute+" with a token granting ROLE_USER in its scope alone", scoped, http.StatusOK)

    payload := tokenAuthPayload{}
    decodeLiveExamplePayload(tokenAuthLabel, scoped, &payload)
    if "e2e-scope-user" != payload.UserIdentifier || false == tokenAuthHasRole(payload.Roles, "ROLE_USER") {
        fail("%s: the scope-granted token authenticated as %q with roles %v, wanted e2e-scope-user holding the scope's ROLE_USER", tokenAuthLabel, payload.UserIdentifier, payload.Roles)
    }

    controlOutput, _ := runExampleMintCommand(target, tokenAuthLabel, "auth:token", "--user", "e2e-scope-user", "--role", "ROLE_NONE")
    control := client.call(tokenAuthLabel, liveExampleRequest{method: "GET", path: tokenAuthRoute, headerList: map[string]string{"Authorization": "Bearer " + exampleMintedToken(tokenAuthLabel, controlOutput)}})
    requireLiveExampleStatus(tokenAuthLabel, tokenAuthRoute+" with a token granting no admitted role and no scope", control, http.StatusForbidden)

    pass("a token granting ROLE_USER in its scope claim alone reaches %s holding it, where one granting no admitted role is refused 403", tokenAuthRoute)
}

func assertTokenAuthAccepted(client *liveExampleClient, token string, mintElapsed time.Duration) {
    response := client.call(tokenAuthLabel, liveExampleRequest{
        method:     "GET",
        path:       tokenAuthRoute,
        headerList: map[string]string{"Authorization": "Bearer " + token},
    })

    if http.StatusUnauthorized == response.statusCode {
        fail(
            "%s: the token the application's own auth:token command minted was refused with 401%s",
            tokenAuthLabel,
            exampleMintDelayDiagnostic(mintElapsed),
        )
    }
    requireLiveExampleStatus(tokenAuthLabel, tokenAuthRoute+" with a minted bearer token", response, http.StatusOK)

    payload := tokenAuthPayload{}
    decodeLiveExamplePayload(tokenAuthLabel, response, &payload)

    /* the identity is asserted, not just the status: a firewall that authenticated the request as somebody else — an anonymous principal that happened to satisfy the access rule, or a cached identity from another token — would answer 200 all the same */
    if "e2e-token-user" != payload.UserIdentifier {
        fail(
            "%s: the route reports userIdentifier %q, wanted the token's subject %q",
            tokenAuthLabel,
            payload.UserIdentifier,
            "e2e-token-user",
        )
    }
    if false == tokenAuthHasRole(payload.Roles, "ROLE_USER") {
        fail("%s: the authenticated principal holds roles %v, wanted the token's ROLE_USER", tokenAuthLabel, payload.Roles)
    }
    if nil != payload.Impersonator {
        fail("%s: a plain token produced an impersonator (%q) — nothing asked for a switch", tokenAuthLabel, payload.Impersonator.UserIdentifier)
    }

    pass("the minted bearer token authenticated as its own subject %q with roles %v", payload.UserIdentifier, payload.Roles)
}

func assertTokenAuthRejected(client *liveExampleClient, what string, token string) {
    headerList := map[string]string{}
    if "" != token {
        headerList["Authorization"] = "Bearer " + token
    }

    response := client.call(tokenAuthLabel, liveExampleRequest{
        method:     "GET",
        path:       tokenAuthRoute,
        headerList: headerList,
    })

    if http.StatusUnauthorized != response.statusCode {
        fail(
            "%s: %s was answered %d, wanted 401 — the firewall admitted a credential it must refuse: %s",
            tokenAuthLabel,
            what,
            response.statusCode,
            exampleTruncate(response.bodyText()),
        )
    }

    pass("%s was refused with 401", what)
}

func tokenAuthHasRole(roles []string, wanted string) bool {
    for _, role := range roles {
        if wanted == role {
            return true
        }
    }

    return false
}

/* tokenAuthForeignToken mints a well-formed, unexpired HS256 token signed with the HARNESS's secret. Every claim the validator reads is correct; only the signing key is wrong, so a firewall that verified the structure but not the signature would admit it. */
func tokenAuthForeignToken(subject string, roles []string) string {
    now := time.Now()

    return tokenAuthSign(
        map[string]any{"alg": "HS256", "typ": "JWT"},
        map[string]any{
            "sub":   subject,
            "roles": roles,
            "iat":   now.Unix(),
            "exp":   now.Add(time.Hour).Unix(),
        },
        []byte(tokenAuthForeignSecret),
    )
}

/* tokenAuthAlgorithmNoneToken mints the classic unsigned-token attack: the header declares alg "none" and the signature segment is empty. A validator that dispatched on the declared algorithm instead of pinning its own would accept it and authenticate whatever the payload claims. */
func tokenAuthAlgorithmNoneToken(subject string, roles []string) string {
    now := time.Now()

    header, _ := json.Marshal(map[string]any{"alg": "none", "typ": "JWT"})
    payload, _ := json.Marshal(map[string]any{
        "sub":   subject,
        "roles": roles,
        "iat":   now.Unix(),
        "exp":   now.Add(time.Hour).Unix(),
    })

    return base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload) + "."
}

func tokenAuthSign(header map[string]any, claims map[string]any, secret []byte) string {
    headerJson, _ := json.Marshal(header)
    claimsJson, _ := json.Marshal(claims)

    signingInput := base64.RawURLEncoding.EncodeToString(headerJson) + "." + base64.RawURLEncoding.EncodeToString(claimsJson)

    mac := hmac.New(sha256.New, secret)
    mac.Write([]byte(signingInput))

    return signingInput + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

/* tokenAuthTamperedSignature rewrites one character of the signature segment and leaves everything else alone. The replacement character is chosen so it always differs from the one it replaces: a "tamper" that reproduced the original token would make the negative vacuous — the firewall would refuse nothing and the check would still be green. It returns the input unchanged only when there is nothing to flip, and the caller's own assertion then fails loudly rather than silently passing. */
func tokenAuthTamperedSignature(token string) string {
    lastDot := strings.LastIndex(token, ".")
    if -1 == lastDot || lastDot == len(token)-1 {
        return token
    }

    signature := []byte(token[lastDot+1:])

    replacement := byte('A')
    if replacement == signature[0] {
        replacement = 'B'
    }
    signature[0] = replacement

    return token[:lastDot+1] + string(signature)
}
