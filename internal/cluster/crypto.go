package cluster

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"golang.org/x/crypto/hkdf"
)

// The member-to-member link is authenticated and encrypted with the deployment's
// static cluster secret, in the spirit of the old IRC server links: a link that
// proves who it is with a shared key and carries its traffic encrypted. No
// certificates, no account system - one secret the cluster shares, set once in
// the config of every member.
//
// The secret never travels: requests carry an HMAC of the envelope (who sent it,
// when, and the ciphertext) and the event itself inside an AES-256-GCM seal whose
// key is derived from the secret with HKDF-SHA256. A member without the secret
// cannot forge a notification and cannot read one.

// clusterInfo is the HKDF info label for the event encryption key.
var clusterInfo = []byte("linchange-cluster-events-v1")

// notifyDrift is how far a member's clock may differ before its notification is
// refused as a replay.
const notifyDrift = 5 * time.Minute

// sealedEnvelope is what members exchange: the event inside a seal, signed.
type sealedEnvelope struct {
	Instance string `json:"instance"`
	Time     int64  `json:"time"`
	IV       string `json:"iv"`
	Data     string `json:"data"`
	Sig      string `json:"sig"`
}

// deriveKey stretches the cluster secret into the event encryption key.
func deriveKey(secret string) ([]byte, error) {
	r := hkdf.New(sha256.New, []byte(secret), nil, clusterInfo)
	key := make([]byte, 32)
	if _, err := io.ReadFull(r, key); err != nil {
		return nil, fmt.Errorf("cluster: deriving the link key: %w", err)
	}
	return key, nil
}

// sealEvent encrypts one event for the link and signs the envelope.
func sealEvent(secret string, ev Event) ([]byte, error) {
	key, err := deriveKey(secret)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("cluster: cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("cluster: gcm: %w", err)
	}
	plain, err := json.Marshal(ev)
	if err != nil {
		return nil, fmt.Errorf("cluster: encoding the event: %w", err)
	}
	iv := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(iv); err != nil {
		return nil, fmt.Errorf("cluster: sealing the event: %w", err)
	}
	env := sealedEnvelope{
		Instance: ev.Instance,
		Time:     time.Now().Unix(),
		IV:       base64.StdEncoding.EncodeToString(iv),
		Data:     base64.StdEncoding.EncodeToString(gcm.Seal(nil, iv, plain, nil)),
	}
	env.Sig = signEnvelope(secret, env)
	return json.Marshal(env)
}

// openEvent verifies and decrypts one member notification.
func openEvent(secret string, body []byte) (Event, error) {
	var env sealedEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return Event{}, fmt.Errorf("cluster: the notification could not be parsed: %w", err)
	}
	if env.Instance == "" || env.Data == "" || env.IV == "" {
		return Event{}, errors.New("cluster: the notification is incomplete")
	}
	drift := time.Since(time.Unix(env.Time, 0))
	if drift > notifyDrift || drift < -notifyDrift {
		return Event{}, errors.New("cluster: the notification is outside the replay window")
	}
	want := signEnvelope(secret, env)
	if subtle.ConstantTimeCompare([]byte(want), []byte(env.Sig)) != 1 {
		return Event{}, errors.New("cluster: the notification signature does not match")
	}
	key, err := deriveKey(secret)
	if err != nil {
		return Event{}, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return Event{}, fmt.Errorf("cluster: cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return Event{}, fmt.Errorf("cluster: gcm: %w", err)
	}
	iv, err := base64.StdEncoding.DecodeString(env.IV)
	if err != nil {
		return Event{}, errors.New("cluster: the notification seal is unreadable")
	}
	data, err := base64.StdEncoding.DecodeString(env.Data)
	if err != nil {
		return Event{}, errors.New("cluster: the notification seal is unreadable")
	}
	plain, err := gcm.Open(nil, iv, data, nil)
	if err != nil {
		return Event{}, errors.New("cluster: the notification could not be decrypted")
	}
	var ev Event
	if err := json.Unmarshal(plain, &ev); err != nil {
		return Event{}, fmt.Errorf("cluster: the notification could not be parsed: %w", err)
	}
	return ev, nil
}

// signEnvelope is the HMAC-SHA256 of the envelope's identity fields.
func signEnvelope(secret string, env sealedEnvelope) string {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%s\x00%d\x00%s\x00%s", env.Instance, env.Time, env.IV, env.Data)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}
