package openapiseam

import (
    "testing"

    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

func TestUnreadableStringOptions_AnswersNothingUntilAFinderIsInstalled(t *testing.T) {
    if options := UnreadableStringOptions(nil, nil); nil != options {
        t.Fatalf("expected nothing without a finder, got %+v", options)
    }

    InstallUnreadableStringOptionFinder(func(routeDefinitions []httpcontract.RouteDefinition, registry any) []UnreadableStringOption {
        return []UnreadableStringOption{{Route: "items"}}
    })
    t.Cleanup(func() { InstallUnreadableStringOptionFinder(nil) })

    if options := UnreadableStringOptions(nil, nil); 1 != len(options) || "items" != options[0].Route {
        t.Fatalf("expected what the installed finder answers, got %+v", options)
    }
}
