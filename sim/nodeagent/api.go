// Package nodeagent is the client side of the node agent: the container that
// boots Firecracker microVMs for the services configured onto it, holding the
// KVM device and the network capability the simulator process never holds.
// The agent's program is cmd/nodeagent, the guest's first process is
// cmd/guestinit, and the types here are their wire contract.
package nodeagent

import "time"

type GuestSpec struct {
	ID       string `json:"id"`
	Hostname string `json:"hostname,omitempty"`
	// Hosts are name:address entries for the guest's hosts file; the address
	// host-gateway stands for the network's gateway, as the engine reads it.
	Hosts []string `json:"hosts,omitempty"`
	// Labels mark the guest for the simulator that placed it, as a
	// container's labels do, so a restarted simulator finds it again.
	Labels  map[string]string `json:"labels,omitempty"`
	Command []string          `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	// WorkingDir is where the first process starts; empty is /.
	WorkingDir string `json:"workingDir,omitempty"`
	// User runs the first process as uid[:gid]; empty is root.
	User string `json:"user,omitempty"`
	// Network places the guest on the agent's network at a fixed address.
	Network GuestNetwork `json:"network"`
	// ExtraNetworks are further networks the guest has an interface on,
	// eth1 onwards, each at its address, with no route out through it: a
	// container's further engine networks.
	ExtraNetworks []GuestNetwork `json:"extraNetworks,omitempty"`
	VCPUs         int            `json:"vcpus,omitempty"`
	// MemoryMiB is the guest's memory; zero takes 512.
	MemoryMiB int `json:"memoryMiB,omitempty"`
	// The agent writes Seed files into the root filesystem before it boots.
	Seed []SeedFile `json:"seed,omitempty"`
	// StopGrace is how long the first process gets between SIGTERM and the
	// guest's power-off.
	StopGrace time.Duration `json:"stopGrace,omitempty"`
	// Ingress is what the guest may receive: stages a packet passes in
	// turn, each a rule list whose first match decides, where an accept
	// hands the packet to the next stage and a stage nothing matches drops
	// it. No stages admit everything, as a cloud with no rules attached
	// does; an empty stage admits nothing.
	Ingress [][]PacketRule `json:"ingress,omitempty"`
	// DiskSlots is how many block devices beyond the root the guest can take
	// while it runs, members' root filesystems among them; zero takes four.
	DiskSlots int `json:"diskSlots,omitempty"`
	// Mounts are the file shares guestinit mounts before the first process
	// starts: what a bind mount gives a container.
	Mounts []Mount `json:"mounts,omitempty"`
}

// Mount is a file share the guest mounts over its network at Path: an
// NFSv4 export the simulator serves at Server's port, read-only when the
// bind was.
type Mount struct {
	// Server is host:/export, the address the guest reaches the share at.
	Server   string `json:"server"`
	Port     int    `json:"port"`
	Path     string `json:"path"`
	ReadOnly bool   `json:"readOnly,omitempty"`
	// File names the share's one entry, which guestinit places at Path as a
	// file: a bind of a single file.
	File string `json:"file,omitempty"`
}

// MemberSpec is a process tree the guest runs beside its first process from
// a root filesystem of its own, sharing the guest's network, hostname and
// kernel: a sidecar container's shape. The member starts once the guest
// runs, and the guest powers off when its first process and every member
// have ended.
type MemberSpec struct {
	Name    string            `json:"name"`
	Labels  map[string]string `json:"labels,omitempty"`
	Command []string          `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	// WorkingDir is where the member's process starts, inside its root.
	WorkingDir string `json:"workingDir,omitempty"`
	// User runs the process as uid[:gid], resolved in the member's root.
	User string `json:"user,omitempty"`
	// The agent writes Seed files into the member's root filesystem before it
	// mounts.
	Seed []SeedFile `json:"seed,omitempty"`
	// StopGrace is how long the process gets between SIGTERM and SIGKILL.
	StopGrace time.Duration `json:"stopGrace,omitempty"`
	// Mounts are the file shares guestinit mounts into the member's root before
	// its process starts.
	Mounts []Mount `json:"mounts,omitempty"`
}

// InitProcess selects the guest's first process where a member name selects
// a member: in a log read and in an exec. No member may take the name.
const InitProcess = "init"

// NoDefaultRoute is the DefaultRoute of a guest with no route out of its
// network.
const NoDefaultRoute = "none"

