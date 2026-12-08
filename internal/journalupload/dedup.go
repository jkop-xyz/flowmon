package journalupload

import (
	"strconv"
	"strings"
	"sync"
)

// A journal cursor reads "s=<seqnum id>;i=<seqnum>;b=<boot id>;m=<monotonic>;t=<real time>;x=<hash>",
// the numbers in hex. Entries of one journal get a seqnum that only grows, in the order
// systemd-journal-upload sends them.
type cursor struct {
	seqnumID string
	seqnum   uint64
	realtime uint64 // microseconds
	hash     string // the x= part, which depends on the entry's content
}

func parseCursor(s string) (cursor, bool) {
	var c cursor
	var haveSeq, haveTime bool
	for _, part := range strings.Split(s, ";") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		switch k {
		case "s":
			c.seqnumID = v
		case "i":
			n, err := strconv.ParseUint(v, 16, 64)
			c.seqnum, haveSeq = n, err == nil
		case "t":
			n, err := strconv.ParseUint(v, 16, 64)
			c.realtime, haveTime = n, err == nil
		case "x":
			c.hash = v
		}
	}
	return c, c.seqnumID != "" && haveSeq && haveTime
}

// seen is what one Data Source has stored, as the furthest seqnum and the latest time
// seen for each seqnum ID, and the hash of the furthest entry. A resent batch starts at a
// place the uploader had not saved yet, so everything in it that was stored already is at
// or before both. An entry counts as seen only when its seqnum and its time are both at
// or before them: a machine restored from a backup repeats seqnums but not times, and its
// lines are not dropped.
//
// An entry with the furthest seqnum but another hash is a different entry, so the
// journal forked (a snapshot was reverted, a VM restored, a clock was set ahead). The
// state of that seqnum ID starts again from it, and nothing of the fork is dropped.
//
// It holds one small entry per seqnum ID, and a journal has one until its files are all
// deleted, so it stays tiny however many lines are stored.
type seen struct {
	mu     sync.Mutex // held while the state is loaded and while a batch is checked, queued and recorded
	loaded bool
	far    map[string]cursor
}

func (s *seen) isNew(c cursor) bool {
	f, ok := s.far[c.seqnumID]
	return !ok || c.seqnum > f.seqnum || c.realtime > f.realtime || forked(f, c)
}

// forked says whether c is another entry than the furthest one stored, with its seqnum.
func forked(f, c cursor) bool {
	return c.seqnum == f.seqnum && c.hash != "" && f.hash != "" && c.hash != f.hash
}

func (s *seen) record(c cursor) {
	f, ok := s.far[c.seqnumID]
	if !ok || forked(f, c) {
		s.far[c.seqnumID] = c
		return
	}
	if c.seqnum > f.seqnum {
		f.hash = c.hash
	}
	f.seqnum, f.realtime = max(f.seqnum, c.seqnum), max(f.realtime, c.realtime)
	s.far[c.seqnumID] = f
}
