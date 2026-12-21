package netrules

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// PacketRule is one ingress or egress rule a cloud's security group, firewall
// or network security group compiles to.
type PacketRule struct {
	Protocol   string
	SourceCIDR string
	FromPort   int
	ToPort     int
	Action     string
}

// PortRange parses a destination port specification the way AWS, Google Cloud
// and Azure write one: "" or "*" for every port (0, 0), "N", or "N-M".
func PortRange(spec string) (from, to int, err error) {
	spec = strings.TrimSpace(spec)
	if spec == "" || spec == "*" {
		return 0, 0, nil
	}
	lo, hi, isRange := strings.Cut(spec, "-")
	if !isRange {
		hi = lo
	}
	if from, err = parsePort(lo); err != nil {
		return 0, 0, fmt.Errorf("invalid port range %q: %w", spec, err)
	}
	if to, err = parsePort(hi); err != nil {
		return 0, 0, fmt.Errorf("invalid port range %q: %w", spec, err)
	}
	if from > to {
		return 0, 0, fmt.Errorf("invalid port range %q: start exceeds end", spec)
	}
	return from, to, nil
}

func parsePort(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("%q is not a port number", s)
	}
	if n < 0 || n > 65535 {
		return 0, fmt.Errorf("port %d is outside 0-65535", n)
	}
	return n, nil
}

// ExpandRules crosses every source prefix with every port specification into
// one PacketRule each. No port specifications means every port.
func ExpandRules(protocol string, sources, ports []string, action string) ([]PacketRule, error) {
	if len(ports) == 0 {
		ports = []string{""}
	}
	ranges := make([][2]int, 0, len(ports))
	for _, port := range ports {
		from, to, err := PortRange(port)
		if err != nil {
			return nil, err
		}
		ranges = append(ranges, [2]int{from, to})
	}
	rules := make([]PacketRule, 0, len(sources)*len(ranges))
	for _, source := range sources {
		for _, r := range ranges {
			rules = append(rules, PacketRule{
				Protocol:   protocol,
				SourceCIDR: source,
				FromPort:   r[0],
				ToPort:     r[1],
				Action:     action,
			})
		}
	}
	return rules, nil
}

// PrioritizedRule is a packet rule from a rule set evaluated in priority
// order, the lower value first.
type PrioritizedRule struct {
	Priority int
	Rule     PacketRule
}

// FlattenByPriority orders a rule set for first-match evaluation. At equal
// priority a drop precedes an accept, which is how Google Cloud resolves a
// deny and an allow firewall rule of the same priority; otherwise the input
// order stands.
func FlattenByPriority(rules []PrioritizedRule) []PacketRule {
	ordered := append([]PrioritizedRule(nil), rules...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Priority != ordered[j].Priority {
			return ordered[i].Priority < ordered[j].Priority
		}
		return isDrop(ordered[i].Rule) && !isDrop(ordered[j].Rule)
	})
	out := make([]PacketRule, len(ordered))
	for i, r := range ordered {
		out[i] = r.Rule
	}
	return out
}

func isDrop(rule PacketRule) bool {
	return strings.EqualFold(rule.Action, "drop")
}

// ProtocolNumber is the IP protocol number a rule's protocol names, and
// whether it names one at all: "", "-1", "all" and "*" match every protocol.
func ProtocolNumber(protocol string) (uint8, bool, error) {
	p := strings.ToLower(strings.TrimSpace(protocol))
	switch p {
	case "", "-1", "all", "*":
		return 0, false, nil
	case "icmp":
		return 1, true, nil
	case "ipip":
		return 4, true, nil
	case "tcp":
		return 6, true, nil
	case "udp":
		return 17, true, nil
	case "gre":
		return 47, true, nil
	case "esp":
		return 50, true, nil
	case "ah":
		return 51, true, nil
	case "icmpv6":
		return 58, true, nil
	case "sctp":
		return 132, true, nil
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 0 || n > 255 {
		return 0, false, fmt.Errorf("packet rule protocol %q is not one the filter knows", protocol)
	}
	return uint8(n), true, nil
}

// HasPorts reports whether a protocol carries the ports a rule's range
// matches.
func HasPorts(number uint8) bool { return number == 6 || number == 17 || number == 132 }

// Ports is the destination port range a rule matches, and false when it
// matches every port. A rule names a range from FromPort, which may be 0, to
// ToPort; 0 to 0 names no range, and a range with no end is the one port.
func Ports(rule PacketRule) (from, to int, ok bool) {
	from, to = rule.FromPort, rule.ToPort
	if from <= 0 && to <= 0 {
		return 0, 0, false
	}
	if to <= 0 {
		to = from
	}
	return max(from, 0), to, true
}