// GuestNetwork is the guest's place on an engine network the agent joined.
type GuestNetwork struct {
	// AgentAddress is the agent's own address on the network, which names the
	// interface the guest bridges onto.
	AgentAddress string `json:"agentAddress"`
	// Address is the guest's address in CIDR notation.
	Address string `json:"address"`
	// Gateway is the network's own gateway, where the guest reaches the
	// engine's host and the shares it serves.
	Gateway string `json:"gateway"`
	// Address6 is the guest's IPv6 address in CIDR notation, and Gateway6
	// the network's IPv6 gateway its IPv6 default route goes through; a guest
	// with no Address6 takes no IPv6 at all.
	Address6 string `json:"address6,omitempty"`
	Gateway6 string `json:"gateway6,omitempty"`
	// DefaultRoute is where the guest's default route goes: empty for
	// Gateway, an address on the network for another next hop, or
	// NoDefaultRoute for none.
	DefaultRoute string `json:"defaultRoute,omitempty"`
	MAC          string `json:"mac"`
	// DNS are the resolvers the guest asks.
	DNS []string `json:"dns,omitempty"`
	// Routes are the guest's further routes, which it takes before its first
	// process starts: the cloud's fixed link-local addresses through the
	// network's sidecar.
	Routes []GuestRoute `json:"routes,omitempty"`
}

// GuestRoute sends what the guest addresses to Destination (a CIDR) through
// Via.
type GuestRoute struct {
	Destination string `json:"destination"`
	Via         string `json:"via"`
}

// SeedFile is one file written into the guest's root filesystem.
type SeedFile struct {
	Path string `json:"path"`
	Mode int64  `json:"mode,omitempty"`
	Data []byte `json:"data"`
}

// PacketRule is one rule at the guest's tap, as netrules.PacketRule spells
// it.
type PacketRule struct {
	Protocol   string `json:"protocol"`
	SourceCIDR string `json:"sourceCIDR"`
	FromPort   int    `json:"fromPort"`
	ToPort     int    `json:"toPort"`
	Action     string `json:"action"`
}

// GuestStatus is what the agent reports about a guest.
type GuestStatus string

const (
	// GuestCreating is a guest whose root filesystem is being prepared.
	GuestCreating GuestStatus = "creating"
	// GuestRunning is a guest whose first process runs.
	GuestRunning GuestStatus = "running"
	// GuestExited is a guest whose first process has ended and whose machine
	// has powered off.
	GuestExited GuestStatus = "exited"
)

// GuestState is a guest as the agent sees it. Status is the machine's;
// ExitedAt is when the first process ended, zero while it runs, and the
// machine runs on past it while members do.
type GuestState struct {
	ID      string            `json:"id"`
	Status  GuestStatus       `json:"status"`
	Labels  map[string]string `json:"labels,omitempty"`
	Address string            `json:"address"`
	// Gateway is the guest's network's gateway, where the guest reaches a
	// share the simulator serves, and AgentAddress the agent's own address on
	// that network, where it reaches a share served from the agent's namespace.
	Gateway      string        `json:"gateway,omitempty"`
	AgentAddress string        `json:"agentAddress,omitempty"`
	ExitCode     int           `json:"exitCode"`
	Error        string        `json:"error,omitempty"`
	OOMKilled    bool          `json:"oomKilled,omitempty"`
	StartedAt    time.Time     `json:"startedAt"`
	ExitedAt     time.Time     `json:"exitedAt,omitempty"`
	StoppedAt    time.Time     `json:"stoppedAt"`
	Members      []MemberState `json:"members,omitempty"`
}

// MemberState is a member as the agent sees it.
type MemberState struct {
	Name      string            `json:"name"`
	Status    GuestStatus       `json:"status"`
	Labels    map[string]string `json:"labels,omitempty"`
	ExitCode  int               `json:"exitCode"`
	Error     string            `json:"error,omitempty"`
	OOMKilled bool              `json:"oomKilled,omitempty"`
	StartedAt time.Time         `json:"startedAt"`
	StoppedAt time.Time         `json:"stoppedAt"`
}

// ExecRequest runs a command in a guest: in its first process's root, or in
// the root of the member Process names.
type ExecRequest struct {
	Command []string `json:"command"`
	Process string   `json:"process,omitempty"`
}

// ExecResponse is what the command produced.
type ExecResponse struct {
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int    `json:"exitCode"`
}

// Process is one process of a workload's process tree, as the kernel that
// runs it accounts for it.
type Process struct {
	PID  int `json:"pid"`
	PPID int `json:"ppid"`
	// User is the owner's name in the process's own root filesystem, or its
	// numeric user ID where that names none, as ps prints it.
	User        string        `json:"user"`
	CommandLine string        `json:"commandLine"`
	RSSKiB      int64         `json:"rssKiB"`
	VSZKiB      int64         `json:"vszKiB"`
	CPUTime     time.Duration `json:"cpuTime"`
	Elapsed     time.Duration `json:"elapsed"`
	Threads     []Thread      `json:"threads"`
}

// Thread is one thread of a Process.
type Thread struct {
	TID      int           `json:"tid"`
	State    string        `json:"state"`
	CPUTime  time.Duration `json:"cpuTime"`
	Priority int           `json:"priority"`
	Elapsed  time.Duration `json:"elapsed"`
}

