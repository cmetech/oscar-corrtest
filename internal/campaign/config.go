// Package campaign holds the campaign configuration shared by the CLI and service.
package campaign

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"

	"github.com/cmetech/oscar-corrtest/internal/campaign/managed"
	"github.com/cmetech/oscar-corrtest/internal/campaign/monitor"
)

// Config is the campaign configuration file. Credential fields are file paths;
// secrets never appear in the file. MetricsCredentialFile is optional.
type Config struct {
	ManagedTL1                               *managed.Config
	NativeObserverDir                        string
	TargetID                                 string
	WorkerURL, WorkerTokenFile, WorkerCAFile string
	ProbeHost, ProbeKeyFile                  string
	SinkURL, SinkAdminTokenFile, SinkCAFile  string
	MetricsURL, MetricsCAFile                string
	MetricsCredentialFile                    string
	SNOWInstanceURL, SNOWCredentialFile      string
	FrontOfficeDir                           string
	CampaignNotifier                         string // "CAMPAIGN_SINK"
	// Monitors are the target's default monitor limits (OSC-484), sized for it.
	Monitors *monitor.Spec `json:",omitempty"`
}

// LoadConfig reads a strict JSON config; unknown fields are rejected.
func LoadConfig(path string) (Config, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- operator-selected --campaign-config path is the CLI contract.
	if err != nil {
		return Config{}, fmt.Errorf("read campaign config: %w", err)
	}
	var c Config
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("parse campaign config: %w", err)
	}
	if dec.More() {
		return Config{}, fmt.Errorf("parse campaign config: trailing data")
	}
	if c.Monitors != nil {
		if err := c.Monitors.Validate(); err != nil {
			return Config{}, fmt.Errorf("parse campaign config: %w", err)
		}
	}
	return c, nil
}
