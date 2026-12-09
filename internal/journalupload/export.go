package journalupload

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

// This file reads the Journal Export Format (https://systemd.io/JOURNAL_EXPORT_FORMATS/):
// entries separated by an empty line, each a run of fields. A text field is
// "NAME=value\n". A field whose value holds a newline or binary data is
// "NAME\n", the value's length as 8 little-endian bytes, the value and "\n".

// ErrMalformed means the stream isn't the Journal Export Format, so it can't be read on.
var ErrMalformed = errors.New("not the journal export format")

// Limits keep one entry from using unbounded memory. Longer values are cut, not refused:
// a refused entry would never be acknowledged, and the uploader would retry it forever.
type Limits struct {
	// MaxFieldBytes is the longest value kept. 0 means 1 MiB.
	MaxFieldBytes int
	// MaxFields is the most fields kept per entry. 0 means 1024, the journal's own limit.
	MaxFields int
	// MaxEntryBytes is the most value bytes kept per entry. 0 means 4 MiB.
	MaxEntryBytes int
}

func (l Limits) withDefaults() Limits {
	if l.MaxFieldBytes <= 0 {
		l.MaxFieldBytes = 1 << 20
	}
	if l.MaxFields <= 0 {
		l.MaxFields = 1024
	}
	if l.MaxEntryBytes <= 0 {
		l.MaxEntryBytes = 4 << 20
	}
	return l
}

// maxNameLen is the longest field name the journal allows.
const maxNameLen = 64

// maxCutNames is how many names an Entry lists in Cut.
const maxCutNames = 64

// malformedFieldsFactor: an entry with more than this many times MaxFields fields is not
// a journal entry, and reading it on would cost memory for nothing.
const malformedFieldsFactor = 10

// Field is one name and value of an entry. A name may repeat within an entry.
type Field struct {
	Name  string
	Value []byte
}

// Entry is one journal entry.
type Entry struct {
	Fields []Field
	// Cut names the fields whose values or count the limits cut short, each once, up to
	// maxCutNames; CutMore counts the names left out of the list.
	Cut     []string
	CutMore int
	// Size is the entry's bytes on the wire.
	Size int64
}

// Parser reads entries from a stream, one at a time, so a backlog of any size is
// handled in constant memory.
type Parser struct {
	r      *bufio.Reader
	limits Limits
	read   int64
}

// NewParser reads from r.
func NewParser(r io.Reader, l Limits) *Parser {
	return &Parser{r: bufio.NewReaderSize(r, 64<<10), limits: l.withDefaults()}
}

// Next returns the next entry. At the clean end of the stream it returns io.EOF. An entry
// the stream ends in the middle of is not returned: the error is io.ErrUnexpectedEOF. A
// stream that breaks the format gives an error that satisfies errors.Is(err, ErrMalformed).
func (p *Parser) Next() (*Entry, error) {
	var e *Entry
	start := p.read
	budget := p.limits.MaxEntryBytes
	count := 0
	var cutSeen map[string]bool
	cut := func(name string) {
		if cutSeen == nil {
			cutSeen = map[string]bool{}
		}
		if cutSeen[name] {
			return
		}
		cutSeen[name] = true
		if len(e.Cut) < maxCutNames {
			e.Cut = append(e.Cut, name)
		} else {
			e.CutMore++
		}
	}
	for {
		line, err := p.readLine()
		if err != nil {
			if errors.Is(err, io.EOF) && (e != nil || len(line) > 0) {
				err = io.ErrUnexpectedEOF
			}
			return nil, err
		}
		if len(line) == 0 {
			if e == nil {
				continue // blank lines between entries
			}
			e.Size = p.read - start
			return e, nil
		}
		if e == nil {
			e = &Entry{}
		}
		name, value, err := p.field(line, &budget)
		if err != nil {
			return nil, err
		}
		count++
		if count > p.limits.MaxFields*malformedFieldsFactor {
			return nil, fmt.Errorf("%w: an entry with more than %d fields", ErrMalformed, p.limits.MaxFields*malformedFieldsFactor)
		}
		if len(e.Fields) >= p.limits.MaxFields {
			cut(name)
			continue
		}
		e.Fields = append(e.Fields, Field{name, value.bytes})
		if value.cut {
			cut(name)
		}
	}
}

type fieldValue struct {
	bytes []byte
	cut   bool
}

// field reads the rest of the field whose first line is line.
func (p *Parser) field(line []byte, budget *int) (string, fieldValue, error) {
	if i := bytes.IndexByte(line, '='); i >= 0 {
		name := string(line[:i])
		if err := checkName(name); err != nil {
			return "", fieldValue{}, err
		}
		v := line[i+1:]
		keep := min(len(v), p.limits.MaxFieldBytes, *budget)
		*budget -= keep
		return name, fieldValue{append([]byte(nil), v[:keep]...), keep < len(v)}, nil
	}
	name := string(line)
	if err := checkName(name); err != nil {
		return "", fieldValue{}, err
	}
	var size [8]byte
	if _, err := io.ReadFull(p.r, size[:]); err != nil {
		return "", fieldValue{}, p.eof(err)
	}
	p.read += 8
	n := binary.LittleEndian.Uint64(size[:])
	if n > math.MaxInt64 {
		return "", fieldValue{}, fmt.Errorf("%w: field %s claims %d bytes", ErrMalformed, name, n)
	}
	keep := min(n, uint64(p.limits.MaxFieldBytes), uint64(*budget))
	buf := make([]byte, keep)
	if _, err := io.ReadFull(p.r, buf); err != nil {
		return "", fieldValue{}, p.eof(err)
	}
	if rest := n - keep; rest > 0 {
		if _, err := io.CopyN(io.Discard, p.r, int64(rest)); err != nil {
			return "", fieldValue{}, p.eof(err)
		}
	}
	p.read += int64(n)
	*budget -= int(keep)
	if end, err := p.r.ReadByte(); err != nil {
		return "", fieldValue{}, p.eof(err)
	} else if end != '\n' {
		return "", fieldValue{}, fmt.Errorf("%w: field %s is not followed by a newline", ErrMalformed, name)
	}
	p.read++
	return name, fieldValue{buf, keep < n}, nil
}

func (p *Parser) eof(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// readLine returns a line without its newline. A line longer than a field can be is cut
// just past the limit; the rest is skipped. At the end of the stream it returns io.EOF,
// with whatever came after the last newline.
func (p *Parser) readLine() ([]byte, error) {
	keep := p.limits.MaxFieldBytes + maxNameLen + 2
	var line []byte
	for {
		chunk, err := p.r.ReadSlice('\n')
		p.read += int64(len(chunk))
		if err == nil {
			chunk = chunk[:len(chunk)-1]
		}
		if room := keep - len(line); room > 0 {
			line = append(line, chunk[:min(len(chunk), room)]...)
		}
		switch {
		case err == nil:
			return line, nil
		case errors.Is(err, bufio.ErrBufferFull):
		default:
			return line, err
		}
	}
}

// checkName holds a name to what the journal accepts: capital letters, digits and
// underscores, not starting with a digit, at most 64 bytes.
func checkName(name string) error {
	if name == "" || len(name) > maxNameLen {
		return fmt.Errorf("%w: field name of %d bytes", ErrMalformed, len(name))
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c == '_' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9' {
			continue
		}
		return fmt.Errorf("%w: %q is not a field name", ErrMalformed, name)
	}
	return nil
}
