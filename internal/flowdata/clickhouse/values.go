package clickhouse

import (
	"fmt"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// holder returns a pointer to scan a column of kind k into.
func holder(k kind) any {
	switch k {
	case kStr, kBytes:
		return new(string)
	case kNStr:
		return new(*string)
	case kU8:
		return new(uint8)
	case kU16:
		return new(uint16)
	case kU32:
		return new(uint32)
	case kU64:
		return new(uint64)
	case kF64:
		return new(float64)
	case kBool:
		return new(bool)
	case kTime:
		return new(time.Time)
	case kStrs:
		return new([]string)
	}
	panic("unknown kind")
}

// value is what a scanned holder holds, as a flowdata.Row value.
func value(k kind, h any) any {
	switch k {
	case kStr:
		return *h.(*string)
	case kBytes:
		return []byte(*h.(*string))
	case kNStr:
		if p := *h.(**string); p != nil {
			return *p
		}
		return nil
	case kU8:
		return *h.(*uint8)
	case kU16:
		return *h.(*uint16)
	case kU32:
		return *h.(*uint32)
	case kU64:
		return *h.(*uint64)
	case kF64:
		return *h.(*float64)
	case kBool:
		return *h.(*bool)
	case kTime:
		return h.(*time.Time).UTC()
	case kStrs:
		v := *h.(*[]string)
		if v == nil {
			v = []string{}
		}
		return v
	}
	panic("unknown kind")
}

func num(v any) (uint64, error) {
	switch n := v.(type) {
	case uint8:
		return uint64(n), nil
	case uint16:
		return uint64(n), nil
	case uint32:
		return uint64(n), nil
	case uint64:
		return n, nil
	case int:
		return uint64(n), nil
	case int64:
		return uint64(n), nil
	}
	return 0, fmt.Errorf("%T is not a number", v)
}

// arg converts a Row value to what the driver appends for a column of kind k.
func arg(k kind, v any) (any, error) {
	switch k {
	case kStr:
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("%T is not a string", v)
		}
		return s, nil
	case kNStr:
		switch s := v.(type) {
		case nil:
			return (*string)(nil), nil
		case string:
			return &s, nil
		}
		return nil, fmt.Errorf("%T is not a string or nil", v)
	case kBytes:
		switch b := v.(type) {
		case []byte:
			return string(b), nil
		case string:
			return b, nil
		}
		return nil, fmt.Errorf("%T is not bytes", v)
	case kU8, kU16, kU32, kU64:
		n, err := num(v)
		if err != nil {
			return nil, err
		}
		switch k {
		case kU8:
			return uint8(n), nil
		case kU16:
			return uint16(n), nil
		case kU32:
			return uint32(n), nil
		}
		return n, nil
	case kF64:
		f, ok := v.(float64)
		if !ok {
			return nil, fmt.Errorf("%T is not a float", v)
		}
		return f, nil
	case kBool:
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("%T is not a bool", v)
		}
		return b, nil
	case kTime:
		t, ok := v.(time.Time)
		if !ok {
			return nil, fmt.Errorf("%T is not a time", v)
		}
		return t.UTC(), nil
	case kStrs:
		switch l := v.(type) {
		case []string:
			if l == nil {
				l = []string{}
			}
			return l, nil
		case nil:
			return []string{}, nil
		}
		return nil, fmt.Errorf("%T is not a list", v)
	}
	panic("unknown kind")
}

// appendRow adds a Row of columns cols to b.
func appendRow(b driver.Batch, cols []column, r flowdata.Row) error {
	if len(r) != len(cols) {
		return fmt.Errorf("%d values for %d columns", len(r), len(cols))
	}
	args := make([]any, len(r))
	for i, c := range cols {
		a, err := arg(c.kind, r[i])
		if err != nil {
			return fmt.Errorf("column %s: %w", c.name, err)
		}
		args[i] = a
	}
	return b.Append(args...)
}
