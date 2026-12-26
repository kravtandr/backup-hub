package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/kravtandr/backup-hub/internal/model"
)

func roots(path string) (*x509.CertPool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(b) {
		return nil, errors.New("invalid ca file")
	}
	return pool, nil
}
func (t TLS) Server() (*tls.Config, error) {
	if err := privateFile(t.KeyFile, 1<<20); err != nil {
		return nil, err
	}
	ca, err := roots(t.CAFile)
	if err != nil {
		return nil, err
	}
	pair, err := tls.LoadX509KeyPair(t.CertFile, t.KeyFile)
	if err != nil {
		return nil, err
	}
	// User API calls use scoped tokens. The worker route additionally requires
	// the peer certificate to match the worker's pinned fingerprint.
	return &tls.Config{MinVersion: tls.VersionTLS13, ClientCAs: ca, ClientAuth: tls.VerifyClientCertIfGiven, Certificates: []tls.Certificate{pair}}, nil
}
func (t TLS) HTTPClient() (*http.Client, error) {
	pool, err := roots(t.CAFile)
	if err != nil {
		return nil, err
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: pool}
	if t.CertFile != "" || t.KeyFile != "" {
		if err := privateFile(t.KeyFile, 1<<20); err != nil {
			return nil, err
		}
		pair, err := tls.LoadX509KeyPair(t.CertFile, t.KeyFile)
		if err != nil {
			return nil, err
		}
		cfg.Certificates = []tls.Certificate{pair}
	}
	return &http.Client{Timeout: 12 * time.Second, Transport: &http.Transport{TLSClientConfig: cfg, IdleConnTimeout: 60 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func serial() (*big.Int, error) { return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 126)) }
func writeNew(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Close())
}
func WriteJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeNew(path, append(data, '\n'))
}
func writeKey(dir string, key *ecdsa.PrivateKey) error {
	b, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	return writeNew(filepath.Join(dir, "identity.key"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b}))
}
func writeCert(path string, b []byte) error {
	return writeNew(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: b}))
}

