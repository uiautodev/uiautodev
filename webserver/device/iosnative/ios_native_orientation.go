package iosnative

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/danielpaulus/go-ios/ios"
)

// The lockdown SpringBoard services report the interface orientation; the
// devicecontrol CoreDevice service would too but its orientation feature
// rejects requests from go-ios's XPC client.
const nativeSpringBoardService = "com.apple.springboardservices"

const (
	nativeOrientationMinInterval  = time.Second
	nativeOrientationMaxInterval  = 5 * time.Second
	nativeOrientationStep         = time.Second
	nativeOrientationActiveWindow = nativeOrientationMaxInterval
)

// InterfaceOrientation reads the current interface orientation and returns
// the rotation relative to the portrait top edge in degrees clockwise
// (0/90/180/270).
func (n *iosNativeClient) InterfaceOrientation(_ context.Context) (int, error) {
	device, err := n.deviceEntry()
	if err != nil {
		return 0, err
	}
	conn, err := ios.ConnectToService(device, nativeSpringBoardService)
	if err != nil {
		return 0, fmt.Errorf("connect springboard services: %w", err)
	}
	defer conn.Close()
	codec := ios.NewPlistCodecReadWriter(conn.Reader(), conn.Writer())
	if err := codec.Write(map[string]interface{}{"command": "getInterfaceOrientation"}); err != nil {
		return 0, fmt.Errorf("send orientation request: %w", err)
	}
	var resp map[string]interface{}
	if err := codec.Read(&resp); err != nil {
		return 0, fmt.Errorf("read orientation reply: %w", err)
	}
	var value int64
	switch v := resp["interfaceOrientation"].(type) {
	case int64:
		value = v
	case uint64:
		value = int64(v)
	}
	return nativeSpringBoardOrientationDegrees(value)
}

// nativeSpringBoardOrientationDegrees converts SpringBoard's
// interfaceOrientation (1 portrait, 2 portrait upside down, 3 landscape right,
// 4 landscape left) to degrees clockwise from the portrait top edge.
func nativeSpringBoardOrientationDegrees(value int64) (int, error) {
	switch value {
	case 1:
		return 0, nil
	case 2:
		return 180, nil
	case 3:
		return 270, nil
	case 4:
		return 90, nil
	default:
		return 0, fmt.Errorf("springboard reported unknown interfaceOrientation %d", value)
	}
}

type nativeOrientationSub struct {
	ch chan int
}

// nativeOrientationHub polls the interface orientation once for all screen
// streams of a device. Its cadence follows iphone-control's RotationWatcher:
// one second while the interface changes or the user is acting, backing off by
// one second per unchanged poll to a five-second idle cap.
type nativeOrientationHub struct {
	mu          sync.Mutex
	poll        func(context.Context) (int, error)
	subs        map[*nativeOrientationSub]struct{}
	latest      int
	hasLatest   bool
	activeUntil time.Time
	wake        chan struct{}
	cancel      context.CancelFunc
}

var nativeOrientationHubs = struct {
	sync.Mutex
	m map[string]*nativeOrientationHub
}{m: map[string]*nativeOrientationHub{}}

func nativeOrientationHubFor(udid string) *nativeOrientationHub {
	nativeOrientationHubs.Lock()
	defer nativeOrientationHubs.Unlock()
	h := nativeOrientationHubs.m[udid]
	if h == nil {
		h = &nativeOrientationHub{
			subs: map[*nativeOrientationSub]struct{}{},
			wake: make(chan struct{}, 1),
		}
		nativeOrientationHubs.m[udid] = h
	}
	return h
}

func (h *nativeOrientationHub) deliver(value int) {
	h.mu.Lock()
	h.latest = value
	h.hasLatest = true
	subs := make([]*nativeOrientationSub, 0, len(h.subs))
	for sub := range h.subs {
		subs = append(subs, sub)
	}
	h.mu.Unlock()
	for _, sub := range subs {
		select {
		case sub.ch <- value:
		default:
			select {
			case <-sub.ch:
			default:
			}
			select {
			case sub.ch <- value:
			default:
			}
		}
	}
}

