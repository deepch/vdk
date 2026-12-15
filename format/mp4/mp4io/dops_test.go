package mp4io

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

func dopsBytes(t *testing.T, spaced string) []byte {
	t.Helper()
	raw, err := hex.DecodeString(strings.ReplaceAll(spaced, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestParseOpusSpecific fails if a dOps box drops the channel count, pre-skip,
// input rate, or signed output gain, or if a short box or a non-zero version
// is accepted.
func TestParseOpusSpecific(t *testing.T) {
	t.Parallel()

	t.Run("family 0 stereo", func(t *testing.T) {
		t.Parallel()
		raw := dopsBytes(t, "00 00 00 13 64 4f 70 73 00 02 0f 00 00 00 bb 80 00 00 00")
		got, err := ParseOpusSpecific(raw)
		if err != nil {
			t.Fatalf("ParseOpusSpecific: %v", err)
		}
		want := OpusSpecific{
			Version:            0,
			OutputChannelCount: 2,
			PreSkip:            3840,
			InputSampleRate:    48000,
			OutputGain:         0,
		}
		if got.Version != want.Version || got.OutputChannelCount != want.OutputChannelCount ||
			got.PreSkip != want.PreSkip || got.InputSampleRate != want.InputSampleRate ||
			got.OutputGain != want.OutputGain || got.ChannelMappingFamily != 0 || got.ChannelMapping != nil {
			t.Fatalf("OpusSpecific = %+v, want %+v", got, want)
		}
	})

	t.Run("family 0 mono negative gain", func(t *testing.T) {
		t.Parallel()
		raw := dopsBytes(t, "00 00 00 13 64 4f 70 73 00 01 01 38 00 00 bb 80 ff ff 00")
		got, err := ParseOpusSpecific(raw)
		if err != nil {
			t.Fatalf("ParseOpusSpecific: %v", err)
		}
		want := OpusSpecific{
			Version:            0,
			OutputChannelCount: 1,
			PreSkip:            312,
			InputSampleRate:    48000,
			OutputGain:         -1,
		}
		if got.Version != want.Version || got.OutputChannelCount != want.OutputChannelCount ||
			got.PreSkip != want.PreSkip || got.InputSampleRate != want.InputSampleRate ||
			got.OutputGain != want.OutputGain || got.ChannelMappingFamily != 0 {
			t.Fatalf("OpusSpecific = %+v, want %+v", got, want)
		}
	})

	t.Run("channel mapping", func(t *testing.T) {
		t.Parallel()
		raw := dopsBytes(t, "00 00 00 17 64 4f 70 73 00 02 0f 00 00 00 bb 80 00 00 01 01 01 00 01")
		got, err := ParseOpusSpecific(raw)
		if err != nil {
			t.Fatalf("ParseOpusSpecific: %v", err)
		}
		if got.ChannelMappingFamily != 1 || got.StreamCount != 1 || got.CoupledCount != 1 {
			t.Fatalf("mapping header = family %d stream %d coupled %d", got.ChannelMappingFamily, got.StreamCount, got.CoupledCount)
		}
		if !bytes.Equal(got.ChannelMapping, []byte{0, 1}) {
			t.Fatalf("ChannelMapping = %v", got.ChannelMapping)
		}
		raw[21] = 9
		if got.ChannelMapping[0] != 0 {
			t.Fatal("ChannelMapping aliases the input buffer")
		}
	})

	t.Run("short", func(t *testing.T) {
		t.Parallel()
		raw := dopsBytes(t, "00 00 00 08 64 4f 70 73")
		if _, err := ParseOpusSpecific(raw); err == nil {
			t.Fatal("short dOps returned nil error")
		}
	})

	t.Run("wrong type", func(t *testing.T) {
		t.Parallel()
		raw := dopsBytes(t, "00 00 00 13 61 76 63 43 00 02 0f 00 00 00 bb 80 00 00 00")
		if _, err := ParseOpusSpecific(raw); err == nil {
			t.Fatal("avcC box was read as dOps")
		}
	})

	t.Run("version", func(t *testing.T) {
		t.Parallel()
		raw := dopsBytes(t, "00 00 00 13 64 4f 70 73 01 02 0f 00 00 00 bb 80 00 00 00")
		if _, err := ParseOpusSpecific(raw); err == nil {
			t.Fatal("version 1 dOps returned nil error")
		}
	})

	t.Run("truncated mapping", func(t *testing.T) {
		t.Parallel()
		raw := dopsBytes(t, "00 00 00 13 64 4f 70 73 00 02 0f 00 00 00 bb 80 00 00 01")
		if _, err := ParseOpusSpecific(raw); err == nil {
			t.Fatal("truncated channel mapping returned nil error")
		}
	})

	t.Run("size past buffer", func(t *testing.T) {
		t.Parallel()
		raw := dopsBytes(t, "00 00 00 20 64 4f 70 73 00 02 0f 00 00 00 bb 80 00 00 00")
		if _, err := ParseOpusSpecific(raw); err == nil {
			t.Fatal("dOps size past the buffer returned nil error")
		}
	})

	t.Run("empty", func(t *testing.T) {
		t.Parallel()
		if _, err := ParseOpusSpecific(nil); err == nil {
			t.Fatal("empty dOps returned nil error")
		}
	})
}
