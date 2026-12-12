// Command templatedownloads records the public package coordinates for a
// console which may never have reached a distribution source.
package main

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"time"

	"gpuworks.ai/gpuworks/internal/server/distribution"
)

func main() {
	client := distribution.Community().Client(nil)
	catalogs := make(map[string]distribution.TemplateCatalog)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, channel := range distribution.Channels {
		index, err := client.FetchIndex(ctx, channel)
		if err != nil {
			log.Fatal(err)
		}
		catalog := index.Index.TemplateCatalog
		if catalog == nil {
			log.Fatalf("%s does not publish a template catalog", channel)
		}
		if _, _, err := client.ReadFile(ctx, index, catalog.File); err != nil {
			log.Fatal(err)
		}
		catalogs[channel] = *catalog
	}
	raw, err := json.MarshalIndent(catalogs, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("template_downloads.json", append(raw, '\n'), 0644); err != nil {
		log.Fatal(err)
	}
}
