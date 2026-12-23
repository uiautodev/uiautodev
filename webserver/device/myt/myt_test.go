package myt

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cnb.cool/openmyt/myt-sdk-golang/api/v2"
	"cnb.cool/openmyt/myt-sdk-golang/api/v3"
	"cnb.cool/openmyt/myt-sdk-golang/rpa"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

func TestNormalizeMYTHostIP(t *testing.T) {
	ok := []struct{ in, want string }{
		{"192.168.10.200", "192.168.10.200"},
		{" 10.0.0.5 ", "10.0.0.5"},
	}
	for _, tc := range ok {
		got, err := NormalizeMYTHostIP(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("NormalizeMYTHostIP(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	for _, in := range []string{"", "host.example.com", "::1", "2001:db8::1", "192.168.1", "192.168.1.1/24"} {
		if _, err := NormalizeMYTHostIP(in); err == nil {
			t.Errorf("NormalizeMYTHostIP(%q) should fail", in)
		}
	}
}

func TestConvertV3MachinesPortsAndRunningFilter(t *testing.T) {
	items := []v3.AndroidItem{
		{
			Id:          "cloud-running",
			Name:        "phone-a",
			Status:      "running",
			AdbPort:     5556,
			DoboxWidth:  "720",
			DoboxHeight: "1280",
			PortBindings: map[string][]v3.PortBinding{
				"9082/tcp": {{HostPort: "30201"}},
				"9083/tcp": {{HostPort: "30202"}},
				"5556/tcp": {{HostPort: "30203"}},
			},
		},
		{
			Id:           "cloud-default-adb",
			Name:         "phone-b",
			Status:       "running",
			PortBindings: map[string][]v3.PortBinding{"5555/tcp": {{HostPort: "30300"}}, "9082/tcp": {{HostPort: "30301"}}, "9083/tcp": {{HostPort: "30302"}}},
		},
		{Id: "cloud-stopped", Name: "stopped", Status: "stopped"},
	}
	machines := convertV3Machines("192.168.10.200", items)
	if len(machines) != 2 {
		t.Fatalf("got %d machines, want 2 running", len(machines))
	}
	a := machines[0]
	if a.APIPort != 30201 || a.RPAPort != 30202 || a.ADBPort != 30203 || a.Width != 720 || a.Height != 1280 {
		t.Fatalf("unexpected ports/dims: %+v", a)
	}
	if a.serial() != "192.168.10.200:cloud-running" {
		t.Fatalf("serial = %q", a.serial())
	}
	b := machines[1]
	if b.ADBPort != 30300 || b.APIPort != 30301 || b.RPAPort != 30302 {
		t.Fatalf("default AdbPort binding not used: %+v", b)
	}
}

func TestConvertV2Machines(t *testing.T) {
	items := []v2.AndroidInfo{
		{ID: "id1", Name: "one", Status: "running", APIPort: 9102, CtrPort: 9103, Adb: 9100, Width: "720", Height: "1280"},
		{ID: "id2", Name: "two", Status: "stopped"},
		{ID: "id3", Name: "three", State: "running", APIPort: 1, CtrPort: 2, Adb: 3},
	}
	machines := convertV2Machines("10.0.0.2", items)
	if len(machines) != 2 {
		t.Fatalf("got %d machines, want 2", len(machines))
	}
	if machines[0].APIPort != 9102 || machines[0].RPAPort != 9103 || machines[0].ADBPort != 9100 {
		t.Fatalf("unexpected v2 ports: %+v", machines[0])
	}
	if machines[1].CloudID != "id3" || machines[1].ADBPort != 3 {
		t.Fatalf("state-only running machine not converted: %+v", machines[1])
	}
}

func TestMYTRegistryDiscoveryMergeAndFailureRetention(t *testing.T) {
	oldList := mytListHostFunc
	oldDiscover := mytDiscoveryFunc
	oldTimeout := mytHostTimeout
	t.Cleanup(func() {
		mytListHostFunc = oldList
		mytDiscoveryFunc = oldDiscover
		mytHostTimeout = oldTimeout
	})
	mytHostTimeout = time.Second

	reg := newMYTRegistry()
	reg.configured = true
	reg.manualHosts = []string{"192.0.2.10"}
	reg.autoDiscover = true
	reg.hosts = map[string]*mytHostState{}

	fail := map[string]bool{}
	mytDiscoveryFunc = func(context.Context) ([]string, error) {
		return []string{"192.0.2.20", "192.0.2.10", "192.0.2.20"}, nil
	}
	mytListHostFunc = func(ctx context.Context, ip string) ([]mytMachine, error) {
		if fail[ip] {
			return nil, errors.New("host down")
		}
		return []mytMachine{{HostIP: ip, CloudID: "cloud-" + strings.ReplaceAll(ip, ".", "-"), Name: "name-" + ip, Status: "running"}}, nil
	}
	reg.Refresh(context.Background())
	serials := reg.listSerials()
	sort.Strings(serials)
	want := []string{
		"192.0.2.10:cloud-192-0-2-10",
		"192.0.2.20:cloud-192-0-2-20",
	}
	if strings.Join(serials, ",") != strings.Join(want, ",") {
		t.Fatalf("merged serials = %v, want %v", serials, want)
	}

	// A failed host keeps its previous list for up to 3 refresh cycles.
	fail["192.0.2.10"] = true
	for cycle := 1; cycle <= 3; cycle++ {
		reg.Refresh(context.Background())
		if _, ok := reg.lookup("192.0.2.10", "cloud-192-0-2-10"); !ok {
			t.Fatalf("host list dropped on failure cycle %d, want retained", cycle)
		}
	}
	reg.Refresh(context.Background())
	if _, ok := reg.lookup("192.0.2.10", "cloud-192-0-2-10"); ok {
		t.Fatalf("host list should be dropped after 3 failed refresh cycles")
	}
	// The other host stays healthy.
	if _, ok := reg.lookup("192.0.2.20", "cloud-192-0-2-20"); !ok {
		t.Fatalf("healthy host disappeared")
	}
}

func TestMYTRegistryMergesManualAndDiscoveredWithoutDuplicates(t *testing.T) {
	oldList := mytListHostFunc
	oldDiscover := mytDiscoveryFunc
	t.Cleanup(func() { mytListHostFunc = oldList; mytDiscoveryFunc = oldDiscover })

	reg := newMYTRegistry()
	reg.configured = true
	reg.manualHosts = []string{"192.0.2.1"}
	reg.autoDiscover = true
	reg.hosts = map[string]*mytHostState{}
	mytDiscoveryFunc = func(context.Context) ([]string, error) { return []string{"192.0.2.2"}, nil }
	mytListHostFunc = func(ctx context.Context, ip string) ([]mytMachine, error) {
		return []mytMachine{{HostIP: ip, CloudID: "cloud" + ip, Status: "running"}}, nil
	}
	reg.Refresh(context.Background())
	if len(reg.listSerials()) != 2 {
		t.Fatalf("expected manual + discovered = 2 devices, got %v", reg.listSerials())
	}

	// Disabling auto discovery removes discovered hosts while keeping manual.
	reg.mu.Lock()
	reg.autoDiscover = false
	reg.mu.Unlock()
	reg.Refresh(context.Background())
	serials := reg.listSerials()
	if len(serials) != 1 || !strings.HasPrefix(serials[0], "192.0.2.1:") {
		t.Fatalf("auto_discover=false should keep only manual host, got %v", serials)
	}
}

func TestMYTDeviceInfoAndConnect(t *testing.T) {
	m := mytMachine{
		HostIP: "192.168.10.200", CloudID: "abcdef123456", Name: "1797400061715_3_1",
		Status: "running", Image: "img", APIPort: 30201, RPAPort: 30202, ADBPort: 30200,
		Width: 720, Height: 1280,
	}
	d := &MYTDevice{machine: m}
	info := d.Info()
	if info.Platform != "android" || info.DeviceType != core.DeviceKindMyT || info.ID != "m-192.168.10.200:abcdef123456" {
		t.Fatalf("unexpected info id/platform/device type: %+v", info)
	}
	if info.Props["serial"] != "1797400061715_3_1" || info.Props["cloud_id"] != "abcdef123456" {
		t.Fatalf("unexpected props: %+v", info.Props)
	}
	connect, err := d.AcquireDeviceConnect()
	if err != nil {
		t.Fatal(err)
	}
	if connect.Type != "tcp" || connect.Transport != "adb" || connect.Endpoint != "192.168.10.200:30200" {
		t.Fatalf("unexpected connect info: %+v", connect)
	}
	if released, err := d.ReleaseDeviceConnect(); released || err != nil {
		t.Fatalf("ReleaseDeviceConnect = %v, %v; want false, nil", released, err)
	}
}

func TestParseMYTScreenSize(t *testing.T) {
	w, h, ok := parseMYTScreenSize("Physical size: 720x1280\nOrientation: Rotation0\n")
	if !ok || w != 720 || h != 1280 {
		t.Fatalf("portrait size = %d,%d,%v", w, h, ok)
	}
	w, h, ok = parseMYTScreenSize("Physical size: 720x1280\nOverride size: 1080x1920\nOrientation: Rotation90\n")
	if !ok || w != 1920 || h != 1080 {
		t.Fatalf("rotated override size = %d,%d,%v", w, h, ok)
	}
}

func TestMYTH264SPSAndAVCC(t *testing.T) {
	sps := []byte{
		0x67, 0x42, 0xc0, 0x1f, 0x8d, 0x8d, 0x50, 0x28, 0x02, 0xd9, 0x35, 0x01, 0x01, 0x01, 0x40,
		0x00, 0x00, 0x03, 0x00, 0x40, 0x00, 0x00, 0x0f, 0x23, 0xc2, 0x01, 0x0a, 0x80,
	}
	pps := []byte{0x68, 0xce, 0x3c, 0x80}
	w, h, err := mytParseSPS(sps)
	if err != nil {
		t.Fatal(err)
	}
	if w != 1280 || h != 720 {
		t.Fatalf("SPS dimensions = %dx%d, want 1280x720", w, h)
	}
	lw, lh := mytLogicalSize(w, h, 90)
	if lw != 720 || lh != 1280 {
		t.Fatalf("logical 90 rotation = %dx%d, want 720x1280", lw, lh)
	}
	lw, lh = mytLogicalSize(w, h, 270)
	if lw != 720 || lh != 1280 {
		t.Fatalf("logical 270 rotation = %dx%d, want 720x1280", lw, lh)
	}
	lw, lh = mytLogicalSize(w, h, 0)
	if lw != 1280 || lh != 720 {
		t.Fatalf("logical 0 rotation = %dx%d, want 1280x720", lw, lh)
	}

	avcc := mytBuildAVCC(sps, pps)
	if avcc[0] != 1 || avcc[1] != 0x42 || avcc[4] != 0xff || avcc[5] != 0xe1 {
		t.Fatalf("unexpected avcC header: % x", avcc[:6])
	}
	guide := int(avcc[6])<<8 | int(avcc[7])
	if int(guide) != len(sps) {
		t.Fatalf("SPS length field = %d, want %d", guide, len(sps))
	}
	// Parse the metadata message structure the WebSocket sends.
	meta := mytMetadataJSON(avcc, lw, lh, 0)
	var decoded mytVideoMetadata
	if err := json.Unmarshal(meta, &decoded); err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(decoded.AvcC)
	if err != nil || string(raw) != string(avcc) {
		t.Fatalf("metadata avcC mismatch: %v", err)
	}
	if decoded.Type != "metadata" || decoded.Width != 1280 || decoded.Height != 720 {
		t.Fatalf("unexpected metadata: %+v", decoded)
	}
}

func TestMYTFrameParsingAndKeyframeDetection(t *testing.T) {
	frame := append([]byte{0, 0, 0, 1, 0x67, 1, 2}, []byte{0, 0, 0, 1, 0x68, 3, 4}...)
	frame = append(frame, []byte{0, 0, 1, 0x65, 5, 6}...)
	nalus := mytSplitAnnexB(frame)
	if len(nalus) != 3 {
		t.Fatalf("got %d NALs, want 3: % x", len(nalus), nalus)
	}
	if mytNALUType(nalus[0]) != 7 || mytNALUType(nalus[1]) != 8 || mytNALUType(nalus[2]) != 5 {
		t.Fatalf("unexpected NAL types: %d %d %d", mytNALUType(nalus[0]), mytNALUType(nalus[1]), mytNALUType(nalus[2]))
	}
	if !mytFrameHasIDR(frame) {
		t.Fatalf("IDR frame not detected")
	}
	if mytFrameHasIDR([]byte{0, 0, 0, 1, 0x41, 9}) {
		t.Fatalf("P frame reported as IDR")
	}
}

func TestMYTVideoHubMetadataRotationAndSlowSubscriberGate(t *testing.T) {
	hub := &mytVideoHub{subs: map[*mytVideoSubscriber]struct{}{}, done: make(chan struct{})}
	hub.machine = mytMachine{Width: 720, Height: 1280}
	sub := &mytVideoSubscriber{ch: make(chan mytVideoMessage, 8), waitingForKeyframe: true}
	hub.subs[sub] = struct{}{}

	sps := []byte{
		0x67, 0x42, 0xc0, 0x1f, 0x8d, 0x8d, 0x50, 0x28, 0x02, 0xd9, 0x35, 0x01, 0x01, 0x01, 0x40,
		0x00, 0x00, 0x03, 0x00, 0x40, 0x00, 0x00, 0x0f, 0x23, 0xc2, 0x01, 0x0a, 0x80,
	}
	pps := []byte{0x68, 0xce, 0x3c, 0x80}
	configFrame := annexBConcat(sps, pps)
	hub.handleFrame(rpa.VideoFrame{Rotation: 90, Data: configFrame})
	msg := <-sub.ch
	if !msg.text {
		t.Fatalf("first message should be metadata text")
	}
	var meta mytVideoMetadata
	if err := json.Unmarshal(msg.data, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Width != 720 || meta.Height != 1280 || meta.Rotation != 90 {
		t.Fatalf("unexpected logical metadata: %+v", meta)
	}
	if !sub.waitingForKeyframe {
		t.Fatalf("subscriber should wait for IDR after metadata")
	}

	idr := []byte{0, 0, 0, 1, 0x65, 0xaa, 0xbb}
	hub.handleFrame(rpa.VideoFrame{Rotation: 90, Data: idr})
	dataMsg := <-sub.ch
	if dataMsg.text || string(dataMsg.data) != string(idr) {
		t.Fatalf("IDR frame not delivered: %+v", dataMsg)
	}
	if sub.waitingForKeyframe {
		t.Fatalf("keyframe gate should clear after IDR enqueued")
	}
	if string(hub.cachedIDR) != string(idr) {
		t.Fatalf("cached IDR mismatch")
	}

	// Rotation changes across orientation groups: re-send metadata with swapped
	// dimensions, drop the cached IDR and wait for a new IDR.
	hub.handleFrame(rpa.VideoFrame{Rotation: 0, Data: annexBConcat(sps, pps, []byte{0x41, 0x01})})
	metaMsg := <-sub.ch
	if !metaMsg.text {
		t.Fatalf("rotation change should re-send metadata")
	}
	var rotated mytVideoMetadata
	if err := json.Unmarshal(metaMsg.data, &rotated); err != nil {
		t.Fatal(err)
	}
	if rotated.Width != 1280 || rotated.Height != 720 || rotated.Rotation != 0 {
		t.Fatalf("rotation metadata should swap width/height: %+v", rotated)
	}
	if hub.cachedIDR != nil || !sub.waitingForKeyframe {
		t.Fatalf("rotation change should clear cached IDR and wait for new IDR")
	}
	if len(sub.ch) != 0 {
		t.Fatalf("P frame after rotation change must not be delivered before new IDR")
	}

	// Same orientation group but rotated 180 degrees: metadata must still be
	// re-sent so the client draws the frame upright.
	hub.handleFrame(rpa.VideoFrame{Rotation: 180, Data: annexBConcat(sps, pps, []byte{0x41, 0x02})})
	metaMsg = <-sub.ch
	if !metaMsg.text {
		t.Fatalf("180 degree rotation change should re-send metadata")
	}
	var flipped mytVideoMetadata
	if err := json.Unmarshal(metaMsg.data, &flipped); err != nil {
		t.Fatal(err)
	}
	if flipped.Rotation != 180 || flipped.Width != 1280 || flipped.Height != 720 {
		t.Fatalf("180 degree metadata mismatch: %+v", flipped)
	}
	if hub.rotation != 180 {
		t.Fatalf("hub rotation = %d, want 180", hub.rotation)
	}

	// Slow subscriber gate: when the queue is full, only an IDR actually
	// enqueued may clear waitingForKeyframe.
	slow := &mytVideoSubscriber{ch: make(chan mytVideoMessage, 1), waitingForKeyframe: false}
	slow.ch <- mytVideoMessage{data: []byte("old")}
	hub.subs = map[*mytVideoSubscriber]struct{}{slow: {}}
	hub.handleFrame(rpa.VideoFrame{Rotation: 0, Data: []byte{0, 0, 0, 1, 0x41, 0x02}})
	if !slow.waitingForKeyframe {
		t.Fatalf("slow subscriber should gate after dropped frame")
	}
	hub.handleFrame(rpa.VideoFrame{Rotation: 0, Data: idr})
	if !slow.waitingForKeyframe {
		t.Fatalf("dropped IDR must not clear the keyframe gate")
	}
	<-slow.ch
	hub.handleFrame(rpa.VideoFrame{Rotation: 0, Data: idr})
	if slow.waitingForKeyframe {
		t.Fatalf("IDR enqueued after draining should clear the gate")
	}
}

func TestMYTVideoEnsureStartedRejectsMissingRPAPort(t *testing.T) {
	hub := &mytVideoHub{
		deviceID: "m-192.0.2.1:cloud",
		machine:  mytMachine{HostIP: "192.0.2.1", RPAPort: 0},
		subs:     map[*mytVideoSubscriber]struct{}{},
		done:     make(chan struct{}),
	}
	err := hub.ensureStarted()
	if err == nil || !strings.Contains(err.Error(), "no RPA port mapping") {
		t.Fatalf("ensureStarted error = %v, want missing RPA port mapping", err)
	}
	if hub.running || hub.client != nil {
		t.Fatalf("hub should not be running after RPAPort rejection")
	}
}

type fakeMYTStreamClient struct {
	rpa.RPA
	closed         bool
	liveErr        error
	checkLiveCalls atomic.Int32
	closeSeen      chan struct{}
}

func (f *fakeMYTStreamClient) IsClosed() bool { return f.closed }

func (f *fakeMYTStreamClient) CheckLive(context.Context) error {
	f.checkLiveCalls.Add(1)
	return f.liveErr
}

func (f *fakeMYTStreamClient) StopVideoStream(context.Context) error { return nil }

func (f *fakeMYTStreamClient) Close() error {
	if f.closeSeen != nil {
		select {
		case <-f.closeSeen:
		default:
			close(f.closeSeen)
		}
	}
	f.closed = true
	return nil
}

func TestMYTVideoHubResetsWhenClientDies(t *testing.T) {
	oldInterval := mytVideoWatchInterval
	mytVideoWatchInterval = 10 * time.Millisecond
	t.Cleanup(func() { mytVideoWatchInterval = oldInterval })

	key := "m-192.0.2.1:cloud-closed"
	client := &fakeMYTStreamClient{closed: true, closeSeen: make(chan struct{})}
	hub := &mytVideoHub{
		deviceID: key,
		machine:  mytMachine{HostIP: "192.0.2.1", RPAPort: 9083},
		client:   client,
		running:  true,
		subs:     map[*mytVideoSubscriber]struct{}{},
		done:     make(chan struct{}),
	}
	sub := &mytVideoSubscriber{ch: make(chan mytVideoMessage, 1), done: make(chan struct{})}
	hub.subs[sub] = struct{}{}
	mytVideoHubsMu.Lock()
	mytVideoHubs[key] = hub
	mytVideoHubsMu.Unlock()
	t.Cleanup(func() {
		mytVideoHubsMu.Lock()
		delete(mytVideoHubs, key)
		mytVideoHubsMu.Unlock()
	})

	go hub.watchStream(client)
	select {
	case <-hub.done:
	case <-time.After(time.Second):
		t.Fatal("hub was not closed after stream failure")
	}
	select {
	case <-client.closeSeen:
	case <-time.After(time.Second):
		t.Fatal("dead client was not closed")
	}

	hub.mu.Lock()
	closed, running, stored := hub.closed, hub.running, hub.client != nil
	hub.mu.Unlock()
	if !closed || running || stored {
		t.Fatalf("hub state after failure: closed=%v running=%v client!=nil=%v", closed, running, stored)
	}
	mytVideoHubsMu.Lock()
	_, stillRegistered := mytVideoHubs[key]
	mytVideoHubsMu.Unlock()
	if stillRegistered {
		t.Fatal("failed hub should be removed from registry")
	}
}

func TestMYTVideoHubIgnoresCheckLiveTimeoutWhileStreaming(t *testing.T) {
	oldInterval := mytVideoWatchInterval
	mytVideoWatchInterval = 10 * time.Millisecond
	t.Cleanup(func() { mytVideoWatchInterval = oldInterval })

	client := &fakeMYTStreamClient{liveErr: errors.New("check live timed out"), closeSeen: make(chan struct{})}
	hub := &mytVideoHub{
		deviceID: "m-192.0.2.1:cloud-checklive",
		machine:  mytMachine{HostIP: "192.0.2.1", RPAPort: 9083},
		client:   client,
		running:  true,
		subs:     map[*mytVideoSubscriber]struct{}{},
		done:     make(chan struct{}),
	}
	watchDone := make(chan struct{})
	go func() {
		hub.watchStream(client)
		close(watchDone)
	}()
	t.Cleanup(func() {
		hub.mu.Lock()
		dead := hub.closeLocked()
		hub.mu.Unlock()
		<-watchDone
		closeMYTVideoClient(dead)
	})

	select {
	case <-hub.done:
		t.Fatal("hub closed while the video stream was still alive")
	case <-time.After(80 * time.Millisecond):
	}
	if calls := client.checkLiveCalls.Load(); calls != 0 {
		t.Fatalf("CheckLive called %d times, want 0 while video streaming", calls)
	}
}

func TestMYTVideoHubResetsAfterFrameSilence(t *testing.T) {
	oldInterval := mytVideoWatchInterval
	oldTimeout := mytVideoSilenceTimeout
	mytVideoWatchInterval = 10 * time.Millisecond
	mytVideoSilenceTimeout = 35 * time.Millisecond
	t.Cleanup(func() {
		mytVideoWatchInterval = oldInterval
		mytVideoSilenceTimeout = oldTimeout
	})

	key := "m-192.0.2.1:cloud-silence"
	client := &fakeMYTStreamClient{closeSeen: make(chan struct{})}
	hub := &mytVideoHub{
		deviceID: key,
		machine:  mytMachine{HostIP: "192.0.2.1", RPAPort: 9083},
		client:   client,
		running:  true,
		subs:     map[*mytVideoSubscriber]struct{}{},
		done:     make(chan struct{}),
	}
	mytVideoHubsMu.Lock()
	mytVideoHubs[key] = hub
	mytVideoHubsMu.Unlock()
	t.Cleanup(func() {
		mytVideoHubsMu.Lock()
		delete(mytVideoHubs, key)
		mytVideoHubsMu.Unlock()
	})

	watchDone := make(chan struct{})
	go func() {
		hub.watchStream(client)
		close(watchDone)
	}()

	select {
	case <-hub.done:
	case <-time.After(time.Second):
		t.Fatal("hub did not close after the stream stopped sending frames")
	}
	<-watchDone
	select {
	case <-client.closeSeen:
	case <-time.After(time.Second):
		t.Fatal("stalled client was not closed")
	}
	mytVideoHubsMu.Lock()
	_, stillRegistered := mytVideoHubs[key]
	mytVideoHubsMu.Unlock()
	if stillRegistered {
		t.Fatal("stalled hub should be removed from registry")
	}
}

func TestMYTVideoHubStaysAliveWhileFramesArrive(t *testing.T) {
	oldInterval := mytVideoWatchInterval
	oldTimeout := mytVideoSilenceTimeout
	mytVideoWatchInterval = 10 * time.Millisecond
	mytVideoSilenceTimeout = 45 * time.Millisecond
	t.Cleanup(func() {
		mytVideoWatchInterval = oldInterval
		mytVideoSilenceTimeout = oldTimeout
	})

	key := "m-192.0.2.1:cloud-frames"
	client := &fakeMYTStreamClient{closeSeen: make(chan struct{})}
	hub := &mytVideoHub{
		deviceID:    key,
		machine:     mytMachine{HostIP: "192.0.2.1", RPAPort: 9083},
		client:      client,
		running:     true,
		lastFrameAt: time.Now(),
		subs:        map[*mytVideoSubscriber]struct{}{},
		done:        make(chan struct{}),
	}
	mytVideoHubsMu.Lock()
	mytVideoHubs[key] = hub
	mytVideoHubsMu.Unlock()
	t.Cleanup(func() {
		mytVideoHubsMu.Lock()
		delete(mytVideoHubs, key)
		mytVideoHubsMu.Unlock()
	})

	watchDone := make(chan struct{})
	go func() {
		hub.watchStream(client)
		close(watchDone)
	}()
	t.Cleanup(func() {
		hub.mu.Lock()
		dead := hub.closeLocked()
		hub.mu.Unlock()
		<-watchDone
		closeMYTVideoClient(dead)
	})

	for i := 0; i < 6; i++ {
		time.Sleep(10 * time.Millisecond)
		hub.handleFrame(rpa.VideoFrame{Data: []byte{0, 0, 0, 1, 0x41, 0x01}})
		select {
		case <-hub.done:
			t.Fatal("hub closed while frames were still arriving")
		default:
		}
	}
	if calls := client.checkLiveCalls.Load(); calls != 0 {
		t.Fatalf("CheckLive called %d times, want 0 while frames are flowing", calls)
	}

	select {
	case <-hub.done:
	case <-time.After(time.Second):
		t.Fatal("hub did not close after frames stopped")
	}
}

type fakeMYTStreamClientNoIsClosed struct {
	rpa.RPA
	liveErr        error
	checkLiveCalls atomic.Int32
}

func (f *fakeMYTStreamClientNoIsClosed) CheckLive(context.Context) error {
	f.checkLiveCalls.Add(1)
	return f.liveErr
}

func TestMYTVideoClientAliveFallsBackToCheckLive(t *testing.T) {
	failing := &fakeMYTStreamClientNoIsClosed{liveErr: errors.New("disconnected")}
	if mytVideoClientAlive(failing) {
		t.Fatal("client without IsClosed should fail when CheckLive fails")
	}
	if calls := failing.checkLiveCalls.Load(); calls != 1 {
		t.Fatalf("CheckLive called %d times, want 1", calls)
	}

	alive := &fakeMYTStreamClientNoIsClosed{}
	if !mytVideoClientAlive(alive) {
		t.Fatal("client without IsClosed should stay alive when CheckLive succeeds")
	}
}

func annexBConcat(nalus ...[]byte) []byte {
	out := make([]byte, 0)
	for _, nalu := range nalus {
		out = append(out, 0, 0, 0, 1)
		out = append(out, nalu...)
	}
	return out
}

func TestMYTParseRPAOutput(t *testing.T) {
	out, code, err := mytParseRPAOutput("hello\n\x00" + mytRPAExitMarker + "7\n")
	if err != nil || code != 7 || out != "hello\n" {
		t.Fatalf("parse = %q, %d, %v", out, code, err)
	}
	if _, _, err := mytParseRPAOutput("no marker"); err == nil {
		t.Fatalf("missing marker should error")
	}
	wrapped := mytRPAWrappedCommand("false")
	if !strings.Contains(wrapped, "echo '"+mytRPAExitMarker+"'") {
		t.Fatalf("wrapped command lacks exit marker: %q", wrapped)
	}
}

func TestMYTScrollGestureMinimumDistance(t *testing.T) {
	sx, sy, ex, ey, ok := mytScrollGesture(360, 640, 0, -10)
	if !ok {
		t.Fatal("scroll gesture should be produced")
	}
	if sx != 360 || sy != 640 {
		t.Fatalf("scroll must start at pointer, got %d,%d", sx, sy)
	}
	dist := math.Hypot(float64(ex-sx), float64(ey-sy))
	if dist < 72 {
		t.Fatalf("scroll distance = %v, want >= 72", dist)
	}
	if ey >= sy {
		t.Fatalf("negative deltaY should move finger up, got %d -> %d", sy, ey)
	}
	sx, sy, ex, ey, _ = mytScrollGesture(100, 100, 150, 0)
	if ex-sx < 150 || sy != 100 || ey != 100 {
		t.Fatalf("large delta should keep direction/magnitude: (%d,%d)->(%d,%d)", sx, sy, ex, ey)
	}
	if _, _, _, _, ok := mytScrollGesture(1, 1, 0, 0); ok {
		t.Fatalf("zero delta should not create a gesture")
	}
}

func TestMYTShellQuote(t *testing.T) {
	if got := mytShellQuote("/sdcard/a b'c"); got != `'/sdcard/a b'\''c'` {
		t.Fatalf("quote = %q", got)
	}
}

func TestMYTUninstallApp(t *testing.T) {
	original := uninstallMYTApp
	t.Cleanup(func() { uninstallMYTApp = original })

	var got string
	uninstallMYTApp = func(_ *MYTDevice, appID string) (string, int, error) {
		got = appID
		return "Success\n", 0, nil
	}

	d := &MYTDevice{}
	if err := d.UninstallApp("com.example.app"); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if got != "com.example.app" {
		t.Fatalf("uninstaller got %q", got)
	}

	if err := d.UninstallApp("bad pkg"); err == nil {
		t.Fatal("expected invalid app_id error")
	}

	uninstallMYTApp = func(*MYTDevice, string) (string, int, error) {
		return "Failure [DELETE_FAILED_INTERNAL_ERROR]", 0, nil
	}
	if err := d.UninstallApp("com.example.app"); err == nil {
		t.Fatal("expected failure output error")
	}
}
