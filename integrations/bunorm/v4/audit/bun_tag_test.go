package audit

import "testing"

func TestBunTag_OptionAnswersTheLastValueAndHasOptionAnOptionWithoutOne(t *testing.T) {
    tag := bunTag{name: "title", options: map[string][]string{"column": {"first", "second"}, "notnull": {""}}}

    if value, has := tag.option("column"); false == has || "second" != value {
        t.Fatalf("expected the last value of a repeated option, got %q %v", value, has)
    }

    if false == tag.hasOption("notnull") || true == tag.hasOption("pk") {
        t.Fatalf("expected notnull present and pk absent")
    }

    if value, has := tag.option("pk"); true == has || "" != value {
        t.Fatalf("expected no value for an absent option, got %q %v", value, has)
    }
}
