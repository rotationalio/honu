package metadata

import (
	"encoding"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

//go:generate msgp
//msgp:timezone utc
//msgp:replace region.Region with:uint32

// DefaultPeerPort is the port of a peer address that does not name one, which is the
// default port of the Honu server.
const DefaultPeerPort = 3264

// AddressList is a list of the addresses of a peer, each a host and a port.
type AddressList []string

// IsZero reports whether the list is empty. msgp calls it for fields tagged omitzero,
// so that an empty list is omitted, as it is in JSON.
func (a AddressList) IsZero() bool {
	return len(a) == 0
}

// A Peer is a replica of the network and how other replicas connect to it. Peers are
// stored as versioned records in the replicas collection of the system database, which
// replicates them, so that every replica learns the full list. Only what every replica
// agrees on is recorded here: what a replica learns by connecting to a peer is its own.
//
// A replica can be reached in several ways, such as a public hostname, a private IP
// address, or a Kubernetes cluster name, so a peer has a list of addresses. A private
// IP address or a cluster name only reaches the peer from inside its network or
// cluster, and the same one can name another machine elsewhere, so the network and
// cluster names say which replicas can use them. Both are optional.
type Peer struct {
	PID       uint32        `json:"pid" msg:"pid"`
	Name      string        `json:"name" msg:"name"`
	Addresses AddressList   `json:"addresses,omitempty" msg:"addresses,omitzero"`
	Cluster   string        `json:"cluster,omitempty" msg:"cluster,omitempty"`
	Network   string        `json:"network,omitempty" msg:"network,omitempty"`
	Region    region.Region `json:"region" msg:"region"`
	Version   *Version      `json:"version" msg:"version"`
	Created   time.Time     `json:"created,omitzero" msg:"created,omitzero"`
	Modified  time.Time     `json:"modified,omitzero" msg:"modified,omitzero"`
}

var (
	_ lani.Encodable             = (*Peer)(nil)
	_ lani.Decodable             = (*Peer)(nil)
	_ encoding.BinaryMarshaler   = (*Peer)(nil)
	_ encoding.BinaryUnmarshaler = (*Peer)(nil)
	_ io.WriterTo                = (*Peer)(nil)
	_ io.ReaderFrom              = (*Peer)(nil)
)

// Returns the name of the peer if it is set, otherwise returns its PID.
func (p *Peer) String() string {
	if p.Name != "" {
		return p.Name
	}
	return strconv.FormatUint(uint64(p.PID), 10)
}

// ID returns the object ID of the peer, which is its PID as a big-endian integer in the
// last bytes, after zeros. The PID is unique, so replicas that add the same peer write
// the same object. IDs are stored on disk and exchanged between replicas, so this
// derivation must never change.
func (p *Peer) ID() (id ulid.ULID) {
	binary.BigEndian.PutUint32(id[len(id)-4:], p.PID)
	return id
}

// Returns true if the peer version is a tombstone, e.g. the peer was deleted.
func (p *Peer) IsTombstone() bool {
	return p.Version != nil && p.Version.Tombstone
}

// Equals reports whether two records describe a peer in the same way: the PID, name,
// addresses, cluster, network, and region. The version and timestamps, which are set
// when a record is stored, are not compared. Addresses are compared as written and in
// order, so canonicalize both peers first (see Canonicalize).
func (p *Peer) Equals(o *Peer) bool {
	if p == nil || o == nil {
		return p == o
	}

	return p.PID == o.PID && p.Name == o.Name && slices.Equal(p.Addresses, o.Addresses) &&
		p.Cluster == o.Cluster && p.Network == o.Network && p.Region == o.Region
}

// Canonicalize replaces each address of the peer with its canonical form (see
// CanonicalAddress) and removes repeated addresses, keeping the order of the first of
// each. An address that is not valid is left as it is, for Validate to report.
//
// NOTE: Canonicalize will remove repeated addresses but must not change the order of
// any address in the list as they could be stored in priority order.
func (p *Peer) Canonicalize() {
	if len(p.Addresses) == 0 {
		return
	}

	addresses := make(AddressList, 0, len(p.Addresses))
	for _, address := range p.Addresses {
		if canonical, err := CanonicalAddress(address); err == nil {
			address = canonical
		}

		if !slices.Contains(addresses, address) {
			addresses = append(addresses, address)
		}
	}
	p.Addresses = addresses
}

// Validate returns ValidationErrors that list every field of the peer that prevents it
// from being stored: a PID of 0, which is reserved for system versions, or an address
// that cannot be parsed (see CanonicalAddress). A peer may have no addresses, since a
// replica that cannot be connected to is still part of the network: it can connect to
// others.
func (p *Peer) Validate() error {
	var fields []*errors.FieldError
	if p.PID == 0 {
		fields = append(fields, errors.MissingField("pid"))
	}

	for i, address := range p.Addresses {
		if _, err := CanonicalAddress(address); err != nil {
			fields = append(fields, errors.InvalidField("", err).SubfieldArray("addresses", i))
		}
	}

	return errors.ValidationError(nil, fields...)
}

// CanonicalAddress parses the address of a peer and returns it as a host and a port,
// with the DefaultPeerPort if it names no port. The host is a hostname, which is
// lowercased, or an IP address; an IPv6 address with a port is written in brackets,
// such as "[2001:db8::1]:3264". ErrInvalidAddress is returned for anything else, such
// as a URL with a scheme or path, a port of 0, or the unspecified address (0.0.0.0 or
// ::), which a server can listen on but cannot be connected to.
func CanonicalAddress(address string) (string, error) {
	host, port := address, strconv.Itoa(DefaultPeerPort)

	// An IPv6 address without a port has colons but no brackets.
	if _, err := netip.ParseAddr(address); err != nil {
		switch {
		case strings.HasPrefix(address, "[") && strings.HasSuffix(address, "]"):
			host = address[1 : len(address)-1]
			if !strings.Contains(host, ":") {
				return "", errors.ErrInvalidAddress
			}
		case strings.Contains(address, ":"):
			if host, port, err = net.SplitHostPort(address); err != nil {
				return "", errors.ErrInvalidAddress
			}
		}
	}

	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		return "", errors.ErrInvalidAddress
	}

	if ip, err := netip.ParseAddr(host); err == nil {
		// A zone names an interface of this machine, which means nothing to a peer.
		if ip.IsUnspecified() || ip.Zone() != "" {
			return "", errors.ErrInvalidAddress
		}
		host = ip.String()
	} else {
		host = strings.ToLower(strings.TrimSuffix(host, "."))
		if !validHostname(host) {
			return "", errors.ErrInvalidAddress
		}
	}

	return net.JoinHostPort(host, strconv.FormatUint(number, 10)), nil
}