func newCA(dir string) (authority, error) {
	// Browsers and Go workers must both be able to negotiate the same TLS
	// endpoint. Use a browser-compatible signature scheme for the whole chain.
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return authority{}, err
	}
	now := time.Now()
	sn, err := serial()
	if err != nil {
		return authority{}, err
	}
	ca := &x509.Certificate{SerialNumber: sn, Subject: pkix.Name{CommonName: "Backup Hub local CA"}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(10, 0, 0), IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, priv.Public(), priv)
	if err != nil {
		return authority{}, err
	}
	ca, err = x509.ParseCertificate(der)
	if err != nil {
		return authority{}, err
	}
	if err = writeCert(filepath.Join(dir, "ca.pem"), der); err != nil {
		return authority{}, err
	}
	return authority{ca, priv}, writeKey(dir, priv)
}
func (a authority) issue(dir, id string, hosts ...string) (string, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", err
	}
	now := time.Now()
	sn, err := serial()
	if err != nil {
		return "", err
	}
	cert := &x509.Certificate{SerialNumber: sn, Subject: pkix.Name{CommonName: id}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(1, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	for _, host := range hosts {
		cert.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		if ip := net.ParseIP(host); ip != nil {
			cert.IPAddresses = append(cert.IPAddresses, ip)
		} else {
			cert.DNSNames = append(cert.DNSNames, host)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, a.cert, key.Public(), a.key)
	if err != nil {
		return "", err
	}
	if err = writeCert(filepath.Join(dir, "ca.pem"), a.cert.Raw); err != nil {
		return "", err
	}
	if err = writeCert(filepath.Join(dir, "identity.pem"), der); err != nil {
		return "", err
	}
	return Hash(der), writeKey(dir, key)
}

func loadCA(root string) (authority, error) {
	if err := privateFile(filepath.Join(root, "identity.key"), 1<<20); err != nil {
		return authority{}, err
	}
	caData, err := os.ReadFile(filepath.Join(root, "ca.pem"))
	if err != nil {
		return authority{}, err
	}
	keyData, err := os.ReadFile(filepath.Join(root, "identity.key"))
	if err != nil {
		return authority{}, err
	}
	caBlock, _ := pem.Decode(caData)
	keyBlock, _ := pem.Decode(keyData)
	if caBlock == nil || keyBlock == nil {
		return authority{}, errors.New("invalid issuing key or CA")
	}
	cert, err := x509.ParseCertificate(caBlock.Bytes)
	if err != nil {
		return authority{}, err
	}
	key, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
	if err != nil {
		return authority{}, err
	}
	pk, ok := key.(*ecdsa.PrivateKey)
	if !ok || !cert.IsCA || !pk.PublicKey.Equal(cert.PublicKey) {
		return authority{}, errors.New("invalid CA pair")
	}
	return authority{cert, pk}, nil
}

func tlsPaths() TLS { return TLS{CAFile: "ca.pem", CertFile: "identity.pem", KeyFile: "identity.key"} }

func Register(caDir, out, project, worker, endpoint string) (Registration, error) {
	if !model.Name(project) || !model.Name(worker) || !validURL(endpoint) {
		return Registration{}, errors.New("invalid worker enrollment")
	}
	ca, err := loadCA(caDir)
	if err != nil {
		return Registration{}, err
	}
	return ca.register(out, project, worker, endpoint)
}

func (ca authority) register(out, project, worker, endpoint string) (Registration, error) {
	if err := os.Mkdir(out, 0700); err != nil {
		return Registration{}, err
	}
	if err := writeNew(filepath.Join(out, ".gitignore"), []byte("*\n")); err != nil {
		return Registration{}, err
	}
	fp, err := ca.issue(out, worker)
	if err != nil {
		return Registration{}, err
	}
	workerFile := Worker{ID: worker, Project: project, URL: endpoint, TLS: tlsPaths(), DB: "worker.db", PollSeconds: 10, TimeoutSeconds: 3600, Sources: []Source{}, Repositories: []Repository{}, Targets: []Destination{}, Rules: []Rule{}}
	return Registration{ID: worker, Project: project, Fingerprint: fp}, WriteJSON(filepath.Join(out, "worker.json"), workerFile)
}

func Init(root, host string, port int, project, worker string) error {
	return initFiles(root, host, port, project, worker, false)
}

// InitService keeps the operator on loopback. Only the worker uses service DNS.
func InitService(root string, localPort int, project, worker string) error {
	return initFiles(root, "127.0.0.1", localPort, project, worker, true)
}

func initFiles(root, host string, port int, project, worker string, service bool) error {
	if host == "" || !model.Name(project) || !model.Name(worker) || worker == "owner" || worker == "agent" || port < 1 || port > 65535 {
		return errors.New("invalid bootstrap parameters")
	}
	endpoint := "https://" + net.JoinHostPort(host, strconv.Itoa(port))
	if !validURL(endpoint) {
		return errors.New("invalid server name")
	}
	if err := os.Mkdir(root, 0700); err != nil {
		return err
	}
	if err := writeNew(filepath.Join(root, ".gitignore"), []byte("*\n")); err != nil {
		return err
	}
	dir := func(name string) string { return filepath.Join(root, name) }
	for _, d := range []string{"authority", "hub", "hub/projects", "agent", "owner"} {
		if err := os.Mkdir(dir(d), 0700); err != nil {
			return err
		}
	}
	ca, err := newCA(dir("authority"))
	if err != nil {
		return err
	}
	hosts := []string{host}
	workerURL := endpoint
	h := Hub{Listen: net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), DB: "hub.db", ProjectsDir: "projects", TLS: tlsPaths(), OfflineAfterSeconds: 120, Telegram: []Telegram{}}
	if service {
		hosts = append(hosts, "backup-hub")
		workerURL = "https://backup-hub:8443"
		h.Listen = "0.0.0.0:8443"
		h.DB = "/state/hub.db"
	}
	if _, err = ca.issue(dir("hub"), "hub", hosts...); err != nil {
		return err
	}
	reg, err := ca.register(dir("worker"), project, worker, workerURL)
	if err != nil {
		return err
	}
	h.Workers = []Registration{reg}
	for _, role := range []string{"owner", "agent"} {
		hash, err := issueClient(dir(role), endpoint, ca)
		if err != nil {
			return err
		}
		h.Actors = append(h.Actors, Actor{Role: role, Project: project, ID: role, TokenHash: hash})
	}
	return WriteJSON(filepath.Join(dir("hub"), "hub.json"), h)
}

func issueClient(dir, endpoint string, ca authority) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)
	if err := writeCert(filepath.Join(dir, "ca.pem"), ca.cert.Raw); err != nil {
		return "", err
	}
	if err := writeNew(filepath.Join(dir, "token"), []byte(token+"\n")); err != nil {
		return "", err
	}
	return Hash([]byte(token)), WriteJSON(filepath.Join(dir, "client.json"), Client{URL: endpoint, TokenFile: "token", CAFile: "ca.pem"})
}

// Identity validates the local key, certificate usage and configured trust
// roots, including intermediate expiry. It cannot establish a remote pin.
func (t TLS) Identity(workerID string) (time.Time, error) {
	cfg, err := t.Server()
	if err != nil {
		return time.Time{}, err
	}
	pair := cfg.Certificates[0]
	leaf := pair.Leaf
	if leaf == nil {
		return time.Time{}, errors.New("missing TLS certificate")
	}
	usage := x509.ExtKeyUsageServerAuth
	if workerID != "" {
		if leaf.Subject.CommonName != workerID {
			return time.Time{}, errors.New("invalid worker identity")
		}
		usage = x509.ExtKeyUsageClientAuth
	}
	pool := x509.NewCertPool()
	for _, raw := range pair.Certificate[1:] {
		if cert, e := x509.ParseCertificate(raw); e == nil {
			pool.AddCert(cert)
		}
	}
	chains, err := leaf.Verify(x509.VerifyOptions{Roots: cfg.ClientCAs, Intermediates: pool, KeyUsages: []x509.ExtKeyUsage{usage}})
	if err != nil {
		return time.Time{}, err
	}
	at := leaf.NotAfter
	for _, cert := range chains[0] {
		if cert.NotAfter.Before(at) {
			at = cert.NotAfter
		}
	}
	return at, nil
}
