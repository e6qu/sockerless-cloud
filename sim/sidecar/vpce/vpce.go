// Package vpce is what an interface endpoint node sidecar and the simulator
// that starts it share: the state the node long-polls the simulator for.
package vpce

import "github.com/e6qu/sockerless-cloud/sim/netrules"

// StatePath is where a node asks the simulator for its state. The query's
// version names the state the node holds; the simulator answers once the
// state differs from it, or after a while with the same state.
const StatePath = "/sockerless/sidecar/vpce"

// StateWaitSeconds bounds how long the simulator holds a state request whose
// state has not changed.
const StateWaitSeconds = 25

// State is what a node enforces at its network interface: the ingress stages
// of the interface's security groups, and the certificates it serves TLS
// with. A packet passes each stage in turn, where the first matching rule
// decides and nothing matched drops it; return traffic of connections the
// node opened always passes.
type State struct {
	Version      string                  `json:"version"`
	Ingress      [][]netrules.PacketRule `json:"ingress"`
	Certificates []Certificate           `json:"certificates"`
}

// Certificate is one certificate a node presents, to a client whose server
// name it covers; the first answers a client that sends none, or a name no
// certificate covers.
type Certificate struct {
	// Names are DNS names, a leading "*." covering one label.
	Names []string `json:"names"`
	// ChainPEM is the leaf, then its issuers.
	ChainPEM string `json:"chainPem"`
	KeyPEM   string `json:"keyPem"`
	// TLS is the handshake the certificate's server names accept.
	TLS TLSPolicy `json:"tls"`
}

// TLSPolicy is the handshake a server name accepts: the lowest and highest
// protocol versions, as crypto/tls numbers them, the TLS 1.2 and earlier
// cipher suites, by their IANA numbers, and the application protocols ALPN
// offers. Zero versions and no suites take crypto/tls's defaults.
type TLSPolicy struct {
	MinVersion   uint16   `json:"minVersion,omitempty"`
	MaxVersion   uint16   `json:"maxVersion,omitempty"`
	CipherSuites []uint16 `json:"cipherSuites,omitempty"`
	NextProtos   []string `json:"nextProtos,omitempty"`
}
