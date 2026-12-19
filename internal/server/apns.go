package server

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"
)

const (
	apnsURL   = "https://api.sandbox.push.apple.com/3/device/"
	apnsTopic = "dev.finklea.harnessdeck.companion"
)

var appleID = regexp.MustCompile("^[A-Z0-9]{10}$")

// No paths, parse errors or provider responses leave the provider boundary.
func privateFile(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || fi.Size() > 16384 {
		return nil, errors.New("invalid private file")
	}
	return io.ReadAll(io.LimitReader(f, 16385))
}

func privateJSON(path string, dst any) error {
	data, err := privateFile(path)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("invalid private JSON")
	}
	return nil
}

// Used by one worker only. Reuse the provider token across pushes.
type apnsProvider struct {
	team, keyID string
	key         *ecdsa.PrivateKey
	transport   http.RoundTripper
	jwt         string
	issued      time.Time
}

func loadAPNS(dir string) *apnsProvider {
	var cfg struct {
		Team string `json:"team_id"`
		Key  string `json:"key_id"`
		Path string `json:"key_path"`
	}
	if privateJSON(filepath.Join(dir, "apns.json"), &cfg) != nil || !appleID.MatchString(cfg.Team) || !appleID.MatchString(cfg.Key) || !filepath.IsAbs(cfg.Path) || filepath.Ext(cfg.Path) != ".p8" {
		return nil
	}
	data, err := privateFile(cfg.Path)
	if err != nil {
		return nil
	}
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "PRIVATE KEY" || len(bytes.TrimSpace(rest)) != 0 {
		return nil
	}
	raw, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	key, ok := raw.(*ecdsa.PrivateKey)
	if err != nil || !ok || key.Curve != elliptic.P256() {
		return nil
	}
	protocols := new(http.Protocols)
	protocols.SetHTTP2(true)
	return &apnsProvider{team: cfg.Team, keyID: cfg.Key, key: key, transport: &http.Transport{
		Protocols: protocols, IdleConnTimeout: time.Minute, MaxResponseHeaderBytes: 8192,
	}}
}

func (p *apnsProvider) authorization(now time.Time) string {
	if age := now.Sub(p.issued); p.jwt != "" && age >= 0 && age < 45*time.Minute {
		return p.jwt
	}
	enc := base64.RawURLEncoding.EncodeToString
	header, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": p.keyID})
	claims, _ := json.Marshal(map[string]any{"iss": p.team, "iat": now.Unix()})
	input := enc(header) + "." + enc(claims)
	digest := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, p.key, digest[:])
	if err != nil {
		return ""
	}
	var signature [64]byte
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	p.jwt = "bearer " + input + "." + enc(signature[:])
	p.issued = now
	return p.jwt
}

// send returns true only for permanent device rejection. RoundTrip never follows redirects or consults an environment proxy. Never
// log errors: the request URL itself contains a device token.
func (p *apnsProvider) send(ctx context.Context, token, host, ref string, history *pushHistory, alert bool) (invalidToken bool) {
	auth := p.authorization(time.Now())
	if auth == "" {
		history.skip(alert, "signing")
		return false
	}
	payload, _ := json.Marshal(map[string]any{
		"aps":   map[string]string{"alert": "Harness Deck needs your attention."},
		"hdeck": map[string]string{"host_id": host, "ref": ref},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apnsURL+token, bytes.NewReader(payload))
	if err != nil || ctx.Err() != nil {
		history.skip(alert, "request_not_ready")
		return false
	}
	req.Header.Set("authorization", auth)
	req.Header.Set("apns-topic", apnsTopic)
	req.Header.Set("apns-push-type", "alert")
	req.Header.Set("apns-expiration", "0")
	req.Header.Set("Content-Type", "application/json")
	attempt := history.record(alert, "attempted", 0, 0)
	resp, err := p.transport.RoundTrip(req)
	if err != nil {
		history.record(alert, "transport_unknown", attempt, 0)
		return false
	}
	defer resp.Body.Close()
	outcome := "unexpected_response"
	switch {
	case resp.StatusCode == http.StatusOK:
		outcome = "apple_accepted"
	case resp.StatusCode >= 400 && resp.StatusCode < 600:
		outcome = "apple_rejected"
	}
	history.record(alert, outcome, attempt, resp.StatusCode)
	if resp.StatusCode == http.StatusGone {
		return true
	}
	var failure struct{ Reason string }
	return resp.StatusCode == http.StatusBadRequest && json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&failure) == nil &&
		(failure.Reason == "BadDeviceToken" || failure.Reason == "DeviceTokenNotForTopic")
}
