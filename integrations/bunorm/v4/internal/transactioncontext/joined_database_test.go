package transactioncontext

import (
    "context"
    "strings"
    "testing"
)

func TestJoinedDatabase_RefusesANestedTransactionNamingTheMethod(t *testing.T) {
    joined := &JoinedDatabase{database: newPooledDatabase()}

    if _, beginErr := joined.BeginTx(context.Background(), nil); nil == beginErr || false == strings.Contains(beginErr.Error(), "joined to a unit of work") {
        t.Fatalf("expected BeginTx refused, got %v", beginErr)
    }

    if runErr := joined.RunInTx(context.Background(), nil, nil); nil == runErr || false == strings.Contains(runErr.Error(), "joined to a unit of work") {
        t.Fatalf("expected RunInTx refused, got %v", runErr)
    }
}
