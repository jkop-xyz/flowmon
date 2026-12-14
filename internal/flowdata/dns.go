package flowdata

import (
	"net/netip"
	"time"
)

// DNSQuery is one DNS lookup a Data Source logged (ADR 0005), stored in the table of the
// UTC day it happened on, dns_YYYYMMDD, listed in dns_days.
type DNSQuery struct {
	Time time.Time
	// Source is the Data Source's id: several sources merge into one log.
	Source string
	Client netip.Addr
	// ClientName is the name the DNS server knows the client by, or "".
	ClientName string
	// Name is the name asked for (domains.Normalize), Registrable its Registrable Domain.
	Name, Registrable string
	// Type is the query type: "A", "AAAA", "HTTPS"…
	Type string
	// Status is the response code: "NOERROR", "NXDOMAIN"…
	Status string
	// Answers are the A and AAAA addresses answered, after any CNAMEs.
	Answers []netip.Addr
	// CNAMEs are the names the answer went through.
	CNAMEs []string
	// Blocked is set when the DNS server blocked the lookup; Reason says why, Rule by
	// which rule.
	Blocked      bool
	Reason, Rule string
	Upstream     string
	Elapsed      time.Duration
	Cached       bool
	// Protocol is how the client asked: "" for plain DNS, "dot", "doh", "doq"…
	Protocol string
}

// RemoteName is a name a Remote IP was looked up as.
type RemoteName struct {
	Name string `json:"name"`
	// Lookups and Clients count the lookups that answered with the Remote IP, and the
	// Local Hosts that made them.
	Lookups int       `json:"lookups"`
	Clients int       `json:"clients"`
	Last    time.Time `json:"last"`
}
