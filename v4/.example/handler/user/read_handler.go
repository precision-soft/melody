package user

import (
    nethttp "net/http"
    "strings"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/presenter"
    "github.com/precision-soft/melody/v4/.example/service"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
)

func ApiReadAllHandler() melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        if false == melodysecurity.IsGranted(runtimeInstance, entity.RoleAdmin) {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusForbidden, "forbidden"), nil
        }

        userService := service.MustGetUserService(runtimeInstance.Context(), runtimeInstance.Scope())

        users, listErr := userService.List(runtimeInstance)
        if nil != listErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "failed to list users", listErr), nil
        }

        payload := make(UserList, 0, len(users))
        for _, user := range users {
            if nil == user {
                continue
            }

            payload = append(payload, mapUserProfile(user))
        }

        return presenter.ApiSuccess(runtimeInstance, request, nethttp.StatusOK, payload), nil
    }
}

func ApiReadHandler() melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        if false == melodysecurity.IsGranted(runtimeInstance, entity.RoleAdmin) {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusForbidden, "forbidden"), nil
        }

        id, exists := request.Parameter("id")
        if false == exists {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, "id is required"), nil
        }

        id = strings.TrimSpace(id)
        if "" == id {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, "id is required"), nil
        }

        userService := service.MustGetUserService(runtimeInstance.Context(), runtimeInstance.Scope())

        user, found, findErr := userService.FindById(runtimeInstance, id)
        if nil != findErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "failed to load user", findErr), nil
        }
        if false == found {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusNotFound, "not found"), nil
        }

        return presenter.ApiSuccess(runtimeInstance, request, nethttp.StatusOK, mapUserProfile(user)), nil
    }
}

type UserList []UserResponse

type UserResponse struct {
    Id       string   `json:"id"`
    Username string   `json:"username"`
    Email    string   `json:"email"`
    Roles    []string `json:"roles"`
}

func mapUserProfile(user *entity.UserProfile) UserResponse {
    return UserResponse{
        Id:       user.Id,
        Username: user.Username,
        Email:    user.Email,
        Roles:    append([]string{}, user.Roles...),
    }
}

func mapUser(user *entity.User) UserResponse {
    return mapUserProfile(&entity.UserProfile{Id: user.Id, Username: user.Username, Email: user.Email, Roles: user.Roles})
}

/* normalizeRoles answers the roles in the order given, deduplicated. The order matters: the repository stores the list comma-joined, and the audit trail compares stored values, so a reordered set would record a change nobody asked for. */
func normalizeRoles(roles []string) []string {
    seen := map[string]struct{}{}
    result := make([]string, 0, len(roles))

    for _, role := range roles {
        normalized := strings.TrimSpace(role)
        if "" == normalized {
            continue
        }

        if _, exists := seen[normalized]; true == exists {
            continue
        }

        seen[normalized] = struct{}{}
        result = append(result, normalized)
    }

    if 0 == len(result) {
        return []string{entity.RoleUser}
    }

    return result
}

/* roleOutsideTheVocabulary answers the first role the application does not know, trimmed: the voter compares spellings exactly, so an unknown spelling would be stored and grant nothing. */
func roleOutsideTheVocabulary(roles []string) (string, bool) {
    for _, role := range roles {
        normalized := strings.TrimSpace(role)
        if "" == normalized {
            continue
        }

        if false == entity.IsKnownRole(normalized) {
            return normalized, true
        }
    }

    return "", false
}

/* roleContainingComma reports the first role carrying a comma: the repository stores the list comma-joined, so such a role would come back as several roles, possibly one nobody granted. */
func roleContainingComma(roles []string) (string, bool) {
    for _, role := range roles {
        if true == strings.Contains(role, ",") {
            return role, true
        }
    }

    return "", false
}
