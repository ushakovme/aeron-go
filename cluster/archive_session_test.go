package cluster

import (
	"errors"
	"testing"

	"github.com/lirm/aeron-go/aeron"
)

type fakeArchive struct {
	connected bool
	closed    int
}

func (a *fakeArchive) AddRecordedPublication(string, int32) (*aeron.Publication, error) {
	return nil, errors.New("not used")
}
func (a *fakeArchive) IsConnected() bool { return a.connected }
func (a *fakeArchive) Close() error      { a.closed++; return nil }

// The agent opens one archive session for all its snapshots: it is reused while connected, a new
// one is opened after it lost the archive or after a failed snapshot dropped it, and drop (the
// close of the agent) closes it once (patch 8 in PATCHES.md).
func TestArchiveSessionReused(t *testing.T) {
	var opened []*fakeArchive
	fail := false
	s := archiveSession{connect: func() (snapshotArchive, error) {
		if fail {
			return nil, errors.New("archive unavailable")
		}
		a := &fakeArchive{connected: true}
		opened = append(opened, a)
		return a, nil
	}}
	mustGet := func() snapshotArchive {
		t.Helper()
		a, err := s.get()
		if err != nil {
			t.Fatal(err)
		}
		return a
	}

	first := mustGet()
	if mustGet() != first || mustGet() != first || len(opened) != 1 {
		t.Fatalf("session not reused: opened %d", len(opened))
	}

	opened[0].connected = false // the archive dropped the session
	second := mustGet()
	if second == first || len(opened) != 2 || opened[0].closed != 1 {
		t.Fatalf("lost session: opened %d, first closed %d", len(opened), opened[0].closed)
	}

	s.drop() // a snapshot failed on it
	fail = true
	if _, err := s.get(); err == nil {
		t.Fatal("get with the archive unavailable: no error")
	}
	if opened[1].closed != 1 || s.arch != nil {
		t.Fatalf("dropped session: closed %d, kept %v", opened[1].closed, s.arch)
	}
	fail = false
	third := mustGet()
	if third == second || len(opened) != 3 {
		t.Fatalf("no new session after the failure: opened %d", len(opened))
	}

	s.drop()
	s.drop()
	if opened[2].closed != 1 {
		t.Fatalf("close of the agent: closed %d times, want 1", opened[2].closed)
	}
}
