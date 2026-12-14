package flowdata

import (
	"time"
)

// DNSFilter narrows DNS Queries for the DNS views (#78).
type DNSFilter struct {
	From, To time.Time
	// Clients, when not nil, keeps lookups by these addresses (a Local Host's).
	Clients []string
	// Domain keeps lookups of this name and the names under it ("bbc.co.uk" keeps
	// "www.bbc.co.uk"). Top domains are then full names, and answers are listed.
	Domain string
}

// DNSPoint is one step of the DNS chart: lookups per minute.
type DNSPoint struct {
	T       time.Time `json:"t"`
	Queries float64   `json:"queries"`
	Blocked float64   `json:"blocked"`
}

// DNSName is how often a name (a Registrable Domain, or a full name under a Domain
// filter) was looked up.
type DNSName struct {
	Name    string    `json:"name"`
	Queries int       `json:"queries"`
	Blocked int       `json:"blocked"`
	Clients int       `json:"clients"`
	Last    time.Time `json:"last"`
}

// DNSClient is how often a client looked names up.
type DNSClient struct {
	Client     string    `json:"client"`
	ClientName string    `json:"clientName,omitempty"`
	Queries    int       `json:"queries"`
	Blocked    int       `json:"blocked"`
	Last       time.Time `json:"last"`
}

// DNSUpstream is how a DNS server's upstream answered lookups it didn't answer from
// its cache.
type DNSUpstream struct {
	Upstream string  `json:"upstream"`
	Queries  int     `json:"queries"`
	AvgMs    float64 `json:"avgMs"`
	P95Ms    float64 `json:"p95Ms"`
}

// DNSAnswer is an address a Domain filter's names were answered with.
type DNSAnswer struct {
	Address string    `json:"address"`
	Queries int       `json:"queries"`
	Last    time.Time `json:"last"`
}

// DNSSummary is what the DNS views show for a range.
type DNSSummary struct {
	From        time.Time     `json:"from"`
	To          time.Time     `json:"to"`
	StepSeconds int           `json:"stepSeconds"`
	Queries     int           `json:"queries"`
	Blocked     int           `json:"blocked"`
	Clients     int           `json:"clients"`
	Points      []DNSPoint    `json:"points"`
	TopNames    []DNSName     `json:"topNames"`
	TopBlocked  []DNSName     `json:"topBlocked"`
	TopClients  []DNSClient   `json:"topClients"`
	Upstreams   []DNSUpstream `json:"upstreams"`
	Answers     []DNSAnswer   `json:"answers,omitempty"`
	// Since is the start of the oldest day of DNS Queries kept; nil when none are.
	Since *time.Time `json:"since,omitempty"`
}
