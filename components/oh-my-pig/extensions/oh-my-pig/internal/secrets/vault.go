package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// ErrCode classifies SecretStore errors.
// upstream: packages/coding-agent/src/secrets/store.ts:14-27 (`SecretStoreError`)
type ErrCode string

const (
	ErrExists    ErrCode = "exists"
	ErrNotFound  ErrCode = "not_found"
	ErrInvalidID ErrCode = "invalid_id"
)

// StoreError mirrors upstream SecretStoreError.
type StoreError struct {
	Code ErrCode
}

func (e *StoreError) Error() string {
	switch e.Code {
	case ErrExists:
		return "A secret with the new ID already exists."
	case ErrNotFound:
		return "Secret to rename was not found."
	case ErrInvalidID:
		return "Invalid secret ID."
	default:
		return string(e.Code)
	}
}

// SecretMeta is non-sensitive metadata for a stored named secret.
type SecretMeta struct {
	ID        string `json:"id"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
}

// Cipher seals and opens secret values at rest.
type Cipher interface {
	Seal(plaintext string) (data, salt string, err error)
	Open(data, salt string) (string, error)
}

// AESGCMCipher implements Cipher using AES-256-GCM with per-secret random salt.
type AESGCMCipher struct {
	masterKey []byte
}

// NewAESGCMCipher constructs a Cipher derived from masterKey.
func NewAESGCMCipher(masterKey []byte) *AESGCMCipher {
	sum := sha256.Sum256(masterKey)
	return &AESGCMCipher{masterKey: sum[:]}
}

func (c *AESGCMCipher) deriveKey(salt []byte) []byte {
	h := sha256.New()
	h.Write(c.masterKey)
	h.Write(salt)
	return h.Sum(nil)
}

func (c *AESGCMCipher) Seal(plaintext string) (string, string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", "", err
	}
	block, err := aes.NewCipher(c.deriveKey(salt))
	if err != nil {
		return "", "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", "", err
	}
	ct := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(ct), base64.StdEncoding.EncodeToString(salt), nil
}

func (c *AESGCMCipher) Open(data, saltStr string) (string, error) {
	salt, err := base64.StdEncoding.DecodeString(saltStr)
	if err != nil {
		return "", err
	}
	ct, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(c.deriveKey(salt))
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	ns := gcm.NonceSize()
	if len(ct) < ns {
		return "", errors.New("ciphertext too short")
	}
	pt, err := gcm.Open(nil, ct[:ns], ct[ns:], nil)
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

type storedRow struct {
	ID        string  `json:"id"`
	Data      string  `json:"data"`
	Salt      *string `json:"salt,omitempty"`
	CreatedAt int64   `json:"created_at"`
	UpdatedAt int64   `json:"updated_at"`
}

// Vault stores named user secrets on disk with 0700 dir / 0600 file permissions
// and optional cipher sealing, mirroring upstream's SecretStore API.
// upstream: packages/coding-agent/src/secrets/store.ts (`vq`)
type Vault struct {
	mu     sync.RWMutex
	path   string
	cipher Cipher
	rows   map[string]storedRow
}

// OpenVault opens or creates the named-secrets vault under agentDir.
func OpenVault(agentDir string, c Cipher) (*Vault, error) {
	return OpenVaultWithFallback(agentDir, "", c)
}

// OpenVaultWithFallback opens the piglet's vault under agentDir (all writes go
// to agentDir/user-secrets.json). If agentDir has no vault file yet and
// fallbackDir has one, its rows are loaded read-only into memory without ever
// modifying fallbackDir.
func OpenVaultWithFallback(agentDir, fallbackDir string, c Cipher) (*Vault, error) {
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(agentDir, "user-secrets.json")
	v := &Vault{
		path:   path,
		cipher: c,
		rows:   make(map[string]storedRow),
	}
	loadFrom := func(p string, recoverCorrupt bool) bool {
		b, err := os.ReadFile(p)
		if err != nil || len(b) == 0 {
			return false
		}
		var list []storedRow
		if err := json.Unmarshal(b, &list); err == nil {
			for _, r := range list {
				if r.ID != "" {
					v.rows[r.ID] = r
				}
			}
			return true
		}
		if recoverCorrupt {
			// Corruption recovery: preserve corrupt copy and start clean.
			_ = os.Rename(p, p+".corrupt")
		}
		return false
	}
	if !loadFrom(path, true) && fallbackDir != "" && filepath.Clean(fallbackDir) != filepath.Clean(agentDir) {
		loadFrom(filepath.Join(fallbackDir, "user-secrets.json"), false)
	}
	return v, nil
}

// Encrypted reports whether the vault seals values with a cipher.
func (v *Vault) Encrypted() bool {
	return v.cipher != nil
}

func (v *Vault) persistLocked() error {
	list := make([]storedRow, 0, len(v.rows))
	for _, r := range v.rows {
		list = append(list, r)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].UpdatedAt != list[j].UpdatedAt {
			return list[i].UpdatedAt > list[j].UpdatedAt
		}
		return list[i].ID < list[j].ID
	})
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := v.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, v.path)
}

func (v *Vault) openRowLocked(r storedRow) (string, bool) {
	if r.Salt == nil {
		return r.Data, true
	}
	if v.cipher == nil {
		return "", false
	}
	pt, err := v.cipher.Open(r.Data, *r.Salt)
	if err != nil {
		return "", false
	}
	return pt, true
}

// ListMeta returns metadata ordered by updated_at DESC, id ASC without decrypting.
func (v *Vault) ListMeta() []SecretMeta {
	v.mu.RLock()
	defer v.mu.RUnlock()
	out := make([]SecretMeta, 0, len(v.rows))
	for _, r := range v.rows {
		out = append(out, SecretMeta{ID: r.ID, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Get fetches and decrypts a single named secret by ID.
func (v *Vault) Get(id string) (string, bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	r, ok := v.rows[id]
	if !ok {
		return "", false
	}
	return v.openRowLocked(r)
}

// Has reports whether id exists in the vault.
func (v *Vault) Has(id string) bool {
	v.mu.RLock()
	defer v.mu.RUnlock()
	_, ok := v.rows[id]
	return ok
}

// FindIDByValue iterates secrets newest-first and returns the first ID matching value.
func (v *Vault) FindIDByValue(value string) (string, bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	list := make([]storedRow, 0, len(v.rows))
	for _, r := range v.rows {
		list = append(list, r)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].UpdatedAt != list[j].UpdatedAt {
			return list[i].UpdatedAt > list[j].UpdatedAt
		}
		return list[i].ID < list[j].ID
	})
	for _, r := range list {
		if pt, ok := v.openRowLocked(r); ok && pt == value {
			return r.ID, true
		}
	}
	return "", false
}

// Set validates/normalizes id, rejects empty value, seals via cipher, and upserts.
func (v *Vault) Set(rawID, value string) (SecretMeta, error) {
	id, ok := NormalizeID(rawID)
	if !ok {
		return SecretMeta{}, &StoreError{Code: ErrInvalidID}
	}
	if value == "" {
		return SecretMeta{}, fmt.Errorf("A secret value cannot be empty.")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	now := time.Now().UnixMilli()
	createdAt := now
	if existing, exists := v.rows[id]; exists {
		createdAt = existing.CreatedAt
	}
	data := value
	var saltPtr *string
	if v.cipher != nil {
		ct, salt, err := v.cipher.Seal(value)
		if err != nil {
			return SecretMeta{}, err
		}
		data = ct
		saltPtr = &salt
	}
	v.rows[id] = storedRow{
		ID:        id,
		Data:      data,
		Salt:      saltPtr,
		CreatedAt: createdAt,
		UpdatedAt: now,
	}
	if err := v.persistLocked(); err != nil {
		return SecretMeta{}, err
	}
	return SecretMeta{ID: id, CreatedAt: createdAt, UpdatedAt: now}, nil
}

// Delete removes id from the vault, returning whether a row was deleted.
func (v *Vault) Delete(id string) (bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, ok := v.rows[id]; !ok {
		return false, nil
	}
	delete(v.rows, id)
	if err := v.persistLocked(); err != nil {
		return false, err
	}
	return true, nil
}

// Rename renames oldID to newID, validating newID and rejecting not_found/exists/invalid_id.
func (v *Vault) Rename(oldID, newID string) error {
	norm, ok := NormalizeID(newID)
	if !ok || norm != newID {
		return &StoreError{Code: ErrInvalidID}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	r, exists := v.rows[oldID]
	if !exists {
		return &StoreError{Code: ErrNotFound}
	}
	if oldID == newID {
		return nil
	}
	if _, dup := v.rows[newID]; dup {
		return &StoreError{Code: ErrExists}
	}
	delete(v.rows, oldID)
	r.ID = newID
	r.UpdatedAt = time.Now().UnixMilli()
	v.rows[newID] = r
	return v.persistLocked()
}

// LoadSecretsYML merges `<agentDir>/secrets.yml` and `<cwd>/.omp/secrets.yml`,
// with project entries overriding user entries by `content`.
// Callers with a session context should use LoadSecretsYMLWithTrust so untrusted
// projects cannot load `<cwd>/.omp/secrets.yml`.
// Supports minimal YAML sequence-of-mappings format used by omp's secrets.yml.
// upstream: packages/coding-agent/src/secrets/index.ts:95-122 (`xXe`)
func LoadSecretsYML(cwd, agentDir string) []Rule {
	return LoadSecretsYMLWithTrust(cwd, agentDir, true)
}

// LoadSecretsYMLWithTrust loads `<agentDir>/secrets.yml` and, only when
// projectTrusted is true, merges `<cwd>/.omp/secrets.yml` on top.
func LoadSecretsYMLWithTrust(cwd, agentDir string, projectTrusted bool) []Rule {
	userRules := parseSecretsYMLFile(filepath.Join(agentDir, "secrets.yml"))
	var projRules []Rule
	if projectTrusted && cwd != "" {
		projRules = parseSecretsYMLFile(filepath.Join(cwd, ".omp", "secrets.yml"))
	}
	if len(userRules) == 0 {
		return projRules
	}
	if len(projRules) == 0 {
		return userRules
	}
	projByContent := make(map[string]bool, len(projRules))
	for _, r := range projRules {
		projByContent[r.Content] = true
	}
	merged := make([]Rule, 0, len(userRules)+len(projRules))
	for _, r := range userRules {
		if !projByContent[r.Content] {
			merged = append(merged, r)
		}
	}
	merged = append(merged, projRules...)
	return merged
}

func parseSecretsYMLFile(path string) []Rule {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var rules []Rule
	var cur *Rule
	flush := func() {
		if cur == nil {
			return
		}
		if cur.Type == "" {
			cur.Type = RulePlain
		}
		if cur.Mode == "" {
			cur.Mode = ModeObfuscate
		}
		if cur.Content != "" && (cur.Type == RulePlain || cur.Type == RuleRegex) &&
			(cur.Mode == ModeObfuscate || cur.Mode == ModeReplace) {
			rules = append(rules, *cur)
		}
		cur = nil
	}
	for _, rawLine := range strings.Split(string(b), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "- ") {
			flush()
			cur = &Rule{}
			line = strings.TrimSpace(line[2:])
		}
		if cur == nil {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:colon])
		v := strings.TrimSpace(line[colon+1:])
		v = strings.Trim(v, `"'`)
		switch k {
		case "type":
			cur.Type = RuleType(v)
		case "content":
			cur.Content = v
		case "mode":
			cur.Mode = RuleMode(v)
		case "replacement":
			cur.Replacement = v
			cur.HasReplacement = true
		case "flags":
			cur.Flags = v
		case "friendlyName":
			cur.FriendlyName = v
		}
	}
	flush()
	return rules
}
