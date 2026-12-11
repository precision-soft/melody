package internal

import (
    "sync/atomic"
)

/* builtRecord counts a process-wide kind of value the boot warns of, and calls the hook the application armed for one built after the boot warnings were written */
type builtRecord struct {
    built     atomic.Int64
    afterBoot atomic.Pointer[func()]
}

func (instance *builtRecord) record() {
    instance.built.Add(1)

    if hook := instance.afterBoot.Load(); nil != hook {
        (*hook)()
    }
}

func (instance *builtRecord) forget() {
    instance.built.Add(-1)
}

func (instance *builtRecord) count() int64 {
    return instance.built.Load()
}

/* armAfterBoot installs the hook a later record calls, replacing the one armed before; the answer disarms it, unless another was armed since */
func (instance *builtRecord) armAfterBoot(hook func()) func() {
    armed := &hook
    instance.afterBoot.Store(armed)

    return func() {
        instance.afterBoot.CompareAndSwap(armed, nil)
    }
}
