package awss3

import (
    "net/http"
    "testing"

    storagecontract "github.com/precision-soft/melody/v4/storage/contract"
)

func TestStorage_PutOfUnknownSizeReturnsOnACyclicBodyError(t *testing.T) {
    store := newScriptedObjectServer(t, http.StatusOK, http.StatusOK, "").newStorage(t)
    assertReturnsOnACyclicChain(t, func() {
        if nil == store.Put(newRuntime(), "a.bin", &cyclicReader{}, -1, storagecontract.PutOptions{}) {
            t.Error("expected the body's failure")
        }
    })
}

func TestStorage_PutOfADeclaredSizeReturnsOnACyclicBodyError(t *testing.T) {
    store := newScriptedObjectServer(t, http.StatusOK, http.StatusOK, "").newStorage(t)
    assertReturnsOnACyclicChain(t, func() {
        if nil == store.Put(newRuntime(), "a.bin", &cyclicReader{}, 5, storagecontract.PutOptions{}) {
            t.Error("expected the body's failure")
        }
    })
}
