package main

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestChangedLines(t *testing.T) {
	linesBefore := configuration{"1.26": {"version": "1.26.9"}, "1.27": {"version": "1.27.3"}, "1.24": {"version": "1.24.13"}}
	lines := configuration{"1.26": {"version": "1.26.9"}, "1.27": {"version": "1.27.4"}, "1.28": {"version": "1.28.0"}}

	if changed := changedLines(lines, linesBefore); !slices.Equal(changed, []string{"1.27", "1.28"}) {
		t.Errorf("changedLines() = %v, expected [1.27 1.28]", changed)
	}

	if changed := changedLines(lines, lines); changed == nil || len(changed) != 0 {
		t.Errorf("changedLines() = %#v, expected an empty non-nil slice", changed)
	}
}

func TestResolveLines(t *testing.T) {
	digest := func(character string) string { return strings.Repeat(character, 64) }
	archives := func(amd64, arm64 string) []goFile {
		return []goFile{
			{OS: "darwin", Arch: "arm64", Kind: "archive", SHA256: digest("0")},
			{OS: "linux", Arch: "amd64", Kind: "installer", SHA256: digest("0")},
			{OS: "linux", Arch: "amd64", Kind: "archive", SHA256: amd64},
			{OS: "linux", Arch: "arm64", Kind: "archive", SHA256: arm64},
			{OS: "", Arch: "", Kind: "source", SHA256: digest("0")},
		}
	}

	releases := []goRelease{
		{Version: "go1.28rc1", Files: archives(digest("1"), digest("1"))},
		{Version: "go1.27.4", Stable: true, Files: archives(digest("a"), digest("b"))},
		{Version: "go1.27.5", Files: archives(digest("1"), digest("1"))},
		{Version: "go1.27.0", Stable: true, Files: archives(digest("1"), digest("1"))},
		{Version: "go1.24.13", Stable: true, Files: archives(digest("c"), digest("d"))},
		{Version: "go1.24.2", Stable: true, Files: archives(digest("1"), digest("1"))},
		{Version: "go1.23.12", Stable: true, Files: archives(digest("1"), digest("1"))},
		{Version: "go1.20", Stable: true, Files: archives(digest("1"), digest("1"))},
	}

	lines, err := resolveLines(releases)
	if err != nil {
		t.Fatal(err)
	}

	expected := configuration{
		"1.24": {"version": "1.24.13", "amd64": "sha256:" + digest("c"), "arm64": "sha256:" + digest("d")},
		"1.27": {"version": "1.27.4", "amd64": "sha256:" + digest("a"), "arm64": "sha256:" + digest("b")},
	}
	if !lines.equal(expected) {
		t.Errorf("resolveLines() = %v, expected %v", lines, expected)
	}

	releases[1].Files = releases[1].Files[:3]
	if _, err := resolveLines(releases); err == nil {
		t.Error("resolveLines() without an arm64 archive succeeded, expected an error")
	}

	if _, err := resolveLines(releases[len(releases)-2:]); err == nil {
		t.Error("resolveLines() without a release from the minimum line on succeeded, expected an error")
	}
}

func TestPin(t *testing.T) {
	gobuildcache := tools[0]

	pin, err := gobuildcache.pin([]githubRelease{
		{TagName: "v2.0.0"},
		{TagName: "v1.10.0", Prerelease: true},
		{TagName: "v1.9.1", Draft: true},
		{TagName: "nightly"},
		{TagName: "v1.9.0"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if expected := map[string]string{"version": "1.9.0"}; !maps.Equal(pin, expected) {
		t.Errorf("pin() = %v, expected %v", pin, expected)
	}

	if _, err := gobuildcache.pin([]githubRelease{{TagName: "v1.10.0", Prerelease: true}}); err == nil {
		t.Error("pin() without a stable release succeeded, expected an error")
	}

	digest := func(character string) string { return "sha256:" + strings.Repeat(character, 64) }
	golangciLint := tools[1]

	pin, err = golangciLint.pin([]githubRelease{
		{TagName: "v1.64.8", Assets: []githubAsset{{Name: "golangci-lint-1.64.8-linux-amd64.tar.gz", Digest: digest("0")}}},
		{TagName: "v2.15.0", Assets: []githubAsset{
			{Name: "golangci-lint-2.15.0-darwin-arm64.tar.gz", Digest: digest("0")},
			{Name: "golangci-lint-2.15.0-linux-amd64.tar.gz", Digest: digest("a")},
			{Name: "golangci-lint-2.15.0-linux-arm64.tar.gz", Digest: digest("b")},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	if expected := map[string]string{"version": "2.15.0", "amd64": digest("a"), "arm64": digest("b")}; !maps.Equal(pin, expected) {
		t.Errorf("pin() = %v, expected %v", pin, expected)
	}

	if _, err := golangciLint.pin([]githubRelease{{TagName: "v2.15.0", Assets: []githubAsset{{Name: "golangci-lint-2.15.0-linux-amd64.tar.gz", Digest: digest("a")}}}}); err == nil {
		t.Error("pin() without an arm64 asset succeeded, expected an error")
	}
}

func TestSortedKeys(t *testing.T) {
	if keys := sortedKeys(map[string]int{"1.9": 0, "1.27": 0, "1.24": 0, "trixie": 0, "gobuildcache": 0}); !slices.Equal(keys, []string{"gobuildcache", "trixie", "1.9", "1.24", "1.27"}) {
		t.Errorf("sortedKeys() = %v", keys)
	}
}
