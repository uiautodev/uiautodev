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
	"sync"
)

const (
	maxManifestSize              = 1 << 20
	maxConcurrentReleaseRequests = 8
)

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

// Releases fetches the release notes for every version after current up to
// latest, newest first, using the version list and each version's release.json.
// Individual releases whose notes cannot be loaded are skipped; the latest
// release falls back to the manifest fields.
func (c *Client) Releases(ctx context.Context, current string) (ReleaseList, error) {
	current = strings.TrimSpace(current)
	result := ReleaseList{Current: current}
	manifest, err := c.latest(ctx)
	if err != nil {
		return result, err
	}
	latest := strings.TrimPrefix(strings.TrimSpace(manifest.Version), "v")
	if latest == "" {
		return result, errors.New("release manifest has no version")
	}
	result.Latest = latest
	if !isNewer(latest, current) {
		result.Updates = []Release{}
		return result, nil
	}
	versions, err := c.versions(ctx)
	if err != nil {
		return result, err
	}
	selected := versionsBetween(current, latest, versions)

	releases := make([]Release, len(selected))
	var wg sync.WaitGroup
	sem := make(chan struct{}, maxConcurrentReleaseRequests)
	for i, version := range selected {
		wg.Add(1)
		go func(i int, version string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()

			release, err := c.release(ctx, version)
			if err != nil {
				if version != latest {
					return
				}
				release = Release{
					Version:     latest,
					PublishedAt: strings.TrimSpace(manifest.PublishedAt),
					ReleaseURL:  strings.TrimSpace(manifest.ReleaseURL),
					Notes:       strings.TrimSpace(manifest.Notes),
				}
			}
			release.Version = version
			release.PublishedAt = strings.TrimSpace(release.PublishedAt)
			release.ReleaseURL = strings.TrimSpace(release.ReleaseURL)
			release.Notes = strings.TrimSpace(release.Notes)
			if release.Notes != "" {
				releases[i] = release
			}
		}(i, version)
	}
	wg.Wait()

	result.Updates = make([]Release, 0, len(releases))
	for _, release := range releases {
		if release.Notes != "" {
			result.Updates = append(result.Updates, release)
		}
	}
	return result, nil
}

// versionsBetween filters versions to the range after current up to latest,
// including latest even when the versions service lags behind the manifest.
func versionsBetween(current, latest string, versions []string) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, len(versions))
	add := func(version string) {
		version = strings.TrimPrefix(strings.TrimSpace(version), "v")
		if version == "" || seen[version] {
			return
		}
		if !isNewer(version, current) || isNewer(version, latest) {
			return
		}
		seen[version] = true
		out = append(out, version)
	}
	for _, version := range versions {
		add(version)
	}
	add(latest)
	sort.Slice(out, func(i, j int) bool {
		cmp, ok := compareVersions(out[i], out[j])
		if !ok {
			return out[i] > out[j]
		}
		return cmp > 0
	})
	return out
}

func (c *Client) versions(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.versionsURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("read release versions: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxManifestSize))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("read release versions: HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Versions []string `json:"versions"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode release versions: %w", err)
	}
	return payload.Versions, nil
}

func (c *Client) release(ctx context.Context, version string) (Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.assetURL(version, "release.json"), nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("read release %s: %w", version, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxManifestSize))
	if err != nil {
		return Release{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Release{}, fmt.Errorf("read release %s: HTTP %d", version, resp.StatusCode)
	}
	var manifest Manifest
	if err := json.Unmarshal(body, &manifest); err != nil {
		return Release{}, fmt.Errorf("decode release %s: %w", version, err)
	}
	notes := strings.TrimSpace(manifest.Notes)
	if notes == "" {
		return Release{}, fmt.Errorf("release %s has no notes", version)
	}
	return Release{
		Version:     version,
		PublishedAt: strings.TrimSpace(manifest.PublishedAt),
		ReleaseURL:  strings.TrimSpace(manifest.ReleaseURL),
		Notes:       notes,
	}, nil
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
