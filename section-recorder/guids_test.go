package main

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestMediaFoundationGUIDs checks our GUIDs against the Windows SDK headers
// (mingw-w64), when they are installed. A single wrong byte here makes every
// MP4 attempt fail (that was the 1.5.0 bug).
func TestMediaFoundationGUIDs(t *testing.T) {
	dir := "/usr/share/mingw-w64/include/"
	var all string
	for _, f := range []string{"mfapi.h", "mfidl.h", "mfreadwrite.h", "mfobjects.h", "codecapi.h"} {
		b, err := os.ReadFile(dir + f)
		if err != nil {
			t.Skip("Windows SDK headers not installed")
		}
		all += string(b)
	}
	want := map[string]GUID{
		"MF_MT_MAJOR_TYPE": mfMTMajorType, "MF_MT_SUBTYPE": mfMTSubtype, "MF_MT_AVG_BITRATE": mfMTAvgBitrate,
		"MF_MT_INTERLACE_MODE": mfMTInterlaceMode, "MF_MT_FRAME_SIZE": mfMTFrameSize, "MF_MT_FRAME_RATE": mfMTFrameRate,
		"MF_MT_PIXEL_ASPECT_RATIO": mfMTPixelAspect, "MF_MT_MPEG2_PROFILE": mfMTMpeg2Profile, "MF_MT_YUV_MATRIX": mfMTYUVMatrix,
		"MF_MT_VIDEO_NOMINAL_RANGE": mfMTNominalRange, "MF_MT_AUDIO_NUM_CHANNELS": mfMTAudioChannels,
		"MF_MT_AUDIO_SAMPLES_PER_SECOND": mfMTAudioRate, "MF_MT_AUDIO_BITS_PER_SAMPLE": mfMTAudioBits,
		"MF_MT_AUDIO_AVG_BYTES_PER_SECOND": mfMTAudioBytesPerSec, "MF_MT_AUDIO_BLOCK_ALIGNMENT": mfMTAudioBlockAlign,
		"MF_MT_AAC_PAYLOAD_TYPE": mfMTAACPayloadType, "MF_MT_AAC_AUDIO_PROFILE_LEVEL_INDICATION": mfMTAACProfileLevel,
		"MF_READWRITE_ENABLE_HARDWARE_TRANSFORMS": mfReadwriteEnableHW, "MF_TRANSCODE_CONTAINERTYPE": mfTranscodeContType,
		"MFTranscodeContainerType_MPEG4": mfContainerMPEG4, "MFTranscodeContainerType_FMPEG4": mfContainerFMPEG4,
		"MF_SINK_WRITER_DISABLE_THROTTLING":   mfSinkWriterNoThrottle,
		"CODECAPI_AVEncCommonRateControlMode": codecRateControlMode, "CODECAPI_AVEncCommonQuality": codecQuality,
		"CODECAPI_AVEncCommonMeanBitRate": codecMeanBitRate, "CODECAPI_AVEncMPVGOPSize": codecGOPSize,
	}
	for name, g := range want {
		re := regexp.MustCompile(`(?:DEFINE_GUID|EXTERN_GUID)\s*\(\s*` + name + `\s*,([^)]*)\)`)
		m := re.FindStringSubmatch(all)
		if m == nil && strings.HasPrefix(name, "CODECAPI_") { // #define STATIC_CODECAPI_x 0x..., ...
			m = regexp.MustCompile(`#define STATIC_` + name + `\s+([0-9a-fA-Fx, ]+)`).FindStringSubmatch(all)
		}
		if m == nil {
			t.Errorf("%s not found in headers", name)
			continue
		}
		var v []uint64
		for _, p := range strings.Split(m[1], ",") {
			n, err := strconv.ParseUint(strings.TrimSpace(p), 0, 32)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			v = append(v, n)
		}
		h := guid(uint32(v[0]), uint16(v[1]), uint16(v[2]))
		for i := 0; i < 8; i++ {
			h.Data4[i] = byte(v[3+i])
		}
		if h != g {
			t.Errorf("%s: have %+v, SDK says %+v", name, g, h)
		}
	}
}
