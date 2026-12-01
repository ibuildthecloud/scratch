// Package p9 is a 9P2000 file server: the wire format and a connection loop
// that runs each request on its own goroutine, so a read that blocks (an
// event stream) holds up nothing else, and Tflush ends it.
//
// It speaks plain 9P2000, not 9P2000.u or .L, because the clients it is for
// are Plan 9 kernels (h9) as well as Linux's v9fs, and Linux accepts the
// plain dialect when a server answers its version with it.
package p9

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Message types.
const (
	Tversion = 100 + iota
	Rversion
	Tauth
	Rauth
	Tattach
	Rattach
	_ // Terror is not a message
	Rerror
	Tflush
	Rflush
	Twalk
	Rwalk
	Topen
	Ropen
	Tcreate
	Rcreate
	Tread
	Rread
	Twrite
	Rwrite
	Tclunk
	Rclunk
	Tremove
	Rremove
	Tstat
	Rstat
	Twstat
	Rwstat
)

// Qid types and mode bits.
const (
	QTDIR    = 0x80
	QTFILE   = 0x00
	DMDIR    = 0x80000000
	NOTAG    = 0xffff
	NOFID    = 0xffffffff
	OREAD    = 0
	OWRITE   = 1
	ORDWR    = 2
	OEXEC    = 3
	OTRUNC   = 0x10
	maxWalk  = 16
	headerSz = 7
	// IOHDRSZ is what a Tread or Twrite's header takes of msize.
	IOHDRSZ = 24
)

// Qid is a file's identity on the server.
type Qid struct {
	Type    uint8
	Version uint32
	Path    uint64
}

// Dir is a stat entry.
type Dir struct {
	Type   uint16
	Dev    uint32
	Qid    Qid
	Mode   uint32
	Atime  uint32
	Mtime  uint32
	Length uint64
	Name   string
	UID    string
	GID    string
	MUID   string
}

// Fcall is one message, either direction; only the fields its type uses are
// set.
type Fcall struct {
	Type    uint8
	Tag     uint16
	Fid     uint32
	Afid    uint32
	Newfid  uint32
	Msize   uint32
	Version string
	Uname   string
	Aname   string
	Ename   string
	Oldtag  uint16
	Wname   []string
	Wqid    []Qid
	Qid     Qid
	Mode    uint8
	Perm    uint32
	Name    string
	Iounit  uint32
	Offset  uint64
	Count   uint32
	Data    []byte
	Stat    []byte
}

var errShort = errors.New("short 9P message")

type buf struct {
	b   []byte
	err error
}

func (b *buf) n(k int) []byte {
	if b.err != nil || len(b.b) < k {
		b.err = errShort
		return make([]byte, k)
	}
	v := b.b[:k]
	b.b = b.b[k:]
	return v
}
func (b *buf) u8() uint8   { return b.n(1)[0] }
func (b *buf) u16() uint16 { return binary.LittleEndian.Uint16(b.n(2)) }
func (b *buf) u32() uint32 { return binary.LittleEndian.Uint32(b.n(4)) }
func (b *buf) u64() uint64 { return binary.LittleEndian.Uint64(b.n(8)) }
func (b *buf) str() string { return string(b.n(int(b.u16()))) }
func (b *buf) qid() Qid    { return Qid{b.u8(), b.u32(), b.u64()} }

func pu8(p []byte, v uint8) []byte   { return append(p, v) }
func pu16(p []byte, v uint16) []byte { return binary.LittleEndian.AppendUint16(p, v) }
func pu32(p []byte, v uint32) []byte { return binary.LittleEndian.AppendUint32(p, v) }
func pu64(p []byte, v uint64) []byte { return binary.LittleEndian.AppendUint64(p, v) }
func pstr(p []byte, s string) []byte { return append(pu16(p, uint16(len(s))), s...) }
func pqid(p []byte, q Qid) []byte    { return pu64(pu32(pu8(p, q.Type), q.Version), q.Path) }

