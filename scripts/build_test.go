package main

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestResolveNames(t *testing.T) {
	lines := []string{"1.24", "1.26", "1.27"}

	for _, testCase := range []struct {
		line, variant, version string
		expected               []string
	}{
		{"1.24", "alpine", "1.24.13", []string{"1.24-alpine", "1.24.13-alpine"}},
		{"1.24", "trixie", "1.24.13", []string{"1.24-trixie", "1.24.13-trixie", "1.24", "1.24.13"}},
		{"1.27", "alpine", "1.27.4", []string{"1.27-alpine", "1.27.4-alpine", "1-alpine", "latest-alpine"}},
		{"1.27", "trixie", "1.27.4", []string{"1.27-trixie", "1.27.4-trixie", "1-trixie", "latest-trixie", "1.27", "1.27.4", "1", "latest"}},
	} {
		if actual := resolveNames(lines, testCase.line, testCase.variant, testCase.version); !slices.Equal(actual, testCase.expected) {
			t.Errorf("resolveNames(%s, %s) = %q, expected %q", testCase.line, testCase.variant, actual, testCase.expected)
		}
	}
}

func TestPlanBuilds(t *testing.T) {
	digest := func(character string) string { return "sha256:" + strings.Repeat(character, 64) }
	basePins := configuration{"alpine": {"image": "docker.io/library/alpine:3.24", "digest": digest("a")}, "trixie": {"image": "docker.io/library/debian:trixie-slim", "digest": digest("a")}}
	pin := map[string]string{"version": "1.27.4", "amd64": digest("b"), "arm64": digest("c")}

	builds, err := planBuilds("1.27", configuration{"1.27": pin}, basePins)
	if err != nil {
		t.Fatal(err)
	}

	if len(builds) != 2 || builds[1].variant != "trixie" || builds[1].base != "docker.io/library/debian:trixie-slim@"+digest("a") || !maps.Equal(builds[1].pin, pin) {
		t.Errorf("planBuilds() = %+v", builds)
	}

	for _, testCase := range []struct {
		lines, basePins configuration
	}{
		{configuration{"1.27": {"version": "1.26.4", "amd64": digest("b"), "arm64": digest("c")}}, basePins},
		{configuration{"1.27": {"version": "1.27.4", "amd64": digest("b")}}, basePins},
		{configuration{"1.27": pin}, configuration{"alpine": {"image": "docker.io/library/alpine:3.24", "digest": "latest"}}},
		{configuration{"1.26": pin}, basePins},
	} {
		if _, err := planBuilds("1.27", testCase.lines, testCase.basePins); err == nil {
			t.Errorf("planBuilds(1.27, %v, %v) succeeded, expected an error", testCase.lines, testCase.basePins)
		}
	}
}

func TestBuildArguments(t *testing.T) {
	lines := configuration{
		"1.9":  {"version": "1.9.7", "amd64": "sha256:a", "arm64": "sha256:b"},
		"1.27": {"version": "1.27.4", "amd64": "sha256:c", "arm64": "sha256:d"},
	}

	toolPins := configuration{
		"docker":        {"image": "docker.io/library/docker:29-cli", "digest": "sha256:g"},
		"gobuildcache":  {"version": "1.9.0"},
		"golangci-lint": {"version": "2.15.0", "amd64": "sha256:e", "arm64": "sha256:f"},
	}

	arguments := buildArguments(toolPins, lines, "local")
	delete(arguments, "BUILD_DATE")

	expected := map[string]string{
		"BUILDER_GO_VERSION":         "1.27.4",
		"BUILDER_GO_SHA256_AMD64":    "sha256:c",
		"BUILDER_GO_SHA256_ARM64":    "sha256:d",
		"DOCKER_IMAGE":               "docker.io/library/docker:29-cli@sha256:g",
		"GOBUILDCACHE_VERSION":       "1.9.0",
		"GOLANGCI_LINT_VERSION":      "2.15.0",
		"GOLANGCI_LINT_SHA256_AMD64": "sha256:e",
		"GOLANGCI_LINT_SHA256_ARM64": "sha256:f",
		"VCS_REF":                    "local",
	}
	if !maps.Equal(arguments, expected) {
		t.Errorf("buildArguments() = %v, expected %v", arguments, expected)
	}
}

func TestPlanManifests(t *testing.T) {
	digest := func(character string) string { return "sha256:" + strings.Repeat(character, 64) }
	lines := configuration{"1.27": {"version": "1.27.4", "amd64": digest("e"), "arm64": digest("f")}}
	basePins := configuration{"trixie": {"image": "docker.io/library/debian:trixie-slim", "digest": digest("a")}}
	fingerprints := configuration{"1.27": {"trixie": digest("d")}}

	creations, err := planManifests(map[string]configuration{
		"amd64": {"1.27": {"trixie": digest("b")}},
		"arm64": {"1.27": {"trixie": digest("c")}},
	}, lines, basePins, fingerprints)
	if err != nil {
		t.Fatal(err)
	}

	if len(creations) != len(registries) {
		t.Fatalf("planManifests() = %d creations, expected %d", len(creations), len(registries))
	}

	expected := []string{
		"buildx", "imagetools", "create",
		"--annotation", "index:net.panascais.docker.ci-go.fingerprint=" + digest("d"),
		"--tag", "quay.io/panascais/ci-go:1.27-trixie",
		"--tag", "quay.io/panascais/ci-go:1.27.4-trixie",
		"--tag", "quay.io/panascais/ci-go:1-trixie",
		"--tag", "quay.io/panascais/ci-go:latest-trixie",
		"--tag", "quay.io/panascais/ci-go:1.27",
		"--tag", "quay.io/panascais/ci-go:1.27.4",
		"--tag", "quay.io/panascais/ci-go:1",
		"--tag", "quay.io/panascais/ci-go:latest",
		"ghcr.io/panascais-docker/ci-go/ci-go@" + digest("b"),
		"ghcr.io/panascais-docker/ci-go/ci-go@" + digest("c"),
	}
	if !slices.Equal(creations[2].arguments, expected) {
		t.Errorf("planManifests() = %q, expected %q", creations[2].arguments, expected)
	}

	if _, err := planManifests(map[string]configuration{"amd64": {"1.27": {"trixie": digest("b")}}}, lines, basePins, fingerprints); err == nil {
		t.Error("planManifests() without an arm64 digest succeeded, expected an error")
	}

	if _, err := planManifests(map[string]configuration{
		"amd64": {"1.27": {"trixie": digest("b")}},
		"arm64": {"1.27": {"trixie": digest("c")}},
	}, lines, basePins, configuration{}); err == nil {
		t.Error("planManifests() without a fingerprint succeeded, expected an error")
	}
}
