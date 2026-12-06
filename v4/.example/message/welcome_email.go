package message

/* WelcomeEmail is the welcome mail of a new account: written to the outbox in the account creation's unit of work, published by the relay onto the async transport and sent by messagehandler.HandleWelcomeEmail to the account's address as it stands at the send, so the stored notice holds the account's id alone */
type WelcomeEmail struct {
    UserId string `json:"userId"`
}
