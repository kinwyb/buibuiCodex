package adminapi

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const (
	HeaderTimestamp = "X-Buibui-Timestamp"
	HeaderNonce     = "X-Buibui-Nonce"
	HeaderProof     = "X-Buibui-Proof"

	authVersion      = 1
	authMaxSkew      = 60 * time.Second
	authReplayWindow = 120 * time.Second
)

var (
	ErrAuthFailed   = errors.New("admin authentication failed")
	ErrAuthReplayed = errors.New("admin authentication nonce replayed")
)

type authClaim struct {
	Version    int    `json:"v"`
	Timestamp  int64  `json:"timestamp"`
	Nonce      string `json:"nonce"`
	Method     string `json:"method"`
	Path       string `json:"path"`
	Query      string `json:"query"`
	BodySHA256 string `json:"bodySha256"`
}

type Authenticator struct {
	key    []byte
	now    func() time.Time
	mu     sync.Mutex
	nonces map[string]time.Time
}

func NewAuthenticator(key []byte) (*Authenticator, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("admin auth key length is %d, expected 32", len(key))
	}
	return &Authenticator{
		key:    key,
		now:    time.Now,
		nonces: make(map[string]time.Time),
	}, nil
}

func (a *Authenticator) Authenticate(r *http.Request) error {
	now := a.now().UTC()
	timestampText := r.Header.Get(HeaderTimestamp)
	nonceText := r.Header.Get(HeaderNonce)
	proofText := r.Header.Get(HeaderProof)
	if timestampText == "" || nonceText == "" || proofText == "" {
		return ErrAuthFailed
	}
	timestamp, err := strconv.ParseInt(timestampText, 10, 64)
	if err != nil {
		return ErrAuthFailed
	}
	requestTime := time.Unix(timestamp, 0).UTC()
	if requestTime.Before(now.Add(-authMaxSkew)) || requestTime.After(now.Add(authMaxSkew)) {
		return ErrAuthFailed
	}
	nonce, err := base64.StdEncoding.DecodeString(nonceText)
	if err != nil {
		return ErrAuthFailed
	}
	proof, err := base64.StdEncoding.DecodeString(proofText)
	if err != nil {
		return ErrAuthFailed
	}
	body, err := readRequestBody(r)
	if err != nil {
		return ErrAuthFailed
	}
	claim, err := a.openClaim(nonce, proof)
	if err != nil {
		return ErrAuthFailed
	}
	bodySum := sha256.Sum256(body)
	if claim.Version != authVersion ||
		claim.Timestamp != timestamp ||
		claim.Nonce != nonceText ||
		claim.Method != r.Method ||
		claim.Path != r.URL.Path ||
		claim.Query != r.URL.RawQuery ||
		claim.BodySHA256 != hex.EncodeToString(bodySum[:]) {
		return ErrAuthFailed
	}
	if err := a.useNonce(nonceText, now); err != nil {
		return err
	}
	return nil
}

func (a *Authenticator) openClaim(nonce, proof []byte) (*authClaim, error) {
	block, err := aes.NewCipher(a.key)
	if err != nil {
		return nil, err
	}
	var gcm cipher.AEAD
	switch len(nonce) {
	case 12:
		gcm, err = cipher.NewGCM(block)
	case 16:
		gcm, err = cipher.NewGCMWithNonceSize(block, 16)
	default:
		return nil, fmt.Errorf("unsupported nonce length %d", len(nonce))
	}
	if err != nil {
		return nil, err
	}
	plaintext, err := gcm.Open(nil, nonce, proof, nil)
	if err != nil {
		return nil, err
	}
	var claim authClaim
	if err := json.Unmarshal(plaintext, &claim); err != nil {
		return nil, err
	}
	return &claim, nil
}

func (a *Authenticator) useNonce(nonce string, now time.Time) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	for value, expiresAt := range a.nonces {
		if !expiresAt.After(now) {
			delete(a.nonces, value)
		}
	}
	if _, exists := a.nonces[nonce]; exists {
		return ErrAuthReplayed
	}
	a.nonces[nonce] = now.Add(authReplayWindow)
	return nil
}

func readRequestBody(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body, nil
}
