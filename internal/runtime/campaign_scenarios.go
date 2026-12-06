package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	campaignscenario "github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	storage "github.com/cmetech/oscar-corrtest/internal/persistence/sqlite"
)

// ErrUnknownScenarioVersion is returned for a saved-version reference that does not exist.
var ErrUnknownScenarioVersion = errors.New("unknown saved scenario version")

// SaveCampaignScenario validates a campaign scenario file and stores it as a
// new immutable version under its id; identical bytes return the existing one.
func (r *Runtime) SaveCampaignScenario(ctx context.Context, source []byte) (domain.CampaignScenarioVersion, bool, error) {
	if len(source) == 0 || len(source) > 1<<20 {
		return domain.CampaignScenarioVersion{}, false, fmt.Errorf("campaign scenario source is empty or over 1 MiB")
	}
	f, err := campaignscenario.DecodeFile(bytes.NewReader(source))
	if err != nil {
		return domain.CampaignScenarioVersion{}, false, err
	}
	if strings.Contains(f.ID, "@") {
		return domain.CampaignScenarioVersion{}, false, fmt.Errorf("campaign scenario: id must not contain @")
	}
	docs, err := resolvedDocuments(f)
	if err != nil {
		return domain.CampaignScenarioVersion{}, false, err
	}
	return r.database.SaveCampaignScenarioVersion(ctx, f.ID, source, docs, time.Now().UTC())
}

// CampaignScenarioVersion returns a stored version for "name" (latest) or "name@N".
func (r *Runtime) CampaignScenarioVersion(ctx context.Context, ref string) (domain.CampaignScenarioVersion, error) {
	name, n, err := parseVersionRef(ref)
	if err != nil {
		return domain.CampaignScenarioVersion{}, err
	}
	v, err := r.database.GetCampaignScenarioVersion(ctx, name, n)
	if errors.Is(err, storage.ErrNotFound) {
		return v, fmt.Errorf("%w: %s", ErrUnknownScenarioVersion, ref)
	}
	return v, err
}

// ResolveCampaignScenario loads a saved version for admission. It runs as
// custom (never qualification-comparable) unless its evaluated scenario is
// exactly a frozen built-in, and is refused if a correlation reference no
// longer resolves to the document stored with the version.
func (r *Runtime) ResolveCampaignScenario(ctx context.Context, ref string) (campaignscenario.Scenario, domain.CampaignScenarioVersion, error) {
	v, err := r.CampaignScenarioVersion(ctx, ref)
	if err != nil {
		return campaignscenario.Scenario{}, v, err
	}
	f, err := campaignscenario.DecodeFile(bytes.NewReader(v.Source))
	if err != nil {
		return campaignscenario.Scenario{}, v, err
	}
	docs, err := resolvedDocuments(f)
	if err != nil {
		return campaignscenario.Scenario{}, v, err
	}
	if !bytes.Equal(docs, v.Documents) {
		return campaignscenario.Scenario{}, v, fmt.Errorf("%s@%d: a correlation reference no longer resolves to the saved document; save a new version", v.Name, v.Version)
	}
	s := f.Scenario()
	if b, ok := campaignscenario.ByHash(s.Hash()); ok {
		return b, v, nil
	}
	s.Custom = true
	e := campaignscenario.ClassifyEffects(f) // admission reads it (OSC-494)
	s.Effects = &e
	return s, v, nil
}

func resolvedDocuments(f campaignscenario.File) (json.RawMessage, error) {
	docs, err := f.ResolvedDocuments()
	if err != nil {
		return nil, err
	}
	return json.Marshal(docs) // map keys marshal sorted, so equal documents give equal bytes
}

func parseVersionRef(ref string) (string, int, error) {
	name, raw, versioned := strings.Cut(ref, "@")
	if name == "" {
		return "", 0, fmt.Errorf("scenario reference is empty")
	}
	if !versioned {
		return name, 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return "", 0, fmt.Errorf("%w: %s (want name or name@N)", ErrUnknownScenarioVersion, ref)
	}
	return name, n, nil
}