// Stats is two readings of a workload's counters, PreRead's and Read's,
// over which a rate is a delta.
type Stats struct {
	Read     time.Time               `json:"read"`
	CPU      CPUStats                `json:"cpu"`
	PreRead  time.Time               `json:"preRead"`
	PreCPU   CPUStats                `json:"preCpu"`
	Memory   MemoryStats             `json:"memory"`
	Networks map[string]NetworkStats `json:"networks"`
}

// CPUStats counts CPU time in nanoseconds: the workload's, split by mode and
// by CPU, against SystemNanos, the time every CPU of the machine counted.
type CPUStats struct {
	TotalNanos       uint64   `json:"totalNanos"`
	KernelNanos      uint64   `json:"kernelNanos"`
	UserNanos        uint64   `json:"userNanos"`
	PerCPUNanos      []uint64 `json:"perCpuNanos,omitempty"`
	SystemNanos      uint64   `json:"systemNanos"`
	OnlineCPUs       uint32   `json:"onlineCpus"`
	Periods          uint64   `json:"periods"`
	ThrottledPeriods uint64   `json:"throttledPeriods"`
	ThrottledNanos   uint64   `json:"throttledNanos"`
}

// MemoryStats counts bytes; MaxUsage is zero where the kernel keeps no peak.
type MemoryStats struct {
	Usage    uint64 `json:"usage"`
	MaxUsage uint64 `json:"maxUsage"`
	Limit    uint64 `json:"limit"`
}

// NetworkStats counts one interface's traffic.
type NetworkStats struct {
	RxBytes   uint64 `json:"rxBytes"`
	RxPackets uint64 `json:"rxPackets"`
	RxErrors  uint64 `json:"rxErrors"`
	RxDropped uint64 `json:"rxDropped"`
	TxBytes   uint64 `json:"txBytes"`
	TxPackets uint64 `json:"txPackets"`
	TxErrors  uint64 `json:"txErrors"`
	TxDropped uint64 `json:"txDropped"`
}

// LogLine is one line a guest's process wrote: the first process when
// Member is empty, else the member named.
type LogLine struct {
	Time   time.Time `json:"time"`
	Stream string    `json:"stream"`
	Text   string    `json:"text"`
	Member string    `json:"member,omitempty"`
}

// GuestConfig is what the agent writes into the guest's root filesystem for
// guestinit: everything the first process needs that the kernel command line
// does not carry.
type GuestConfig struct {
	Hostname   string            `json:"hostname"`
	Address    string            `json:"address"`
	Hosts      []string          `json:"hosts"`
	Command    []string          `json:"command"`
	Args       []string          `json:"args"`
	Env        map[string]string `json:"env"`
	WorkingDir string            `json:"workingDir"`
	User       string            `json:"user"`
	DNS        []string          `json:"dns"`
	StopGrace  time.Duration     `json:"stopGrace"`
}

// GuestConfigPath is where guestinit reads its configuration.
const GuestConfigPath = "/etc/sockerless/guest.json"

// GuestInitPath is where the agent places guestinit in the root filesystem.
const GuestInitPath = "/sbin/sockerless-init"

// The vsock ports the guest and the agent talk on: the guest serves its
// control API on ControlPort; it reports its first process's exit to the
// agent, which listens on ExitPort.
const (
	ControlPort = 5000
	ExitPort    = 5001
)

// SessionRequest starts an interactive command in a guest, as ExecRequest
// names where; with TTY the command runs on a terminal of Rows by Cols.
type SessionRequest struct {
	Command []string `json:"command"`
	Process string   `json:"process,omitempty"`
	TTY     bool     `json:"tty,omitempty"`
	Rows    uint16   `json:"rows,omitempty"`
	Cols    uint16   `json:"cols,omitempty"`
}

// ProcessRead reads the memory image of a process in the tree of the guest
// process Process names, as ExecRequest names it: Image is "maps", its
// mapping table, or "core", an ELF core. The guest refuses with ErrProcessGone
// when PID no longer runs CommandLine.
type ProcessRead struct {
	Process     string `json:"process,omitempty"`
	PID         int    `json:"pid"`
	CommandLine string `json:"commandLine"`
	Image       string `json:"image"`
}

// SessionProtocol is the Upgrade token of a session: once the guest answers
// 101, each side writes frames of one kind byte, a big-endian uint32 length
// and the payload.
const SessionProtocol = "sockerless-session"

// The frame kinds of a session. The client writes stdin, the end of stdin
// and resizes (rows then cols, two big-endian uint16s); the guest writes
// output and, once the command has ended and its output is drained, its exit
// code as a big-endian int32.
const (
	FrameStdin byte = iota
	FrameStdinEnd
	FrameResize
	FrameStdout
	FrameStderr
	FrameExit
)
