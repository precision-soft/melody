package user

import (
    "errors"
    "fmt"
    nethttp "net/http"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/security"
)

func TestApiCreateHandlerRefusesARoleCarryingAComma(t *testing.T) {
    userRepository := newRecordingUserRepository(administrator("admin-1"))
    runtimeInstance := adminRuntime(t, userRepository, "admin-1", []string{entity.RoleAdmin})

    statusCode, body := callDoor(
        t,
        runtimeInstance,
        ApiCreateHandler(),
        nethttp.MethodPost,
        "/users/api/create/",
        nil,
        `{"username":"smuggled","email":"smuggled@example.test","password":"a-password","roles":["ROLE_X,`+entity.RoleAdmin+`"]}`,
    )

    if nethttp.StatusBadRequest != statusCode {
        t.Fatalf("the smuggled role answered %d: %s", statusCode, body)
    }

    if false == strings.Contains(body, "must not contain commas") {
        t.Fatalf("the refusal did not name the reason: %s", body)
    }

    if _, exists, _ := userRepository.FindByUsername(exampleTestRuntime(), "smuggled"); true == exists {
        t.Fatal("the refused account reached the directory anyway")
    }
}

/* longer than the 255-byte column, and than the cache key grammar admits once escaped */
func TestApiCreateHandlerRefusesAUsernameTheTableCannotHold(t *testing.T) {
    userRepository := newRecordingUserRepository(administrator("admin-1"))
    runtimeInstance := adminRuntime(t, userRepository, "admin-1", []string{entity.RoleAdmin})

    longUsername := strings.Repeat("a", 256)

    statusCode, body := callDoor(
        t,
        runtimeInstance,
        ApiCreateHandler(),
        nethttp.MethodPost,
        "/users/api/create/",
        nil,
        `{"username":"`+longUsername+`","email":"long-name@example.test","password":"a-password","roles":["`+entity.RoleUser+`"]}`,
    )

    if nethttp.StatusBadRequest != statusCode {
        t.Fatalf("the oversized username answered %d: %s", statusCode, body)
    }

    if false == strings.Contains(body, "within 255 bytes") {
        t.Fatalf("the refusal did not name the reason: %s", body)
    }

    if _, exists, _ := userRepository.FindByUsername(exampleTestRuntime(), longUsername); true == exists {
        t.Fatal("the refused account reached the directory anyway")
    }
}

func TestApiCreateHandlerAcceptsAPlainRoleList(t *testing.T) {
    userRepository := newRecordingUserRepository(administrator("admin-1"))
    runtimeInstance := adminRuntime(t, userRepository, "admin-1", []string{entity.RoleAdmin})

    statusCode, body := callDoor(
        t,
        runtimeInstance,
        ApiCreateHandler(),
        nethttp.MethodPost,
        "/users/api/create/",
        nil,
        `{"username":"plain","email":"plain@example.test","password":"a-password","roles":["`+entity.RoleUser+`","`+entity.RoleEditor+`"]}`,
    )

    if nethttp.StatusCreated != statusCode {
        t.Fatalf("a plain role list answered %d: %s", statusCode, body)
    }

    created, exists, err := userRepository.FindByUsername(exampleTestRuntime(), "plain")
    if nil != err || false == exists {
        t.Fatalf("the accepted account did not reach the directory: %v", err)
    }

    if 2 != len(created.Roles) || entity.RoleUser != created.Roles[0] || entity.RoleEditor != created.Roles[1] {
        t.Fatalf("unexpected roles stored: %v", created.Roles)
    }
}

func TestApiCreateHandlerAnswersTheIndexsRefusalOfATakenUsernameAs400(t *testing.T) {
    userRepository := newRecordingUserRepository(administrator("admin-1"))
    userRepository.refuseWrites(fmt.Errorf("audited insert failed: %w", repository.ErrUsernameAlreadyExists))
    runtimeInstance := adminRuntime(t, userRepository, "admin-1", []string{entity.RoleAdmin})

    statusCode, body := callDoor(
        t,
        runtimeInstance,
        ApiCreateHandler(),
        nethttp.MethodPost,
        "/users/api/create/",
        nil,
        `{"username":"taken","email":"taken@example.test","password":"a-password","roles":["`+entity.RoleUser+`"]}`,
    )

    if nethttp.StatusBadRequest != statusCode || false == strings.Contains(body, "username already exists") {
        t.Fatalf("the index's refusal answered %d: %s, wanted 400 username already exists", statusCode, body)
    }
}

