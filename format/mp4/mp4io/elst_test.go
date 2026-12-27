package mp4io

import (
	"encoding/hex"
	"strings"
	"testing"
)

func elstBytes(t *testing.T, spaced string) []byte {
	t.Helper()
	raw, err := hex.DecodeString(strings.ReplaceAll(spaced, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestParseEditList fails if a version 0 elst reads media time as unsigned,
// if a version 1 elst drops the high half of a 64-bit duration or media time,
// or if a buffer shorter than that version's fields is accepted.
func TestParseEditList(t *testing.T) {
	t.Parallel()

	t.Run("version 0", func(t *testing.T) {
		t.Parallel()
		raw := elstBytes(t, ""+
			"00 00 00 28 65 6c 73 74 00 00 00 00 00 00 00 02"+
			"00 00 00 21 ff ff ff ff 00 01 00 00"+
			"00 00 9b 24 7f ff ff ff 80 00 00 ff")
		version, edits, err := ParseEditList(raw)
		if err != nil {
			t.Fatalf("ParseEditList: %v", err)
		}
		if version != 0 {
			t.Fatalf("version = %d, want 0", version)
		}
		want := []Edit{
			{Duration: 0x21, MediaTime: -1, MediaRate: 1},
			{Duration: 0x9b24, MediaTime: 0x7fffffff, MediaRate: -32768},
		}
		if len(edits) != len(want) {
			t.Fatalf("len(edits) = %d, want %d", len(edits), len(want))
		}
		for i := range want {
			if edits[i] != want[i] {
				t.Fatalf("edit %d = %+v, want %+v", i, edits[i], want[i])
			}
		}
	})

	t.Run("version 0 minimum media time", func(t *testing.T) {
		t.Parallel()
		raw := elstBytes(t, ""+
			"00 00 00 1c 65 6c 73 74 00 00 00 00 00 00 00 01"+
			"00 00 00 01 80 00 00 00 7f ff 00 00")
		version, edits, err := ParseEditList(raw)
		if err != nil {
			t.Fatalf("ParseEditList: %v", err)
		}
		if version != 0 {
			t.Fatalf("version = %d, want 0", version)
		}
		want := Edit{Duration: 1, MediaTime: -2147483648, MediaRate: 32767}
		if len(edits) != 1 || edits[0] != want {
			t.Fatalf("edits = %+v, want %+v", edits, want)
		}
	})

	t.Run("version 1", func(t *testing.T) {
		t.Parallel()
		raw := elstBytes(t, ""+
			"00 00 00 24 65 6c 73 74 01 00 00 00 00 00 00 01"+
			"00 00 00 01 00 00 00 07"+
			"ff ff ff ff 00 00 00 00"+
			"ff ff 00 07")
		version, edits, err := ParseEditList(raw)
		if err != nil {
			t.Fatalf("ParseEditList: %v", err)
		}
		if version != 1 {
			t.Fatalf("version = %d, want 1", version)
		}
		want := Edit{Duration: 0x100000007, MediaTime: -4294967296, MediaRate: -1}
		if len(edits) != 1 || edits[0] != want {
			t.Fatalf("edits = %+v, want %+v", edits, want)
		}
	})

	t.Run("empty list", func(t *testing.T) {
		t.Parallel()
		for _, raw := range [][]byte{
			elstBytes(t, "00 00 00 10 65 6c 73 74 00 00 00 00 00 00 00 00"),
			elstBytes(t, "00 00 00 10 65 6c 73 74 01 00 00 00 00 00 00 00"),
		} {
			version, edits, err := ParseEditList(raw)
			if err != nil {
				t.Fatalf("ParseEditList version %d: %v", raw[8], err)
			}
			if version != raw[8] || len(edits) != 0 {
				t.Fatalf("version %d edits = %+v, want none", raw[8], edits)
			}
		}
	})

	t.Run("trailing bytes", func(t *testing.T) {
		t.Parallel()
		raw := elstBytes(t, ""+
			"00 00 00 24 65 6c 73 74 01 00 00 00 00 00 00 01"+
			"00 00 00 01 00 00 00 07"+
			"ff ff ff ff 00 00 00 00"+
			"ff ff 00 07"+
			"ff ff ff ff")
		_, edits, err := ParseEditList(raw)
		if err != nil {
			t.Fatalf("ParseEditList: %v", err)
		}
		if len(edits) != 1 || edits[0].Duration != 0x100000007 || edits[0].MediaTime != -4294967296 {
			t.Fatalf("edits = %+v", edits)
		}
	})

	t.Run("short header", func(t *testing.T) {
		t.Parallel()
		raw := elstBytes(t, ""+
			"00 00 00 24 65 6c 73 74 01 00 00 00 00 00 00 01"+
			"00 00 00 01 00 00 00 07"+
			"ff ff ff ff 00 00 00 00"+
			"ff ff 00 07")
		for _, n := range []int{0, 8, 12, 15, 16, 24, len(raw) - 1} {
			if _, _, err := ParseEditList(raw[:n]); err == nil {
				t.Fatalf("ParseEditList accepted %d bytes of a %d byte version 1 elst", n, len(raw))
			}
		}
		v0 := elstBytes(t, ""+
			"00 00 00 28 65 6c 73 74 00 00 00 00 00 00 00 02"+
			"00 00 00 21 ff ff ff ff 00 01 00 00"+
			"00 00 9b 24 7f ff ff ff 80 00 00 ff")
		if _, _, err := ParseEditList(v0[:len(v0)-1]); err == nil {
			t.Fatalf("ParseEditList accepted %d bytes of a %d byte version 0 elst", len(v0)-1, len(v0))
		}
		if _, _, err := ParseEditList(nil); err == nil {
			t.Fatal("ParseEditList accepted a nil buffer")
		}
		bad := append([]byte(nil), v0...)
		bad[8] = 2
		if _, _, err := ParseEditList(bad); err == nil {
			t.Fatal("ParseEditList accepted version 2")
		}
		huge := elstBytes(t, "00 00 00 10 65 6c 73 74 00 00 00 00 ff ff ff ff")
		if _, _, err := ParseEditList(huge); err == nil {
			t.Fatal("ParseEditList accepted an entry count past the buffer")
		}
	})
}
