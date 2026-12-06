package main

import (
	"log"
	"os"

	campaign "github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
	"github.com/cmetech/oscar-corrtest/internal/scenario"
)

func main() {
	for path, generate := range map[string]func() ([]byte, error){
		"docs/schema/correlation-scenario.schema.json": scenario.GenerateJSONSchema,
		"docs/schema/campaign-scenario.schema.json":    campaign.GenerateFileSchema,
	} {
		raw, err := generate()
		if err != nil {
			log.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o644); err != nil { // #nosec G306 -- fixed output is an intentionally public checked-in and distributed JSON Schema.
			log.Fatal(err)
		}
	}
}
