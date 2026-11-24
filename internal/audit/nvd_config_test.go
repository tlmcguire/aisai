package audit

import (
	"encoding/json"
	"testing"

	"github.com/tlmcguire/aisai/internal/config"
)

// NVD is asked only when the configuration enables it and the advisory layer
// is online: offline mode must never send a CVE identifier anywhere.
func TestNVDClientForRespectsEnableAndOffline(t *testing.T) {
	if NVDClientFor(nil) != nil {
		t.Error("nil config must not enable NVD")
	}
	if NVDClientFor(&config.Config{}) != nil {
		t.Error("NVD must be off by default")
	}
	if NVDClientFor(&config.Config{NVDEnabled: true, AdvisoryOffline: true}) != nil {
		t.Error("offline mode must never ask NVD")
	}
	if NVDClientFor(&config.Config{NVDEnabled: true}) == nil {
		t.Error("enabled and online should give a client")
	}
}

// The NVD key never reaches the configuration file or a redacted copy.
func TestNVDKeyIsNotSerialized(t *testing.T) {
	cfg := &config.Config{NVDEnabled: true, NVDAPIKey: "secret-key"}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if containsString(string(data), "secret-key") {
		t.Errorf("key leaked into JSON: %s", data)
	}
	if cfg.Redacted().NVDAPIKey != "" {
		t.Error("Redacted kept the key")
	}
}

func containsString(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
