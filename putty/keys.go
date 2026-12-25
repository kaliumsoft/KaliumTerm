package putty

import (
	"bytes"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
)

type Key struct {
	algorithm string
	Public    string
	private   []byte
	locked    bool
}

var errInvalidPuttyKey = errors.New("invalid or unrecognized PuTTY key")

func DecodeKey(raw []byte) (Key, error) {
	if block, _ := pem.Decode(raw); block != nil && block.Type == "OPENSSH PRIVATE KEY" {
		return DecodeExistingOpenSSHKey(raw, block.Bytes)
	}
	text := strings.ReplaceAll(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) < 8 {
		return Key{}, errInvalidPuttyKey
	}
	format, algorithm, _ := strings.Cut(lines[0], ": ")
	encryption, encOK := strings.CutPrefix(lines[1], "Encryption: ")
	comment, commentOK := strings.CutPrefix(lines[2], "Comment: ")
	if (format != "PuTTY-User-Key-File-2" && format != "PuTTY-User-Key-File-3") ||
		!encOK || (encryption != "none" && encryption != "aes256-cbc") || !commentOK {
		return Key{}, errInvalidPuttyKey
	}
	public, lines := readPuttyBlob(lines[3:], "Public-Lines: ")
	if len(public) == 0 || len(lines) == 0 {
		return Key{}, errInvalidPuttyKey
	}
	wantAlgorithm, publicParts, ok := ReadSSHString(public)
	if !ok || string(wantAlgorithm) != algorithm || strings.ContainsAny(algorithm, " \t\x00") {
		return Key{}, errInvalidPuttyKey
	}
	key := Key{algorithm: algorithm, Public: algorithm + " " + base64.StdEncoding.EncodeToString(public)}
	if encryption != "none" && format == "PuTTY-User-Key-File-3" {
		for _, prefix := range []string{"Key-Derivation: ", "Argon2-Memory: ", "Argon2-Passes: ", "Argon2-Parallelism: ", "Argon2-Salt: "} {
			if len(lines) == 0 || !strings.HasPrefix(lines[0], prefix) {
				return Key{}, errInvalidPuttyKey
			}
			lines = lines[1:]
		}
	}
	private, lines := readPuttyBlob(lines, "Private-Lines: ")
	if len(private) == 0 || len(lines) != 1 {
		return Key{}, errInvalidPuttyKey
	}
	macText, ok := strings.CutPrefix(lines[0], "Private-MAC: ")
	mac, hexErr := hex.DecodeString(macText)
	macSize := sha256.Size
	if format == "PuTTY-User-Key-File-2" {
		macSize = sha1.Size
	}
	if !ok || hexErr != nil || len(mac) != macSize {
		return Key{}, errInvalidPuttyKey
	}
	if encryption != "none" {
		// OpenSSH cannot read a .ppk file, and KaliumTerm does not decrypt one.
		return Key{}, errors.New("the PuTTY key has a passphrase: export it from PuTTYgen in OpenSSH format")
	}
	if !validPuttyMAC(format, mac, []byte(algorithm), []byte(encryption), []byte(comment), public, private) {
		return Key{}, errors.New("PuTTY key integrity check failed")
	}
	privateParts, err := puttyPrivateParts(algorithm, publicParts, private)
	if err != nil {
		return Key{}, err
	}
	key.private, err = MarshalOpenSSH(public, algorithm, privateParts, comment)
	return key, err
}

func DecodeExistingOpenSSHKey(raw, decoded []byte) (Key, error) {
	header, ok := bytes.CutPrefix(decoded, []byte("openssh-key-v1\x00"))
	if !ok {
		return Key{}, errInvalidPuttyKey
	}
	cipherName, header, ok := ReadSSHString(header)
	if !ok {
		return Key{}, errInvalidPuttyKey
	}
	_, header, ok = ReadSSHString(header)
	if !ok {
		return Key{}, errInvalidPuttyKey
	}
	_, header, ok = ReadSSHString(header)
	if !ok || len(header) < 4 || binary.BigEndian.Uint32(header) != 1 {
		return Key{}, errInvalidPuttyKey
	}
	public, header, ok := ReadSSHString(header[4:])
	if !ok {
		return Key{}, errInvalidPuttyKey
	}
	algorithm, _, ok := ReadSSHString(public)
	if !ok || len(algorithm) == 0 || strings.ContainsAny(string(algorithm), " \t\x00") {
		return Key{}, errInvalidPuttyKey
	}
	private, tail, ok := ReadSSHString(header)
	if !ok || len(private) == 0 || len(tail) != 0 {
		return Key{}, errInvalidPuttyKey
	}
	return Key{
		algorithm: string(algorithm), Public: string(algorithm) + " " + base64.StdEncoding.EncodeToString(public),
		private: raw, locked: string(cipherName) != "none",
	}, nil
}

func readPuttyBlob(lines []string, prefix string) ([]byte, []string) {
	if len(lines) == 0 {
		return nil, nil
	}
	countText, ok := strings.CutPrefix(lines[0], prefix)
	count, err := strconv.Atoi(countText)
	if !ok || err != nil || count <= 0 || count >= len(lines) {
		return nil, nil
	}
	blob, err := base64.StdEncoding.DecodeString(strings.Join(lines[1:count+1], ""))
	if err != nil {
		return nil, nil
	}
	return blob, lines[count+1:]
}

func validPuttyMAC(format string, expected []byte, fields ...[]byte) bool {
	mac := hmac.New(sha256.New, nil)
	if format == "PuTTY-User-Key-File-2" {
		key := sha1.Sum([]byte("putty-private-key-file-mac-key"))
		mac = hmac.New(sha1.New, key[:])
	}
	for _, field := range fields {
		_, _ = mac.Write(AppendSSHString(nil, field))
	}
	return hmac.Equal(expected, mac.Sum(nil))
}

