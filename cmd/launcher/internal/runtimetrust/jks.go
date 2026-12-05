package runtimetrust

import (
	"crypto/sha1"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
)

// JKS writes every CERTIFICATE block of a PEM bundle as one trusted-certificate
// entry of a Java KeyStore with an empty password. Hand-rolled because the
// image carries no JDK and the format is a few fixed fields. Blocks are copied
// unparsed: a root Go rejects must not cost the JVM every other root.
func JKS(bundle []byte) ([]byte, error) {
	var ders [][]byte
	for rest := bundle; ; {
		var blk *pem.Block
		blk, rest = pem.Decode(rest)
		if blk == nil {
			break
		}
		if blk.Type != "CERTIFICATE" {
			continue
		}
		ders = append(ders, blk.Bytes)
	}
	if len(ders) == 0 {
		return nil, errors.New("the trust bundle holds no CERTIFICATE block")
	}

	buf := binary.BigEndian.AppendUint32(nil, 0xFEEDFEED)
	buf = binary.BigEndian.AppendUint32(buf, 2)
	buf = binary.BigEndian.AppendUint32(buf, uint32(len(ders)))
	appendUTF := func(s string) {
		buf = binary.BigEndian.AppendUint16(buf, uint16(len(s)))
		buf = append(buf, s...)
	}
	for i, der := range ders {
		buf = binary.BigEndian.AppendUint32(buf, 2) // trusted certificate entry
		appendUTF(fmt.Sprintf("cert-%04d", i+1))
		buf = binary.BigEndian.AppendUint64(buf, 0) // creation time, zero to keep the output deterministic
		appendUTF("X.509")
		buf = binary.BigEndian.AppendUint32(buf, uint32(len(der)))
		buf = append(buf, der...)
	}
	// The password is empty, so the digest covers only the fixed salt.
	sum := sha1.Sum(append([]byte("Mighty Aphrodite"), buf...))
	return append(buf, sum[:]...), nil
}
