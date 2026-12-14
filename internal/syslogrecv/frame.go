package syslogrecv

import (
	"bufio"
	"bytes"
	"io"
)

// MaxMessage is the most bytes of one message that are kept. A longer one is cut here and
// the line records it in FieldCut; the rest is read and thrown away.
const MaxMessage = 64 << 10

// maxOctetCount is the largest length an octet-counting frame may announce. A count above
// it is read as the start of a newline-framed line instead, so a stray number can't make
// Flowmon swallow the stream.
const maxOctetCount = 1 << 20

// frameReader splits a TCP stream into messages the way RFC 6587 describes: each message is
// either "<length> <message>" (octet counting) or ends at a line feed. Which one is decided
// per message, by whether it starts with digits and a space, so a sender that mixes them,
// or that adds a line feed after an octet-counted frame, still reads right. A syslog message
// starts with "<PRI>", never a digit, so the two can't be confused.
type frameReader struct {
	br  *bufio.Reader
	max int
}

func newFrameReader(br *bufio.Reader) *frameReader { return &frameReader{br: br, max: MaxMessage} }

// Next returns the next message. cut is set when it was longer than MaxMessage. A final
// message that has no line feed is returned, and the call after it returns io.EOF.
func (f *frameReader) Next() (msg []byte, cut bool, err error) {
	b, err := f.br.ReadByte()
	if err != nil {
		return nil, false, err
	}
	if b < '0' || b > '9' {
		_ = f.br.UnreadByte()
		return f.line(nil)
	}
	digits := []byte{b}
	for len(digits) < 8 {
		c, err := f.br.ReadByte()
		if err != nil {
			return digits, false, nil
		}
		switch {
		case c >= '0' && c <= '9':
			digits = append(digits, c)
		case c == ' ':
			if n := atoi(digits); n > 0 && n <= maxOctetCount && len(digits) <= 7 {
				return f.octets(n)
			}
			return f.line(append(digits, c))
		case c == '\n':
			return digits, false, nil
		default:
			return f.line(append(digits, c))
		}
	}
	return f.line(digits)
}

func atoi(digits []byte) int {
	n := 0
	for _, d := range digits {
		n = n*10 + int(d-'0')
	}
	return n
}

func (f *frameReader) octets(n int) ([]byte, bool, error) {
	keep := min(n, f.max)
	buf := make([]byte, keep)
	if got, err := io.ReadFull(f.br, buf); err != nil {
		if err == io.ErrUnexpectedEOF {
			err = nil // the sender hung up inside a frame: keep what came
		}
		return buf[:got], false, err
	}
	if n > keep {
		if _, err := f.br.Discard(n - keep); err != nil {
			return buf, true, err
		}
		return buf, true, nil
	}
	return buf, false, nil
}

// line reads up to the next line feed, after prefix, which has been read already.
func (f *frameReader) line(prefix []byte) ([]byte, bool, error) {
	buf := prefix
	cut := false
	for {
		chunk, err := f.br.ReadSlice('\n')
		if room := f.max - len(buf); len(chunk) > room {
			chunk, cut = chunk[:max(room, 0)], true
		}
		buf = append(buf, chunk...)
		switch err {
		case nil:
			return bytes.TrimRight(buf, "\r\n"), cut, nil
		case bufio.ErrBufferFull:
			continue
		default:
			if len(buf) > 0 && err == io.EOF {
				return buf, cut, nil
			}
			return buf, cut, err
		}
	}
}
