package core

type EncoderInfo struct {
	Name   string `json:"name" example:"c2.android.avc.encoder"`
	Codec  string `json:"codec" example:"h264"`
	Type   string `json:"type" example:"hw"`
	Vendor bool   `json:"vendor"`
}

type EncoderList struct {
	Video []EncoderInfo `json:"video"`
	Audio []EncoderInfo `json:"audio"`
}
