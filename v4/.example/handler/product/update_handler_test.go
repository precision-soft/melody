package product

import (
    nethttp "net/http"
    "strconv"
    "strings"
    "testing"
)

func productUpdateBody(price string, version int64) string {
    return `{"name":"Probe","description":"d","categoryId":"cat-1","price":` + price + `,"currencyId":"cur-eur","stock":1,"version":` + strconv.FormatInt(version, 10) + `}`
}

func TestApiUpdateDoor_RefusesAPriceAtTheBound(t *testing.T) {
    fixture := newProductDoorFixture(t)

    for _, price := range []string{"1000000000000", "1.8e307"} {
        status, body := fixture.call(t, ApiUpdateHandler(), nethttp.MethodPost, productUpdateBody(price, 1), map[string]string{"id": "prod-1"})
        if nethttp.StatusBadRequest != status || false == strings.Contains(strings.Join(errorListOf(t, body), "\n"), "price: ") {
            t.Fatalf("price %s: expected 400 naming the price, got %d %q", price, status, body)
        }
    }

    if product, _ := fixture.stored(t, "prod-1"); nil == product || 1000000000000 <= product.Price {
        t.Fatalf("expected the stored price untouched, got %+v", product)
    }

    if status, body := fixture.call(t, ApiUpdateHandler(), nethttp.MethodPost, productUpdateBody("999999999999.99", 1), map[string]string{"id": "prod-1"}); nethttp.StatusOK != status {
        t.Fatalf("expected a price below the bound updated, got %d %q", status, body)
    }
}

func TestApiUpdateDoor_UpdatesTheProductUnderAPaddedIdentifier(t *testing.T) {
    fixture := newProductDoorFixture(t)

    if status, body := fixture.call(t, ApiUpdateHandler(), nethttp.MethodPost, productUpdateBody("10.00", 1), map[string]string{"id": " prod-1 "}); nethttp.StatusOK != status {
        t.Fatalf("expected the padded identifier updated, got %d %s", status, body)
    }
}

func TestApiUpdateDoor_AnswersConflictToTheSecondSaveOfOneReadAndKeepsTheFirst(t *testing.T) {
    fixture := newProductDoorFixture(t)

    if status, body := fixture.call(t, ApiUpdateHandler(), nethttp.MethodPost, productUpdateBody("10.00", 1), map[string]string{"id": "prod-1"}); nethttp.StatusOK != status || false == strings.Contains(body, `"version":2`) {
        t.Fatalf("expected the first save answered under version 2, got %d %s", status, body)
    }

    status, body := fixture.call(t, ApiUpdateHandler(), nethttp.MethodPost, productUpdateBody("20.00", 1), map[string]string{"id": "prod-1"})
    if nethttp.StatusConflict != status || false == strings.Contains(strings.Join(errorListOf(t, body), "\n"), ProductVersionConflictMessage) {
        t.Fatalf("expected 409 for the second save of the same read, got %d %s", status, body)
    }

    if product, _ := fixture.stored(t, "prod-1"); nil == product || 10 != product.Price || 2 != product.Version {
        t.Fatalf("expected the first save to stand, got %+v", product)
    }
}

func TestApiUpdateDoor_RefusesABodyWithoutTheVersionItRead(t *testing.T) {
    fixture := newProductDoorFixture(t)

    status, body := fixture.call(t, ApiUpdateHandler(), nethttp.MethodPost, productBody("", "10.00"), map[string]string{"id": "prod-1"})
    if nethttp.StatusBadRequest != status || false == strings.Contains(strings.Join(errorListOf(t, body), "\n"), "version: ") {
        t.Fatalf("expected 400 naming the version, got %d %s", status, body)
    }
}

func TestApiUpdateDoor_TakesADescriptionAsWideAsItsColumn(t *testing.T) {
    fixture := newProductDoorFixture(t)

    for description, wanted := range map[string]int{strings.Repeat("d", 255): nethttp.StatusOK, strings.Repeat("d", 256): nethttp.StatusBadRequest} {
        body := `{"name":"Probe","description":"` + description + `","categoryId":"cat-1","price":1,"currencyId":"cur-eur","stock":1,"version":1}`
        if status, answer := fixture.call(t, ApiUpdateHandler(), nethttp.MethodPost, body, map[string]string{"id": "prod-1"}); wanted != status {
            t.Fatalf("a description of %d characters answered %d (%s), wanted %d", len(description), status, answer, wanted)
        }
    }
}
