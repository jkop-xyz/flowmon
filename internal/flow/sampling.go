package flow

import (
	"math"

	"github.com/jkop-xyz/flowmon/internal/ipfix"
)

// Elements that say how an Exporter samples packets. A data record may carry them
// itself; more often an Options record announces them for the whole Observation Domain,
// or for one sampler that data records then name by ID.
const (
	ieSamplingInterval       = 34  // NetFlow v5/v9: 1 in N packets
	ieSamplerID              = 48  // which sampler (NetFlow v9 FLOW_SAMPLER_ID)
	ieSamplerRandomInterval  = 50  // 1 in N, chosen at random
	ieSelectorID             = 302 // which selector (PSAMP, RFC 5477)
	ieSamplingPacketInterval = 305 // select this many packets...
	ieSamplingPacketSpace    = 306 // ...then skip this many
	ieSamplingSize           = 309 // select this many packets...
	ieSamplingPopulation     = 310 // ...out of this many
	ieSamplingProbability    = 311 // each packet with this probability
)

// MaxSamplingRate bounds a sampling rate, so a garbage value can't multiply counts into
// nonsense.
const MaxSamplingRate = 1 << 20

// recordSamplingRate is the sampling rate a record states, and whether it states one. A
// rate of 1 means every packet: "not sampled". A stated 0 means no sampling is
// configured. An element that is absent, garbage, or one half of a pair states nothing.
func recordSamplingRate(rec ipfix.Record) (rate uint32, stated bool) {
	state := func(r float64) {
		switch {
		case rate > 0 || math.IsNaN(r) || r < 0 || r > 0 && r < 1:
		default:
			rate, stated = uint32(min(math.Round(r), MaxSamplingRate)), true
		}
	}
	if n, ok := uintFieldOK(rec, ieSamplingPacketInterval); ok {
		if n == 0 {
			state(0)
		} else if space, ok := uintFieldOK(rec, ieSamplingPacketSpace); ok {
			state((float64(n) + float64(space)) / float64(n))
		}
	}
	if size, ok := uintFieldOK(rec, ieSamplingSize); ok {
		if size == 0 {
			state(0)
		} else if pop, ok := uintFieldOK(rec, ieSamplingPopulation); ok {
			state(float64(pop) / float64(size))
		}
	}
	if f, ok := rec.Get(ieSamplingProbability); ok {
		if v, err := f.Value(); err == nil && v.Kind == ipfix.KindFloat {
			if v.Float == 0 {
				state(0)
			} else if v.Float <= 1 {
				state(1 / v.Float)
			}
		}
	}
	for _, id := range []uint16{ieSamplerRandomInterval, ieSamplingInterval} {
		if n, ok := uintFieldOK(rec, id); ok {
			state(float64(n))
		}
	}
	return rate, stated
}

// samplerID is the sampler or selector a record names, if any.
func samplerID(rec ipfix.Record) (uint64, bool) {
	for _, id := range []uint16{ieSelectorID, ieSamplerID} {
		if v, ok := uintFieldOK(rec, id); ok {
			return v, true
		}
	}
	return 0, false
}

type samplerKey struct {
	domain domainKey
	id     uint64
}

// domainRate is the rate for data records that name no sampler: the last one announced
// in the Observation Domain, and the sampler it was announced for, if any.
type domainRate struct {
	rate    uint32
	sampler uint64
	named   bool
}

// samplingState remembers the rates Options records announced, per Observation Domain
// and per sampler. A sampler with rate 0 was announced as off. It is guarded by the
// Normalizer's mutex.
type samplingState struct {
	domains  map[domainKey]domainRate
	samplers map[samplerKey]uint32
}

func newSamplingState() samplingState {
	return samplingState{domains: map[domainKey]domainRate{}, samplers: map[samplerKey]uint32{}}
}

// learn takes the sampling rate an Options record announces, if it does. A rate of 0
// forgets the one announced before: for the sampler the record names, or for the whole
// Observation Domain if it names none.
func (s samplingState) learn(key domainKey, rec ipfix.Record) {
	rate, stated := recordSamplingRate(rec)
	if !stated {
		return
	}
	id, named := samplerID(rec)
	if named {
		k := samplerKey{key, id}
		if _, known := s.samplers[k]; known || len(s.samplers) < maxDomains {
			s.samplers[k] = rate
		}
	}
	was, known := s.domains[key]
	switch {
	case rate > 0:
		if known || len(s.domains) < maxDomains {
			s.domains[key] = domainRate{rate, id, named}
		}
	case !named || was.named && was.sampler == id:
		delete(s.domains, key)
	}
}

// rate is a data record's sampling rate: what it states itself, else what was announced
// for the sampler it names, else for its Observation Domain. 0: nothing announced, or
// sampling is off; 1: announced as not sampled.
//
// A record that states 0 itself can still name a sampler that has a rate, but it doesn't
// take the Observation Domain's.
func (s samplingState) rate(key domainKey, rec ipfix.Record) uint32 {
	rate, stated := recordSamplingRate(rec)
	if rate > 0 {
		return rate
	}
	if id, named := samplerID(rec); named {
		if r, known := s.samplers[samplerKey{key, id}]; known {
			return r
		}
	}
	if stated {
		return 0
	}
	return s.domains[key].rate
}

// ApplySampling scales a sampled Flow's counts up to estimates of the real traffic.
// manual is the rate set for the Exporter by hand, used when the Exporter announces
// none, or announces 0 (SamplingRate 0); an announced rate, including 1 for "not sampled", wins. It
// returns the rate applied, 0 if the Flow isn't sampled.
func (f *Flow) ApplySampling(manual uint32) uint32 {
	if f.SamplingRate == 0 && manual > 1 {
		f.SamplingRate = min(manual, MaxSamplingRate)
	}
	if f.SamplingRate <= 1 {
		f.SamplingRate = 0
		return 0
	}
	f.Bytes *= uint64(f.SamplingRate)
	f.Packets *= uint64(f.SamplingRate)
	return f.SamplingRate
}