// Reports whether the lowercase string is a hostname: labels of letters, digits,
// underscores, and dashes that do not start or end with a dash. The last label must
// not be a number, so that a mistyped IPv4 address is not taken as a hostname.
func validHostname(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}

	labels := strings.Split(host, ".")
	for _, label := range labels {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}

		for _, c := range label {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
				return false
			}
		}
	}

	_, err := strconv.ParseUint(labels[len(labels)-1], 10, 64)
	return err != nil
}

// Modifies the peer in place to be a tombstone version, which is written when the peer
// is deleted: the version is replaced with the next version, marked as a tombstone, and
// every field other than the PID, name, and created time is cleared. The PID and
// region of the arguments are those of the replica that deletes the peer.
func (p *Peer) Tombstone(pid lamport.PID, deletedIn region.Region) {
	tombstone := &Version{
		Scalar:    pid.Next(&p.Version.Scalar),
		Region:    deletedIn,
		Parent:    &p.Version.Scalar,
		Tombstone: true,
		Created:   time.Now(),
	}

	p.Version = tombstone
	p.Addresses = nil
	p.Cluster = ""
	p.Network = ""
	p.Region = region.UNKNOWN
	p.Modified = tombstone.Created
}

//===========================================================================
// Lani Encoding
//===========================================================================

func (p *Peer) Size() (s int) {
	// PID and Name
	s = lani.SizeUvarint(uint64(p.PID)) + sizeBytes(len(p.Name))

	// Addresses list length followed by each address
	s += lani.SizeUvarint(uint64(len(p.Addresses)))
	for _, address := range p.Addresses {
		s += sizeBytes(len(address))
	}

	s += sizeBytes(len(p.Cluster)) + sizeBytes(len(p.Network))
	s += lani.SizeUvarint(uint64(p.Region))

	// The version may be nil and is encoded with a not nil bool followed by the struct.
	s += 1
	if p.Version != nil {
		s += p.Version.Size()
	}

	s += lani.SizeTime(p.Created)
	s += lani.SizeTime(p.Modified)
	return
}

func (p *Peer) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeUint32(p.PID); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeString(p.Name); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint64(uint64(len(p.Addresses))); err != nil {
		return n + m, err
	}
	n += m

	for _, address := range p.Addresses {
		if m, err = e.EncodeString(address); err != nil {
			return n + m, err
		}
		n += m
	}

	if m, err = e.EncodeString(p.Cluster); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeString(p.Network); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint32(uint32(p.Region)); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeStruct(p.Version); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeTime(p.Created); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeTime(p.Modified); err != nil {
		return n + m, err
	}
	n += m

	return
}

func (p *Peer) Decode(d *lani.Decoder) (err error) {
	if p.PID, err = d.DecodeUint32(); err != nil {
		return err
	}

	if p.Name, err = d.DecodeString(); err != nil {
		return err
	}

	// The count is untrusted, so the list grows as it is decoded.
	var count uint64
	if count, err = d.DecodeUint64(); err != nil {
		return err
	}

	p.Addresses = nil
	if count > 0 {
		p.Addresses = make(AddressList, 0, preallocate(count))
		for i := uint64(0); i < count; i++ {
			var address string
			if address, err = d.DecodeString(); err != nil {
				return err
			}
			p.Addresses = append(p.Addresses, address)
		}
	}

	if p.Cluster, err = d.DecodeString(); err != nil {
		return err
	}

	if p.Network, err = d.DecodeString(); err != nil {
		return err
	}

	var code uint32
	if code, err = d.DecodeUint32(); err != nil {
		return err
	}
	p.Region = region.Region(code)

	p.Version = &Version{}
	var isNil bool
	if isNil, err = d.DecodeStruct(p.Version); err != nil {
		return err
	} else if isNil {
		p.Version = nil
	}

	if p.Created, err = d.DecodeTime(); err != nil {
		return err
	}

	p.Modified, err = d.DecodeTime()
	return err
}

// MarshalBinary implements encoding.BinaryMarshaler using lani.Marshal.
func (p *Peer) MarshalBinary() ([]byte, error) {
	return lani.Marshal(p)
}

// UnmarshalBinary implements encoding.BinaryUnmarshaler using lani.Unmarshal.
func (p *Peer) UnmarshalBinary(data []byte) error {
	return lani.Unmarshal(data, p)
}

// WriteTo implements io.WriterTo by writing a lani frame to w using lani.WriteTo.
func (p *Peer) WriteTo(w io.Writer) (int64, error) {
	return lani.WriteTo(w, p)
}

// ReadFrom implements io.ReaderFrom by reading a lani frame from r using lani.ReadFrom.
func (p *Peer) ReadFrom(r io.Reader) (int64, error) {
	return lani.ReadFrom(r, p)
}
