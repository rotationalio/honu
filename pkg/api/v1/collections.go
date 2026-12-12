package api

import "go.rtnl.ai/honu/pkg/lani"

//go:generate msgp

var (
	_ lani.Encodable = (*CountReply)(nil)
	_ lani.Decodable = (*CountReply)(nil)
)

//===========================================================================
// Count Reply
//===========================================================================

// CountReply is returned by the count of the live objects in a collection.
type CountReply struct {
	Count uint64 `json:"count" msg:"count"`
}

// Size returns the number of bytes that Encode writes for the count reply.
func (c *CountReply) Size() int {
	return lani.SizeUvarint(c.Count)
}

// Encode the count reply as its count.
func (c *CountReply) Encode(e *lani.Encoder) (n int, err error) {
	return e.EncodeUint64(c.Count)
}

// Decode the count reply in the order that Encode writes it.
func (c *CountReply) Decode(d *lani.Decoder) (err error) {
	c.Count, err = d.DecodeUint64()
	return err
}