func TestApiCreateHandlerAnswersAnyOtherFailedWriteAs500(t *testing.T) {
    userRepository := newRecordingUserRepository(administrator("admin-1"))
    userRepository.refuseWrites(errors.New("audited insert failed"))
    runtimeInstance := adminRuntime(t, userRepository, "admin-1", []string{entity.RoleAdmin})

    statusCode, _ := callDoor(
        t,
        runtimeInstance,
        ApiCreateHandler(),
        nethttp.MethodPost,
        "/users/api/create/",
        nil,
        `{"username":"plain","email":"plain@example.test","password":"a-password","roles":["`+entity.RoleUser+`"]}`,
    )

    if nethttp.StatusInternalServerError != statusCode {
        t.Fatalf("a failed write answered %d, wanted 500", statusCode)
    }
}

func TestApiCreateHandlerRefusesARoleTheApplicationDoesNotKnow(t *testing.T) {
    userRepository := newRecordingUserRepository(administrator("admin-1"))
    runtimeInstance := adminRuntime(t, userRepository, "admin-1", []string{entity.RoleAdmin})

    statusCode, body := callDoor(
        t,
        runtimeInstance,
        ApiCreateHandler(),
        nethttp.MethodPost,
        "/users/api/create/",
        nil,
        `{"username":"misspelt","email":"misspelt@example.test","password":"a-password","roles":["ROLE_ADMIM"]}`,
    )

    if nethttp.StatusBadRequest != statusCode || false == strings.Contains(body, "ROLE_ADMIM is not one this application knows") {
        t.Fatalf("the misspelt role answered %d: %s", statusCode, body)
    }

    if _, exists, _ := userRepository.FindByUsername(exampleTestRuntime(), "misspelt"); true == exists {
        t.Fatal("the refused account was created anyway")
    }
}

/* bcrypt reads 72 bytes of the plaintext, so the door takes the 72nd and refuses the 73rd */
func TestApiCreateDoor_AcceptsA72BytePasswordAndRefuses73(t *testing.T) {
    userRepository := newRecordingUserRepository(administrator("admin-1"))
    runtimeInstance := adminRuntime(t, userRepository, "admin-1", []string{entity.RoleAdmin})

    statusCode, body := callDoor(t, runtimeInstance, ApiCreateHandler(), nethttp.MethodPost, "/users/api/create/", nil,
        `{"username":"refused-73","email":"refused-73@example.test","password":"`+strings.Repeat("p", security.PasswordMaximumBytes+1)+`","roles":["`+entity.RoleUser+`"]}`)
    if nethttp.StatusBadRequest != statusCode || false == strings.Contains(body, security.PasswordTooLongMessage) {
        t.Fatalf("the 73-byte password answered %d: %s", statusCode, body)
    }

    statusCode, body = callDoor(t, runtimeInstance, ApiCreateHandler(), nethttp.MethodPost, "/users/api/create/", nil,
        `{"username":"accepted-72","email":"accepted-72@example.test","password":"`+strings.Repeat("p", security.PasswordMaximumBytes)+`","roles":["`+entity.RoleUser+`"]}`)
    if nethttp.StatusCreated != statusCode {
        t.Fatalf("the 72-byte password answered %d: %s", statusCode, body)
    }

    if _, exists, _ := userRepository.FindByUsername(exampleTestRuntime(), "refused-73"); true == exists {
        t.Fatal("the refused account reached the directory anyway")
    }
}

func TestApiCreateDoor_RefusesAPasswordShorterThanTheMinimum(t *testing.T) {
    userRepository := newRecordingUserRepository(administrator("admin-1"))
    runtimeInstance := adminRuntime(t, userRepository, "admin-1", []string{entity.RoleAdmin})

    statusCode, body := callDoor(t, runtimeInstance, ApiCreateHandler(), nethttp.MethodPost, "/users/api/create/", nil,
        `{"username":"short-password","email":"short-password@example.test","password":"`+strings.Repeat("p", security.PasswordMinimumBytes-1)+`","roles":["`+entity.RoleUser+`"]}`)
    if nethttp.StatusBadRequest != statusCode || false == strings.Contains(body, security.PasswordTooShortMessage) {
        t.Fatalf("the short password answered %d: %s", statusCode, body)
    }

    if _, exists, _ := userRepository.FindByUsername(exampleTestRuntime(), "short-password"); true == exists {
        t.Fatal("the refused account reached the directory anyway")
    }
}

