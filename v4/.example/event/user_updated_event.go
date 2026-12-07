package event

import "github.com/precision-soft/melody/v4/.example/entity"

const (
    EventUserUpdated = "user.updated"
)

func NewUserUpdatedEvent(user *entity.User, previousUsername string) *UserUpdatedEvent {
    return &UserUpdatedEvent{user: user, previousUsername: previousUsername}
}

type UserUpdatedEvent struct {
    user *entity.User
    /* the username the account answered to before this update: the by-username cache is keyed on that spelling, and an invalidation that knows only the new one leaves the previous key serving the pre-rename account */
    previousUsername string
    passwordChanged  bool
}

func (instance *UserUpdatedEvent) User() *entity.User {
    return instance.user
}

func (instance *UserUpdatedEvent) PreviousUsername() string {
    return instance.previousUsername
}

/* MarkPasswordChanged records that the update wrote a new password, so the listeners that end the account's credentials act */
func (instance *UserUpdatedEvent) MarkPasswordChanged() {
    instance.passwordChanged = true
}

func (instance *UserUpdatedEvent) PasswordChanged() bool {
    return instance.passwordChanged
}
