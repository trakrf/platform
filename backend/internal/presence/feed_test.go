package presence

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func pos(org, asset, loc int) Record {
	return Record{Kind: KindPosition, OrgID: org, AssetID: asset, LocationID: loc}
}

func drain(ch <-chan Record) []Record {
	var out []Record
	for {
		select {
		case r := <-ch:
			out = append(out, r)
		default:
			return out
		}
	}
}

func TestFeed_ThrottlesPerAssetAndKeepsTheLatest(t *testing.T) {
	clk := newFakeClock()
	f := NewFeed(clk, time.Second)
	ch, cancel := f.Subscribe(1)
	defer cancel()

	f.Publish(pos(1, 100, 5))
	f.Publish(pos(1, 100, 6))
	f.Publish(pos(1, 100, 7))
	f.Publish(pos(1, 200, 5)) // another asset is not held back
	assert.Equal(t, []Record{pos(1, 100, 5), pos(1, 200, 5)}, drain(ch))

	clk.Advance(999 * time.Millisecond)
	assert.Empty(t, drain(ch))
	clk.Advance(time.Millisecond)
	assert.Equal(t, []Record{pos(1, 100, 7)}, drain(ch), "trailing edge: only the latest")

	clk.Advance(2 * time.Second)
	f.Publish(pos(1, 100, 8))
	assert.Equal(t, []Record{pos(1, 100, 8)}, drain(ch), "quiet for a second: straight through")
}

func TestFeed_IsPerOrg_AndCancelUnsubscribes(t *testing.T) {
	clk := newFakeClock()
	f := NewFeed(clk, time.Second)
	ch1, cancel1 := f.Subscribe(1)
	ch2, cancel2 := f.Subscribe(2)
	defer cancel2()

	f.Publish(pos(2, 100, 5))
	assert.Empty(t, drain(ch1))
	assert.Len(t, drain(ch2), 1)

	cancel1()
	cancel1() // idempotent
	f.Publish(pos(1, 300, 5))
	assert.Empty(t, drain(ch1))
}

func TestFeed_SlowSubscriberDropsInsteadOfBlocking(t *testing.T) {
	clk := newFakeClock()
	f := NewFeed(clk, 0)
	ch, cancel := f.Subscribe(1)
	defer cancel()
	for i := 0; i < subscriberBuffer+10; i++ {
		f.Publish(pos(1, i, 5))
	}
	assert.Len(t, drain(ch), subscriberBuffer)
}
