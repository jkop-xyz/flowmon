package flow

import (
	"math"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/ipfix"
	"github.com/jkop-xyz/flowmon/internal/ipfix/ipfixtest"
)

func probability(v float64) ipfix.Field {
	return ipfix.Field{Spec: ipfix.FieldSpec{ID: ieSamplingProbability, Length: 8}, Raw: float64Bytes(v)}
}

// announced is the rate a Flow without sampling fields gets after these Options records.
func announced(t *testing.T, n *Normalizer, extra []ipfix.Field, options ...ipfix.Record) uint32 {
	t.Helper()
	for _, o := range options {
		if _, err := n.Normalize(exp, o, recvT); err != ErrOptionsRecord {
			t.Fatal(err)
		}
	}
	got, err := n.Normalize(exp, record(extra...), recvT)
	if err != nil {
		t.Fatal(err)
	}
	return got.SamplingRate
}

func TestOptionsThatSaySamplingIsOffForgetTheRate(t *testing.T) {
	u32 := func(id uint16, v uint32) ipfix.Field { return f(id, ipfixtest.U32(v)) }
	on := optionsRecord(u32(ieSamplingInterval, 1000))
	for _, c := range []struct {
		name   string
		fields []ipfix.Field
		want   uint32
	}{
		{"samplingInterval 0", []ipfix.Field{u32(ieSamplingInterval, 0)}, 0},
		{"samplerRandomInterval 0", []ipfix.Field{u32(ieSamplerRandomInterval, 0)}, 0},
		{"samplingProbability 0", []ipfix.Field{probability(0)}, 0},
		{"0 packets, then skip 0", []ipfix.Field{u32(ieSamplingPacketInterval, 0), u32(ieSamplingPacketSpace, 0)}, 0},
		{"0 packets, no space given", []ipfix.Field{u32(ieSamplingPacketInterval, 0)}, 0},
		{"0 out of 0", []ipfix.Field{u32(ieSamplingSize, 0), u32(ieSamplingPopulation, 0)}, 0},
		{"10 out of 0", []ipfix.Field{u32(ieSamplingSize, 10), u32(ieSamplingPopulation, 0)}, 0},
		{"one element 0, another not", []ipfix.Field{u32(ieSamplerRandomInterval, 0), u32(ieSamplingInterval, 50)}, 50},
		{"skip 0: every packet", []ipfix.Field{u32(ieSamplingPacketInterval, 1), u32(ieSamplingPacketSpace, 0)}, 1},
		// These say nothing of a rate, so the one announced stays.
		{"no sampling element", []ipfix.Field{u32(41, 7)}, 1000},
		{"a packet interval without its space", []ipfix.Field{u32(ieSamplingPacketInterval, 100)}, 1000},
		{"a space without its interval", []ipfix.Field{u32(ieSamplingPacketSpace, 0)}, 1000},
		{"a size without its population", []ipfix.Field{u32(ieSamplingSize, 10)}, 1000},
		{"a probability above 1", []ipfix.Field{probability(3)}, 1000},
		{"an endless probability", []ipfix.Field{probability(math.Inf(1))}, 1000},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := announced(t, NewNormalizer(), nil, on, optionsRecord(c.fields...)); got != c.want {
				t.Errorf("rate %d, want %d", got, c.want)
			}
		})
	}
	// Switched on again, the new rate counts.
	if got := announced(t, NewNormalizer(), nil, on, optionsRecord(u32(ieSamplingInterval, 0)), optionsRecord(u32(ieSamplingInterval, 64))); got != 64 {
		t.Errorf("on again: %d", got)
	}
}

