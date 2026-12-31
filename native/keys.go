package native

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/big"
	"strings"

	"kaliumterm/i18n"
	"kaliumterm/putty"
	"kaliumterm/storage"
)

func sshPositiveInteger(number *big.Int) []byte {
	data := number.Bytes()
	if len(data) > 0 && data[0]&0x80 != 0 {
		return append([]byte{0}, data...)
	}
	return data
}

func generateKey(algorithm, label string) (storage.KeyEntry, []byte, error) {
	label = strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(label))
	if label == "" {
		return storage.KeyEntry{}, nil, errors.New(i18n.T("enter a key label"))
	}
	result := storage.KeyEntry{ID: storage.NewRecordID(), Label: label, Kind: algorithm}
	var public, private []byte
	switch algorithm {
	case "Ed25519":
		key, secret, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return storage.KeyEntry{}, nil, err
		}
		defer clear(secret)
		public = putty.AppendSSHString(nil, []byte("ssh-ed25519"))
		public = putty.AppendSSHString(public, key)
		private, err = putty.MarshalOpenSSH(public, "ssh-ed25519", [][]byte{key, secret}, label)
		if err != nil {
			return storage.KeyEntry{}, nil, err
		}
		result.Public = "ssh-ed25519 "
	case "RSA":
		key, err := rsa.GenerateKey(rand.Reader, 3072)
		if err != nil {
			return storage.KeyEntry{}, nil, err
		}
		public = putty.AppendSSHString(nil, []byte("ssh-rsa"))
		public = putty.AppendSSHString(public, sshPositiveInteger(big.NewInt(int64(key.E))))
		public = putty.AppendSSHString(public, sshPositiveInteger(key.N))
		der := x509.MarshalPKCS1PrivateKey(key)
		defer clear(der)
		private = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: der})
		result.Public = "ssh-rsa "
	default:
		return storage.KeyEntry{}, nil, errors.New(i18n.T("choose Ed25519 or RSA"))
	}
	result.Public += base64.StdEncoding.EncodeToString(public) + " " + label
	return result, private, nil
}
