package main

import (
    "encoding/json"
    "fmt"
    "io"
    "net"
    "net/http"
    "net/http/cookiejar"
    "net/url"
    "os"
    "os/exec"
    "path/filepath"
    "regexp"
    "strconv"
    "strings"
    "time"
)

/* unset means every major */
const exampleMajorListVariable = "MELODY_E2E_MAJORS"

const exampleMajorListDefault = "1 2 3 4"

/* "user" holds ROLE_USER only, so the admin route answers 403 */
const (
    exampleUsername       = "user"
    examplePassword       = "user"
    exampleWrongPassword  = "definitely-not-the-password"
    exampleSessionCookie  = "MELODYSESSID"
    exampleReadinessRoute = "/routes/"
)

/* the ports are distinct so all four run at once, off 8080 (the supervised v3 example) and 18080 (stack-v3.sh) */
type exampleMajor struct {
    number            int
    label             string
    relativeDirectory string
    port              int
    /* v4's example serves on its own key, and the framework's key refuses its boot there */
    httpAddressKey string
    /* off for v3: its demos would spend the rate-limit budget EXAMPLE OVER HTTP counts against the supervised application */
    integrationDemos bool
    /* the examples do not mirror each other, so each wiring is a per-major capability */
    showcaseProbes      exampleShowcaseProbes
    sessionRestartProbe bool
    loginThrottleProbe  bool
    /* the v1 example keeps its journal on postgres beside a mysql catalogue */
    journalOnPostgres       bool
    processServiceInventory bool
    requestSurfaceProbes    bool
    /* the closing SIGINT is sent with a signed-in stream still open */
    shutdownStreamProbe bool
    firewallDoors       bool
    /* the probes speak through a client that states no origin, as a script would */
    csrfProbe            bool
    catalogueSliceProbes bool
    /* a file planted under public/ must not shadow this door */
    excludedStaticDoor string
}

var exampleMajorCatalog = []exampleMajor{
    {number: 1, label: "v1", relativeDirectory: ".example", port: 18081, httpAddressKey: "MELODY_HTTP_ADDRESS", integrationDemos: true, showcaseProbes: exampleShowcaseProbesAll, sessionRestartProbe: true, loginThrottleProbe: true, journalOnPostgres: true},
    {number: 2, label: "v2", relativeDirectory: "v2/.example", port: 18082, httpAddressKey: "MELODY_HTTP_ADDRESS", integrationDemos: true, showcaseProbes: exampleShowcaseProbesAll, sessionRestartProbe: true, loginThrottleProbe: true},
    {number: 3, label: "v3", relativeDirectory: "v3/.example", port: 18083, httpAddressKey: "MELODY_HTTP_ADDRESS", integrationDemos: false, showcaseProbes: exampleShowcaseProbes{cors: true, gzip: true, validation: true, staticCache: true}, sessionRestartProbe: true, loginThrottleProbe: true, processServiceInventory: true, shutdownStreamProbe: true, requestSurfaceProbes: true, excludedStaticDoor: "/storage/object"},
    {number: 4, label: "v4", relativeDirectory: "v4/.example", port: 18094, httpAddressKey: "APP_HTTP_ADDRESS", integrationDemos: false, showcaseProbes: exampleShowcaseProbes{cors: true, gzip: true, validation: true, staticCache: true}, sessionRestartProbe: true, loginThrottleProbe: true, processServiceInventory: true, shutdownStreamProbe: true, requestSurfaceProbes: true, firewallDoors: true, csrfProbe: true, catalogueSliceProbes: true, excludedStaticDoor: "/outbox/status"},
}

/* an empty dsn, or one with no database segment, is answered unchanged */
func exampleMysqlDsn(major exampleMajor, mysqlDsn string) string {
    if "" == mysqlDsn {
        return ""
    }

    separatorIndex := strings.LastIndex(mysqlDsn, "/")
    if 0 > separatorIndex {
        return mysqlDsn
    }

    parameters := ""
    remainder := mysqlDsn[separatorIndex+1:]
    if parameterIndex := strings.Index(remainder, "?"); 0 <= parameterIndex {
        parameters = remainder[parameterIndex:]
    }

    return mysqlDsn[:separatorIndex+1] + exampleMysqlDatabase(major) + parameters
}

/* spelled as the example's .env and .dev/docker/mysql/init.sql spell it */
func exampleMysqlDatabase(major exampleMajor) string {
    return "melody_example_v" + strconv.Itoa(major.number)
}

/* the query, sslmode=disable on the shipped value, is carried across the swap */
func examplePostgresDsn(major exampleMajor, postgresDsn string) string {
    if "" == postgresDsn {
        return ""
    }

    parameters := ""
    remainder := postgresDsn
    if parameterIndex := strings.Index(remainder, "?"); 0 <= parameterIndex {
        parameters = remainder[parameterIndex:]
        remainder = remainder[:parameterIndex]
    }

    separatorIndex := strings.LastIndex(remainder, "/")
    if 0 > separatorIndex {
        return postgresDsn
    }

    return remainder[:separatorIndex+1] + exampleMysqlDatabase(major) + parameters
}

/* unset means all four; an empty value opts out; an unknown entry is a hard error */
func exampleMajorList() []exampleMajor {
    raw, isSet := os.LookupEnv(exampleMajorListVariable)
    if false == isSet {
        raw = exampleMajorListDefault
    }

    entries := strings.FieldsFunc(raw, func(candidate rune) bool {
        return ' ' == candidate || ',' == candidate || '\t' == candidate || '\n' == candidate
    })

    majors := make([]exampleMajor, 0, len(entries))

    for _, entry := range entries {
        number, convertErr := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(entry), "v"))
        if nil != convertErr {
            fail("%s: %q is not a melody major number", exampleMajorListVariable, entry)
        }

        major, exists := exampleMajorByNumber(number)
        if false == exists {
            fail("%s: melody has no major %d — expected one of 1, 2, 3, 4", exampleMajorListVariable, number)
        }

        majors = append(majors, major)
    }

    return majors
}

func exampleMajorByNumber(number int) (exampleMajor, bool) {
    for _, major := range exampleMajorCatalog {
        if number == major.number {
            return major, true
        }
    }

    return exampleMajor{}, false
}

