package api

import (
	"strings"
	"time"
)

// Tide (Spot) capacity, wire value "spot"; Standard is "on-demand". A create
// asks for it with the body's "capacity" ("tide" and "standard" are accepted
// as aliases); a Tide sandbox's metadata then carries MetaCapacity = CapacitySpot and, once it is
// warned, the interruption keys below. The gateway writes those keys; a create
// that sets an interruption key is refused.
const (
	CapacitySpot     = "spot"
	CapacityOnDemand = "on-demand"

	MetaCapacity          = "anona.capacity"
	MetaInterruption      = "anona.interruption"       // "risk" or "notice"
	MetaInterruptionSince = "anona.interruption_since" // RFC 3339: when the level was first reached
	MetaInterruptAt       = "anona.interrupt_at"       // RFC 3339: when it is stopped (at "notice")
)

// Capacity is "spot" (Tide) or "on-demand" (Standard) for a sandbox's metadata.
func Capacity(md map[string]string) string {
	if v := strings.ToLower(md[MetaCapacity]); v == CapacitySpot || v == "tide" {
		return CapacitySpot
	}
	return CapacityOnDemand
}

// Interruption is a Spot sandbox's warning state from its metadata. Level is
// "" (none), "risk" or "notice"; the times are zero when absent or unreadable.
type Interruption struct {
	Level       string
	Since       time.Time
	InterruptAt time.Time
}

// InterruptionOf reads the warning state from a sandbox's metadata.
func InterruptionOf(md map[string]string) Interruption {
	lvl := md[MetaInterruption]
	if lvl != "risk" && lvl != "notice" {
		return Interruption{}
	}
	in := Interruption{Level: lvl}
	in.Since, _ = time.Parse(time.RFC3339, md[MetaInterruptionSince])
	in.InterruptAt, _ = time.Parse(time.RFC3339, md[MetaInterruptAt])
	return in
}
