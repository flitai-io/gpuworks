package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
)

const legacyVersionSuffix = "-schema3"

// The runner catalog generator identifies releases with a date and eight hex digits.
var publishedCatalogVersion = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}\.[0-9a-f]{8}$`)

// IsLegacyProjection identifies the lossy catalog emitted for older readers.
func (m Manifest) IsLegacyProjection() bool {
	if m.SchemaVersion != 3 {
		return false
	}
	if version, ok := strings.CutSuffix(m.CatalogVersion, legacyVersionSuffix); ok {
		return publishedCatalogVersion.MatchString(version)
	}
	// Previously published projections used schema3.<SHA-256>.
	suffix, ok := strings.CutPrefix(m.CatalogVersion, "schema3.")
	if !ok || len(suffix) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(suffix)
	return err == nil
}

// RunnerCatalog omits download measurements for schema 4 readers while
// retaining their selection policy, digests and pull sources.
func RunnerCatalog(m Manifest) ([]byte, error) {
	if m.SchemaVersion == DownloadSizeSchema {
		m = project(m, RunnerSchema)
		m.CatalogVersion = projectionVersion(m, "")
		m.SHA256 = ComputeSHA256(m)
	}
	return marshalCatalog(m)
}

// LegacyCatalog preserves manual references but prevents schema 3 readers
// from automatically selecting them. Partial platform winners remain multi.
func LegacyCatalog(body []byte) ([]byte, error) {
	m, err := Parse(body)
	if err != nil || m.SchemaVersion < RunnerSchema {
		return body, err
	}
	m = project(m, 3)
	m.CatalogVersion = projectionVersion(m, legacyVersionSuffix)
	since := strings.TrimSuffix(m.CatalogVersion, legacyVersionSuffix)
	if strings.HasPrefix(since, "schema3.") {
		since = since[:len("schema3.")+8]
	}
	for _, series := range m.Series {
		for i := range series.Versions {
			v := &series.Versions[i]
			if v.AutoSelect == "manual" {
				v.DeprecatedSince = since
				v.AutoSelect = ""
			}
		}
	}
	m.SHA256 = ComputeSHA256(m)
	return marshalCatalog(m)
}

func project(m Manifest, schema int) Manifest {
	m.SchemaVersion = schema
	m.Signature = ""
	// Clone the slices so the source remains available to other projections.
	m.Series = append([]ManifestSeries(nil), m.Series...)
	for i := range m.Series {
		series := &m.Series[i]
		series.Versions = append([]ManifestVersion(nil), series.Versions...)
		for j := range series.Versions {
			v := &series.Versions[j]
			v.DownloadBytes = 0
			if schema == 3 {
				v.RegistryDigest = ""
				if v.AutoSelect == "manual" && !v.Deprecated {
					v.Deprecated = true
					v.DeprecatedSince = ""
					// Keep the policy as a marker until the projection has
					// its own version to use as deprecated_since.
					continue
				}
				v.AutoSelect = ""
			}
		}
	}
	return m
}

func projectionVersion(m Manifest, suffix string) string {
	series, _ := json.Marshal(m.Series)
	sum := sha256.Sum256(series)
	digest := hex.EncodeToString(sum[:])
	if publishedCatalogVersion.MatchString(m.CatalogVersion) {
		return m.CatalogVersion[:len("2006-01-02.")] + digest[:8] + suffix
	}
	if suffix == legacyVersionSuffix {
		return "schema3." + digest
	}
	return "schema4." + digest
}

func marshalCatalog(m Manifest) ([]byte, error) {
	body, err := json.MarshalIndent(m, "", "  ")
	return append(body, '\n'), err
}