// ReadFcall reads one T-message.
func ReadFcall(r io.Reader, msize uint32) (*Fcall, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	size := binary.LittleEndian.Uint32(hdr[:])
	if size < headerSz || size > msize {
		return nil, fmt.Errorf("9P message of %d bytes", size)
	}
	body := make([]byte, size-4)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	b := &buf{b: body}
	f := &Fcall{Type: b.u8(), Tag: b.u16()}
	switch f.Type {
	case Tversion:
		f.Msize, f.Version = b.u32(), b.str()
	case Tauth:
		f.Afid, f.Uname, f.Aname = b.u32(), b.str(), b.str()
	case Tattach:
		f.Fid, f.Afid, f.Uname, f.Aname = b.u32(), b.u32(), b.str(), b.str()
	case Tflush:
		f.Oldtag = b.u16()
	case Twalk:
		f.Fid, f.Newfid = b.u32(), b.u32()
		n := int(b.u16())
		if n > maxWalk {
			return nil, fmt.Errorf("walk of %d names", n)
		}
		for range n {
			f.Wname = append(f.Wname, b.str())
		}
	case Topen:
		f.Fid, f.Mode = b.u32(), b.u8()
	case Tcreate:
		f.Fid, f.Name, f.Perm, f.Mode = b.u32(), b.str(), b.u32(), b.u8()
	case Tread:
		f.Fid, f.Offset, f.Count = b.u32(), b.u64(), b.u32()
	case Twrite:
		f.Fid, f.Offset, f.Count = b.u32(), b.u64(), b.u32()
		f.Data = b.n(int(f.Count))
	case Tclunk, Tremove, Tstat:
		f.Fid = b.u32()
	case Twstat:
		f.Fid = b.u32()
		f.Stat = b.n(int(b.u16()))
	default:
		return nil, fmt.Errorf("unknown 9P message type %d", f.Type)
	}
	if b.err != nil {
		return nil, b.err
	}
	return f, nil
}

// Bytes encodes an R-message.
func (f *Fcall) Bytes() []byte {
	p := make([]byte, 4, 64+len(f.Data)+len(f.Stat))
	p = pu16(pu8(p, f.Type), f.Tag)
	switch f.Type {
	case Rversion:
		p = pstr(pu32(p, f.Msize), f.Version)
	case Rauth, Rattach:
		p = pqid(p, f.Qid)
	case Rerror:
		p = pstr(p, f.Ename)
	case Rwalk:
		p = pu16(p, uint16(len(f.Wqid)))
		for _, q := range f.Wqid {
			p = pqid(p, q)
		}
	case Ropen, Rcreate:
		p = pu32(pqid(p, f.Qid), f.Iounit)
	case Rread:
		p = append(pu32(p, uint32(len(f.Data))), f.Data...)
	case Rwrite:
		p = pu32(p, f.Count)
	case Rstat:
		p = append(pu16(p, uint16(len(f.Stat))), f.Stat...)
	}
	binary.LittleEndian.PutUint32(p, uint32(len(p)))
	return p
}

// UnmarshalDir decodes a stat entry, as Bytes encodes it.
func UnmarshalDir(p []byte) (Dir, error) {
	b := &buf{b: p}
	var d Dir
	b.u16() // size
	d.Type, d.Dev = b.u16(), b.u32()
	d.Qid = b.qid()
	d.Mode, d.Atime, d.Mtime = b.u32(), b.u32(), b.u32()
	d.Length = b.u64()
	d.Name, d.UID, d.GID, d.MUID = b.str(), b.str(), b.str(), b.str()
	return d, b.err
}

// Bytes encodes a stat entry, its own size first.
func (d *Dir) Bytes() []byte {
	p := make([]byte, 2, 64+len(d.Name)+len(d.UID)+len(d.GID)+len(d.MUID))
	p = pu32(pu16(p, d.Type), d.Dev)
	p = pqid(p, d.Qid)
	p = pu32(pu32(pu32(p, d.Mode), d.Atime), d.Mtime)
	p = pu64(p, d.Length)
	p = pstr(pstr(pstr(pstr(p, d.Name), d.UID), d.GID), d.MUID)
	binary.LittleEndian.PutUint16(p, uint16(len(p)-2))
	return p
}
