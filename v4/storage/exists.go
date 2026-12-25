package storage

import (
    "github.com/precision-soft/melody/v4/exception"
    storagecontract "github.com/precision-soft/melody/v4/storage/contract"
)

/* Exists reports whether the key names an object the storage can serve, asking Stat with the options: true when Stat answers, false when Stat answers ErrObjectNotFound or ErrKeyIsDirectory, and Stat's error beside false for anything else, a key the storage refuses included. */
func (instance Bound) Exists(key string, options storagecontract.StatOptions) (bool, error) {
    _, statErr := instance.Stat(key, options)
    if nil == statErr {
        return true, nil
    }

    if true == exception.ChainIs(statErr, storagecontract.ErrObjectNotFound) || true == exception.ChainIs(statErr, storagecontract.ErrKeyIsDirectory) {
        return false, nil
    }

    return false, statErr
}
