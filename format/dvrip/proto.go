// Package dvrip implements a client for the DVR-IP (NetSurveillance,
// "Sofia") protocol of Xiongmai based cameras and recorders.
//
// The client logs in, claims a live stream and demuxes its H.264, H.265
// and G.711 A-law frames into av.Packet. It implements av.DemuxCloser:
//
//	c, err := dvrip.Dial("dvrip://admin:password@192.168.1.10:34567/Main")
//	if err != nil { ... }
//	defer c.Close()
//	streams, err := c.Streams()
//	for {
//		pkt, err := c.ReadPacket()
//		...
//	}
package dvrip

import (
	"bytes"
	"crypto/md5"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// DefaultPort is the TCP port DVR-IP devices listen on.
const DefaultPort = "34567"

// Message IDs. A response carries the request ID plus one.
const (
	msgLogin        = 1000
	msgKeepAlive    = 1006
	msgMonitorStart = 1410
	msgMonitorData  = 1412
	msgMonitorClaim = 1413
	msgTimeSetting  = 1450
)

// Ret codes that mean success.
const (
	statusOK                = 100
	statusUpgradeSuccessful = 515
)

var statusText = map[int]string{
	100: "OK",
	101: "unknown error",
	102: "unsupported version",
	103: "request not permitted",
	104: "user already logged in",
	105: "user is not logged in",
	106: "username or password is incorrect",
	107: "user does not have necessary permissions",
	203: "password is incorrect",
	511: "start of upgrade",
	512: "upgrade was not started",
	513: "upgrade data errors",
	514: "upgrade error",
	515: "upgrade successful",
}

// StatusError is returned when a device answers with a failure Ret code.
type StatusError struct {
	Ret int
}

func (e *StatusError) Error() string {
	if s, ok := statusText[e.Ret]; ok {
		return fmt.Sprintf("dvrip: status %d: %s", e.Ret, s)
	}
	return fmt.Sprintf("dvrip: status %d", e.Ret)
}

func checkRet(ret int) error {
	if ret == statusOK || ret == statusUpgradeSuccessful {
		return nil
	}
	return &StatusError{Ret: ret}
}

const (
	headerSize = 20
	headMagic  = 0xff
	// maxBodySize bounds one message; devices send media in pieces of
	// a few kilobytes.
	maxBodySize = 1 << 20
)

var (
	ErrBadHeader    = errors.New("dvrip: bad message header")
	ErrBodyTooLarge = errors.New("dvrip: message body too large")
)

// header is the fixed 20 byte little-endian header of every message:
//
//	0  head (0xff)    1  version   2-3 reserved
//	4  session ID     8  sequence number
//	12 total packets  13 current packet
//	14 message ID     16 body size
type header struct {
	Session  uint32
	Seq      uint32
	MsgID    uint16
	BodySize uint32
}

func (h header) marshal(b []byte) {
	b[0], b[1], b[2], b[3] = headMagic, 0, 0, 0
	binary.LittleEndian.PutUint32(b[4:], h.Session)
	binary.LittleEndian.PutUint32(b[8:], h.Seq)
	b[12], b[13] = 0, 0
	binary.LittleEndian.PutUint16(b[14:], h.MsgID)
	binary.LittleEndian.PutUint32(b[16:], h.BodySize)
}

func parseHeader(b []byte) (h header, err error) {
	if len(b) < headerSize || b[0] != headMagic {
		return h, ErrBadHeader
	}
	h.Session = binary.LittleEndian.Uint32(b[4:])
	h.Seq = binary.LittleEndian.Uint32(b[8:])
	h.MsgID = binary.LittleEndian.Uint16(b[14:])
	h.BodySize = binary.LittleEndian.Uint32(b[16:])
	if h.BodySize > maxBodySize {
		return h, ErrBodyTooLarge
	}
	return h, nil
}

type message struct {
	header
	Body []byte
}

// readMessage reads one message. The body reuses buf when it is large
// enough, so it is valid only until the next call with the same buf.
func readMessage(r io.Reader, buf []byte) (m message, err error) {
	var hb [headerSize]byte
	if _, err = io.ReadFull(r, hb[:]); err != nil {
		return
	}
	if m.header, err = parseHeader(hb[:]); err != nil {
		return
	}
	n := int(m.BodySize)
	if cap(buf) >= n {
		m.Body = buf[:n]
	} else {
		m.Body = make([]byte, n)
	}
	if _, err = io.ReadFull(r, m.Body); err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return
}

// jsonTerminator ends the JSON body of a request.
var jsonTerminator = []byte{0x0a, 0x00}

// marshalRequest builds a message with a JSON body.
func marshalRequest(session, seq uint32, msgID uint16, v interface{}) ([]byte, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if len(body) > maxBodySize-len(jsonTerminator) {
		return nil, ErrBodyTooLarge
	}
	b := make([]byte, headerSize, headerSize+len(body)+len(jsonTerminator))
	header{
		Session:  session,
		Seq:      seq,
		MsgID:    msgID,
		BodySize: uint32(len(body) + len(jsonTerminator)),
	}.marshal(b)
	b = append(b, body...)
	return append(b, jsonTerminator...), nil
}

// unmarshalResponse decodes a JSON body, which may end with "\n\x00".
func unmarshalResponse(body []byte, v interface{}) error {
	if err := json.Unmarshal(bytes.TrimRight(body, "\x00\r\n "), v); err != nil {
		return fmt.Errorf("dvrip: bad response: %w", err)
	}
	return nil
}

// sessionString formats a session ID the way devices expect it.
func sessionString(id uint32) string {
	return fmt.Sprintf("0x%08X", id)
}

const hashAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// sofiaHash is the password digest of DVR-IP logins: MD5 folded into
// 8 alphanumeric characters. The device firmware defines it; it is not
// used to store passwords.
func sofiaHash(password string) string {
	digest := md5.Sum([]byte(password))
	hash := make([]byte, 0, len(digest)/2)
	for i := 0; i < len(digest); i += 2 {
		sum := int(digest[i]) + int(digest[i+1])
		hash = append(hash, hashAlphabet[sum%len(hashAlphabet)])
	}
	return string(hash)
}
