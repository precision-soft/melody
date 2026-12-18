package internal

import (
    "testing"
)

func TestSupportedEnvironments_AnswersAListACallerCannotChange(t *testing.T) {
    SupportedEnvironments()[0] = "staging"

    if "dev" != SupportedEnvironments()[0] {
        t.Fatalf("expected a write into an answered list not to reach the next one")
    }
}