func AppendSSHString(dst, field []byte) []byte {
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(field)))
	return append(dst, field...)
}

func ReadSSHString(blob []byte) (field, rest []byte, ok bool) {
	if len(blob) < 4 {
		return nil, nil, false
	}
	length := binary.BigEndian.Uint32(blob)
	if uint64(length) > uint64(len(blob)-4) {
		return nil, nil, false
	}
	return blob[4 : 4+length], blob[4+length:], true
}

func readPuttyParts(blob []byte, count int) ([][]byte, bool) {
	fields := make([][]byte, 0, count)
	for i := 0; i < count; i++ {
		field, remaining, ok := ReadSSHString(blob)
		if !ok || len(field) == 0 || len(field) > 1025 {
			return nil, false
		}
		fields = append(fields, field)
		blob = remaining
	}
	return fields, len(blob) == 0
}

func positivePuttyInteger(raw []byte) *big.Int {
	if len(raw) == 0 || raw[0]&0x80 != 0 {
		return new(big.Int)
	}
	return new(big.Int).SetBytes(raw)
}

func puttyPrivateParts(algorithm string, public, private []byte) ([][]byte, error) {
	switch algorithm {
	case "ssh-rsa":
		pub, pubOK := readPuttyParts(public, 2)
		priv, privOK := readPuttyParts(private, 4)
		if pubOK && privOK {
			exponent, modulus := positivePuttyInteger(pub[0]), positivePuttyInteger(pub[1])
			d, p, q := positivePuttyInteger(priv[0]), positivePuttyInteger(priv[1]), positivePuttyInteger(priv[2])
			if exponent.BitLen() <= 31 && exponent.Sign() > 0 && p.Sign() > 0 && q.Sign() > 0 && d.Sign() > 0 {
				key := rsa.PrivateKey{
					PublicKey: rsa.PublicKey{E: int(exponent.Int64()), N: modulus},
					D:         d, Primes: []*big.Int{p, q},
				}
				inverse := new(big.Int).ModInverse(q, p)
				if key.Validate() == nil && inverse != nil && inverse.Cmp(positivePuttyInteger(priv[3])) == 0 {
					return [][]byte{pub[1], pub[0], priv[0], priv[3], priv[1], priv[2]}, nil
				}
			}
		}
	case "ssh-dss":
		pub, pubOK := readPuttyParts(public, 4)
		priv, privOK := readPuttyParts(private, 1)
		if pubOK && privOK {
			p, q := positivePuttyInteger(pub[0]), positivePuttyInteger(pub[1])
			g, y, x := positivePuttyInteger(pub[2]), positivePuttyInteger(pub[3]), positivePuttyInteger(priv[0])
			if p.BitLen() == 1024 && q.BitLen() == 160 && g.Sign() > 0 && g.Cmp(p) < 0 &&
				x.Sign() > 0 && x.Cmp(q) < 0 && new(big.Int).Exp(g, x, p).Cmp(y) == 0 {
				return append(pub, priv[0]), nil
			}
		}
	case "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521":
		pub, pubOK := readPuttyParts(public, 2)
		priv, privOK := readPuttyParts(private, 1)
		if pubOK && privOK && algorithm == "ecdsa-sha2-"+string(pub[0]) {
			curve := map[string]elliptic.Curve{
				"nistp256": elliptic.P256(), "nistp384": elliptic.P384(), "nistp521": elliptic.P521(),
			}[string(pub[0])]
			scalar := positivePuttyInteger(priv[0])
			if scalar.Sign() > 0 && scalar.Cmp(curve.Params().N) < 0 {
				x, y := curve.ScalarBaseMult(scalar.Bytes())
				if bytes.Equal(pub[1], elliptic.Marshal(curve, x, y)) {
					return append(pub, priv[0]), nil
				}
			}
		}
	case "ssh-ed25519":
		pub, pubOK := readPuttyParts(public, 1)
		priv, privOK := readPuttyParts(private, 1)
		if pubOK && privOK && len(pub[0]) == ed25519.PublicKeySize && len(priv[0]) == ed25519.SeedSize {
			// PuTTY uses a fixed-width, little-endian seed string.
			key := ed25519.NewKeyFromSeed(priv[0])
			if bytes.Equal(pub[0], key[ed25519.SeedSize:]) {
				return [][]byte{pub[0], key}, nil
			}
		}
	default:
		return nil, fmt.Errorf("PuTTY key algorithm %q cannot be converted to OpenSSH", algorithm)
	}
	return nil, errInvalidPuttyKey
}

func MarshalOpenSSH(public []byte, algorithm string, privateParts [][]byte, comment string) ([]byte, error) {
	var check [4]byte
	if _, err := rand.Read(check[:]); err != nil {
		return nil, err
	}
	private := append(append([]byte{}, check[:]...), check[:]...)
	private = AppendSSHString(private, []byte(algorithm))
	for _, part := range privateParts {
		private = AppendSSHString(private, part)
	}
	private = AppendSSHString(private, []byte(comment))
	for pad := byte(1); len(private)%8 != 0; pad++ {
		private = append(private, pad)
	}
	outer := []byte("openssh-key-v1\x00")
	outer = AppendSSHString(outer, []byte("none"))
	outer = AppendSSHString(outer, []byte("none"))
	outer = AppendSSHString(outer, nil)
	outer = binary.BigEndian.AppendUint32(outer, 1)
	outer = AppendSSHString(outer, public)
	outer = AppendSSHString(outer, private)
	return pem.EncodeToMemory(&pem.Block{Type: "OPENSSH PRIVATE KEY", Bytes: outer}), nil
}
