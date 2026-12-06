package campaign

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigStrict(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.json")
	_ = os.WriteFile(good, []byte(`{"TargetID":"t1","SinkURL":"https://s","CampaignNotifier":"CAMPAIGN_SINK"}`), 0o600)
	c, err := LoadConfig(good)
	if err != nil || c.TargetID != "t1" || c.MetricsCredentialFile != "" {
		t.Fatalf("c=%+v err=%v", c, err)
	}
	bad := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(bad, []byte(`{"TargetID":"t1","Bogus":1}`), 0o600)
	if _, err := LoadConfig(bad); err == nil {
		t.Fatal("unknown field accepted")
	}
	mon := filepath.Join(dir, "mon.json")
	_ = os.WriteFile(mon, []byte(`{"TargetID":"t1","Monitors":{"limits":[{"metric":"memory_bytes","service":"taskmanager","max":8e9}]}}`), 0o600)
	if c, err := LoadConfig(mon); err != nil || c.Monitors == nil || c.Monitors.Limits[0].Max != 8e9 {
		t.Fatalf("monitor defaults: %+v %v", c, err)
	}
	_ = os.WriteFile(mon, []byte(`{"TargetID":"t1","Monitors":{"limits":[{"metric":"disk","max":1}]}}`), 0o600)
	if _, err := LoadConfig(mon); err == nil {
		t.Fatal("unknown monitor metric accepted")
	}
	if _, err := LoadConfig(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("missing file accepted")
	}
}
