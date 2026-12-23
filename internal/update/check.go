package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
)

const maxManifestSize = 1 << 20

// Check reads the latest release manifest and resolves the asset for this
// platform when an update is available and the client is a desktop app.
func (c *Client) Check(ctx context.Context, current string) (Info, error) {
	manifest, err := c.latest(ctx)
	if err != nil {
		return Info{}, err
	}
	latest := strings.TrimPrefix(strings.TrimSpace(manifest.Version), "v")
	if latest == "" {
		return Info{}, errors.New("release manifest has no version")
	}
	current = strings.TrimSpace(current)
	info := Info{
		Current:     current,
		Latest:      latest,
		Dev:         isDevVersion(current),
		ReleaseURL:  strings.TrimSpace(manifest.ReleaseURL),
		Notes:       strings.TrimSpace(manifest.Notes),
		PublishedAt: strings.TrimSpace(manifest.PublishedAt),
		Desktop:     c.desktop,
	}
	info.Available = isNewer(latest, current)
	if !info.Available {
		return info, nil
	}
	info.Updates = releasesBetween(current, latest, manifest)
	if !c.desktop {
		return info, nil
	}
	assetName, err := AssetName(c.goos, c.goarch, latest)
	if err != nil {
		return info, err
	}
	for _, asset := range manifest.Assets {
		if asset.Name != assetName {
			continue
		}
		if strings.TrimSpace(asset.SHA256) == "" {
			return info, fmt.Errorf("release %s has no sha256 for %s", latest, assetName)
		}
		info.Asset = asset.Name
		info.AssetSize = asset.Size
		info.SHA256 = strings.ToLower(strings.TrimSpace(asset.SHA256))
		info.DownloadURL = c.assetURL(latest, asset.Name)
		return info, nil
	}
	return info, fmt.Errorf("release %s does not include %s", latest, assetName)
}

// releasesBetween collects the release notes for versions after current up to
// latest, newest first. The top-level manifest fields stay authoritative for
// the latest release; history entries without notes are ignored.
func releasesBetween(current, latest string, manifest Manifest) []Release {
	latest = strings.TrimPrefix(strings.TrimSpace(latest), "v")
	byVersion := make(map[string]Release)
	add := func(release Release) {
		version := strings.TrimPrefix(strings.TrimSpace(release.Version), "v")
		if version == "" {
			return
		}
		release.Version = version
		release.PublishedAt = strings.TrimSpace(release.PublishedAt)
		release.ReleaseURL = strings.TrimSpace(release.ReleaseURL)
		release.Notes = strings.TrimSpace(release.Notes)
		if release.Notes == "" {
			return
		}
		byVersion[version] = release
	}
	for _, release := range manifest.History {
		add(release)
	}
	add(Release{
		Version:     latest,
		PublishedAt: manifest.PublishedAt,
		ReleaseURL:  manifest.ReleaseURL,
		Notes:       manifest.Notes,
	})

	releases := make([]Release, 0, len(byVersion))
	for _, release := range byVersion {
		if !isNewer(release.Version, current) || isNewer(release.Version, latest) {
			continue
		}
		releases = append(releases, release)
	}
	sort.Slice(releases, func(i, j int) bool {
		cmp, ok := compareVersions(releases[i].Version, releases[j].Version)
		if !ok {
			return releases[i].Version > releases[j].Version
		}
		return cmp > 0
	})
	return releases
}

func (c *Client) latest(ctx context.Context) (Manifest, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.manifestURL, nil)
	if err != nil {
		return Manifest{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return Manifest{}, fmt.Errorf("read release manifest: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxManifestSize))
	if err != nil {
		return Manifest{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Manifest{}, fmt.Errorf("read release manifest: HTTP %d", resp.StatusCode)
	}
	var manifest Manifest
	if err := json.Unmarshal(body, &manifest); err != nil {
		return Manifest{}, fmt.Errorf("decode release manifest: %w", err)
	}
	return manifest, nil
}
