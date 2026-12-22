package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mitncCopyrightNotice is the copyright line shared by build/config.yml and the
// packaging metadata generated from it.
const mitncCopyrightNotice = "Licensed under the MITNC-1.0 License."

// repoFile resolves a repository-relative path from the desktop package directory.
func repoFile(name string) string {
	return filepath.Join("..", name)
}

// TestLicenseMetadata guards the license metadata packaged with the app:
// LICENSE and README must carry the current MITNC-1.0 terms, while the
// generated Info.plist and info.json are rewritten from build/config.yml by
// update:build-assets, so a stale config would quietly restore old wording.
func TestLicenseMetadata(t *testing.T) {
	license, err := os.ReadFile(repoFile("LICENSE"))
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(license), "MIT + NO CLAUDE License (MITNC-1.0)"), "LICENSE must start with the MITNC-1.0 template")
	assert.Contains(t, string(license), "SPDX-License-Identifier: LicenseRef-MITNC-1.0")
	assert.Contains(t, string(license), "Permission is hereby granted, free of charge")
	assert.Contains(t, string(license), "NO CLAUDE EXCLUSION")
	assert.NotContains(t, string(license), "MIT License\n")

	readme, err := os.ReadFile(repoFile("README.md"))
	require.NoError(t, err)
	assert.Contains(t, string(readme), "MITNC-1.0 License")
	assert.NotContains(t, string(readme), "双授权")
	assert.NotContains(t, string(readme), "本项目采用 [MIT License]")

	readmeEN, err := os.ReadFile(repoFile("README.en.md"))
	require.NoError(t, err)
	assert.Contains(t, string(readmeEN), "MITNC-1.0 License")

	var pkg struct {
		License string `json:"license"`
	}
	data, err := os.ReadFile(repoFile("frontend/package.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &pkg))
	assert.Equal(t, "LicenseRef-MITNC-1.0", pkg.License)

	layout, err := os.ReadFile(repoFile("frontend/src/routes/+layout.svelte"))
	require.NoError(t, err)
	assert.Contains(t, string(layout), "&copy; 2026 UiautoDev")
	assert.NotContains(t, string(layout), "All rights reserved")

	for _, path := range []string{
		"build/config.yml",
		"build/darwin/Info.plist",
		"build/darwin/Info.dev.plist",
		"build/windows/info.json",
	} {
		data, err := os.ReadFile(repoFile(path))
		require.NoError(t, err)
		assert.Contains(t, string(data), mitncCopyrightNotice, "%s must carry the MITNC-1.0 copyright notice", path)
		assert.NotContains(t, string(data), "Licensed under the MIT License", "%s still advertises the old MIT license", path)
		assert.NotContains(t, string(data), "Free for personal", "%s still advertises the old dual license", path)
	}
}
