package flowdata

import (
	"encoding/base64"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/ipfix"
)

// FlowKey identifies a raw Flow: raw Flows have no stored ID, and row ids of an engine
// change when rows are deleted (reprocessing does). Identical Flows share a key; they are
// indistinguishable anyway. Every engine makes the same ID from the same Flow, so a Flow
// Explorer link opens the same Flow whichever engine answers.
type FlowKey struct {
	Exporter         string
	Domain           uint32
	Received         time.Time
	Start, End       time.Time
	Src, Dst         string
	SrcPort, DstPort uint16
	Protocol         uint8
	Bytes            uint64
}

// String is the Flow ID of the key.
func (k FlowKey) String() string {
	s := strings.Join([]string{k.Exporter, strconv.FormatUint(uint64(k.Domain), 10),
		strconv.FormatInt(k.Received.UnixMicro(), 10), strconv.FormatInt(k.Start.UnixMicro(), 10), strconv.FormatInt(k.End.UnixMicro(), 10),
		k.Src, k.Dst, strconv.Itoa(int(k.SrcPort)), strconv.Itoa(int(k.DstPort)), strconv.Itoa(int(k.Protocol)),
		strconv.FormatUint(k.Bytes, 10)}, "|")
	return base64.RawURLEncoding.EncodeToString([]byte(s))
}

// ParseFlowKey reads a Flow ID; one that isn't one is ErrNotFound.
func ParseFlowKey(id string) (FlowKey, error) {
	b, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil {
		return FlowKey{}, ErrNotFound
	}
	f := strings.Split(string(b), "|")
	if len(f) != 11 {
		return FlowKey{}, ErrNotFound
	}
	var micros [3]int64
	for i, j := range []int{2, 3, 4} {
		v, err := strconv.ParseInt(f[j], 10, 64)
		if err != nil {
			return FlowKey{}, ErrNotFound
		}
		micros[i] = v
	}
	// Bytes can pass the int64 limit: a counter is unsigned.
	var nums [5]uint64
	for i, j := range []int{1, 7, 8, 9, 10} {
		v, err := strconv.ParseUint(f[j], 10, 64)
		if err != nil {
			return FlowKey{}, ErrNotFound
		}
		nums[i] = v
	}
	return FlowKey{Exporter: f[0], Domain: uint32(nums[0]), Received: time.UnixMicro(micros[0]).UTC(),
		Start: time.UnixMicro(micros[1]).UTC(), End: time.UnixMicro(micros[2]).UTC(), Src: f[5], Dst: f[6],
		SrcPort: uint16(nums[1]), DstPort: uint16(nums[2]), Protocol: uint8(nums[3]), Bytes: nums[4]}, nil
}

// Finish fills what the stored columns of a list item imply: its times in UTC, the
// Direction's name, the Service Port and the Flow ID. Direction holds the stored number
// on the way in; domain and received are the two key columns a list item doesn't show.
func (f *FlowItem) Finish(dir uint8, domain uint32, received time.Time) {
	f.Start, f.End = f.Start.UTC(), f.End.UTC()
	f.Direction = flow.Direction(dir).String()
	f.ServicePort = flow.ServicePort(f.Protocol, f.SrcPort, f.DstPort)
	if f.LocalHost != "" {
		f.ServicePort = flow.ServicePort(f.Protocol, f.LocalPort, f.PeerPort)
	}
	f.ID = FlowKey{Exporter: f.Exporter, Domain: domain, Received: received.UTC(), Start: f.Start, End: f.End, Src: f.Src, Dst: f.Dst,
		SrcPort: f.SrcPort, DstPort: f.DstPort, Protocol: f.Protocol, Bytes: f.Bytes}.String()
}

// BiflowHalf says which direction of an RFC 5103 biflow record a stored Flow is: the
// record's source address is the forward direction's. It is "" for a Flow of no biflow.
func BiflowHalf(d FlowDetail) string {
	biflow, forward := false, false
	for _, f := range d.Fields {
		if f.Enterprise == ipfix.EnterpriseReverse {
			biflow = true
		}
		if f.Enterprise == 0 && (f.ID == 8 || f.ID == 27) && f.Value == d.Src {
			forward = true
		}
	}
	switch {
	case !biflow:
		return ""
	case forward:
		return "forward"
	}
	return "reverse"
}