func exampleRepositoryDirectory() string {
    workingDirectory, workingDirectoryErr := os.Getwd()
    if nil != workingDirectoryErr {
        fail("example application: resolve the working directory: %v", workingDirectoryErr)
    }

    return filepath.Clean(filepath.Join(workingDirectory, "..", ".."))
}

func (instance exampleMajor) directory() string {
    return filepath.Join(exampleRepositoryDirectory(), instance.relativeDirectory)
}

func (instance exampleMajor) baseUrl() string {
    return fmt.Sprintf("http://127.0.0.1:%d", instance.port)
}

/* built untagged into a workspace beside its own .env: melody_env_embedded would ignore the .env.local written there */
func runExampleApplicationCheck(major exampleMajor, redisAddress string, mysqlDsn string, postgresDsn string) {
    /* the dsn the caller passes names v3's database whatever major is driven */
    mysqlDsn = exampleMysqlDsn(major, mysqlDsn)

    workspace := filepath.Join(os.TempDir(), "melody-e2e-example-"+major.label)

    prepareExampleWorkspace(major, workspace)
    removeWorkspaceOnFailure := pushFailureCleanup(func() {
        _ = os.RemoveAll(workspace)
    })
    defer func() {
        removeWorkspaceOnFailure()
        _ = os.RemoveAll(workspace)
    }()

    requireFreeExamplePort(major)

    application := startExampleApplication(major, workspace)
    stopApplicationOnFailure := pushFailureCleanup(application.kill)

    waitForExampleReadiness(major, application)
    pass("[%s] built from %s and answered %s on port %d", major.label, major.relativeDirectory, exampleReadinessRoute, major.port)

    runExampleHttpAssertions(major, application, redisAddress, mysqlDsn, postgresDsn)
    assertExampleCreatesConcurrentlyWithDistinctIdentifiers(major, redisAddress, mysqlDsn)

    if true == major.catalogueSliceProbes {
        runExampleCatalogueSliceAssertions(major, workspace, redisAddress, mysqlDsn)
    }
    runExampleCliAssertions(major, workspace)

    if true == major.processServiceInventory {
        assertExampleProcessServicesAreClassified(major, workspace)
    }

    if true == major.sessionRestartProbe {
        application = assertExampleSessionSurvivesRestart(major, workspace, application, &stopApplicationOnFailure)
    }

    assertExampleGracefulShutdown(major, application)

    stopApplicationOnFailure()
}

/* the caller's failure-cleanup slot moves to the new process, which is returned for the closing shutdown assertion */
func assertExampleSessionSurvivesRestart(
    major exampleMajor,
    workspace string,
    application *exampleApplication,
    stopApplicationOnFailure *func(),
) *exampleApplication {
    client := newExampleClient(major)

    signedIn := client.call("POST", exampleSignInRoute(major), "", "application/json", exampleCredentialBody(exampleUsername, examplePassword))
    if http.StatusOK != signedIn.statusCode {
        fail("[%s] the restart probe could not sign in (%d): %s", major.label, signedIn.statusCode, exampleTruncate(signedIn.body))
    }
    if nil == client.sessionCookie() {
        fail("[%s] the restart probe holds no session cookie after login", major.label)
    }

    granted := client.call("GET", exampleUserRoute, "", "", "")
    if http.StatusOK != granted.statusCode {
        fail("[%s] %s answered %d to the fresh session before the restart, wanted 200", major.label, exampleUserRoute, granted.statusCode)
    }

    assertExampleGracefulShutdown(major, application)
    (*stopApplicationOnFailure)()

    restarted := startExampleApplication(major, workspace)
    *stopApplicationOnFailure = pushFailureCleanup(restarted.kill)

    waitForExampleReadiness(major, restarted)

    replayed := client.call("GET", exampleUserRoute, "", "", "")
    if http.StatusOK != replayed.statusCode {
        fail(
            "[%s] %s answered %d to the pre-restart session cookie, wanted 200 — the session did not survive the process (file-backed storage)\n%s",
            major.label,
            exampleUserRoute,
            replayed.statusCode,
            restarted.logTail(20),
        )
    }
    pass("[%s] the session cookie issued before the restart still admits after it (file-backed session storage)", major.label)

    return restarted
}

func prepareExampleWorkspace(major exampleMajor, workspace string) {
    if removeErr := os.RemoveAll(workspace); nil != removeErr {
        fail("[%s] example application: clear the workspace %s: %v", major.label, workspace, removeErr)
    }
    if makeErr := os.MkdirAll(workspace, 0o755); nil != makeErr {
        fail("[%s] example application: create the workspace %s: %v", major.label, workspace, makeErr)
    }

    directory := major.directory()
    if _, statErr := os.Stat(filepath.Join(directory, "go.mod")); nil != statErr {
        fail("[%s] example application: %s is not a go module: %v", major.label, directory, statErr)
    }

    build := exec.Command("go", "build", "-o", filepath.Join(workspace, "application"), ".")
    build.Dir = directory
    build.Env = exampleBuildEnvironment()

    if buildOutput, buildErr := build.CombinedOutput(); nil != buildErr {
        fail("[%s] example application: build %s: %v\n%s", major.label, directory, buildErr, buildOutput)
    }

    environmentFile, readErr := os.ReadFile(filepath.Join(directory, ".env"))
    if nil != readErr {
        fail("[%s] example application: read %s/.env: %v", major.label, directory, readErr)
    }
    if writeErr := os.WriteFile(filepath.Join(workspace, ".env"), environmentFile, 0o644); nil != writeErr {
        fail("[%s] example application: write the workspace .env: %v", major.label, writeErr)
    }

    /* the browser assets are built at container start, so their absence is named here rather than read downstream as bare 404s */
    if _, statErr := os.Stat(filepath.Join(directory, "assets", "package.json")); nil == statErr {
        producedPathList := []string{
            filepath.Join("public", "assets", "app.js"),
            filepath.Join("public", "favicon.ico"),
            filepath.Join("public", "assets", "favicon.svg"),
            filepath.Join("public", "assets", "logo.png"),
            filepath.Join("public", "assets", "apple-touch-icon.png"),
        }

        for _, producedPath := range producedPathList {
            if _, producedErr := os.Stat(filepath.Join(directory, producedPath)); nil != producedErr {
                fail("[%s] example application: %s has a frontend source in assets/ but %s was never produced — run `cd %s/assets && npm ci && npm run build` (the container entrypoint does this per major at startup): %v", major.label, major.relativeDirectory, producedPath, major.relativeDirectory, producedErr)
            }
        }
    }

    if copyErr := os.CopyFS(filepath.Join(workspace, "public"), os.DirFS(filepath.Join(directory, "public"))); nil != copyErr {
        fail("[%s] example application: copy the public directory: %v", major.label, copyErr)
    }

    override := fmt.Sprintf("%s=:%d\n", major.httpAddressKey, major.port)
    if true == major.catalogueSliceProbes {
        override = override + fmt.Sprintf("%s=%s\n", exampleStreamRevisionKey, exampleStreamRevisionInterval)
    }
    if writeErr := os.WriteFile(filepath.Join(workspace, ".env.local"), []byte(override), 0o644); nil != writeErr {
        fail("[%s] example application: write the workspace .env.local: %v", major.label, writeErr)
    }
}

