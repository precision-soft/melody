package event

import (
    melodyevent "github.com/precision-soft/melody/v4/event"
    melodyeventcontract "github.com/precision-soft/melody/v4/event/contract"
)

const EventUserDeleted = "user.deleted"

/* UserDeletedEventConfig is the deletion's declaration, made where its name is defined: its listeners are independent and each carries melodyevent.TagRunsAfterFailure, so an outage of one leaves none of the others undone. */
func UserDeletedEventConfig() melodyeventcontract.EventConfig {
    return melodyeventcontract.EventConfig{
        TagsToRunAfterFailure: []string{melodyevent.TagRunsAfterFailure},
    }
}

func NewUserDeletedEvent(userId string, username string) *UserDeletedEvent {
    return &UserDeletedEvent{userId: userId, username: username}
}

type UserDeletedEvent struct {
    userId   string
    username string
}

func (instance *UserDeletedEvent) UserId() string {
    return instance.userId
}

func (instance *UserDeletedEvent) Username() string {
    return instance.username
}
