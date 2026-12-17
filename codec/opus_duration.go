package codec

import "time"

// OpusPacketDuration returns zero for invalid RFC 6716 framing, without
// the legacy 20 ms fallback of OpusCodecData.PacketDuration.
func OpusPacketDuration(data []byte) time.Duration {
	d := opusTOCDuration(data)
	if d == 0 {
		return 0
	}
	code := data[0] & 3
	data = data[1:]
	count, vbr := 1, false
	switch code {
	case 1, 2:
		count, vbr = 2, code == 2
	case 3:
		flags := data[0] // TOC duration already checked the count byte.
		count, vbr = int(flags&63), flags&128 != 0
		data = data[1:]
		if flags&64 != 0 {
			for {
				if len(data) == 0 {
					return 0
				}
				pad := int(data[0])
				data = data[1:]
				more := pad == 255
				if more {
					pad = 254
				}
				if pad > len(data) {
					return 0
				}
				data = data[:len(data)-pad]
				if !more {
					break
				}
			}
		}
	}
	if !vbr {
		if len(data)%count != 0 || len(data)/count > 1275 {
			return 0
		}
		return d
	}
	// VBR lengths precede all frame bytes. The last size is implicit.
	for i := 1; i < count; i++ {
		if len(data) == 0 {
			return 0
		}
		n := int(data[0])
		data = data[1:]
		if n >= 252 {
			if len(data) == 0 {
				return 0
			}
			n += 4 * int(data[0])
			data = data[1:]
		}
		if n > len(data) {
			return 0
		}
		data = data[:len(data)-n]
	}
	if len(data) > 1275 {
		return 0
	}
	return d
}
