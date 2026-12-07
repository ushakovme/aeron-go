package cluster

import (
	"testing"

	"github.com/lirm/aeron-go/aeron"
	"github.com/lirm/aeron-go/aeron/logbuffer/term"
)

// emptyImage is a log image with no new frames: BoundedPoll reads nothing.
type emptyImage struct{ aeron.Image }

func (emptyImage) BoundedPoll(term.FragmentHandler, int64, int) int { return 0 }

// Polling the log in the service loop does not allocate: the fragment handler is created once, as
// in newClusteredServiceAgent, not as a method value on every poll call.
func TestBoundedLogAdapterPollDoesNotAllocate(t *testing.T) {
	adapter := &boundedLogAdapter{options: &Options{LogFragmentLimit: 50}, image: emptyImage{}}
	adapter.fragmentHandler = adapter.onFragment
	if allocs := testing.AllocsPerRun(1000, func() { adapter.poll(0) }); allocs != 0 {
		t.Fatalf("poll allocates %.0f times per call", allocs)
	}
}