func TestApiCreateDoor_AcceptsA255ByteUsername(t *testing.T) {
    userRepository := newRecordingUserRepository(administrator("admin-1"))
    runtimeInstance := adminRuntime(t, userRepository, "admin-1", []string{entity.RoleAdmin})

    username := strings.Repeat("a", 255)
    statusCode, body := callDoor(t, runtimeInstance, ApiCreateHandler(), nethttp.MethodPost, "/users/api/create/", nil,
        `{"username":"`+username+`","email":"long-name@example.test","password":"a-password","roles":["`+entity.RoleUser+`"]}`)
    if nethttp.StatusCreated != statusCode {
        t.Fatalf("the 255-byte username answered %d: %s", statusCode, body)
    }

    if _, exists, _ := userRepository.FindByUsername(exampleTestRuntime(), username); false == exists {
        t.Fatal("the accepted account is not in the directory")
    }
}

func TestApiCreateDoor_AnswersABodyPastTheLimit413(t *testing.T) {
    userRepository := newRecordingUserRepository(administrator("admin-1"), editor("editor-1"))
    runtimeInstance := adminRuntime(t, userRepository, "admin-1", []string{entity.RoleAdmin})

    statusCode, body := callDoorBoundedTo(t, runtimeInstance, ApiCreateHandler(), nethttp.MethodPost, "/users/api/create/", nil, `{"username":"bounded-account","email":"bounded-account@example.test","password":"a-password"}`, 8)
    if nethttp.StatusRequestEntityTooLarge != statusCode {
        t.Fatalf("expected 413, got %d: %s", statusCode, body)
    }

    if _, exists, _ := userRepository.FindByUsername(exampleTestRuntime(), "bounded-account"); true == exists {
        t.Fatal("expected nothing stored from a body never read")
    }
}

func TestApiCreateHandlerEndsWithTheRequest(t *testing.T) {
    userRepository := &slowUserRepository{recordingUserRepository: newRecordingUserRepository(administrator("admin-1"))}
    runtimeInstance := newCanceledRuntime(adminRuntime(t, userRepository, "admin-1", []string{entity.RoleAdmin}))

    statusCode, body := callDoor(
        t,
        runtimeInstance,
        ApiCreateHandler(),
        nethttp.MethodPost,
        "/users/api/create/",
        nil,
        `{"username":"late","email":"late@example.test","password":"a-password","roles":["`+entity.RoleUser+`"]}`,
    )
    if nethttp.StatusInternalServerError != statusCode {
        t.Fatalf("the create answered %d for a request that had ended: %s", statusCode, body)
    }

    if _, exists, _ := userRepository.recordingUserRepository.FindByUsername(exampleTestRuntime(), "late"); true == exists {
        t.Fatal("the account reached the directory after its request had ended")
    }
}

