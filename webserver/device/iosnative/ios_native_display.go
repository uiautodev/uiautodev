package iosnative

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/danielpaulus/go-ios/ios"
	"github.com/danielpaulus/go-ios/ios/xpc"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protowire"
	"howett.net/plist"
)

const (
	nativeDisplayStreamService    = "com.apple.coredevice.displayservice"
	nativeDisplayStartFeature     = "com.apple.coredevice.feature.startmediastream"
	nativeDisplayStopFeature      = "com.apple.coredevice.feature.stopmediastream"
	nativeDisplayStartAction      = "com.apple.coredevice.action.mediastreamstart"
	nativeDisplayStopAction       = "com.apple.coredevice.action.mediastreamstop"
	nativeDisplaySupportedFeature = uint64(140)
	nativeDisplayAccessNetwork    = int64(1)
	nativeDisplayTransport        = int64(2)
	nativeDisplayTimeoutSeconds   = uint64(3600)
	nativeDisplayIDMain           = 1

	nativeNegotiatorModeVideo = 5
	nativeDecoderName         = "Viceroy 1.7.0"
	nativeResEntryCodecCapID  = 50115
	nativeHEVCFeatures        = "FLS;SW:1;"
	nativeAVCFeatures         = "FLS;MS:-1;LF:-1;LTR;CABAC;POS:0;EOD:1;HTS:2;RR:3;AR:16/9,5/8;XR:16/9,5/8;"
	nativeHEVCPayloadType     = 123
	nativeAVCPayloadType      = 100
	nativeCapturedVideoTime   = uint64(17137042128614416384)

	nativeScreenBitrateDefault   = uint64(20_000_000)
	nativeScreenBitrateMin       = uint64(500_000)
	nativeScreenBitrateMax       = uint64(20_000_000)
	nativeScreenBitrateTierFlags = uint64(0x20000)
)

var nativeHostIdentity = struct {
	Model     string
	OSVersion string
	Build     string
}{
	Model:     "Mac15,9",
	OSVersion: "2205.3.1",
	Build:     "25F80",
}

// [parameter id value flags]; the id 0 / 0x20000 entry carries the negotiated max bitrate.
var nativeDefaultBitrateTiers = [][3]uint64{
	{4074, 0, 16384},
	{0, 75_000_000, 524288},
	{0, 40_000_000, 12288},
	{16, 4100, 0},
	{0, 20_000_000, 98304},
	{4, 6500, 0},
	{0, nativeScreenBitrateDefault, nativeScreenBitrateTierFlags},
	{0, 100_000_000, 1048576},
	{0, 60_000_000, 262144},
	{1, 299, 0},
}

func nativeFieldVarint(out []byte, field, value uint64) []byte {
	out = protowire.AppendTag(out, protowire.Number(field), protowire.VarintType)
	return protowire.AppendVarint(out, value)
}

func nativeFieldBool(out []byte, field uint64, value bool) []byte {
	if value {
		return nativeFieldVarint(out, field, 1)
	}
	return nativeFieldVarint(out, field, 0)
}

func nativeFieldBytes(out []byte, field uint64, value []byte) []byte {
	out = protowire.AppendTag(out, protowire.Number(field), protowire.BytesType)
	return protowire.AppendBytes(out, value)
}

func nativeFieldString(out []byte, field uint64, value string) []byte {
	out = protowire.AppendTag(out, protowire.Number(field), protowire.BytesType)
	return protowire.AppendString(out, value)
}

func nativeFieldVarintPadded(out []byte, field, value uint64, width int) []byte {
	out = protowire.AppendTag(out, protowire.Number(field), protowire.VarintType)
	encoded := protowire.AppendVarint(nil, value)
	for len(encoded) < width {
		encoded[len(encoded)-1] |= 0x80
		encoded = append(encoded, 0x00)
	}
	return append(out, encoded...)
}

func nativeResEntry(pairIndex uint64) []byte {
	entry := nativeFieldVarint(nil, 1, 1)
	entry = nativeFieldVarint(entry, 2, pairIndex)
	entry = nativeFieldVarint(entry, 3, nativeResEntryCodecCapID)
	return nativeFieldVarint(entry, 4, 0)
}

func nativeCodecBank(payloadType uint64, features string, trailer uint64, resPairCount int) []byte {
	bank := nativeFieldVarint(nil, 1, payloadType)
	for i := 0; i < resPairCount; i++ {
		bank = nativeFieldBytes(bank, 2, nativeResEntry(uint64(1+i%2)))
	}
	bank = nativeFieldString(bank, 3, features)
	return nativeFieldVarint(bank, 4, trailer)
}

