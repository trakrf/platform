package actor

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// blocked returns an actor whose first item blocks until release is closed, and
// the items it processed, in order.
func blocked(t *testing.T, capacity int, onDrop func()) (*Actor[int], chan struct{}, func() []int) {
	t.Helper()
	release, started := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	var got []int
	a := New(capacity, onDrop, func(n int) {
		if n == 0 {
			close(started)
			<-release
		}
		mu.Lock()
		got = append(got, n)
		mu.Unlock()
	})
	t.Cleanup(a.Stop)
	require.True(t, a.Submit(0))
	<-started
	return a, release, func() []int {
		mu.Lock()
		defer mu.Unlock()
		return append([]int(nil), got...)
	}
}

func TestActor_OverflowDropsTheOldestAndCountsIt(t *testing.T) {
	dropped := 0
	a, release, got := blocked(t, 2, func() { dropped++ })
	for n := 1; n <= 4; n++ {
		a.Submit(n)
	}
	assert.Equal(t, 2, a.Queued())
	assert.Equal(t, 2, dropped)

	close(release)
	require.Eventually(t, func() bool { return len(got()) == 3 }, time.Second, time.Millisecond)
	assert.Equal(t, []int{0, 3, 4}, got(), "the two oldest waiting were dropped; order kept")
}

func TestActor_ControlRunsBeforeQueuedItems(t *testing.T) {
	a, release, got := blocked(t, 8, nil)
	a.Submit(1)
	ran := make(chan []int, 1)
	a.Control(func() { ran <- got() })
	close(release)
	assert.Equal(t, []int{0}, <-ran)
}

func TestActor_StopDropsTheMailboxAndRefusesMore(t *testing.T) {
	a, release, got := blocked(t, 8, nil)
	a.Submit(1)
	a.Stop()
	close(release)
	<-a.Done()
	assert.False(t, a.Submit(2))
	assert.False(t, a.Control(func() {}))
	assert.Never(t, func() bool { return len(got()) > 1 }, 50*time.Millisecond, time.Millisecond)
}
