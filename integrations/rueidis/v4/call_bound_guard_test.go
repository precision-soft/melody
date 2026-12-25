package rueidis

import (
    "go/ast"
    "go/parser"
    "go/token"
    "testing"
)

/* boundExemptions are the client calls a service makes outside callbound on purpose, keyed by the enclosing function and the method */
var boundExemptions = map[string]string{
    "releaseAmbiguousAcquire Exec": "the give-back of an abandoned acquire runs detached, under its own release timeout",
    "listen Receive":               "the backplane's subscription lives as long as its listener, not a call",
    "unlinkKeys DoMulti":           "a helper whose one caller runs it inside callbound.Within",
}

var boundClientMethods = map[string]bool{
    "Do":           true,
    "DoMulti":      true,
    "DoCache":      true,
    "DoMultiCache": true,
    "Exec":         true,
    "ExecMulti":    true,
    "Receive":      true,
}

func TestServices_EveryClientCallRunsInsideCallbound(t *testing.T) {
    paths := []string{
        "nonce_guard.go",
        "lock.go",
        "token_store.go",
        "rate_limit.go",
        "session_storage.go",
        "server_sent_event_backplane.go",
        "cache/backend.go",
    }

    seenExemptions := make(map[string]bool)

    for _, path := range paths {
        fileSet := token.NewFileSet()
        file, parseErr := parser.ParseFile(fileSet, path, nil, 0)
        if nil != parseErr {
            t.Fatalf("parse %s: %v", path, parseErr)
        }

        for _, unbound := range unboundClientCalls(file) {
            if _, exempt := boundExemptions[unbound.key]; true == exempt {
                seenExemptions[unbound.key] = true

                continue
            }

            t.Errorf("%s: %s calls the client outside callbound.Within, so a store that stops answering holds it past its deadline", fileSet.Position(unbound.position), unbound.key)
        }
    }

    for key := range boundExemptions {
        if false == seenExemptions[key] {
            t.Errorf("the exemption %q names no call any more; remove it", key)
        }
    }
}

type unboundClientCall struct {
    key      string
    position token.Pos
}

func unboundClientCalls(file *ast.File) []unboundClientCall {
    var unbound []unboundClientCall
    var stack []ast.Node

    ast.Inspect(file, func(node ast.Node) bool {
        if nil == node {
            stack = stack[:len(stack)-1]

            return true
        }

        stack = append(stack, node)

        call, isCall := node.(*ast.CallExpr)
        if false == isCall {
            return true
        }

        selector, isSelector := call.Fun.(*ast.SelectorExpr)
        if false == isSelector || false == boundClientMethods[selector.Sel.Name] {
            return true
        }

        functionName := ""
        insideCallbound := false
        for index := len(stack) - 2; 0 <= index; index-- {
            if declaration, isDeclaration := stack[index].(*ast.FuncDecl); true == isDeclaration {
                functionName = declaration.Name.Name
            }

            if outer, isOuterCall := stack[index].(*ast.CallExpr); true == isOuterCall && true == isCallboundCall(outer) {
                insideCallbound = true
            }
        }

        if false == insideCallbound {
            unbound = append(unbound, unboundClientCall{key: functionName + " " + selector.Sel.Name, position: call.Pos()})
        }

        return true
    })

    return unbound
}

func isCallboundCall(call *ast.CallExpr) bool {
    function := call.Fun
    if index, isIndex := function.(*ast.IndexExpr); true == isIndex {
        function = index.X
    }

    selector, isSelector := function.(*ast.SelectorExpr)
    if false == isSelector {
        return false
    }

    packageName, isIdentifier := selector.X.(*ast.Ident)

    return true == isIdentifier && "callbound" == packageName.Name
}
