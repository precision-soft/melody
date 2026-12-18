//go:build linux

package cron

import (
    "encoding/binary"
    "syscall"
    "testing"
)

func TestHasAccessControlList_APlainDirectoryHasNone(t *testing.T) {
    if true == hasAccessControlList(t.TempDir()) {
        t.Fatal("expected a directory without an extended access control list to answer false")
    }
}

func TestHasAccessControlList_AnExtendedListIsSeen(t *testing.T) {
    directory := t.TempDir()

    entries := [][3]uint32{{0x01, 7, 0xFFFFFFFF}, {0x02, 7, 65534}, {0x04, 5, 0xFFFFFFFF}, {0x10, 7, 0xFFFFFFFF}, {0x20, 5, 0xFFFFFFFF}}
    value := binary.LittleEndian.AppendUint32(nil, 2)
    for _, entry := range entries {
        value = binary.LittleEndian.AppendUint16(value, uint16(entry[0]))
        value = binary.LittleEndian.AppendUint16(value, uint16(entry[1]))
        value = binary.LittleEndian.AppendUint32(value, entry[2])
    }

    if setErr := syscall.Setxattr(directory, "system.posix_acl_access", value, 0); nil != setErr {
        t.Skipf("the filesystem refuses an access control list: %v", setErr)
    }

    if false == hasAccessControlList(directory) {
        t.Fatal("expected the extended access control list seen")
    }
}

func TestHasAccessControlList_AMissingPathHasNone(t *testing.T) {
    if true == hasAccessControlList("/nonexistent/melody-cron-acl") {
        t.Fatal("expected a missing path to answer false")
    }
}
