package gittransport

import "time"

// Accepted initial defaults from ADR-002. Do not change them silently.
const (
	DiscoveryBodyLimit = 32 << 20
	MaxAdvertisedRefs  = 100_000
	MaxHaves           = 16_384
	RequestBodyLimit   = 32 << 20
	ResponseBodyLimit  = 8 << 30
	HeaderBlockLimit   = 64 << 10
	MaxHeaderFields    = 64
	MaxHeaderValue     = 8 << 10
	MaxPktLine         = 65520

	DialTimeout       = 30 * time.Second
	FirstByteTimeout  = 60 * time.Second
	IdleByteTimeout   = 60 * time.Second
	NetworkPhaseLimit = 15 * time.Minute
	DNSBudget         = 5 * time.Second
)