func exampleBuildEnvironment() []string {
    environment := []string{
        "PATH=" + os.Getenv("PATH"),
        "HOME=" + os.Getenv("HOME"),
        "GOWORK=off",
    }

    if cache := os.Getenv("GOCACHE"); "" != cache {
        environment = append(environment, "GOCACHE="+cache)
    }
    if modules := os.Getenv("GOMODCACHE"); "" != modules {
        environment = append(environment, "GOMODCACHE="+modules)
    }
    if flags := os.Getenv("GOFLAGS"); "" != flags {
        environment = append(environment, "GOFLAGS="+flags)
    }

    return environment
}

/* the backend variables are withheld, so the application runs configured as it ships */
func exampleRunEnvironment() []string {
    return []string{
        "PATH=" + os.Getenv("PATH"),
        "HOME=" + os.Getenv("HOME"),
    }
}

/* Wait is called once, in the goroutine, so the readiness loop and the shutdown assertion can both observe the exit */
type exampleApplication struct {
    major    exampleMajor
    command  *exec.Cmd
    exitList chan error
    logPath  string
}

func (instance *exampleApplication) kill() {
    if nil == instance.command || nil == instance.command.Process {
        return
    }

    _ = instance.command.Process.Kill()
}

func (instance *exampleApplication) logTail(lines int) string {
    content, readErr := os.ReadFile(instance.logPath)
    if nil != readErr {
        return fmt.Sprintf("(the application log at %s could not be read: %v)", instance.logPath, readErr)
    }

    all := strings.Split(strings.TrimRight(string(content), "\n"), "\n")
    if len(all) > lines {
        all = all[len(all)-lines:]
    }

    return strings.Join(all, "\n")
}

/* a leftover application would answer every probe and the section would never exercise the fresh binary */
func requireFreeExamplePort(major exampleMajor) {
    connection, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", major.port), time.Second)
    if nil != dialErr {
        return
    }

    _ = connection.Close()

    fail(
        "[%s] example application: port %d is already served — a leftover process from an interrupted run would answer for the binary under test; kill it first",
        major.label,
        major.port,
    )
}

func startExampleApplication(major exampleMajor, workspace string) *exampleApplication {
    logPath := filepath.Join(workspace, "e2e-application.log")

    logFile, createErr := os.Create(logPath)
    if nil != createErr {
        fail("[%s] example application: create the application log: %v", major.label, createErr)
    }
    defer func() {
        _ = logFile.Close()
    }()

    command := exec.Command(filepath.Join(workspace, "application"))
    command.Dir = workspace
    command.Env = exampleRunEnvironment()
    command.Stdout = logFile
    command.Stderr = logFile

    if startErr := command.Start(); nil != startErr {
        fail("[%s] example application: start the built binary: %v", major.label, startErr)
    }

    application := &exampleApplication{
        major:    major,
        command:  command,
        exitList: make(chan error, 1),
        logPath:  logPath,
    }

    go func() {
        application.exitList <- command.Wait()
    }()

    return application
}

/* an application that died at boot must produce a boot diagnostic, not a readiness timeout */
func waitForExampleReadiness(major exampleMajor, application *exampleApplication) {
    client := &http.Client{Timeout: 2 * time.Second}
    deadline := time.Now().Add(60 * time.Second)

    for time.Now().Before(deadline) {
        select {
        case exitErr := <-application.exitList:
            fail(
                "[%s] example application: the process exited during boot (%v), so nothing below was exercised\n%s",
                major.label,
                exitErr,
                application.logTail(20),
            )
        default:
        }

        response, responseErr := client.Get(major.baseUrl() + exampleReadinessRoute)
        if nil == responseErr {
            _, _ = io.Copy(io.Discard, response.Body)
            _ = response.Body.Close()

            if http.StatusOK == response.StatusCode {
                return
            }
        }

        time.Sleep(200 * time.Millisecond)
    }

    fail(
        "[%s] example application: %s never answered 200 within the readiness budget, so nothing below was exercised\n%s",
        major.label,
        exampleReadinessRoute,
        application.logTail(20),
    )
}

/* redirects are never followed: the 302s are the assertions themselves */
type exampleClient struct {
    major  exampleMajor
    client *http.Client
    jar    *cookiejar.Jar
}

func newExampleClient(major exampleMajor) *exampleClient {
    jar, jarErr := cookiejar.New(nil)
    if nil != jarErr {
        fail("[%s] example application: open a cookie jar: %v", major.label, jarErr)
    }

    return &exampleClient{
        major: major,
        jar:   jar,
        client: &http.Client{
            Timeout:   10 * time.Second,
            Jar:       jar,
            Transport: newOriginStatingTransport(),
            CheckRedirect: func(request *http.Request, previous []*http.Request) error {
                return http.ErrUseLastResponse
            },
        },
    }
}

type exampleResponse struct {
    statusCode int
    location   string
    body       string
    cookieList []*http.Cookie
    headerList http.Header
}

/* joined as a raw string so an encoded traversal ("%2e%2e") reaches the application still encoded */
func (instance *exampleClient) call(method string, path string, accept string, contentType string, body string) exampleResponse {
    return instance.callWithHeaderList(method, path, accept, contentType, nil, body)
}