func nativeVideoSettings(sessionID uint32) []byte {
	out := nativeFieldVarintPadded(nil, 1, uint64(sessionID), 5)
	// allowRTCPFB lets the device act on PLI/FIR keyframe requests.
	out = nativeFieldBool(out, 2, true)
	out = nativeFieldBytes(out, 3, nativeCodecBank(nativeHEVCPayloadType, nativeHEVCFeatures, 1, 4))
	out = nativeFieldBytes(out, 3, nativeCodecBank(nativeAVCPayloadType, nativeAVCFeatures, 14, 2))
	out = nativeFieldBool(out, 7, false)
	out = nativeFieldVarint(out, 8, 63)
	out = nativeFieldVarint(out, 10, 1)
	return nativeFieldVarint(out, 12, 1)
}

func normalizeNativeScreenBitrate(bitrate uint64) uint64 {
	if bitrate == 0 {
		return nativeScreenBitrateDefault
	}
	if bitrate < nativeScreenBitrateMin {
		return nativeScreenBitrateMin
	}
	if bitrate > nativeScreenBitrateMax {
		return nativeScreenBitrateMax
	}
	return bitrate
}

func nativeVideoMediaBlob(sessionID uint32, maxBitrate uint64) []byte {
	maxBitrate = normalizeNativeScreenBitrate(maxBitrate)
	blob := nativeFieldVarint(nil, 1, 1)
	blob = nativeFieldVarint(blob, 2, 1)
	blob = nativeFieldBytes(blob, 5, nativeVideoSettings(sessionID))
	blob = nativeFieldString(blob, 6, nativeDecoderName)
	blob = nativeFieldVarint(blob, 8, 0)
	for _, tier := range nativeDefaultBitrateTiers {
		id, value, flags := tier[0], tier[1], tier[2]
		if id == 0 && flags == nativeScreenBitrateTierFlags {
			value = maxBitrate
		}
		entry := nativeFieldVarint(nil, 1, id)
		entry = nativeFieldVarint(entry, 2, value)
		if flags != 0 {
			entry = nativeFieldVarint(entry, 3, flags)
		}
		blob = nativeFieldBytes(blob, 9, entry)
	}
	blob = nativeFieldVarint(blob, 13, nativeCapturedVideoTime)
	blob = nativeFieldVarint(blob, 14, 2)
	blob = nativeFieldVarint(blob, 16, 0)
	return nativeFieldVarint(blob, 18, 1)
}

func nativeRemoteEndpointInfo() []byte {
	info := nativeFieldVarint(nil, 1, 0)
	info = nativeFieldVarint(info, 2, 1)
	info = nativeFieldString(info, 3, nativeHostIdentity.Model)
	info = nativeFieldString(info, 4, nativeHostIdentity.OSVersion)
	return nativeFieldString(info, 5, nativeHostIdentity.Build)
}

type nativeNegotiatorOffer struct {
	RemoteEndpointInfo []byte `plist:"avcMediaStreamOptionRemoteEndpointInfo"`
	NegotiatorMode     int    `plist:"avcMediaStreamNegotiatorMode"`
	MediaBlob          []byte `plist:"avcMediaStreamNegotiatorMediaBlob"`
	CallID             string `plist:"avcMediaStreamOptionCallID"`
}

func buildNativeVideoNegotiatorOffer(callID uuid.UUID, sessionID uint32, maxBitrate uint64) ([]byte, error) {
	blob, err := compressNativeMediaBlob(nativeVideoMediaBlob(sessionID, maxBitrate))
	if err != nil {
		return nil, err
	}
	offer := nativeNegotiatorOffer{
		RemoteEndpointInfo: nativeRemoteEndpointInfo(),
		NegotiatorMode:     nativeNegotiatorModeVideo,
		MediaBlob:          blob,
		CallID:             strings.ToUpper(callID.String()),
	}
	data, err := plist.Marshal(offer, plist.BinaryFormat)
	if err != nil {
		return nil, fmt.Errorf("marshal video offer: %w", err)
	}
	return data, nil
}

