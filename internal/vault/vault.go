package vault

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/egoist/mygo"
	"github.com/google/uuid"
)

const ServiceName = "io.github.ljmstark.colabtools"

var ErrNotFound = errors.New("secret not found")

type Backend interface {
	Set(key string, value []byte) error
	Get(key string) ([]byte, error)
	Delete(key string) error
}

// MyGoBackend delegates directly to MyGo's zero-CGO cross-platform Secrets module
// (macOS Keychain / Windows Credential Manager / Linux Secret Service).
type MyGoBackend struct {
	svc mygo.SecretsModule
}

func NewMyGoBackend() *MyGoBackend {
	return &MyGoBackend{svc: mygo.Secrets.Service(ServiceName)}
}

func (b *MyGoBackend) Set(key string, value []byte) error {
	return b.svc.Set(key, value)
}

func (b *MyGoBackend) Get(key string) ([]byte, error) {
	v, err := b.svc.Get(key)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return nil, ErrNotFound
	}
	return v, err
}

func (b *MyGoBackend) Delete(key string) error {
	err := b.svc.Delete(key)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return nil
	}
	return err
}

// MemoryBackend is a thread-safe in-memory backend for unit tests.
type MemoryBackend struct {
	mu   sync.RWMutex
	data map[string][]byte
}

func NewMemoryBackend() *MemoryBackend {
	return &MemoryBackend{data: map[string][]byte{}}
}

func (m *MemoryBackend) Set(key string, value []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = bytes.Clone(value)
	return nil
}

func (m *MemoryBackend) Get(key string) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.data[key]
	if !ok {
		return nil, ErrNotFound
	}
	return bytes.Clone(v), nil
}

func (m *MemoryBackend) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}

type Vault struct {
	backend      Backend
	ephemeralDir string
}

func New(backend Backend) *Vault {
	if backend == nil {
		backend = NewMyGoBackend()
	}
	return &Vault{
		backend:      backend,
		ephemeralDir: filepath.Join(core.ConfigDir(), "ephemeral"),
	}
}

func adcKey(accountID string) string    { return "adc-v2-" + accountID }
func llmAPIKey(accountID string) string { return "llm-apikey-v2-" + accountID }
func provisionProxyKey() string         { return "provision-proxy-v1" }

func (v *Vault) SaveProvisionProxyURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return v.DeleteProvisionProxyURL()
	}
	return v.backend.Set(provisionProxyKey(), []byte(trimmed))
}

func (v *Vault) LoadProvisionProxyURL() (string, error) {
	b, err := v.backend.Get(provisionProxyKey())
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

func (v *Vault) DeleteProvisionProxyURL() error {
	return v.backend.Delete(provisionProxyKey())
}

func legacyKeys(prefix, accountID string) []string {
	keys := []string{prefix + accountID}
	upper := strings.ToUpper(accountID)
	if upper != accountID {
		keys = append(keys, prefix+upper)
	}
	if lower := strings.ToLower(accountID); lower != accountID && lower != upper {
		keys = append(keys, prefix+lower)
	}
	return keys
}

func (v *Vault) loadWithLegacy(newKey string, oldKeys []string, convert func(raw []byte) (value string, migrate []byte, ok bool)) (string, error) {
	raw, err := v.backend.Get(newKey)
	if err == nil {
		return string(raw), nil
	}
	if errors.Is(err, ErrNotFound) {
		for _, oldKey := range oldKeys {
			if legacyRaw, lErr := v.backend.Get(oldKey); lErr == nil {
				if val, migrate, ok := convert(legacyRaw); ok {
					if migrate != nil && v.backend.Set(newKey, migrate) == nil {
						_ = v.backend.Delete(oldKey)
					}
					return val, nil
				}
			}
		}
	}
	return "", err
}

func (v *Vault) deleteWithLegacy(newKey string, oldKeys []string) error {
	err := v.backend.Delete(newKey)
	for _, oldKey := range oldKeys {
		_ = v.backend.Delete(oldKey)
	}
	return err
}

// NormalizeADCCredentials validates and normalizes OAuth2 authorized_user JSON before storing in system vault.
func NormalizeADCCredentials(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("凭证 JSON 为空")
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return nil, fmt.Errorf("凭证 JSON 解析失败: %w", err)
	}
	refresh, _ := obj["refresh_token"].(string)
	clientID, _ := obj["client_id"].(string)
	if strings.TrimSpace(refresh) == "" || strings.TrimSpace(clientID) == "" {
		return nil, errors.New("凭证缺少必要字段 refresh_token 或 client_id")
	}
	if _, ok := obj["type"]; !ok {
		obj["type"] = "authorized_user"
	}
	compact, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	if len(compact) > mygo.MaxSecretSize {
		return nil, fmt.Errorf("凭证体积（%d 字节）超出系统凭据库限制（%d 字节）", len(compact), mygo.MaxSecretSize)
	}
	return compact, nil
}

