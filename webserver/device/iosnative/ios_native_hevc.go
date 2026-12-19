package iosnative

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"strings"
)

// hevcCodecString parses an HEVC SPS NAL (without start code) into the
// WebCodecs codec string, for example "hvc1.1.6.L150.B0".
func hevcCodecString(sps []byte) (string, error) {
	if len(sps) < 14 {
		return "", errors.New("SPS too short")
	}
	var rbsp []byte
	for i := 2; i < len(sps); i++ {
		if i+2 < len(sps) && sps[i] == 0 && sps[i+1] == 0 && sps[i+2] == 3 {
			rbsp = append(rbsp, sps[i], sps[i+1])
			i += 2
			continue
		}
		rbsp = append(rbsp, sps[i])
	}
	if len(rbsp) < 13 {
		return "", errors.New("SPS RBSP too short")
	}
	ptl := rbsp[1:13]
	space := []string{"", "A", "B", "C"}[ptl[0]>>6]
	tier := "L"
	if ptl[0]&0x20 != 0 {
		tier = "H"
	}
	profile := ptl[0] & 0x1f
	compat := bits.Reverse32(binary.BigEndian.Uint32(ptl[1:5]))
	constraints := ptl[5:11]
	last := len(constraints)
	for last > 0 && constraints[last-1] == 0 {
		last--
	}
	parts := []string{fmt.Sprintf("hvc1.%s%d.%X.%s%d", space, profile, compat, tier, ptl[11])}
	for _, b := range constraints[:last] {
		parts = append(parts, fmt.Sprintf("%X", b))
	}
	return strings.Join(parts, "."), nil
}

// hevcTextConfigMessage is the websocket text message that switches the
// browser to WebCodecs HEVC. The codec string is derived from the SPS; the
// first binary keyframe carries VPS/SPS/PPS inline as Annex-B.
type hevcTextConfigMessage struct {
	Type        string `json:"type"`
	Codec       string `json:"codec"`
	Description string `json:"description"`
}