func TestASamplerThatIsOffLeavesTheOthers(t *testing.T) {
	sampler := func(id uint8, rate uint32) ipfix.Record {
		return optionsRecord(f(ieSamplerID, ipfixtest.U8(id)), f(ieSamplerRandomInterval, ipfixtest.U32(rate)))
	}
	names := func(id uint8) []ipfix.Field { return []ipfix.Field{f(ieSamplerID, ipfixtest.U8(id))} }
	n := NewNormalizer()
	if got := announced(t, n, names(8), sampler(7, 1000), sampler(8, 100), sampler(7, 0)); got != 100 {
		t.Errorf("sampler 8: %d", got)
	}
	if got := announced(t, n, names(7)); got != 0 {
		t.Errorf("sampler 7, which is off: %d", got)
	}
	if got := announced(t, n, nil); got != 100 {
		t.Errorf("the domain's default, which is sampler 8's: %d", got)
	}
	if got := announced(t, n, nil, sampler(8, 0)); got != 0 {
		t.Errorf("the domain's default once sampler 8 is off: %d", got)
	}
}

// An Exporter can have Options for the whole Observation Domain beside those of its samplers.
func TestAWholeDomainThatIsOffLeavesItsSamplers(t *testing.T) {
	sampler := func(rate uint32) ipfix.Record {
		return optionsRecord(f(ieSamplerID, ipfixtest.U8(7)), f(ieSamplerRandomInterval, ipfixtest.U32(rate)))
	}
	whole := func(rate uint32) ipfix.Record { return optionsRecord(f(ieSamplingInterval, ipfixtest.U32(rate))) }
	for _, c := range []struct {
		name    string
		options []ipfix.Record
		want    uint32
	}{
		{"off, then the sampler", []ipfix.Record{whole(0), sampler(1000)}, 1000},
		{"the sampler, then off", []ipfix.Record{sampler(1000), whole(0)}, 1000},
		{"on, the sampler, then off", []ipfix.Record{whole(50), sampler(1000), whole(0)}, 1000},
		{"on, then the sampler off", []ipfix.Record{whole(50), sampler(1000), sampler(0)}, 50},
		{"the sampler off, then on", []ipfix.Record{sampler(1000), sampler(0), whole(50)}, 50},
		{"both off", []ipfix.Record{whole(50), sampler(1000), sampler(0), whole(0)}, 0},
		{"both on: the last one counts", []ipfix.Record{sampler(1000), whole(50)}, 50},
	} {
		if got := announced(t, NewNormalizer(), nil, c.options...); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

func TestA0InADataRecordSaysNothing(t *testing.T) {
	zero := f(ieSamplingInterval, ipfixtest.U16(0))
	on := optionsRecord(f(ieSamplingInterval, ipfixtest.U32(1000)))
	n := NewNormalizer()
	if got := announced(t, n, []ipfix.Field{zero}); got != 0 {
		t.Errorf("before any Options record: %d", got)
	}
	for range 2 {
		if got := announced(t, n, []ipfix.Field{zero}, on); got != 1000 {
			t.Errorf("while the Options records say 1000: %d", got)
		}
	}
	if got := announced(t, n, nil); got != 1000 {
		t.Errorf("the next record, without the element: %d", got)
	}
	if got := announced(t, n, []ipfix.Field{zero}, optionsRecord(f(ieSamplingInterval, ipfixtest.U32(0)))); got != 0 {
		t.Errorf("once the Options records say 0: %d", got)
	}
	named := []ipfix.Field{f(ieSamplerID, ipfixtest.U8(7)), zero}
	if got := announced(t, n, named, optionsRecord(f(ieSamplerID, ipfixtest.U8(7)), f(ieSamplerRandomInterval, ipfixtest.U32(500)))); got != 500 {
		t.Errorf("a record of sampler 7: %d", got)
	}
}

// collect normalizes decoded records and applies a rate set by hand.
type collect struct {
	t      *testing.T
	n      *Normalizer
	manual uint32
	flows  []Flow
}

func (c *collect) Records(rs []ipfix.Record) {
	for _, r := range rs {
		fl, err := c.n.Normalize(exp, r, recvT)
		if err == ErrOptionsRecord {
			continue
		}
		if err != nil {
			c.t.Fatal(err)
		}
		fl.ApplySampling(c.manual)
		c.flows = append(c.flows, fl)
	}
}

func (c *collect) Template(uint32, *ipfix.Template, ipfix.TemplateEvent) {}

func (c *collect) Deviation(d ipfix.Deviation, detail string) { c.t.Errorf("%v: %s", d, detail) }

// Sampling at 1 in 1000 is switched off on the router. Each protocol says so its own way,
// and then a rate set by hand applies, as before anything was announced.
func TestSamplingSwitchedOffInEachProtocol(t *testing.T) {
	specs := func(fs []ipfix.Field) (out []ipfix.FieldSpec, raw [][]byte) {
		for _, fl := range fs {
			out, raw = append(out, fl.Spec), append(raw, fl.Raw)
		}
		return out, raw
	}
	dataSpecs, dataRaw := specs(baseFields())
	data := ipfix.Template{ID: 256, Fields: dataSpecs}
	opts := ipfix.Template{ID: 257, ScopeFieldCount: 1, Fields: []ipfix.FieldSpec{{ID: 149, Length: 4}, {ID: ieSamplingInterval, Length: 4}}}
	rate := func(n uint32) [][]byte { return [][]byte{ipfixtest.U32(0), ipfixtest.U32(n)} }
	boot := exportT.Add(-time.Hour)
	opts9 := ipfix.Template{ID: 257, ScopeFieldCount: 1, Fields: []ipfix.FieldSpec{{ID: 1, Length: 4}, {ID: ieSamplingInterval, Length: 4}}}
	v5 := func(sampling uint16, seq uint32) []byte {
		return (&ipfixtest.NetFlowV5{Sequence: seq, ExportTime: exportT, Boot: boot, Sampling: sampling, Records: []ipfixtest.NetFlowV5Record{{
			Src: exp, Dst: exp.Next(), NextHop: exp, Packets: 3, Octets: 1500, First: exportT.Add(-time.Second), Last: exportT, SrcPort: 1, DstPort: 443, Protocol: 6}}}).Bytes()
	}
	v9 := func(n, seq uint32) []byte {
		return ipfixtest.NewNetFlowV9(0, seq, exportT, boot).OptionsTemplateFlowSet(opts9).TemplateFlowSet(data).DataFlowSet(opts9, rate(n)).DataFlowSet(data, dataRaw).Bytes()
	}
	v10 := func(n, seq uint32) []byte {
		return ipfixtest.NewMessage(0, seq, exportT).OptionsTemplateSet(opts).TemplateSet(data).DataSet(opts, rate(n)).DataSet(data, dataRaw).Bytes()
	}
	for _, c := range []struct {
		name string
		msgs [][]byte
	}{
		{"NetFlow v5", [][]byte{v5(0x4000|1000, 0), v5(0x4000, 1)}},
		{"NetFlow v9", [][]byte{v9(1000, 0), v9(0, 1)}},
		{"IPFIX", [][]byte{v10(1000, 0), v10(0, 2)}},
	} {
		for _, manual := range []uint32{0, 10} {
			got := &collect{t: t, n: NewNormalizer(), manual: manual}
			for i, msg := range c.msgs {
				s := ipfix.NewSession(ipfix.TransportUDP, ipfix.DefaultLimits())
				if _, err := s.Decode(msg, exportT, got); err != nil {
					t.Fatalf("%s, message %d: %v", c.name, i, err)
				}
			}
			want := []uint64{1_500_000, 1500 * uint64(max(manual, 1))}
			if len(got.flows) != 2 || got.flows[0].Bytes != want[0] || got.flows[1].Bytes != want[1] {
				t.Errorf("%s, set by hand %d: %+v, want bytes %v", c.name, manual, got.flows, want)
			}
		}
	}
}