// catchUp hands `value` to subscribers whose channel is still empty (they
// have not seen any orientation yet) without disturbing the ones already
// up to date. Called right after each poll so a stream opened while a poll
// was in flight still receives the initial rotation.
func (h *nativeOrientationHub) catchUp(value int) {
	h.mu.Lock()
	subs := make([]*nativeOrientationSub, 0, len(h.subs))
	for sub := range h.subs {
		select {
		case <-sub.ch:
			subs = append(subs, sub)
		default:
		}
	}
	h.mu.Unlock()
	for _, sub := range subs {
		select {
		case sub.ch <- value:
		default:
		}
	}
}

func (h *nativeOrientationHub) acting(now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return now.Before(h.activeUntil)
}

func (h *nativeOrientationHub) run(ctx context.Context) {
	interval := nativeOrientationMinInterval
	var lastPoll time.Time
	last := -1
	hasValue := false
	for {
		var wait time.Duration
		if lastPoll.IsZero() {
			wait = 0
		} else if remaining := nativeOrientationMinInterval - time.Since(lastPoll); remaining > 0 && remaining < interval {
			wait = remaining
		} else {
			wait = interval
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		case <-h.wake:
			timer.Stop()
			interval = nativeOrientationMinInterval
			if !lastPoll.IsZero() {
				remaining := nativeOrientationMinInterval - time.Since(lastPoll)
				if remaining > 0 {
					timer := time.NewTimer(remaining)
					select {
					case <-ctx.Done():
						timer.Stop()
						return
					case <-timer.C:
					case <-h.wake:
						timer.Stop()
						continue
					}
				}
			}
		}
		h.mu.Lock()
		poll := h.poll
		h.mu.Unlock()
		if poll == nil {
			continue
		}
		value, err := poll(ctx)
		lastPoll = time.Now()
		if err != nil {
			interval = nativeOrientationMinInterval
			continue
		}
		changed := !hasValue || value != last
		hasValue = true
		last = value
		if changed || h.acting(lastPoll) {
			interval = nativeOrientationMinInterval
		} else {
			interval += nativeOrientationStep
			if interval > nativeOrientationMaxInterval {
				interval = nativeOrientationMaxInterval
			}
		}
		if changed {
			h.deliver(value)
		}
		// Late subscribers joined while the first poll was in flight and
		// missed the deliver above; hand the fresh value to them directly.
		h.catchUp(value)
	}
}

// subscribeNativeOrientation joins the shared orientation sampler for a
// device. The returned channel receives the current orientation immediately
// (once known) and every change; call cancel when the stream closes.
func SubscribeOrientation(ctx context.Context, udid string, poll func(context.Context) (int, error)) (<-chan int, func()) {
	h := nativeOrientationHubFor(udid)
	sub := &nativeOrientationSub{ch: make(chan int, 1)}
	h.mu.Lock()
	h.poll = poll
	h.activeUntil = time.Now().Add(nativeOrientationActiveWindow)
	h.subs[sub] = struct{}{}
	if h.hasLatest {
		select {
		case sub.ch <- h.latest:
		default:
		}
	}
	if h.cancel == nil {
		runCtx, cancel := context.WithCancel(context.Background())
		h.cancel = cancel
		go h.run(runCtx)
	}
	h.mu.Unlock()
	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subs, sub)
			if len(h.subs) == 0 && h.cancel != nil {
				h.cancel()
				h.cancel = nil
				h.hasLatest = false
			}
			h.mu.Unlock()
		})
	}
	return sub.ch, unsubscribe
}

// noteNativeOrientationActivity keeps orientation polling at its fast cadence
// for a short while after user input and wakes an idle-backed-off sampler.
func NoteOrientationActivity(udid string) {
	nativeOrientationHubs.Lock()
	h := nativeOrientationHubs.m[udid]
	nativeOrientationHubs.Unlock()
	if h == nil {
		return
	}
	now := time.Now()
	h.mu.Lock()
	wasActive := now.Before(h.activeUntil)
	h.activeUntil = now.Add(nativeOrientationActiveWindow)
	h.mu.Unlock()
	if !wasActive {
		select {
		case h.wake <- struct{}{}:
		default:
		}
	}
}
