package device

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
)

// mytVideoMetadata is the text WebSocket message sent before Annex-B frames.
type mytVideoMetadata struct {
	Type     string `json:"type"`
	Codec    string `json:"codec"`
	AvcC     string `json:"avcC"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Rotation int    `json:"rotation"`
}

// mytSplitAnnexB returns the NAL units of an Annex-B byte stream. Returned
// slices are trimmed copies so they can outlive the frame buffer.
func mytSplitAnnexB(data []byte) [][]byte {
	nalus := make([][]byte, 0, 4)
	start, codeLen := mytFindStartCode(data, 0)
	for start >= 0 {
		nalStart := start + codeLen
		next, nextLen := mytFindStartCode(data, nalStart)
		end := len(data)
		if next >= 0 {
			end = next
		}
		nalu := data[nalStart:end]
		for len(nalu) > 0 && nalu[len(nalu)-1] == 0 {
			nalu = nalu[:len(nalu)-1]
		}
		if len(nalu) > 0 {
			nalus = append(nalus, append([]byte(nil), nalu...))
		}
		start, codeLen = next, nextLen
	}
	return nalus
}

func mytFindStartCode(data []byte, from int) (int, int) {
	for i := from; i+3 <= len(data); i++ {
		if data[i] == 0 && data[i+1] == 0 && data[i+2] == 1 {
			if i > from && data[i-1] == 0 {
				return i - 1, 4
			}
			return i, 3
		}
	}
	return -1, 0
}

func mytNALUType(nalu []byte) int {
	if len(nalu) == 0 {
		return 0
	}
	return int(nalu[0] & 0x1f)
}

// mytBuildAVCC constructs an AVCDecoderConfigurationRecord from SPS/PPS NALUs
// (including their NAL header bytes, without Annex-B start codes).
func mytBuildAVCC(sps, pps []byte) []byte {
	if len(sps) < 4 || len(pps) < 1 {
		return nil
	}
	out := make([]byte, 0, 11+len(sps)+len(pps))
	out = append(out,
		1,      // configurationVersion
		sps[1], // AVCProfileIndication
		sps[2], // profile_compatibility
		sps[3], // AVCLevelIndication
		0xff,   // lengthSizeMinusOne = 3 (4-byte NAL lengths)
		0xe0|1, // one SPS
		byte(len(sps)>>8), byte(len(sps)),
	)
	out = append(out, sps...)
	out = append(out, 1, byte(len(pps)>>8), byte(len(pps)))
	out = append(out, pps...)
	return out
}

func mytMetadataJSON(avcc []byte, width, height, rotation int) []byte {
	meta := mytVideoMetadata{
		Type:     "metadata",
		Codec:    "h264",
		AvcC:     base64.StdEncoding.EncodeToString(avcc),
		Width:    width,
		Height:   height,
		Rotation: rotation,
	}
	data, _ := json.Marshal(meta)
	return data
}

func mytNormalizeRotation(rotation int) int {
	rotation %= 360
	if rotation < 0 {
		rotation += 360
	}
	// Quantize unexpected values to the nearest 90-degree step.
	return ((rotation + 45) / 90 * 90) % 360
}

func mytRotationPortrait(rotation int) bool {
	return rotation == 90 || rotation == 270
}

func mytLogicalSize(encodedWidth, encodedHeight, rotation int) (int, int) {
	if mytRotationPortrait(rotation) {
		return encodedHeight, encodedWidth
	}
	return encodedWidth, encodedHeight
}

// --- Minimal H.264 SPS parser (dimensions only) ---

type mytBitReader struct {
	data   []byte
	bitPos int
}

func (r *mytBitReader) readBit() (int, error) {
	if r.bitPos >= len(r.data)*8 {
		return 0, fmt.Errorf("unexpected end of SPS")
	}
	value := int((r.data[r.bitPos/8] >> uint(7-r.bitPos%8)) & 1)
	r.bitPos++
	return value, nil
}

func (r *mytBitReader) readBits(n int) (int, error) {
	value := 0
	for i := 0; i < n; i++ {
		bit, err := r.readBit()
		if err != nil {
			return 0, err
		}
		value = (value << 1) | bit
	}
	return value, nil
}

func (r *mytBitReader) readUE() (int, error) {
	leadingZeros := 0
	for {
		bit, err := r.readBit()
		if err != nil {
			return 0, err
		}
		if bit == 1 {
			break
		}
		leadingZeros++
		if leadingZeros > 31 {
			return 0, fmt.Errorf("invalid exp-golomb value")
		}
	}
	if leadingZeros == 0 {
		return 0, nil
	}
	remainder, err := r.readBits(leadingZeros)
	if err != nil {
		return 0, err
	}
	return (1 << leadingZeros) - 1 + remainder, nil
}

func (r *mytBitReader) readSE() (int, error) {
	value, err := r.readUE()
	if err != nil {
		return 0, err
	}
	if value%2 == 0 {
		return -(value / 2), nil
	}
	return (value + 1) / 2, nil
}

func mytRemoveEmulationPrevention(data []byte) []byte {
	out := make([]byte, 0, len(data))
	zeros := 0
	for i := 0; i < len(data); i++ {
		b := data[i]
		if zeros >= 2 && b == 3 {
			zeros = 0
			continue
		}
		out = append(out, b)
		if b == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return out
}

// mytParseSPS returns the cropped encoded dimensions advertised by an SPS NAL.
func mytParseSPS(sps []byte) (int, int, error) {
	if len(sps) < 4 || mytNALUType(sps) != 7 {
		return 0, 0, fmt.Errorf("invalid SPS NAL")
	}
	payload := mytRemoveEmulationPrevention(sps[1:])
	r := &mytBitReader{data: payload}
	profileIDC, err := r.readBits(8)
	if err != nil {
		return 0, 0, err
	}
	if _, err := r.readBits(8); err != nil { // constraint flags
		return 0, 0, err
	}
	if _, err := r.readBits(8); err != nil { // level_idc
		return 0, 0, err
	}
	if _, err := r.readUE(); err != nil { // seq_parameter_set_id
		return 0, 0, err
	}

	chromaFormatIDC := 1
	switch profileIDC {
	case 100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134:
		chromaFormatIDC, err = r.readUE()
		if err != nil {
			return 0, 0, err
		}
		if chromaFormatIDC == 3 {
			if _, err := r.readBit(); err != nil { // separate_colour_plane_flag
				return 0, 0, err
			}
		}
		if _, err := r.readUE(); err != nil { // bit_depth_luma_minus8
			return 0, 0, err
		}
		if _, err := r.readUE(); err != nil { // bit_depth_chroma_minus8
			return 0, 0, err
		}
		if _, err := r.readBit(); err != nil { // qpprime_y_zero_transform_bypass_flag
			return 0, 0, err
		}
		scalingMatrixPresent, err := r.readBit()
		if err != nil {
			return 0, 0, err
		}
		if scalingMatrixPresent == 1 {
			count := 8
			if chromaFormatIDC == 3 {
				count = 12
			}
			for i := 0; i < count; i++ {
				present, err := r.readBit()
				if err != nil {
					return 0, 0, err
				}
				if present == 0 {
					continue
				}
				size := 16
				if i >= 6 {
					size = 64
				}
				lastScale, nextScale := 8, 8
				for j := 0; j < size; j++ {
					if nextScale != 0 {
						delta, err := r.readSE()
						if err != nil {
							return 0, 0, err
						}
						nextScale = (lastScale + delta + 256) % 256
					}
					if nextScale != 0 {
						lastScale = nextScale
					}
				}
			}
		}
	}
	if _, err := r.readUE(); err != nil { // log2_max_frame_num_minus4
		return 0, 0, err
	}
	picOrderCntType, err := r.readUE()
	if err != nil {
		return 0, 0, err
	}
	if picOrderCntType == 0 {
		if _, err := r.readUE(); err != nil { // log2_max_pic_order_cnt_lsb_minus4
			return 0, 0, err
		}
	} else if picOrderCntType == 1 {
		if _, err := r.readBit(); err != nil { // delta_pic_order_always_zero_flag
			return 0, 0, err
		}
		if _, err := r.readSE(); err != nil { // offset_for_non_ref_pic
			return 0, 0, err
		}
		if _, err := r.readSE(); err != nil { // offset_for_top_to_bottom_field
			return 0, 0, err
		}
		cycleLength, err := r.readUE()
		if err != nil {
			return 0, 0, err
		}
		for i := 0; i < cycleLength; i++ {
			if _, err := r.readSE(); err != nil {
				return 0, 0, err
			}
		}
	}
	if _, err := r.readUE(); err != nil { // max_num_ref_frames
		return 0, 0, err
	}
	if _, err := r.readBit(); err != nil { // gaps_in_frame_num_value_allowed_flag
		return 0, 0, err
	}
	picWidthInMbsMinus1, err := r.readUE()
	if err != nil {
		return 0, 0, err
	}
	picHeightInMapUnitsMinus1, err := r.readUE()
	if err != nil {
		return 0, 0, err
	}
	frameMbsOnlyFlag, err := r.readBit()
	if err != nil {
		return 0, 0, err
	}
	if frameMbsOnlyFlag == 0 {
		if _, err := r.readBit(); err != nil { // mb_adaptive_frame_field_flag
			return 0, 0, err
		}
	}
	if _, err := r.readBit(); err != nil { // direct_8x8_inference_flag
		return 0, 0, err
	}
	croppingFlag, err := r.readBit()
	if err != nil {
		return 0, 0, err
	}
	cropLeft, cropRight, cropTop, cropBottom := 0, 0, 0, 0
	if croppingFlag == 1 {
		if cropLeft, err = r.readUE(); err != nil {
			return 0, 0, err
		}
		if cropRight, err = r.readUE(); err != nil {
			return 0, 0, err
		}
		if cropTop, err = r.readUE(); err != nil {
			return 0, 0, err
		}
		if cropBottom, err = r.readUE(); err != nil {
			return 0, 0, err
		}
	}
	encodedWidth := (picWidthInMbsMinus1 + 1) * 16
	encodedHeight := (picHeightInMapUnitsMinus1 + 1) * (2 - frameMbsOnlyFlag) * 16
	cropUnitX := 1
	if chromaFormatIDC == 1 || chromaFormatIDC == 2 {
		cropUnitX = 2
	}
	cropUnitY := cropUnitX * (2 - frameMbsOnlyFlag)
	croppedWidth := encodedWidth - (cropLeft+cropRight)*cropUnitX
	croppedHeight := encodedHeight - (cropTop+cropBottom)*cropUnitY
	if croppedWidth <= 0 || croppedHeight <= 0 {
		return 0, 0, fmt.Errorf("invalid SPS dimensions %dx%d", croppedWidth, croppedHeight)
	}
	return croppedWidth, croppedHeight, nil
}

// mytFrameHasIDR reports whether an Annex-B frame contains an IDR slice.
func mytFrameHasIDR(frame []byte) bool {
	for _, nalu := range mytSplitAnnexB(frame) {
		if mytNALUType(nalu) == 5 {
			return true
		}
	}
	return false
}