func (v *Vault) SaveADCCredentials(accountID, rawJSON string) error {
	norm, err := NormalizeADCCredentials(rawJSON)
	if err != nil {
		return err
	}
	return v.backend.Set(adcKey(accountID), norm)
}

func (v *Vault) LoadADCCredentials(accountID string) (string, error) {
	return v.loadWithLegacy(adcKey(accountID), legacyKeys("account:", accountID), func(raw []byte) (string, []byte, bool) {
		if len(raw) == 0 {
			return "", nil, false
		}
		if norm, err := NormalizeADCCredentials(string(raw)); err == nil {
			return string(norm), norm, true
		}
		return string(raw), nil, true
	})
}

func (v *Vault) DeleteADCCredentials(accountID string) error {
	return v.deleteWithLegacy(adcKey(accountID), legacyKeys("account:", accountID))
}

func (v *Vault) SaveLLMAPIKey(accountID, key string) error {
	clean := strings.TrimSpace(key)
	if clean == "" {
		return errors.New("API Key 不能为空")
	}
	return v.backend.Set(llmAPIKey(accountID), []byte(clean))
}

func (v *Vault) LoadLLMAPIKey(accountID string) (string, error) {
	val, err := v.loadWithLegacy(llmAPIKey(accountID), legacyKeys("apikey:", accountID), func(raw []byte) (string, []byte, bool) {
		if clean := strings.TrimSpace(string(raw)); clean != "" {
			return clean, []byte(clean), true
		}
		return "", nil, false
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(val), nil
}

func (v *Vault) DeleteLLMAPIKey(accountID string) error {
	return v.deleteWithLegacy(llmAPIKey(accountID), legacyKeys("apikey:", accountID))
}

func (v *Vault) CleanupStaleEphemeralFiles() {
	entries, err := os.ReadDir(v.ephemeralDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		full := filepath.Join(v.ephemeralDir, e.Name())
		if e.IsDir() {
			if sub, err := os.ReadDir(full); err == nil {
				for _, se := range sub {
					if !se.IsDir() {
						ShredAndRemove(filepath.Join(full, se.Name()))
					}
				}
			}
			_ = os.RemoveAll(full)
			continue
		}
		ShredAndRemove(full)
	}
}

func (v *Vault) MkdirEphemeral(prefix string) (string, error) {
	if err := EnsurePrivateDir(v.ephemeralDir); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(v.ephemeralDir, prefix+"-*")
	if err != nil {
		return "", err
	}
	_ = os.Chmod(dir, 0o700)
	return dir, nil
}

func (v *Vault) WriteEphemeralFile(prefix, ext string, content []byte) (string, error) {
	if err := EnsurePrivateDir(v.ephemeralDir); err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s-%s.%s", prefix, uuid.New().String()[:12], ext)
	dst := filepath.Join(v.ephemeralDir, name)
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, wErr := f.Write(content)
	if err := cmp.Or(wErr, f.Close()); err != nil {
		ShredAndRemove(dst)
		return "", err
	}
	return dst, nil
}

func (v *Vault) WithEphemeralADCFile(accountID string, fn func(adcPath string) error) error {
	raw, err := v.LoadADCCredentials(accountID)
	if err != nil {
		return fmt.Errorf("未找到账号凭据（请重新绑定账号）: %w", err)
	}
	path, err := v.WriteEphemeralFile("adc", "json", []byte(raw))
	if err != nil {
		return err
	}
	defer ShredAndRemove(path)
	return fn(path)
}

// ShredAndRemove overwrites sensitive temporary files with random bytes before unlinking.
func ShredAndRemove(path string) {
	st, err := os.Lstat(path)
	if err == nil && st.Mode().IsRegular() && st.Size() > 0 && st.Size() <= 1024*1024 {
		if f, err := os.OpenFile(path, os.O_WRONLY, 0o600); err == nil {
			noise := make([]byte, st.Size())
			_, _ = rand.Read(noise)
			_, _ = f.WriteAt(noise, 0)
			_ = f.Sync()
			_ = f.Close()
		}
	}
	_ = os.Remove(path)
}