/* an explicit Accept-Encoding switches off the transport's transparent gunzip, so the wire bytes arrive as sent */
func (instance *exampleClient) callWithHeaderList(method string, path string, accept string, contentType string, headerList map[string]string, body string) exampleResponse {
    var reader io.Reader
    if "" != body {
        reader = strings.NewReader(body)
    }

    request, requestErr := http.NewRequest(method, instance.major.baseUrl()+path, reader)
    if nil != requestErr {
        fail("[%s] example application: build a %s %s request: %v", instance.major.label, method, path, requestErr)
    }

    if "" != accept {
        request.Header.Set("Accept", accept)
    }
    if "" != contentType {
        request.Header.Set("Content-Type", contentType)
    }
    for headerName, headerValue := range headerList {
        request.Header.Set(headerName, headerValue)
    }

    response, responseErr := instance.client.Do(request)
    if nil != responseErr {
        fail("[%s] example application: %s %s: %v", instance.major.label, method, path, responseErr)
    }
    defer func() {
        _ = response.Body.Close()
    }()

    payload, readErr := io.ReadAll(response.Body)
    if nil != readErr {
        fail("[%s] example application: read the %s %s body: %v", instance.major.label, method, path, readErr)
    }

    return exampleResponse{
        statusCode: response.StatusCode,
        location:   response.Header.Get("Location"),
        body:       string(payload),
        cookieList: response.Cookies(),
        headerList: response.Header,
    }
}

func (instance *exampleClient) sessionCookie() *http.Cookie {
    base, parseErr := url.Parse(instance.major.baseUrl())
    if nil != parseErr {
        fail("[%s] example application: parse the base url: %v", instance.major.label, parseErr)
    }

    for _, cookie := range instance.jar.Cookies(base) {
        if exampleSessionCookie == cookie.Name {
            return cookie
        }
    }

    return nil
}

/* the root rule is anchored at "^/$", so /index.html needs a rule of its own */
const (
    exampleRoutesRoute        = "/routes/"
    exampleRoutesRouteNoSlash = "/routes"
    exampleMissingRoute       = "/assets/no-such-route/"
    exampleLoginRoute         = "/login/"
    exampleLoginDoorRoute     = "/login/check/"
    exampleLogoutRoute        = "/logout/"
    exampleHealthRoute        = "/health"
    exampleIndexFileRoute     = "/index.html"
    exampleUserRoute          = "/categories/api/read/"
    exampleAdminRoute         = "/users/api/read/"
    exampleStaticAsset        = "/assets/app.css"
    exampleFrontendBundle     = "/assets/app.js"
)

/* a ceiling past the 30 writes a minute, so a missing throttle fails with a number instead of never ending */
const exampleLoginThrottleAttemptCeiling = 60

/* produced by assets/sync-icons.mjs from <root>/.assets, git-ignored under every example */
var exampleSyncedIconList = []string{
    "/favicon.ico",
    "/assets/favicon.svg",
    "/assets/logo.png",
    "/assets/apple-touch-icon.png",
}

func runExampleHttpAssertions(major exampleMajor, application *exampleApplication, redisAddress string, mysqlDsn string, postgresDsn string) {
    client := newExampleClient(major)

    assertExamplePublicRoutes(major, client)
    assertExampleBrowserAssets(major, client)
    assertExampleAnonymousRejection(major, client)
    assertExampleLoginFlow(major, client)
    assertExampleSignInRefusesAFormBody(major, redisAddress)

    if true == major.loginThrottleProbe {
        assertExampleLoginIsThrottled(major, client, redisAddress)
    }

    assertExampleStaticTraversal(major, client)

    /* before the integration demos: their rate-limit subsection resets the counters these probes spend */
    runExampleShowcaseAssertions(major, application, redisAddress)

    if true == major.requestSurfaceProbes {
        runExampleRequestSurfaceAssertions(major, application)
    }

    if true == major.csrfProbe {
        assertExampleCsrf(major)
    }

    assertExampleTextPlainErrorsAreReadable(major)

    /* the demo routes sit under the ROLE_USER catch-all, so they run with the session the login established */
    if true == major.integrationDemos {
        runExampleIntegrationAssertions(major, client, application, redisAddress, mysqlDsn, postgresDsn)
    }

    assertExampleLogout(major, client)
}

func assertExamplePublicRoutes(major exampleMajor, client *exampleClient) {
    listing := client.call("GET", exampleRoutesRoute, "", "", "")
    if http.StatusOK != listing.statusCode {
        fail("[%s] %s answered %d, wanted 200 from the public route listing", major.label, exampleRoutesRoute, listing.statusCode)
    }
    /* an error page answers 200 too, so the route table itself is looked for in the body */
    signInRouteName := "example.login.submit"
    if true == major.firewallDoors {
        signInRouteName = "example.login.check"
    }
    if false == strings.Contains(listing.body, signInRouteName) {
        fail("[%s] %s answered 200 without the route table in it: %s", major.label, exampleRoutesRoute, exampleTruncate(listing.body))
    }
    pass("[%s] the public route listing served the booted route table", major.label)

    /* the url generator emits patterns without the trailing slash */
    withoutSlash := client.call("GET", exampleRoutesRouteNoSlash, "", "", "")
    if http.StatusOK != withoutSlash.statusCode {
        fail(
            "[%s] %s (the form the url generator emits) answered %d while %s answered 200",
            major.label,
            exampleRoutesRouteNoSlash,
            withoutSlash.statusCode,
            exampleRoutesRoute,
        )
    }
    pass("[%s] both %s and the generator's %s resolve to the same route", major.label, exampleRoutesRoute, exampleRoutesRouteNoSlash)

    /* under a public prefix: elsewhere the ROLE_USER catch-all answers before the not-found handler */
    missing := client.call("GET", exampleMissingRoute, "", "", "")
    if http.StatusNotFound != missing.statusCode {
        fail("[%s] %s answered %d, wanted 404 from the not-found handler", major.label, exampleMissingRoute, missing.statusCode)
    }
    pass("[%s] an unrouted path under a public prefix answered 404", major.label)

    health := client.call("GET", exampleHealthRoute, "", "", "")
    if http.StatusOK != health.statusCode {
        fail(
            "[%s] %s answered %d to an anonymous probe, wanted 200: a monitoring system cannot authenticate, so the readiness route has to sit outside the catch-all",
            major.label,
            exampleHealthRoute,
            health.statusCode,
        )
    }
    if false == strings.Contains(health.body, "\"status\"") {
        fail("[%s] %s answered 200 without the health payload in it: %s", major.label, exampleHealthRoute, exampleTruncate(health.body))
    }
    pass("[%s] the monitoring probe answered %s anonymously", major.label, exampleHealthRoute)

    indexFile := client.call("GET", exampleIndexFileRoute, "", "", "")
    if http.StatusOK != indexFile.statusCode {
        fail(
            "[%s] %s answered %d while / is public: the two spellings of one page must carry one policy",
            major.label,
            exampleIndexFileRoute,
            indexFile.statusCode,
        )
    }
    pass("[%s] %s carries the same public policy as the root it serves", major.label, exampleIndexFileRoute)
}

