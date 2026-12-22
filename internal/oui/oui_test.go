package oui

import (
	"net"
	"testing"
)

func mac(s string) net.HardwareAddr {
	m, err := net.ParseMAC(s)
	if err != nil {
		panic(err)
	}
	return m
}

func TestVendor(t *testing.T) {
	for in, want := range map[string]string{
		"48:a9:8a:01:02:03": "Routerboard.com", // MA-L
		"b8:27:eb:aa:bb:cc": "Raspberry Pi Foundation",
		"f0:d2:f1:00:00:01": "Amazon Technologies",
		"e4:95:6e:00:00:00": "SMC Networks",       // an MA-M block in a subdivided MA-L block
		"00:1b:c5:00:00:01": "Converging Systems", // an MA-S block in a subdivided MA-L block that has no MA-M blocks
		"de:ad:be:ef:00:01": "",                   // locally administered
		"01:00:5e:00:00:fb": "",                   // multicast
		"00:00:00:00:00:00": "XEROX",
	} {
		if got := Vendor(mac(in)); got != want {
			t.Errorf("Vendor(%s) = %q, want %q", in, got, want)
		}
	}
	if Vendor(net.HardwareAddr{1, 2, 3}) != "" {
		t.Error("a 3-byte address got a vendor")
	}
}

// In every block IEEE subdivided, an address outside each MA-M and MA-S block listed in it
// has no known vendor: the MA-L entry names IEEE, not who uses the address. Each block's
// first such address is checked, so the result doesn't hang on map order.
func TestSubdividedBlockWithoutItsSmallBlockIsUnknown(t *testing.T) {
	load.Do(loadTable)
	checked := 0
	for k, name := range blocks {
		if k.bits != 24 || name != subdivided {
			continue
		}
		for low := uint64(0); low < 1<<12; low++ {
			ma36 := k.value<<12 | low
			_, inMAS := blocks[blockKey{36, ma36}]
			_, inMAM := blocks[blockKey{28, ma36 >> 8}]
			if inMAS || inMAM {
				continue
			}
			v := ma36<<12 | 0x001
			m := net.HardwareAddr{byte(v >> 40), byte(v >> 32), byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}
			if got := Vendor(m); got != "" {
				t.Errorf("Vendor(%s) = %q; want unknown, not a block it isn't in", m, got)
			}
			checked++
			break
		}
	}
	if checked == 0 {
		t.Fatal("no subdivided block has an address outside its smaller blocks")
	}
}

func TestLongestBlockWins(t *testing.T) {
	load.Do(loadTable)
	var ma28, ma36 int
	for k, name := range blocks {
		switch {
		case k.bits == 28 && ma28 == 0:
			m := net.HardwareAddr{byte(k.value >> 20), byte(k.value >> 12), byte(k.value >> 4), byte(k.value<<4) | 0x0a, 0x12, 0x34}
			if got := Vendor(m); got != name {
				t.Errorf("MA-M %07X: Vendor(%s) = %q, want %q", k.value, m, got, name)
			}
			ma28++
		case k.bits == 36 && ma36 == 0:
			m := net.HardwareAddr{byte(k.value >> 28), byte(k.value >> 20), byte(k.value >> 12), byte(k.value >> 4), byte(k.value<<4) | 0x0b, 0x77}
			if got := Vendor(m); got != name {
				t.Errorf("MA-S %09X: Vendor(%s) = %q, want %q", k.value, m, got, name)
			}
			ma36++
		}
	}
	if ma28 == 0 || ma36 == 0 {
		t.Errorf("the table has %d MA-M and %d MA-S blocks checked; want both", ma28, ma36)
	}
}

func TestPrivate(t *testing.T) {
	for in, want := range map[string]bool{
		"48:a9:8a:01:02:03": false,
		"da:a1:19:00:00:01": true,
		"02:42:ac:11:00:02": true, // Docker
		"6e:00:00:00:00:00": true,
	} {
		if got := Private(mac(in)); got != want {
			t.Errorf("Private(%s) = %v, want %v", in, got, want)
		}
	}
}
