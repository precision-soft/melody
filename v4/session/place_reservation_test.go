package session

import (
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

func TestPlaceReservation_ReservesTheRemovedExpiryOrTheRetentionForTheReplacingId(t *testing.T) {
    now := time.Unix(1_700_000_000, 0)
    reservation := newPlaceReservation()

    reservation.reserve(sessioncontract.DeleteOptions{}, now.Add(time.Hour), now)
    reservation.reserve(sessioncontract.DeleteOptions{ReplacedBy: "lapsed"}, now.Add(-time.Second), now)
    reservation.reserve(sessioncontract.DeleteOptions{ReplacedBy: "unbounded"}, time.Time{}, now)

    if 0 != reservation.count(now) {
        t.Fatalf("expected no place for a delete naming no id, a lapsed entry or an unbounded one without retention, got %d", reservation.count(now))
    }

    reservation.reserve(sessioncontract.DeleteOptions{ReplacedBy: "rotated"}, now.Add(time.Hour), now)
    reservation.reserve(sessioncontract.DeleteOptions{ReplacedBy: "retained", Retention: bound.Of(time.Minute)}, time.Time{}, now)

    if false == reservation.holds("rotated", now) || false == reservation.holds("retained", now) || true == reservation.holds("retained", now.Add(time.Minute)) {
        t.Fatalf("expected the removed expiry and the retention held until they lapse")
    }
}

func TestPlaceReservation_HandOnMovesThePlaceKeepingItsLapse(t *testing.T) {
    now := time.Unix(1_700_000_000, 0)
    reservation := newPlaceReservation()
    reservation.reserve(sessioncontract.DeleteOptions{ReplacedBy: "first"}, now.Add(time.Hour), now)

    reservation.handOn("first", "second", now)

    if true == reservation.holds("first", now) || false == reservation.holds("second", now) || true == reservation.holds("second", now.Add(time.Hour)) {
        t.Fatalf("expected the place moved to the next id with its lapse kept")
    }

    reservation.handOn("second", "", now)

    if 0 != reservation.count(now) {
        t.Fatalf("expected a delete naming no id to free the place")
    }

    reservation.handOn("absent", "other", now)

    if true == reservation.holds("other", now) {
        t.Fatalf("expected an id holding no place to hand none on")
    }
}

func TestPlaceReservation_CountDropsTheLapsedPlacesAndReleaseAndClearFreeThem(t *testing.T) {
    now := time.Unix(1_700_000_000, 0)
    reservation := newPlaceReservation()
    reservation.reserve(sessioncontract.DeleteOptions{ReplacedBy: "short"}, now.Add(time.Second), now)
    reservation.reserve(sessioncontract.DeleteOptions{ReplacedBy: "long"}, now.Add(time.Hour), now)
    reservation.reserve(sessioncontract.DeleteOptions{ReplacedBy: "other"}, now.Add(time.Hour), now)

    if 2 != reservation.count(now.Add(time.Minute)) || 2 != len(reservation.expiryById) {
        t.Fatalf("expected the lapsed place dropped by the count, got %v", reservation.expiryById)
    }

    reservation.release("long")

    if 1 != reservation.count(now) {
        t.Fatalf("expected the released place freed")
    }

    reservation.clear()

    if 0 != reservation.count(now) {
        t.Fatalf("expected every place freed by the clear")
    }
}