func assertExampleAnonymousRejection(major exampleMajor, client *exampleClient) {
    anonymous := client.call("GET", exampleUserRoute, "", "", "")
    if http.StatusUnauthorized != anonymous.statusCode {
        fail("[%s] %s answered %d to an anonymous request, wanted 401", major.label, exampleUserRoute, anonymous.statusCode)
    }
    pass("[%s] the protected route rejected the anonymous request with 401", major.label)

    /* the same route asked for html goes through the entry point instead, which redirects to the login page */
    browser := client.call("GET", exampleUserRoute, "text/html", "", "")
    if http.StatusFound != browser.statusCode {
        fail("[%s] %s answered %d to an html request, wanted 302 from the login entry point", major.label, exampleUserRoute, browser.statusCode)
    }
    if false == strings.HasPrefix(browser.location, exampleLoginRoute) {
        fail("[%s] the login entry point redirected to %q, wanted %s", major.label, browser.location, exampleLoginRoute)
    }
    pass("[%s] an html request for the protected route redirected to %s", major.label, exampleLoginRoute)
}

func assertExampleLoginFlow(major exampleMajor, client *exampleClient) {
    rejected := client.call("POST", exampleSignInRoute(major), "", "application/json", exampleCredentialBody(exampleUsername, exampleWrongPassword))
    if http.StatusUnauthorized != rejected.statusCode {
        fail("[%s] login with a wrong password answered %d, wanted 401: %s", major.label, rejected.statusCode, exampleTruncate(rejected.body))
    }
    if nil != client.sessionCookie() {
        fail("[%s] login with a wrong password handed out a session cookie", major.label)
    }
    pass("[%s] login with a wrong password was refused and issued no session", major.label)

    accepted := client.call("POST", exampleSignInRoute(major), "", "application/json", exampleCredentialBody(exampleUsername, examplePassword))
    if http.StatusOK != accepted.statusCode {
        fail("[%s] login answered %d, wanted 200: %s", major.label, accepted.statusCode, exampleTruncate(accepted.body))
    }
    pass("[%s] login with the seeded credentials was accepted", major.label)

    /* the seeded account holds ROLE_USER only, so the door lands it on the catalogue, the page its role opens, and not on the product list its role is refused */
    if false == strings.Contains(accepted.body, `"redirectUrl":"/catalogue"`) {
        fail("[%s] login answered the ROLE_USER account a landing other than the catalogue: %s", major.label, exampleTruncate(accepted.body))
    }
    pass("[%s] login landed the ROLE_USER account on the catalogue", major.label)

    issued := exampleSetCookie(accepted.cookieList)
    if nil == issued {
        fail("[%s] login answered 200 without setting the %s cookie, so no session was published", major.label, exampleSessionCookie)
    }
    if "" == issued.Value {
        fail("[%s] login set an empty %s cookie", major.label, exampleSessionCookie)
    }
    if false == issued.HttpOnly {
        fail("[%s] the session cookie was set without HttpOnly, so script can read the session id", major.label)
    }
    if http.SameSiteDefaultMode == issued.SameSite {
        fail("[%s] the session cookie carries no SameSite attribute", major.label)
    }
    pass("[%s] the session cookie is HttpOnly and carries SameSite=%s", major.label, exampleSameSiteName(issued.SameSite))

    if nil == client.sessionCookie() {
        fail("[%s] the cookie jar did not keep the session cookie, so the flow below would not be a session flow", major.label)
    }

    granted := client.call("GET", exampleUserRoute, "", "", "")
    if http.StatusOK != granted.statusCode {
        fail("[%s] %s answered %d after login, wanted 200 — the session did not survive the round trip", major.label, exampleUserRoute, granted.statusCode)
    }
    if false == strings.Contains(granted.body, "cat-1") {
        fail("[%s] %s answered 200 after login without its payload: %s", major.label, exampleUserRoute, exampleTruncate(granted.body))
    }
    pass("[%s] the session loaded from the cookie admitted the protected route", major.label)

    /* a 401 here would mean the session was not loaded, proving nothing about authorization */
    forbidden := client.call("GET", exampleAdminRoute, "", "", "")
    if http.StatusForbidden != forbidden.statusCode {
        fail(
            "[%s] %s answered %d to the ROLE_USER session, wanted 403 (401 would mean the session was not loaded)",
            major.label,
            exampleAdminRoute,
            forbidden.statusCode,
        )
    }
    pass("[%s] the admin route answered 403 to the authenticated non-admin session", major.label)

    /* the landing is a page the role opens, carrying the viewer's roles the page hides its links by; the page the role is refused offers the way out rather than a bare refusal */
    catalogue := client.call("GET", "/catalogue/", "text/html", "", "")
    if http.StatusOK != catalogue.statusCode || false == strings.Contains(catalogue.body, `window.melodyViewer = JSON.parse('{"roles":["ROLE_USER"]}')`) {
        fail("[%s] /catalogue/ answered %d to the ROLE_USER session without its viewer: %s", major.label, catalogue.statusCode, exampleTruncate(catalogue.body))
    }
    pass("[%s] the catalogue answered the ROLE_USER session with its viewer's roles", major.label)

    refusedPage := client.call("GET", "/products/", "text/html", "", "")
    logoutExit := regexp.MustCompile(regexp.QuoteMeta(`href="/logout/">Log out<`))
    if true == major.firewallDoors {
        /* the logout door checks the csrf token, so the refusal page's form carries the session's */
        logoutExit = regexp.MustCompile(`action="/logout/" class="d-inline"><input name="_csrf_token" type="hidden" value="[A-Za-z0-9_-]+"/><button class="btn btn-primary" type="submit">Log out<`)
    }
    if http.StatusForbidden != refusedPage.statusCode || false == logoutExit.MatchString(refusedPage.body) || false == strings.Contains(refusedPage.body, `href="/catalogue/">Home<`) {
        fail("[%s] /products/ answered %d to the ROLE_USER session without the refusal page's exits: %s", major.label, refusedPage.statusCode, exampleTruncate(refusedPage.body))
    }
    pass("[%s] the product list refused the ROLE_USER session with a page offering the catalogue and the logout", major.label)
}

