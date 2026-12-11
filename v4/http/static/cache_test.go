package static

import (
    "testing"
)

func TestBuildCacheControlValue_APositiveAgeIsPubliclyCacheable(t *testing.T) {
    if "public, max-age=3600" != buildCacheControlValue(3600, false) {
        t.Fatalf("unexpected value: %q", buildCacheControlValue(3600, false))
    }

    if "public, max-age=1" != buildCacheControlValue(1, false) {
        t.Fatalf("unexpected value: %q", buildCacheControlValue(1, false))
    }
}

func TestBuildCacheControlValue_APrivateAnswerKeepsItsAgeOutOfASharedCache(t *testing.T) {
    if "private, max-age=3600" != buildCacheControlValue(3600, true) {
        t.Fatalf("unexpected value: %q", buildCacheControlValue(3600, true))
    }

    if "private, max-age=0" != buildCacheControlValue(0, true) {
        t.Fatalf("unexpected value: %q", buildCacheControlValue(0, true))
    }
}

func TestBuildCacheControlValue_ZeroIsAlwaysRevalidateAndNegativeIsSilence(t *testing.T) {
    if "public, max-age=0" != buildCacheControlValue(0, false) {
        t.Fatalf("expected the explicit zero to instruct revalidation, got: %q", buildCacheControlValue(0, false))
    }

    if "" != buildCacheControlValue(-1, false) {
        t.Fatalf("expected a negative age to produce no header, got: %q", buildCacheControlValue(-1, false))
    }

    if "" != buildCacheControlValue(-1, true) {
        t.Fatalf("expected a negative age to produce no header, got: %q", buildCacheControlValue(-1, true))
    }
}
