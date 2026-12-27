//go:build ignore

// Regenerate with:
// go run tests/fixtures/generate-go-certs.go > tests/fixtures/go-issued-certs.json
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"time"
)

type Identity struct {
	Cert string `json:"cert"`
	Key  string `json:"key"`
}
type Set struct {
	CA              Identity   `json:"ca"`
	Servers         []Identity `json:"servers"`
	ServersMismatch []Identity `json:"servers_mismatch"`
	ServersEmpty    []Identity `json:"servers_empty"`
	Clients         []Identity `json:"clients"`
}

func makeCert(curve elliptic.Curve, ca *x509.Certificate, caKey *ecdsa.PrivateKey, name string, isCA, isClient bool) (Identity, *x509.Certificate, *ecdsa.PrivateKey) {
	key, err := ecdsa.GenerateKey(curve, rand.Reader)
	if err != nil {
		panic(err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		panic(err)
	}
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: name}, NotBefore: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: time.Date(2034, 1, 1, 0, 0, 0, 0, time.UTC), KeyUsage: x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature, BasicConstraintsValid: isCA, IsCA: isCA}
	if isCA {
		tmpl.KeyUsage |= x509.KeyUsageCertSign
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}
		tmpl.DNSNames = []string{name}
		ca = tmpl
		caKey = key
	} else if isClient {
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	} else {
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		if ip := net.ParseIP(name); ip != nil {
			tmpl.IPAddresses = []net.IP{ip}
		} else {
			tmpl.DNSNames = []string{name}
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		panic(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		panic(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		panic(err)
	}
	return Identity{Cert: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), Key: string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))}, cert, key
}

func main() {
	curves := []elliptic.Curve{elliptic.P256(), elliptic.P384(), elliptic.P521()}
	sets := make([]Set, 0, 3)
	for _, caCurve := range curves {
		ca, caCert, caKey := makeCert(caCurve, nil, nil, "Go Sliver CA", true, false)
		s := Set{CA: ca}
		for _, curve := range curves {
			server, _, _ := makeCert(curve, caCert, caKey, "127.0.0.1", false, false)
			serverMismatch, _, _ := makeCert(curve, caCert, caKey, "0.0.0.0", false, false)
			serverEmpty, _, _ := makeCert(curve, caCert, caKey, "", false, false)
			client, _, _ := makeCert(curve, caCert, caKey, "Go Sliver client", false, true)
			s.Servers = append(s.Servers, server)
			s.ServersMismatch = append(s.ServersMismatch, serverMismatch)
			s.ServersEmpty = append(s.ServersEmpty, serverEmpty)
			s.Clients = append(s.Clients, client)
		}
		sets = append(sets, s)
	}
	if err := json.NewEncoder(os.Stdout).Encode(sets); err != nil {
		panic(err)
	}
}