/* asserted on content: a static surface answers 200 for an empty file too */
func assertExampleBrowserAssets(major exampleMajor, client *exampleClient) {
    for _, iconPath := range exampleSyncedIconList {
        icon := client.call("GET", iconPath, "", "", "")

        if http.StatusOK != icon.statusCode {
            fail("[%s] %s answered %d, wanted 200 — the icon is copied out of <root>/.assets by assets/sync-icons.mjs, which `npm run build` runs", major.label, iconPath, icon.statusCode)
        }
        if 0 == len(icon.body) {
            fail("[%s] %s answered 200 with an empty body — the file is present and truncated, which every status-code check reports as served", major.label, iconPath)
        }
    }
    pass("[%s] the %d shared icons are served whole", major.label, len(exampleSyncedIconList))

    bundle := client.call("GET", exampleFrontendBundle, "", "", "")
    if http.StatusOK != bundle.statusCode {
        fail("[%s] %s answered %d, wanted 200 — the browser interface is dead without it; the bundle is built from assets/app.ts by `npm run build`", major.label, exampleFrontendBundle, bundle.statusCode)
    }

    /* every page calls window.melodyExample, and the bundle hides the links the viewer's roles do not open */
    for _, expected := range []string{"melodyExample", "melodyRoutes", "melodyViewer", "data-requires-role"} {
        if false == strings.Contains(bundle.body, expected) {
            fail("[%s] %s answered 200 but carries no %q — it is not the example's bundle", major.label, exampleFrontendBundle, expected)
        }
    }
    /* the harness runs no script, so the hiding rule is pinned as written, unminified */
    if false == exampleRoleVisibilityRulePattern.MatchString(bundle.body) {
        fail("[%s] %s does not carry the role rule as app.ts writes it — viewerHoldsRole reading window.melodyViewer.roles and applyRoleVisibility hiding a data-requires-role link only from a viewer without its role", major.label, exampleFrontendBundle)
    }
    if false == exampleRoleVisibilityReadyPattern.MatchString(bundle.body) {
        fail("[%s] %s does not run applyRoleVisibility on document ready, so no page hides a marked link", major.label, exampleFrontendBundle)
    }
    pass("[%s] the frontend bundle is served and installs window.melodyExample (%d bytes)", major.label, len(bundle.body))

    /* the generator reads the manifest as an object under "routes"; a bare array builds it empty */
    loginPage := client.call("GET", exampleLoginRoute, "", "", "")
    if http.StatusOK != loginPage.statusCode {
        fail("[%s] %s answered %d, wanted 200", major.label, exampleLoginRoute, loginPage.statusCode)
    }
    if false == strings.Contains(loginPage.body, `window.melodyRoutes = JSON.parse('{"routes":[`) {
        fail("[%s] %s does not carry the route manifest in the envelope shape the frontend RouteGenerator reads", major.label, exampleLoginRoute)
    }
    if false == strings.Contains(loginPage.body, `src="`+exampleFrontendBundle+`"`) {
        fail("[%s] %s does not load %s, so nothing installs window.melodyExample", major.label, exampleLoginRoute, exampleFrontendBundle)
    }
    pass("[%s] the login page carries the route manifest envelope and loads the bundle", major.label)
}

/* the answer must change from 401 to 429, since a wrong password refuses on its own; the budget is reset on the way in and out */
func assertExampleLoginIsThrottled(major exampleMajor, client *exampleClient, redisAddress string) {
    if "" == redisAddress {
        skip("[%s] REDIS_ADDRESS is cleared, so the login throttle has no limiter behind it and was not asserted", major.label)

        return
    }

    label := fmt.Sprintf("[%s] login throttle", major.label)
    prefix := exampleMajorRateLimitPrefix(major)

    resetExampleRateLimitCounters(label, redisAddress, prefix)
    defer resetExampleRateLimitCounters(label, redisAddress, prefix)

    acceptedCount := 0
    throttledAt := 0

    for attempt := 1; attempt <= exampleLoginThrottleAttemptCeiling; attempt++ {
        response := client.call("POST", exampleSignInRoute(major), "", "application/json", exampleCredentialBody(fmt.Sprintf("throttle-probe-%d", attempt), exampleWrongPassword))

        if http.StatusTooManyRequests == response.statusCode {
            throttledAt = attempt

            break
        }

        if http.StatusUnauthorized != response.statusCode {
            fail(
                "[%s] the %d%s login attempt answered %d, wanted 401 or 429: %s",
                major.label, attempt, exampleOrdinalSuffix(attempt), response.statusCode, exampleTruncate(response.body),
            )
        }

        acceptedCount = acceptedCount + 1
    }

    if 0 == throttledAt {
        fail(
            "[%s] %d wrong-password logins in a row were all answered 401 — the login submit is not behind the write budget",
            major.label, exampleLoginThrottleAttemptCeiling,
        )
    }

    if 0 == acceptedCount {
        fail(
            "[%s] the very first login attempt answered 429, so the budget was already spent and nothing about the login door was measured",
            major.label,
        )
    }

    pass("[%s] the login submit is throttled: %d attempts answered 401 and the next answered 429", major.label, acceptedCount)
}

func exampleOrdinalSuffix(number int) string {
    if 11 <= number%100 && 13 >= number%100 {
        return "th"
    }

    switch number % 10 {
    case 1:
        return "st"
    case 2:
        return "nd"
    case 3:
        return "rd"
    }

    return "th"
}