func TestApiCreateDoor_RefusesABodyThatIsNotOneJsonDocument(t *testing.T) {
    userRepository := newRecordingUserRepository(administrator("admin-1"))
    runtimeInstance := adminRuntime(t, userRepository, "admin-1", []string{entity.RoleAdmin})

    cases := []struct {
        contentType string
        body        string
        status      int
        message     string
    }{
        {"text/plain", `{"username":"typed-account","email":"typed-account@example.test","password":"a-password"}`, nethttp.StatusUnsupportedMediaType, "unsupported media type"},
        {"", `{"username":"typed-account","email":"typed-account@example.test","password":"a-password"}`, nethttp.StatusUnsupportedMediaType, "unsupported media type"},
        {"application/json", `{"username":"typed-account","email":"typed-account@example.test","password":"a-password"}{"roles":["` + entity.RoleAdmin + `"]}`, nethttp.StatusBadRequest, "invalid json"},
        {"application/json", `{"username":"typed-account","email":"typed-account@example.test","password":"a-password"} ]`, nethttp.StatusBadRequest, "invalid json"},
        {"application/json", `{"username":"typed-account","email":"typed-account@example.test","password":["a-password"]}`, nethttp.StatusBadRequest, "password: this field must be a string"},
        {"application/json", ``, nethttp.StatusBadRequest, "empty request body"},
    }

    for _, testCase := range cases {
        statusCode, body := callDoorSending(t, runtimeInstance, ApiCreateHandler(), nethttp.MethodPost, "/users/api/create/", nil, testCase.body, 0, testCase.contentType)
        if testCase.status != statusCode || false == strings.Contains(body, testCase.message) {
            t.Fatalf("%s %q: expected %d with %q, got %d: %s", testCase.contentType, testCase.body, testCase.status, testCase.message, statusCode, body)
        }
    }

    if _, exists, _ := userRepository.FindByUsername(exampleTestRuntime(), "typed-account"); true == exists {
        t.Fatal("expected nothing stored from a refused body")
    }
}

func TestApiCreateHandlerRefusesAMissingOrMalformedAddressBeforeWriting(t *testing.T) {
    for body, refusal := range map[string]string{
        `{"username":"no-address","password":"a-password","roles":["` + entity.RoleUser + `"]}`:                           "email is required",
        `{"username":"no-address","email":"no-address","password":"a-password","roles":["` + entity.RoleUser + `"]}`:      "email is not a valid address",
        `{"username":"no-address","email":" a@example.test","password":"a-password","roles":["` + entity.RoleUser + `"]}`: "email is not a valid address",
    } {
        userRepository := newRecordingUserRepository(administrator("admin-1"))
        runtimeInstance := adminRuntime(t, userRepository, "admin-1", []string{entity.RoleAdmin})

        statusCode, answered := callDoor(t, runtimeInstance, ApiCreateHandler(), nethttp.MethodPost, "/users/api/create/", nil, body)
        if nethttp.StatusBadRequest != statusCode || false == strings.Contains(answered, refusal) {
            t.Fatalf("%s: expected 400 %q, got %d: %s", body, refusal, statusCode, answered)
        }

        if _, exists, _ := userRepository.FindByUsername(exampleTestRuntime(), "no-address"); true == exists {
            t.Fatalf("%s: a refused address wrote the account", body)
        }
    }
}

func TestApiCreateHandlerAnswersATakenAddressAs400(t *testing.T) {
    userRepository := newRecordingUserRepository(administrator("admin-1"))
    userRepository.refuseWrites(fmt.Errorf("audited insert failed: %w", repository.ErrEmailAlreadyExists))
    runtimeInstance := adminRuntime(t, userRepository, "admin-1", []string{entity.RoleAdmin})

    statusCode, body := callDoor(t, runtimeInstance, ApiCreateHandler(), nethttp.MethodPost, "/users/api/create/", nil, `{"username":"second","email":"taken@example.test","password":"a-password","roles":["`+entity.RoleUser+`"]}`)
    if nethttp.StatusBadRequest != statusCode || false == strings.Contains(body, "email already exists") {
        t.Fatalf("a taken address answered %d: %s, wanted 400 email already exists", statusCode, body)
    }
}

func TestApiCreateHandlerHandsTheAddressToTheDirectoryAndAnswersIt(t *testing.T) {
    userRepository := newRecordingUserRepository(administrator("admin-1"))
    runtimeInstance := adminRuntime(t, userRepository, "admin-1", []string{entity.RoleAdmin})

    statusCode, body := callDoor(t, runtimeInstance, ApiCreateHandler(), nethttp.MethodPost, "/users/api/create/", nil, `{"username":"addressed","email":"addressed@example.test","password":"a-password","roles":["`+entity.RoleUser+`"]}`)
    if nethttp.StatusCreated != statusCode || false == strings.Contains(body, `"email":"addressed@example.test"`) {
        t.Fatalf("expected 201 answering the address, got %d: %s", statusCode, body)
    }

    created, exists, _ := userRepository.FindByUsername(exampleTestRuntime(), "addressed")
    if false == exists || "addressed@example.test" != created.Email {
        t.Fatalf("expected the address handed to the directory, got %+v", created)
    }
}
