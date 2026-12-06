// Package kitpack reads CorrTest test kits built as standard OSCAR project packs
// and checks a target's pack load receipt before a run sends inputs (OSC-499).
package kitpack

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// MinSchema is the lowest pack schema that carries correlation rules.
const MinSchema = 9

// RulePrefix is required on every kit correlation rule name; names are global in OSCAR.
const RulePrefix = "corrtest-"

const maxArchiveBytes = 16 << 20

// Artifact is one OSCAR artifact a kit declares, keyed like Taskmanager's ArtifactRef.
type Artifact struct {
	Type     string            `json:"artifact_type"`
	Identity map[string]string `json:"identity"`
}

func (a Artifact) key() string {
	keys := make([]string, 0, len(a.Identity))
	for k := range a.Identity {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(a.Type)
	for _, k := range keys {
		b.WriteString("|" + k + "=" + a.Identity[k])
	}
	return b.String()
}

// Lock is what a trusted kit archive pins: identity, transport digest and the
// pack_content_hash Taskmanager derives from the installed files.
type Lock struct {
	PackID        string     `json:"pack_id"`
	Version       string     `json:"pack_version"`
	Schema        int        `json:"schema_version"`
	ArchiveSHA256 string     `json:"archive_sha256"`
	ContentHash   string     `json:"pack_content_hash"`
	Artifacts     []Artifact `json:"artifacts"`
}

// ReadArchive verifies the archive digest against the trusted value and derives its Lock.
func ReadArchive(file, trustedSHA256 string) (Lock, error) {
	raw, err := os.ReadFile(file) // #nosec G304 -- operator-selected kit archive.
	if err != nil {
		return Lock{}, err
	}
	if len(raw) > maxArchiveBytes {
		return Lock{}, errors.New("kit archive is too large")
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	if digest != strings.ToLower(strings.TrimSpace(trustedSHA256)) {
		return Lock{}, fmt.Errorf("kit archive sha256 %s does not match the trusted digest", digest)
	}
	files, err := untar(raw)
	if err != nil {
		return Lock{}, err
	}
	lock, err := FromFiles(files)
	lock.ArchiveSHA256 = digest
	return lock, err
}

func untar(raw []byte) (map[string][]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("kit archive is not gzip: %w", err)
	}
	tr := tar.NewReader(io.LimitReader(gz, maxArchiveBytes))
	files := map[string][]byte{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return files, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read kit archive: %w", err)
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		_, rel, ok := strings.Cut(h.Name, "/")
		if h.Typeflag != tar.TypeReg || !ok || path.Clean(rel) != rel || strings.HasPrefix(rel, "../") {
			return nil, fmt.Errorf("kit archive member %q is not a plain pack file", h.Name)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		files[rel] = body
	}
}

// FromFiles derives a Lock from pack-relative files (pack.yml plus conf/...).
// It applies the kit rules: schema >= 9, every correlation rule disabled and prefixed.
func FromFiles(files map[string][]byte) (Lock, error) {
	manifest, ok := files["pack.yml"]
	if !ok {
		return Lock{}, errors.New("kit archive has no pack.yml")
	}
	var head struct {
		Schema  int    `yaml:"schema_version"`
		ID      string `yaml:"id"`
		Version string `yaml:"version"`
	}
	if err := yaml.Unmarshal(manifest, &head); err != nil || head.ID == "" || head.Version == "" {
		return Lock{}, errors.New("kit pack.yml is invalid")
	}
	if head.Schema < MinSchema {
		return Lock{}, fmt.Errorf("kit pack schema %d is below %d", head.Schema, MinSchema)
	}
	// Same derivation as Taskmanager pack_content.load_installed_pack.
	conf := make([]string, 0, len(files))
	for name := range files {
		if strings.HasPrefix(name, "conf/") {
			conf = append(conf, name)
		}
	}
	sort.Strings(conf) // byte order equals Python's UTF-8 canonical_path_key
	h := sha256.New()
	h.Write(manifest)
	lock := Lock{PackID: head.ID, Version: head.Version, Schema: head.Schema}
	for _, name := range conf {
		h.Write([]byte(name))
		h.Write(files[name])
		artifacts, err := artifactsIn(name, files[name])
		if err != nil {
			return Lock{}, err
		}
		lock.Artifacts = append(lock.Artifacts, artifacts...)
	}
	lock.ContentHash = "sha256:" + hex.EncodeToString(h.Sum(nil))
	return lock, nil
}

func artifactsIn(name string, body []byte) ([]Artifact, error) {
	dir := path.Dir(name)
	var items []map[string]any
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, fmt.Errorf("%s is not a JSON array: %w", name, err)
	}
	out := make([]Artifact, 0, len(items))
	for _, item := range items {
		str := func(k string) string { s, _ := item[k].(string); return strings.TrimSpace(s) }
		switch dir {
		case "conf/correlation-rules":
			if !strings.HasPrefix(str("name"), RulePrefix) {
				return nil, fmt.Errorf("%s: correlation rule %q lacks the %s prefix", name, str("name"), RulePrefix)
			}
			if enabled, ok := item["enabled"].(bool); !ok || enabled {
				return nil, fmt.Errorf("%s: correlation rule %q must be authored enabled: false", name, str("name"))
			}
			out = append(out, Artifact{"correlation_rule", map[string]string{"name": str("name")}})
		case "conf/mappings":
			out = append(out, Artifact{"mapping", map[string]string{"namespace": str("mapping_namespace_name"), "name": str("name")}})
		case "conf/probes":
			if enabled, ok := item["enabled"].(bool); ok && enabled {
				return nil, fmt.Errorf("%s: probe %q must be authored disabled", name, str("name"))
			}
			out = append(out, Artifact{"probe", map[string]string{"type": str("type"), "name": str("name")}})
		default:
			// shortcut: kits use only these artifact kinds; add hooks/suppressions/triggers when a kit ships one.
			return nil, fmt.Errorf("%s: unsupported kit configuration directory", name)
		}
	}
	return out, nil
}

// API is the authenticated OSCAR JSON transport (oscar.Client satisfies it).
type API interface {
	DoJSON(ctx context.Context, method, path string, query url.Values, in, out any) error
}

// Item is one loaded artifact from the target's receipt.
type Item struct {
	Artifact
	ItemID      int64  `json:"id"`
	Result      string `json:"result"`
	ExternalID  string `json:"external_id"`
	AppliedHash string `json:"applied_hash"`
}

// Receipt is the verified pack load receipt a run records before sending inputs.
type Receipt struct {
	Lock   Lock   `json:"lock"`
	LoadID string `json:"load_id"`
	Items  []Item `json:"items"`
}

// Rule returns the loaded correlation rule ID by name.
func (r Receipt) Rule(name string) (Item, bool) {
	for _, item := range r.Items {
		if item.Type == "correlation_rule" && item.Identity["name"] == name {
			return item, true
		}
	}
	return Item{}, false
}

var ErrNotLoaded = errors.New("kit pack is not installed and loaded on the target")

// Verify reads the target's installed pack and its latest load, and refuses unless
// both match the lock exactly and every kit artifact loaded with an applied hash.
func Verify(ctx context.Context, api API, lock Lock) (Receipt, error) {
	var pack struct {
		Version     string `json:"pack_version"`
		ContentHash string `json:"pack_content_hash"`
		Manifest    string `json:"manifest_status"`
		Latest      *struct {
			LoadID      string `json:"load_id"`
			Version     string `json:"pack_version"`
			ContentHash string `json:"pack_content_hash"`
			Status      string `json:"status"`
			Failed      int    `json:"failed_count"`
		} `json:"latest_load"`
	}
	if err := api.DoJSON(ctx, http.MethodGet, "/api/v1/packs/"+url.PathEscape(lock.PackID), nil, nil, &pack); err != nil {
		return Receipt{}, fmt.Errorf("%w: %v", ErrNotLoaded, err)
	}
	switch {
	case pack.Manifest == "missing":
		return Receipt{}, fmt.Errorf("%w: pack files were removed", ErrNotLoaded)
	case pack.Version != lock.Version || pack.ContentHash != lock.ContentHash:
		return Receipt{}, fmt.Errorf("installed pack %s %s (%s) differs from kit %s (%s)", lock.PackID, pack.Version, pack.ContentHash, lock.Version, lock.ContentHash)
	case pack.Latest == nil:
		return Receipt{}, fmt.Errorf("%w: no configuration load", ErrNotLoaded)
	case pack.Latest.Status != "completed" || pack.Latest.Failed != 0:
		return Receipt{}, fmt.Errorf("latest load %s is %s with %d failed items", pack.Latest.LoadID, pack.Latest.Status, pack.Latest.Failed)
	case pack.Latest.Version != lock.Version || pack.Latest.ContentHash != lock.ContentHash:
		return Receipt{}, fmt.Errorf("latest load %s is for different pack content %s", pack.Latest.LoadID, pack.Latest.ContentHash)
	}
	items, err := loadItems(ctx, api, lock.PackID, pack.Latest.LoadID)
	if err != nil {
		return Receipt{}, err
	}
	byKey := map[string]Item{}
	for _, item := range items {
		byKey[item.key()] = item
	}
	if len(byKey) != len(lock.Artifacts) || len(items) != len(lock.Artifacts) {
		return Receipt{}, fmt.Errorf("load %s has %d items, kit declares %d", pack.Latest.LoadID, len(items), len(lock.Artifacts))
	}
	receipt := Receipt{Lock: lock, LoadID: pack.Latest.LoadID}
	for _, want := range lock.Artifacts {
		got, ok := byKey[want.key()]
		if !ok {
			return Receipt{}, fmt.Errorf("load %s is missing %s", pack.Latest.LoadID, want.key())
		}
		switch got.Result {
		case "created", "replaced", "unchanged":
		default:
			return Receipt{}, fmt.Errorf("load %s item %s result %q", pack.Latest.LoadID, want.key(), got.Result)
		}
		if !strings.HasPrefix(got.AppliedHash, "sha256:") || got.ExternalID == "" {
			return Receipt{}, fmt.Errorf("load %s item %s has no applied hash or OSCAR id", pack.Latest.LoadID, want.key())
		}
		receipt.Items = append(receipt.Items, got)
	}
	return receipt, nil
}

func loadItems(ctx context.Context, api API, packID, loadID string) ([]Item, error) {
	var items []Item
	for page := 1; page <= 50; page++ {
		var status struct {
			Status string `json:"status"`
			Items  []Item `json:"items"`
			Total  int    `json:"total"`
		}
		query := url.Values{"page": {strconv.Itoa(page)}, "per_page": {"100"}}
		p := "/api/v1/packs/" + url.PathEscape(packID) + "/configuration/loads/" + url.PathEscape(loadID)
		if err := api.DoJSON(ctx, http.MethodGet, p, query, nil, &status); err != nil {
			return nil, fmt.Errorf("read load %s: %w", loadID, err)
		}
		items = append(items, status.Items...)
		if len(items) >= status.Total || len(status.Items) == 0 {
			return items, nil
		}
	}
	return nil, fmt.Errorf("load %s has too many items", loadID)
}

// SetRuleEnabled toggles one loaded kit correlation rule (a declared scenario step).
func SetRuleEnabled(ctx context.Context, api API, item Item, enabled bool) error {
	if item.Type != "correlation_rule" {
		return errors.New("not a correlation rule")
	}
	if _, err := strconv.ParseInt(item.ExternalID, 10, 64); err != nil {
		return fmt.Errorf("rule %q has no numeric OSCAR id", item.Identity["name"])
	}
	return api.DoJSON(ctx, http.MethodPut, "/api/v1/correlation_rules/"+item.ExternalID, nil, map[string]bool{"enabled": enabled}, nil)
}

// UnloadRules removes every kit correlation rule through the explicit pack unload
// API, one at a time, using fresh preview live hashes. Rules must already be disabled.
func UnloadRules(ctx context.Context, api API, receipt Receipt) error {
	var preview struct {
		Items []struct {
			Artifact
			ExpectedLiveHash string `json:"expected_live_hash"`
		} `json:"items"`
	}
	if err := api.DoJSON(ctx, http.MethodPost, "/api/v1/packs/"+url.PathEscape(receipt.Lock.PackID)+"/configuration/preview", nil, nil, &preview); err != nil {
		return fmt.Errorf("preview %s: %w", receipt.Lock.PackID, err)
	}
	live := map[string]string{}
	for _, item := range preview.Items {
		live[item.key()] = item.ExpectedLiveHash
	}
	var failed []error
	for _, item := range receipt.Items {
		if item.Type != "correlation_rule" {
			continue
		}
		ruleID, err := strconv.ParseInt(item.ExternalID, 10, 64)
		hash := live[item.key()]
		if err != nil || !strings.HasPrefix(hash, "sha256:") {
			failed = append(failed, fmt.Errorf("rule %q: no OSCAR id or live hash", item.Identity["name"]))
			continue
		}
		body := map[string]any{"pack_id": receipt.Lock.PackID, "pack_version": receipt.Lock.Version,
			"pack_content_hash": receipt.Lock.ContentHash, "load_id": receipt.LoadID, "item_id": item.ItemID,
			"rule_id": ruleID, "expected_live_hash": hash}
		if err := api.DoJSON(ctx, http.MethodPost, "/api/v1/correlation_rules/pack/unload", nil, body, nil); err != nil {
			failed = append(failed, fmt.Errorf("unload rule %q: %w", item.Identity["name"], err))
		}
	}
	return errors.Join(failed...)
}