/* the served asset is asserted first, or a disabled static surface would pass every traversal probe with a 404 */
func assertExampleStaticTraversal(major exampleMajor, client *exampleClient) {
    asset := client.call("GET", exampleStaticAsset, "", "", "")
    if http.StatusOK != asset.statusCode {
        fail("[%s] %s answered %d, wanted 200 — the static surface the traversal probes target is not being served", major.label, exampleStaticAsset, asset.statusCode)
    }
    pass("[%s] the static surface serves %s (the traversal probes below have a live target)", major.label, exampleStaticAsset)

    probeList := []struct {
        path   string
        leaked string
        what   string
    }{
        {path: "/assets/%2e%2e/%2e%2e/go.mod", leaked: "module github.com/precision-soft/melody", what: "the example's own go.mod one level above the public directory"},
        {path: "/assets/%2e%2e/%2e%2e/%2e%2e/%2e%2e/%2e%2e/etc/passwd", leaked: "root:x:", what: "/etc/passwd through the assets prefix"},
        {path: "/%2e%2e%2f%2e%2e%2fetc/passwd", leaked: "root:x:", what: "/etc/passwd from the root of the application"},
    }

    for _, probe := range probeList {
        response := client.call("GET", probe.path, "", "", "")

        if http.StatusOK == response.statusCode {
            fail("[%s] %s answered 200 — an encoded traversal reached %s", major.label, probe.path, probe.what)
        }
        if true == strings.Contains(response.body, probe.leaked) {
            fail("[%s] %s leaked %s in a %d response", major.label, probe.path, probe.what, response.statusCode)
        }
    }

    pass("[%s] %d encoded ../ traversal attempts stayed inside the public directory", major.label, len(probeList))
}

func exampleSignInRoute(major exampleMajor) string {
    if true == major.firewallDoors {
        return exampleLoginDoorRoute
    }

    return exampleLoginRoute
}

func assertExampleLogout(major exampleMajor, client *exampleClient) {
    var loggedOut exampleResponse
    if true == major.firewallDoors {
        for _, method := range []string{"GET", "HEAD"} {
            if ignored := client.call(method, exampleLogoutRoute, "", "", ""); http.StatusNotFound != ignored.statusCode {
                fail("[%s] %s %s answered %d, wanted 404: the door serves POST alone and no route may stand on its path", major.label, method, exampleLogoutRoute, ignored.statusCode)
            }
        }

        if ignored := client.call("GET", exampleLoginDoorRoute, "", "", ""); http.StatusNotFound != ignored.statusCode {
            fail("[%s] GET %s answered %d, wanted 404", major.label, exampleLoginDoorRoute, ignored.statusCode)
        }

        pass("[%s] a safe method on a firewall door's path answered 404", major.label)

        loggedOut = client.call("POST", exampleLogoutRoute, "text/html", "", "")
    } else {
        loggedOut = client.call("GET", exampleLogoutRoute, "", "", "")
    }
    if http.StatusFound != loggedOut.statusCode {
        fail("[%s] %s answered %d, wanted 302", major.label, exampleLogoutRoute, loggedOut.statusCode)
    }
    if "/" != loggedOut.location {
        fail("[%s] %s redirected to %q, wanted /", major.label, exampleLogoutRoute, loggedOut.location)
    }
    pass("[%s] logout redirected to /", major.label)

    /* the jar still holds the cookie, so the protected route has to answer 401 again */
    after := client.call("GET", exampleUserRoute, "", "", "")
    if http.StatusUnauthorized != after.statusCode {
        fail(
            "[%s] %s answered %d after logout, wanted 401 — the session id the client still holds still authenticates",
            major.label,
            exampleUserRoute,
            after.statusCode,
        )
    }
    pass("[%s] the session the client still names no longer admits the protected route", major.label)
}

func exampleCredentialBody(username string, password string) string {
    payload, marshalErr := json.Marshal(map[string]string{
        "username": username,
        "password": password,
    })
    if nil != marshalErr {
        fail("example application: encode the login body: %v", marshalErr)
    }

    return string(payload)
}

func exampleSetCookie(cookieList []*http.Cookie) *http.Cookie {
    for _, cookie := range cookieList {
        if exampleSessionCookie == cookie.Name {
            return cookie
        }
    }

    return nil
}

func exampleSameSiteName(sameSite http.SameSite) string {
    switch sameSite {
    case http.SameSiteLaxMode:
        return "Lax"
    case http.SameSiteStrictMode:
        return "Strict"
    case http.SameSiteNoneMode:
        return "None"
    default:
        return "Default"
    }
}

func exampleTruncate(body string) string {
    body = strings.ReplaceAll(body, "\n", " ")
    if 200 < len(body) {
        return body[:200] + "…"
    }

    return body
}

var exampleAnsiPattern = regexp.MustCompile("\x1b\\[[0-9;]*[a-zA-Z]")

/* the flag layer is exercised through debug:router, the one command declaring the standard flag set in every major */
func runExampleCliAssertions(major exampleMajor, workspace string) {
    information := runExampleCommand(major, workspace, "app:info")

    expectedAddress := fmt.Sprintf("http_address: :%d", major.port)
    if false == strings.Contains(information, expectedAddress) {
        fail(
            "[%s] app:info reported no %q, so the workspace .env.local never reached the running configuration:\n%s",
            major.label,
            expectedAddress,
            exampleTail(information, 20),
        )
    }
    if false == exampleReportsPositiveCount(information, "routes:") {
        fail("[%s] app:info reported no routes, so the command booted an empty application:\n%s", major.label, exampleTail(information, 20))
    }
    pass("[%s] app:info booted the same configuration over the command line (http_address :%d)", major.label, major.port)

    products := runExampleCommand(major, workspace, "product:list")
    for _, expected := range []string{"NAME", "CREATED_AT", "prod-1"} {
        if false == strings.Contains(products, expected) {
            fail("[%s] product:list printed no %q:\n%s", major.label, expected, exampleTail(products, 20))
        }
    }
    pass("[%s] product:list resolved its services and printed the seeded catalogue", major.label)

    routerOutput := runExampleCommand(major, workspace, "debug:router", "--format=json", "--limit=2")

    var envelope struct {
        Data struct {
            Items []struct {
                Name    string `json:"name"`
                Pattern string `json:"pattern"`
            } `json:"items"`
            Total int `json:"total"`
            Limit int `json:"limit"`
        } `json:"data"`
    }

    document := exampleJsonDocument(routerOutput)
    if decodeErr := json.NewDecoder(strings.NewReader(document)).Decode(&envelope); nil != decodeErr {
        fail("[%s] debug:router --format=json emitted no decodable envelope (%v):\n%s", major.label, decodeErr, exampleTail(routerOutput, 20))
    }

    if 2 != envelope.Data.Limit {
        fail("[%s] debug:router echoed limit=%d, wanted the 2 that was passed", major.label, envelope.Data.Limit)
    }
    if 2 != len(envelope.Data.Items) {
        fail("[%s] debug:router --limit=2 emitted %d items, wanted 2", major.label, len(envelope.Data.Items))
    }
    /* a total not past the limit would make the truncation vacuous */
    if 2 >= envelope.Data.Total {
        fail("[%s] debug:router reported total=%d, so --limit=2 truncated nothing", major.label, envelope.Data.Total)
    }
    pass("[%s] debug:router --format=json --limit=2 truncated %d routes to 2 (the flag layer)", major.label, envelope.Data.Total)
}

