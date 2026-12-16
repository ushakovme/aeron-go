package archive

import (
	"testing"

	"github.com/lirm/aeron-go/aeron"
)

// noDriverTests are the tests of the package that run without a media driver (TestMain).
const noDriverTests = "^TestCloseLeavesBorrowedAeronOpen$"

// A session opened on the caller's aeron client (NewArchiveWithAeron) leaves the client open on
// Close: the client is not the session's (patch 8 in PATCHES.md). A zero aeron.Aeron panics on
// Close, so the test fails if Close touches it.
func TestCloseLeavesBorrowedAeronOpen(t *testing.T) {
	a := &Archive{aeron: &aeron.Aeron{}, Proxy: &Proxy{}, Control: &Control{}}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if a.IsConnected() {
		t.Fatal("a session without publication and subscription is connected")
	}
	if _, err := NewArchiveWithAeron(nil, nil, nil); err == nil {
		t.Fatal("NewArchiveWithAeron with a nil client: no error")
	}
}
