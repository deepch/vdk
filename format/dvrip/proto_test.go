package dvrip

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"testing"
)

func TestSofiaHash(t *testing.T) {
	for password, want := range map[string]string{
		"":      "tlJwpbo6",
		"admin": "6QNMIQGe",
	} {
		if got := sofiaHash(password); got != want {
			t.Errorf("sofiaHash(%q) = %q, want %q", password, got, want)
		}
	}
}

func TestMessageRoundTrip(t *testing.T) {
	b, err := marshalRequest(0x1b, 7, msgKeepAlive, map[string]string{"Name": "KeepAlive"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := readMessage(bytes.NewReader(b), nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.Session != 0x1b || m.Seq != 7 || m.MsgID != msgKeepAlive || int(m.BodySize) != len(m.Body) {
		t.Fatalf("header = %+v", m.header)
	}
	if !bytes.HasSuffix(m.Body, jsonTerminator) {
		t.Fatalf("body %q does not end with the terminator", m.Body)
	}
	var v map[string]string
	if err := unmarshalResponse(m.Body, &v); err != nil || v["Name"] != "KeepAlive" {
		t.Fatalf("body = %v, %v", v, err)
	}
}

func TestReadMessageErrors(t *testing.T) {
	good, _ := marshalRequest(1, 1, msgLogin, map[string]string{})

	bad := append([]byte(nil), good...)
	bad[0] = 0
	if _, err := readMessage(bytes.NewReader(bad), nil); err != ErrBadHeader {
		t.Errorf("bad magic: err = %v", err)
	}

	big := append([]byte(nil), good[:headerSize]...)
	header{BodySize: maxBodySize + 1}.marshal(big)
	if _, err := readMessage(bytes.NewReader(big), nil); err != ErrBodyTooLarge {
		t.Errorf("large body: err = %v", err)
	}

	if _, err := readMessage(bytes.NewReader(good[:len(good)-1]), nil); err != io.ErrUnexpectedEOF {
		t.Errorf("short body: err = %v", err)
	}
	if _, err := readMessage(bytes.NewReader(good[:5]), nil); err != io.ErrUnexpectedEOF {
		t.Errorf("short header: err = %v", err)
	}
}

func TestReadMessageReusesBuffer(t *testing.T) {
	b, _ := marshalRequest(1, 1, msgLogin, map[string]string{"a": "b"})
	buf := make([]byte, 0, 1024)
	m, err := readMessage(bytes.NewReader(b), buf)
	if err != nil {
		t.Fatal(err)
	}
	if &m.Body[0] != &buf[:1][0] {
		t.Error("body does not reuse the buffer")
	}
}

func TestCheckRet(t *testing.T) {
	if checkRet(statusOK) != nil || checkRet(statusUpgradeSuccessful) != nil {
		t.Error("success codes rejected")
	}
	var se *StatusError
	err := checkRet(106)
	if !errors.As(err, &se) || se.Ret != 106 {
		t.Fatalf("err = %v", err)
	}
	if err.Error() != "dvrip: status 106: username or password is incorrect" {
		t.Errorf("message = %q", err)
	}
}

func TestUnmarshalResponseTrims(t *testing.T) {
	var r response
	body, _ := json.Marshal(map[string]interface{}{"Ret": 100, "SessionID": "0x0000001B"})
	if err := unmarshalResponse(append(body, '\n', 0), &r); err != nil {
		t.Fatal(err)
	}
	if r.Ret != 100 || r.SessionID != "0x0000001B" {
		t.Errorf("r = %+v", r)
	}
	if err := unmarshalResponse([]byte("{"), &r); err == nil {
		t.Error("bad JSON accepted")
	}
}
