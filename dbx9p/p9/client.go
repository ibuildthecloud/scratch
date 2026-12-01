package p9

import (
	"encoding/binary"
	"fmt"
	"io"
)

// TBytes encodes a T-message, the client's side of Bytes.
func (f *Fcall) TBytes() []byte {
	p := make([]byte, 4, 64+len(f.Data))
	p = pu16(pu8(p, f.Type), f.Tag)
	switch f.Type {
	case Tversion:
		p = pstr(pu32(p, f.Msize), f.Version)
	case Tauth:
		p = pstr(pstr(pu32(p, f.Afid), f.Uname), f.Aname)
	case Tattach:
		p = pstr(pstr(pu32(pu32(p, f.Fid), f.Afid), f.Uname), f.Aname)
	case Tflush:
		p = pu16(p, f.Oldtag)
	case Twalk:
		p = pu16(pu32(pu32(p, f.Fid), f.Newfid), uint16(len(f.Wname)))
		for _, w := range f.Wname {
			p = pstr(p, w)
		}
	case Topen:
		p = pu8(pu32(p, f.Fid), f.Mode)
	case Tcreate:
		p = pu8(pu32(pstr(pu32(p, f.Fid), f.Name), f.Perm), f.Mode)
	case Twstat:
		p = append(pu16(pu32(p, f.Fid), uint16(len(f.Stat))), f.Stat...)
	case Tread:
		p = pu32(pu64(pu32(p, f.Fid), f.Offset), f.Count)
	case Twrite:
		p = append(pu32(pu64(pu32(p, f.Fid), f.Offset), uint32(len(f.Data))), f.Data...)
	case Tclunk, Tremove, Tstat:
		p = pu32(p, f.Fid)
	}
	binary.LittleEndian.PutUint32(p, uint32(len(p)))
	return p
}

// ReadRcall reads one R-message.
func ReadRcall(r io.Reader) (*Fcall, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	size := binary.LittleEndian.Uint32(hdr[:])
	if size < headerSz {
		return nil, fmt.Errorf("9P message of %d bytes", size)
	}
	body := make([]byte, size-4)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	b := &buf{b: body}
	f := &Fcall{Type: b.u8(), Tag: b.u16()}
	switch f.Type {
	case Rversion:
		f.Msize, f.Version = b.u32(), b.str()
	case Rauth, Rattach:
		f.Qid = b.qid()
	case Rerror:
		f.Ename = b.str()
	case Rwalk:
		for range int(b.u16()) {
			f.Wqid = append(f.Wqid, b.qid())
		}
	case Ropen, Rcreate:
		f.Qid, f.Iounit = b.qid(), b.u32()
	case Rread:
		f.Data = b.n(int(b.u32()))
	case Rwrite:
		f.Count = b.u32()
	case Rstat:
		f.Stat = b.n(int(b.u16()))
	}
	return f, b.err
}
