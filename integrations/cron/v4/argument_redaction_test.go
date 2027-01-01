package cron

import (
    "testing"
)

func TestReportedArgumentsOf_RedactsACamelCaseSecretFlagAtItsWordBoundaries(t *testing.T) {
    for _, flag := range []string{"--accessKey", "--signingKey", "--databaseDsn", "--apiToken", "--dbPassword", "--awsSecretAccessKey", "--JWTSecret"} {
        reported := reportedArgumentsOf([]string{flag + "=hunter2"}, false)
        if 1 != len(reported) || flag+"="+RedactedArgumentValue != reported[0] {
            t.Fatalf("%s: expected the value redacted, got %v", flag, reported)
        }

        reported = reportedArgumentsOf([]string{flag, "hunter2"}, false)
        if 2 != len(reported) || RedactedArgumentValue != reported[1] {
            t.Fatalf("%s: expected the next argument redacted, got %v", flag, reported)
        }
    }

    for _, flag := range []string{"--keyboard", "--monkey", "--verbose", "--batchSize"} {
        reported := reportedArgumentsOf([]string{flag + "=value"}, false)
        if 1 != len(reported) || flag+"=value" != reported[0] {
            t.Fatalf("%s: expected an ordinary flag kept, got %v", flag, reported)
        }
    }
}
