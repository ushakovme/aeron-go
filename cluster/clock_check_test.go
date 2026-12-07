package cluster

import "testing"

// The clock is checked on the first DoWork iteration and then once per clockCheckInterval.
func TestClockCheckDueEveryInterval(t *testing.T) {
	var agent ClusteredServiceAgent
	var due []int
	for i := 0; i < 3*clockCheckInterval; i++ {
		if agent.clockCheckDue() {
			due = append(due, i)
		}
	}
	want := []int{0, clockCheckInterval, 2 * clockCheckInterval}
	if len(due) != len(want) {
		t.Fatalf("clock checked on iterations %v, want %v", due, want)
	}
	for i := range want {
		if due[i] != want[i] {
			t.Fatalf("clock checked on iterations %v, want %v", due, want)
		}
	}
}