func runExampleCommand(major exampleMajor, workspace string, arguments ...string) string {
    command := exec.Command(filepath.Join(workspace, "application"), arguments...)
    command.Dir = workspace
    command.Env = exampleRunEnvironment()

    output, runErr := command.CombinedOutput()
    plain := exampleStripAnsi(string(output))

    if nil != runErr {
        fail("[%s] %s exited %v:\n%s", major.label, strings.Join(arguments, " "), runErr, exampleTail(plain, 20))
    }

    return plain
}

/* the boot logs json lines before the envelope, so the document is the last line carrying the meta key; "{" alone opens a json-pretty one */
func exampleJsonDocument(output string) string {
    lines := strings.Split(output, "\n")

    for index := len(lines) - 1; 0 <= index; index = index - 1 {
        trimmed := strings.TrimSpace(lines[index])
        if false == strings.HasPrefix(trimmed, "{") {
            continue
        }

        probe := struct {
            Meta *struct {
                Command string `json:"command"`
            } `json:"meta"`
        }{}

        if decodeErr := json.Unmarshal([]byte(trimmed), &probe); nil != decodeErr {
            continue
        }

        if nil == probe.Meta {
            continue
        }

        return trimmed
    }

    for index, line := range lines {
        if "{" == strings.TrimSpace(line) {
            return strings.Join(lines[index:], "\n")
        }
    }

    return output
}

func exampleReportsPositiveCount(output string, label string) bool {
    for _, line := range strings.Split(output, "\n") {
        trimmed := strings.TrimSpace(line)
        if false == strings.HasPrefix(trimmed, label) {
            continue
        }

        count, convertErr := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(trimmed, label)))
        if nil == convertErr && 0 < count {
            return true
        }
    }

    return false
}

func exampleTail(output string, lines int) string {
    all := strings.Split(strings.TrimRight(output, "\n"), "\n")
    if len(all) > lines {
        all = all[len(all)-lines:]
    }

    return strings.Join(all, "\n")
}

/* probed just before the signal, so an application that already left cannot pass the exit-status assertion */
func assertExampleGracefulShutdown(major exampleMajor, application *exampleApplication) {
    client := &http.Client{Timeout: 2 * time.Second}

    response, responseErr := client.Get(major.baseUrl() + exampleReadinessRoute)
    if nil != responseErr {
        fail("[%s] example application: the application had already stopped serving before the SIGINT (%v), so the graceful path was not exercised", major.label, responseErr)
    }
    _, _ = io.Copy(io.Discard, response.Body)
    _ = response.Body.Close()

    var heldStream *http.Response
    if true == major.shutdownStreamProbe {
        heldStream = openExampleShutdownStream(major)
    }

    signalledAt := time.Now()
    if signalErr := application.command.Process.Signal(os.Interrupt); nil != signalErr {
        fail("[%s] example application: send SIGINT: %v", major.label, signalErr)
    }

    select {
    case exitErr := <-application.exitList:
        if nil != exitErr {
            fail("[%s] one SIGINT while serving http exited %v, wanted a zero exit\n%s", major.label, exitErr, application.logTail(20))
        }

        pass("[%s] one SIGINT while serving http exited 0 with no SIGKILL needed", major.label)

        if nil != heldStream {
            assertExampleShutdownReleasedTheStream(major, heldStream, time.Since(signalledAt))
        }
    case <-time.After(30 * time.Second):
        application.kill()
        <-application.exitList

        fail("[%s] the application was still running 30s after one SIGINT and had to be SIGKILLed\n%s", major.label, application.logTail(20))
    }
}

/* well under the 5s DefaultHttpShutdownTimeout, so an exit inside it means the hub closed the stream */
const exampleShutdownStreamCeiling = 3 * time.Second

/* the body is registered for release on the failure path, since fail() runs no deferred function */
func openExampleShutdownStream(major exampleMajor) *http.Response {
    editorClient := newExampleHttpClient()
    signInExampleHttpMajorEditor(editorClient, major, major.baseUrl(), "")

    response := newLiveExampleClient(major.baseUrl()).openStream(serverSentEventLabel, serverSentEventStreamRoute+"?topic="+liveExampleUnique("e2e-shutdown"), map[string]string{
        "Accept": "text/event-stream",
        "Cookie": exampleSessionCookieHeader(editorClient, major.baseUrl()),
    })
    pushFailureCleanup(func() {
        _ = response.Body.Close()
    })

    if http.StatusOK != response.StatusCode {
        fail("[%s] the shutdown probe's event stream answered %d, wanted 200, so no stream was held across the SIGINT", major.label, response.StatusCode)
    }

    reader := newServerSentEventStreamReader(response.Body)
    if _, arrived := reader.next(serverSentEventArrivalBudget); false == arrived {
        fail("[%s] the shutdown probe's event stream sent no preamble, so it was not live when the SIGINT was sent", major.label)
    }

    return response
}

func assertExampleShutdownReleasedTheStream(major exampleMajor, heldStream *http.Response, exitedAfter time.Duration) {
    defer func() {
        _ = heldStream.Body.Close()
    }()

    if exampleShutdownStreamCeiling <= exitedAfter {
        fail(
            "[%s] with a signed-in event stream open, the SIGINT exit took %s, not under %s: the http shutdown hook did not release the stream and the server waited out its budget",
            major.label,
            exitedAfter.Round(time.Millisecond),
            exampleShutdownStreamCeiling,
        )
    }

    pass("[%s] with a signed-in event stream held open, one SIGINT exited 0 after %s: OnHttpShutdown closed the hub and released the stream", major.label, exitedAfter.Round(time.Millisecond))
}
