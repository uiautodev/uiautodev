package iosnative

import (
	"context"
	"testing"
	"time"
)

func TestNativeSpringBoardOrientationDegrees(t *testing.T) {
	cases := map[int64]int{1: 0, 2: 180, 3: 270, 4: 90}
	for value, want := range cases {
		got, err := nativeSpringBoardOrientationDegrees(value)
		if err != nil || got != want {
			t.Fatalf("nativeSpringBoardOrientationDegrees(%d) = %d, %v; want %d", value, got, err, want)
		}
	}
	if _, err := nativeSpringBoardOrientationDegrees(0); err == nil {
		t.Fatal("orientation 0 should be unknown")
	}
}

func TestSubscribeNativeOrientationSharesSamplerAndDelivers(t *testing.T) {
	udid := "orientation-hub"
	polls := make(chan int, 8)
	defer close(polls)
	t.Cleanup(func() {
		nativeOrientationHubs.Lock()
		if hub := nativeOrientationHubs.m[udid]; hub != nil {
			if hub.cancel != nil {
				hub.cancel()
			}
			delete(nativeOrientationHubs.m, udid)
		}
		nativeOrientationHubs.Unlock()
	})

	ctx := context.Background()
	ch1, cancel1 := SubscribeOrientation(ctx, udid, func(c context.Context) (int, error) {
		select {
		case v := <-polls:
			return v, nil
		case <-time.After(50 * time.Millisecond):
			return 0, nil
		}
	})
	defer cancel1()

	select {
	case v := <-ch1:
		if v != 0 {
			t.Fatalf("first value = %d, want 0", v)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting initial orientation")
	}

	polls <- 90
	select {
	case v := <-ch1:
		if v != 90 {
			t.Fatalf("second value = %d, want 90", v)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting rotation change")
	}

	// A second subscriber gets the cached value immediately through the same
	// sampler (the hub was already polling; the poll func stays shared).
	ch2, cancel2 := SubscribeOrientation(ctx, udid, nil)
	defer cancel2()
	select {
	case v := <-ch2:
		if v != 90 {
			t.Fatalf("late subscriber value = %d, want cached 90", v)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting cached orientation")
	}

	// A third subscriber joining between polls still receives the fresh value
	// right after the next poll completes (catch-up path).
	ch3, cancel3 := SubscribeOrientation(ctx, udid, nil)
	defer cancel3()
	select {
	case v := <-ch3:
		if v != 90 {
			t.Fatalf("catch-up subscriber value = %d, want 90", v)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting catch-up orientation")
	}

	// Unsubscribing all stops the sampler.
	cancel1()
	cancel2()
	cancel3()
	// Wait for the poll in flight (up to 50ms) to notice the cancellation.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		nativeOrientationHubs.Lock()
		hub := nativeOrientationHubs.m[udid]
		stopped := hub == nil || hub.cancel == nil
		nativeOrientationHubs.Unlock()
		if stopped {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	nativeOrientationHubs.Lock()
	hub := nativeOrientationHubs.m[udid]
	stopped := hub == nil || hub.cancel == nil
	nativeOrientationHubs.Unlock()
	if !stopped {
		t.Fatal("sampler did not stop after the last subscriber left")
	}
}

func TestNoteNativeOrientationActivityWakesIdleSampler(t *testing.T) {
	udid := "orientation-wake"
	h := nativeOrientationHubFor(udid)
	h.mu.Lock()
	h.activeUntil = time.Now().Add(-time.Minute)
	h.mu.Unlock()
	t.Cleanup(func() {
		nativeOrientationHubs.Lock()
		if hub := nativeOrientationHubs.m[udid]; hub != nil {
			if hub.cancel != nil {
				hub.cancel()
			}
			delete(nativeOrientationHubs.m, udid)
		}
		nativeOrientationHubs.Unlock()
	})

	NoteOrientationActivity(udid)
	h.mu.Lock()
	active := time.Now().Before(h.activeUntil)
	h.mu.Unlock()
	if !active {
		t.Fatal("activity did not extend the active window")
	}
}