func compressNativeMediaBlob(blob []byte) ([]byte, error) {
	var compressed bytes.Buffer
	writer, err := zlib.NewWriterLevel(&compressed, zlib.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := writer.Write(blob); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return compressed.Bytes(), nil
}

func buildCoreDeviceActionRequest(deviceID, feature, action string, input map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{
		"CoreDevice.CoreDeviceDDIProtocolVersion": int64(2),
		"CoreDevice.action":                       map[string]interface{}{},
		"CoreDevice.actionIdentifier":             action,
		"CoreDevice.coreDeviceVersion": map[string]interface{}{
			"components":              []interface{}{uint64(629), uint64(3)},
			"originalComponentsCount": int64(2),
			"stringValue":             "629.3",
		},
		"CoreDevice.deviceIdentifier":     deviceID,
		"CoreDevice.featureIdentifier":    feature,
		"CoreDevice.input":                input,
		"CoreDevice.invocationIdentifier": uuid.New().String(),
	}
}

type nativeDisplayService struct {
	conn     *xpc.Connection
	deviceID string
	mu       sync.Mutex
}

func newNativeDisplayService(device ios.DeviceEntry) (*nativeDisplayService, error) {
	conn, err := ios.ConnectToXpcServiceTunnelIface(device, nativeDisplayStreamService)
	if err != nil {
		return nil, fmt.Errorf("connect display service: %w", err)
	}
	return &nativeDisplayService{conn: conn, deviceID: uuid.New().String()}, nil
}

func (s *nativeDisplayService) Close() error {
	return s.conn.Close()
}

func (s *nativeDisplayService) invoke(ctx context.Context, feature, action string, input map[string]interface{}) (map[string]interface{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stop := context.AfterFunc(ctx, func() { _ = s.conn.Close() })
	defer stop()
	req := buildCoreDeviceActionRequest(s.deviceID, feature, action, input)
	if err := s.conn.Send(req, xpc.HeartbeatRequestFlag); err != nil {
		_ = s.conn.Close()
		return nil, fmt.Errorf("display request %s: %w", feature, err)
	}
	resp, err := s.conn.ReceiveOnServerClientStream()
	if err != nil {
		_ = s.conn.Close()
		return nil, fmt.Errorf("display response %s: %w", feature, err)
	}
	if e, ok := resp["CoreDevice.error"]; ok {
		return nil, fmt.Errorf("display %s error: %v", feature, e)
	}
	output, ok := resp["CoreDevice.output"].(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("unexpected display response: %v", resp)
	}
	return output, nil
}

type nativeVideoStreamParams struct {
	ReceiverIP   string
	ReceiverPort int
	SenderIP     string
	DisplayID    int
	MaxBitrate   uint64
	HostSSRC     uint32
}

func (s *nativeDisplayService) StartVideoStream(ctx context.Context, params nativeVideoStreamParams) (uuid.UUID, error) {
	if params.ReceiverIP == "" || params.ReceiverPort == 0 {
		return uuid.Nil, errors.New("receiver address is required")
	}
	if params.SenderIP == "" {
		return uuid.Nil, errors.New("sender address is required")
	}
	displayID := params.DisplayID
	if displayID == 0 {
		displayID = nativeDisplayIDMain
	}
	clientSessionID := uuid.New()
	offer, err := buildNativeVideoNegotiatorOffer(uuid.New(), params.HostSSRC, params.MaxBitrate)
	if err != nil {
		return uuid.Nil, err
	}
	input := map[string]interface{}{
		"clientSupportedFeatures": nativeDisplaySupportedFeature,
		"direction":               "output",
		"negotiatorOffer":         offer,
		"options": map[string]interface{}{
			"AVCMediaStreamNegotiatorAccessNetworkType":     map[string]interface{}{"int": nativeDisplayAccessNetwork},
			"AVCMediaStreamNegotiatorTransportProtocolType": map[string]interface{}{"int": nativeDisplayTransport},
			"CoreDeviceVideoDisplayMode":                    map[string]interface{}{"string": "DisplayByID"},
			"VideoStreamForDisplayID":                       map[string]interface{}{"int": int64(displayID)},
			"avcMediaStreamOptionClientSessionID":           map[string]interface{}{"uuid": clientSessionID},
		},
		"receiverIP":   params.ReceiverIP,
		"receiverPort": uint64(params.ReceiverPort),
		"senderIP":     params.SenderIP,
		"timeout":      nativeDisplayTimeoutSeconds,
		"type":         "video",
	}
	if _, err := s.invoke(ctx, nativeDisplayStartFeature, nativeDisplayStartAction, input); err != nil {
		return clientSessionID, err
	}
	return clientSessionID, nil
}

func (s *nativeDisplayService) StopMediaStream(ctx context.Context, clientSessionID uuid.UUID) error {
	input := map[string]interface{}{
		"avcMediaStreamOptionClientSessionID": map[string]interface{}{"uuid": clientSessionID},
		"stopAll":                             true,
	}
	_, err := s.invoke(ctx, nativeDisplayStopFeature, nativeDisplayStopAction, input)
	return err
}
