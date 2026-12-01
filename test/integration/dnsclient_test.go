package integration

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

const (
	typeA     = 1
	typeCNAME = 5
	typeAAAA  = 28
)

type record struct {
	Type  uint16
	RdLen int
}

type reply struct {
	ID      uint16
	Rcode   int
	Answers []record
	// Trailing is the number of bytes left after the declared records were read.
	Trailing int
}

func buildQuery(id uint16, name string, qtype uint16) []byte {
	b := make([]byte, 12)
	binary.BigEndian.PutUint16(b[0:], id)
	binary.BigEndian.PutUint16(b[2:], 0x0100) // RD
	binary.BigEndian.PutUint16(b[4:], 1)      // QDCOUNT
	for _, label := range strings.Split(strings.TrimSuffix(name, "."), ".") {
		b = append(b, byte(len(label)))
		b = append(b, label...)
	}
	b = append(b, 0)
	b = binary.BigEndian.AppendUint16(b, qtype)
	b = binary.BigEndian.AppendUint16(b, 1) // IN
	return b
}

func skipName(b []byte, i int) (int, error) {
	for {
		if i >= len(b) {
			return 0, errors.New("name runs past the packet")
		}
		switch {
		case b[i] == 0:
			return i + 1, nil
		case b[i]&0xC0 == 0xC0:
			return i + 2, nil
		default:
			i += 1 + int(b[i])
		}
	}
}

func parseReply(b []byte) (*reply, error) {
	if len(b) < 12 {
		return nil, errors.New("reply shorter than a header")
	}
	r := &reply{ID: binary.BigEndian.Uint16(b[0:]), Rcode: int(b[3] & 0x0F)}
	qd := int(binary.BigEndian.Uint16(b[4:]))
	an := int(binary.BigEndian.Uint16(b[6:]))
	i := 12
	var err error
	for range qd {
		if i, err = skipName(b, i); err != nil {
			return nil, err
		}
		i += 4
	}
	for range an {
		if i, err = skipName(b, i); err != nil {
			return nil, err
		}
		if i+10 > len(b) {
			return nil, errors.New("record header runs past the packet")
		}
		rec := record{
			Type:  binary.BigEndian.Uint16(b[i:]),
			RdLen: int(binary.BigEndian.Uint16(b[i+8:])),
		}
		i += 10
		if i+rec.RdLen > len(b) {
			return nil, errors.New("rdata runs past the packet")
		}
		i += rec.RdLen
		r.Answers = append(r.Answers, rec)
	}
	r.Trailing = len(b) - i
	return r, nil
}

// ask sends one query from a fresh socket and waits for the reply.
func ask(addr string, name string, qtype uint16, timeout time.Duration) (*reply, error) {
	conn, err := net.Dial("udp", addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	id := uint16(time.Now().UnixNano())
	if _, err := conn.Write(buildQuery(id, name, qtype)); err != nil {
		return nil, err
	}
	if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return nil, err
	}
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil {
		return nil, fmt.Errorf("no reply for %s within %s: %w", name, timeout, err)
	}
	r, err := parseReply(buf[:n])
	if err != nil {
		return nil, fmt.Errorf("malformed reply for %s: %w", name, err)
	}
	if r.ID != id {
		return nil, fmt.Errorf("reply id %d does not match query id %d", r.ID, id)
	}
	return r, nil
}
